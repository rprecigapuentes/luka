package service_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/rprecigapuentes/luka/internal/service"
	"github.com/rprecigapuentes/luka/internal/store"
)

type fixture struct {
	svc *service.Service
	db  *store.Store
}

func setup(t *testing.T) fixture {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(filepath.Join(t.TempDir(), "luka.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	// 2026-12-23 03:00 UTC is still 2026-12-22 22:00 in Bogotá.
	clock := func() time.Time { return time.Date(2026, 12, 23, 3, 0, 0, 0, time.UTC) }
	n := 0
	svc := service.New(db, service.WithClock(clock), service.WithIDs(func() string { n++; return "id" + string(rune('0'+n)) }))
	for _, a := range []service.AccountInput{
		{ID: "nu", Name: "Nu", Kind: "savings", Currency: "COP", Opening: "200000", OpeningDate: "2026-12-01"},
		{ID: "card", Name: "Card", Kind: "credit_card", Currency: "COP", Opening: "0", OpeningDate: "2026-12-01"},
		{ID: "usd", Name: "USD", Kind: "savings", Currency: "USD", Opening: "10", OpeningDate: "2026-12-01"},
	} {
		if _, err := svc.CreateAccount(ctx, a); err != nil {
			t.Fatalf("CreateAccount %s: %v", a.ID, err)
		}
	}
	if err := svc.CreateCategory(ctx, service.CategoryInput{ID: "food", Name: "Food", InAllowance: true}); err != nil {
		t.Fatal(err)
	}
	return fixture{svc, db}
}

func expense(key string) service.ExpenseInput {
	return service.ExpenseInput{Amount: "50000", Account: "nu", Category: "food", Description: "lunch", IdempotencyKey: key, Source: "mcp"}
}

func TestRecordExpenseUpdatesBalanceAndDefaultsDateToBogotaToday(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	res, err := f.svc.RecordExpense(ctx, expense("k1"))
	if err != nil {
		t.Fatal(err)
	}
	if res.Transaction.Date != "2026-12-22" {
		t.Fatalf("date = %s, want the Bogotá day 2026-12-22", res.Transaction.Date)
	}
	if res.Transaction.Amount != "50000.00" || res.Transaction.Currency != "COP" {
		t.Fatalf("tx = %+v", res.Transaction)
	}
	if res.Balances["nu"] != "150000.00" {
		t.Fatalf("balance = %v, want 150000.00", res.Balances)
	}
}

// R2.1
func TestSameIdempotencyKeyStoresOneTransaction(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	a, err := f.svc.RecordExpense(ctx, expense("k1"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := f.svc.RecordExpense(ctx, expense("k1"))
	if err != nil {
		t.Fatal(err)
	}
	if a.Transaction.ID != b.Transaction.ID {
		t.Fatalf("ids differ: %s vs %s", a.Transaction.ID, b.Transaction.ID)
	}
	if !b.Replayed || a.Replayed {
		t.Fatalf("Replayed: first=%v second=%v", a.Replayed, b.Replayed)
	}
	list, err := f.svc.ListTransactions(ctx, service.ListFilter{})
	if err != nil || len(list.Transactions) != 1 {
		t.Fatalf("stored %d transactions, want 1 (%v)", len(list.Transactions), err)
	}
	if b.Balances["nu"] != "150000.00" {
		t.Fatalf("balance charged twice: %v", b.Balances)
	}
}

// R2.4
func TestSourceIsRecordedAndValidated(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	in := expense("k1")
	in.Source = "cli"
	res, err := f.svc.RecordExpense(ctx, in)
	if err != nil || res.Transaction.Source != "cli" {
		t.Fatalf("source = %q, %v", res.Transaction.Source, err)
	}
	in = expense("k2")
	in.Source = "carrier-pigeon"
	if _, err := f.svc.RecordExpense(ctx, in); fieldOf(err) != "source" {
		t.Fatalf("bad source: %v", err)
	}
	in.Source = ""
	if _, err := f.svc.RecordExpense(ctx, in); fieldOf(err) != "source" {
		t.Fatalf("missing source: %v", err)
	}
}

func fieldOf(err error) string {
	var fe *service.FieldError
	if errors.As(err, &fe) {
		return fe.Field
	}
	return ""
}

// R4.4 groundwork: invalid input names the field and writes nothing.
func TestInvalidInputNamesFieldAndWritesNothing(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	cases := []struct {
		name, field string
		mod         func(*service.ExpenseInput)
	}{
		{"zero amount", "amount", func(i *service.ExpenseInput) { i.Amount = "0" }},
		{"negative", "amount", func(i *service.ExpenseInput) { i.Amount = "-5" }},
		{"three decimals", "amount", func(i *service.ExpenseInput) { i.Amount = "10.001" }},
		{"not a number", "amount", func(i *service.ExpenseInput) { i.Amount = "abc" }},
		{"unknown account", "account", func(i *service.ExpenseInput) { i.Account = "nope" }},
		{"unknown category", "category", func(i *service.ExpenseInput) { i.Category = "nope" }},
		{"bad date", "date", func(i *service.ExpenseInput) { i.Date = "22/12/2026" }},
		{"no key", "idempotency_key", func(i *service.ExpenseInput) { i.IdempotencyKey = "" }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := expense("k-" + c.name)
			c.mod(&in)
			_, err := f.svc.RecordExpense(ctx, in)
			if got := fieldOf(err); got != c.field {
				t.Fatalf("field = %q (%v), want %q", got, err, c.field)
			}
		})
	}
	if list, _ := f.svc.ListTransactions(ctx, service.ListFilter{}); len(list.Transactions) != 0 {
		t.Fatalf("invalid input wrote %d rows", len(list.Transactions))
	}
}

func TestIncomeAndTransferAndCardPayment(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	if _, err := f.svc.RecordIncome(ctx, service.IncomeInput{Amount: "1000000", Account: "nu", Description: "salary", IdempotencyKey: "i1", Source: "mcp"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.RecordExpense(ctx, service.ExpenseInput{Amount: "300000", Account: "card", Category: "food", IdempotencyKey: "e1", Source: "mcp"}); err != nil {
		t.Fatal(err)
	}
	res, err := f.svc.Transfer(ctx, service.TransferInput{Amount: "300000", From: "nu", To: "card", IdempotencyKey: "x1", Source: "mcp"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Balances["nu"] != "900000.00" || res.Balances["card"] != "0.00" {
		t.Fatalf("balances = %v", res.Balances)
	}
	if _, err := f.svc.Transfer(ctx, service.TransferInput{Amount: "1", From: "nu", To: "nu", IdempotencyKey: "x2", Source: "mcp"}); fieldOf(err) != "to" {
		t.Fatalf("same account: %v", err)
	}
	if _, err := f.svc.Transfer(ctx, service.TransferInput{Amount: "1", From: "nu", To: "usd", IdempotencyKey: "x3", Source: "mcp"}); err == nil {
		t.Fatal("cross-currency transfer accepted")
	}
}

func TestBalancesComputedByService(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	if _, err := f.svc.RecordExpense(ctx, service.ExpenseInput{Amount: "100000", Account: "card", Category: "food", IdempotencyKey: "e1", Source: "mcp"}); err != nil {
		t.Fatal(err)
	}
	b, err := f.svc.Balances(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cop := b.Totals["COP"]
	if cop.Assets != "200000.00" || cop.Debt != "100000.00" || cop.NetWorth != "100000.00" {
		t.Fatalf("COP summary = %+v", cop)
	}
	if len(b.Accounts) != 3 {
		t.Fatalf("accounts = %+v", b.Accounts)
	}
}

func TestVoidExcludesFromBalanceAndKeepsRow(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	res, _ := f.svc.RecordExpense(ctx, expense("k1"))
	v, err := f.svc.Void(ctx, service.VoidInput{ID: res.Transaction.ID, Reason: "typo", Source: "mcp"})
	if err != nil {
		t.Fatal(err)
	}
	if v.Transaction.VoidReason != "typo" || v.Transaction.VoidedAt == "" || v.Balances["nu"] != "200000.00" {
		t.Fatalf("void result = %+v", v)
	}
	list, _ := f.svc.ListTransactions(ctx, service.ListFilter{})
	if len(list.Transactions) != 1 || list.Transactions[0].VoidedAt == "" {
		t.Fatalf("voided row missing: %+v", list.Transactions)
	}
	if _, err := f.svc.Void(ctx, service.VoidInput{ID: res.Transaction.ID, Reason: "again", Source: "mcp"}); err == nil {
		t.Fatal("double void accepted")
	}
	if _, err := f.svc.Void(ctx, service.VoidInput{ID: "ghost", Reason: "x", Source: "mcp"}); fieldOf(err) != "id" {
		t.Fatalf("unknown id: %v", err)
	}
	if _, err := f.svc.Void(ctx, service.VoidInput{ID: res.Transaction.ID, Source: "mcp"}); fieldOf(err) != "reason" {
		t.Fatalf("missing reason: %v", err)
	}
}

func TestListFilters(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	for i, d := range []string{"2026-12-10", "2026-12-15", "2026-12-20"} {
		in := expense("k" + d)
		in.Date = d
		in.Amount = []string{"1000", "2000", "3000"}[i]
		if _, err := f.svc.RecordExpense(ctx, in); err != nil {
			t.Fatal(err)
		}
	}
	got, err := f.svc.ListTransactions(ctx, service.ListFilter{From: "2026-12-12", To: "2026-12-20"})
	if err != nil || len(got.Transactions) != 2 {
		t.Fatalf("range = %d, %v", len(got.Transactions), err)
	}
	if got.Totals["COP"].Expense != "5000.00" {
		t.Fatalf("totals = %+v", got.Totals)
	}
	got, _ = f.svc.ListTransactions(ctx, service.ListFilter{Limit: 1})
	if len(got.Transactions) != 1 || got.Transactions[0].Date != "2026-12-20" {
		t.Fatalf("limit should keep the newest: %+v", got.Transactions)
	}
	if _, err := f.svc.ListTransactions(ctx, service.ListFilter{From: "bad"}); fieldOf(err) != "from" {
		t.Fatalf("bad from: %v", err)
	}
}

func TestCreateAccountValidation(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	bad := service.AccountInput{ID: "x", Name: "X", Kind: "savings", Currency: "JPY", Opening: "0", OpeningDate: "2026-12-01"}
	if _, err := f.svc.CreateAccount(ctx, bad); fieldOf(err) != "currency" {
		t.Fatalf("currency: %v", err)
	}
	bad.Currency, bad.Kind = "COP", "piggy"
	if _, err := f.svc.CreateAccount(ctx, bad); fieldOf(err) != "kind" {
		t.Fatalf("kind: %v", err)
	}
	dup := service.AccountInput{ID: "nu", Name: "Nu", Kind: "savings", Currency: "COP", Opening: "0", OpeningDate: "2026-12-01"}
	if _, err := f.svc.CreateAccount(ctx, dup); !errors.Is(err, store.ErrExists) {
		t.Fatalf("duplicate: %v", err)
	}
}

func setAllowance(t *testing.T, f fixture) {
	t.Helper()
	if _, err := f.svc.SetAllowance(context.Background(), service.AllowanceInput{Amount: "250000", Currency: "COP", WeekStartDay: "tuesday", StartsOn: "2026-12-22"}); err != nil {
		t.Fatal(err)
	}
}

// R3.1 and R3.2 through the service.
func TestWeekAllowanceReportsWhatIsLeft(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	setAllowance(t, f)
	in := expense("k1")
	in.Amount = "70000"
	res, err := f.svc.RecordExpense(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if res.AllowanceLeft != "180000.00" {
		t.Fatalf("AllowanceLeft = %q, want 180000.00", res.AllowanceLeft)
	}
	w, err := f.svc.WeekAllowance(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if w.WeekFrom != "2026-12-22" || w.WeekTo != "2026-12-28" || w.Allowance != "250000.00" ||
		w.Spent != "70000.00" || w.CarriedOver != "0.00" || w.Left != "180000.00" || w.Currency != "COP" {
		t.Fatalf("week = %+v", w)
	}
}

// R3.3 through the service: a category outside the allowance leaves it untouched.
func TestCategoryOutsideAllowance(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	setAllowance(t, f)
	if err := f.svc.CreateCategory(ctx, service.CategoryInput{ID: "rent", Name: "Rent"}); err != nil {
		t.Fatal(err)
	}
	in := expense("k1")
	in.Category, in.Amount = "rent", "900000"
	if _, err := f.svc.RecordExpense(ctx, in); err != nil {
		t.Fatal(err)
	}
	w, _ := f.svc.WeekAllowance(ctx, "")
	if w.Left != "250000.00" {
		t.Fatalf("rent reduced the allowance: %+v", w)
	}
}

// R1.10: 2026-12-29 03:00 UTC is Monday 22:00 in Bogotá, still the old week.
func TestBogotaDecidesTheWeek(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(filepath.Join(t.TempDir(), "luka.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	clock := func() time.Time { return time.Date(2026, 12, 29, 3, 0, 0, 0, time.UTC) }
	svc := service.New(db, service.WithClock(clock))
	if _, err := svc.SetAllowance(ctx, service.AllowanceInput{Amount: "250000", Currency: "COP", WeekStartDay: "tuesday", StartsOn: "2026-12-22"}); err != nil {
		t.Fatal(err)
	}
	w, err := svc.WeekAllowance(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if w.WeekFrom != "2026-12-22" || w.WeekTo != "2026-12-28" {
		t.Fatalf("week = %s..%s, want 2026-12-22..2026-12-28 (UTC would say the next week)", w.WeekFrom, w.WeekTo)
	}
}

func TestWeekAllowanceErrors(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	if _, err := f.svc.WeekAllowance(ctx, ""); !errors.Is(err, service.ErrNoAllowance) {
		t.Fatalf("no rule: %v", err)
	}
	setAllowance(t, f)
	if _, err := f.svc.WeekAllowance(ctx, "2026-12-01"); fieldOf(err) != "date" {
		t.Fatalf("before rule: %v", err)
	}
	bad := service.AllowanceInput{Amount: "1", Currency: "COP", WeekStartDay: "tuesday", StartsOn: "2026-12-23"}
	if _, err := f.svc.SetAllowance(ctx, bad); fieldOf(err) != "starts_on" {
		t.Fatalf("starts_on weekday: %v", err)
	}
	bad = service.AllowanceInput{Amount: "1", Currency: "COP", WeekStartDay: "someday"}
	if _, err := f.svc.SetAllowance(ctx, bad); fieldOf(err) != "week_start_day" {
		t.Fatalf("weekday name: %v", err)
	}
}

func TestListAccountsAndCategories(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	accs, err := f.svc.ListAccounts(ctx)
	if err != nil || len(accs) != 3 || accs[0].ID != "nu" || accs[1].Kind != "credit_card" || accs[2].Currency != "USD" {
		t.Fatalf("ListAccounts = %+v, %v", accs, err)
	}
	cats, err := f.svc.ListCategories(ctx)
	if err != nil || len(cats) != 1 || cats[0].ID != "food" || !cats[0].InAllowance {
		t.Fatalf("ListCategories = %+v, %v", cats, err)
	}
}
