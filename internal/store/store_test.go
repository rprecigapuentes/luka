package store_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rprecigapuentes/luka/internal/ledger"
	"github.com/rprecigapuentes/luka/internal/money"
	"github.com/rprecigapuentes/luka/internal/store"
)

func open(t *testing.T) (*store.Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "nested", "luka.db")
	s, err := store.Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, path
}

func cop(t *testing.T, s string) money.Amount {
	t.Helper()
	a, err := money.Parse(s, money.COP)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func day(t *testing.T, s string) ledger.Date {
	t.Helper()
	d, err := ledger.ParseDate(s)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func account(t *testing.T, id string, kind ledger.AccountKind, opening string) ledger.Account {
	t.Helper()
	a, err := ledger.NewAccount(id, id, kind, cop(t, opening), day(t, "2026-12-01"))
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// R5.3: all data lives in one SQLite file at the path the owner chooses.
func TestOpenCreatesFileAtChosenPath(t *testing.T) {
	s, path := open(t)
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("database file not at %s: %v", path, err)
	}
	v, err := s.SchemaVersion(context.Background())
	if err != nil || v < 1 {
		t.Fatalf("SchemaVersion = %d, %v", v, err)
	}
}

func TestReopenKeepsDataAndMigrationsAreIdempotent(t *testing.T) {
	ctx := context.Background()
	s, path := open(t)
	if err := s.AddAccount(ctx, account(t, "nu", ledger.Savings, "200000")); err != nil {
		t.Fatal(err)
	}
	v1, _ := s.SchemaVersion(ctx)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s2, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s2.Close() }()
	if v2, _ := s2.SchemaVersion(ctx); v2 != v1 {
		t.Fatalf("version %d after reopen, was %d", v2, v1)
	}
	accs, err := s2.Accounts(ctx)
	if err != nil || len(accs) != 1 || accs[0].Opening.String() != "200000.00" {
		t.Fatalf("Accounts = %+v, %v", accs, err)
	}
}

func TestAccountRoundTripAndDuplicate(t *testing.T) {
	ctx := context.Background()
	s, _ := open(t)
	card := account(t, "card", ledger.CreditCard, "-1500000")
	if err := s.AddAccount(ctx, card); err != nil {
		t.Fatal(err)
	}
	if err := s.AddAccount(ctx, card); !errors.Is(err, store.ErrExists) {
		t.Fatalf("duplicate account: %v, want ErrExists", err)
	}
	got, err := s.Account(ctx, "card")
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != ledger.CreditCard || got.Opening.String() != "-1500000.00" || got.OpeningDate.String() != "2026-12-01" {
		t.Fatalf("got %+v", got)
	}
	if _, err := s.Account(ctx, "nope"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing account: %v, want ErrNotFound", err)
	}
}

func TestCategories(t *testing.T) {
	ctx := context.Background()
	s, _ := open(t)
	if err := s.AddCategory(ctx, store.Category{ID: "food", Name: "Food", InAllowance: true}); err != nil {
		t.Fatal(err)
	}
	if err := s.AddCategory(ctx, store.Category{ID: "rent", Name: "Rent"}); err != nil {
		t.Fatal(err)
	}
	cats, err := s.Categories(ctx)
	if err != nil || len(cats) != 2 {
		t.Fatalf("Categories = %+v, %v", cats, err)
	}
	if !cats[0].InAllowance || cats[1].InAllowance {
		t.Fatalf("in_allowance lost: %+v", cats)
	}
}

func seed(t *testing.T, s *store.Store) (ledger.Account, ledger.Account) {
	t.Helper()
	ctx := context.Background()
	nu, card := account(t, "nu", ledger.Savings, "200000"), account(t, "card", ledger.CreditCard, "0")
	for _, a := range []ledger.Account{nu, card} {
		if err := s.AddAccount(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.AddCategory(ctx, store.Category{ID: "food", Name: "Food", InAllowance: true}); err != nil {
		t.Fatal(err)
	}
	return nu, card
}

func TestTransactionRoundTrip(t *testing.T) {
	ctx := context.Background()
	s, _ := open(t)
	nu, card := seed(t, s)
	created := time.Date(2026, 12, 22, 15, 0, 0, 0, time.UTC)

	exp, _ := ledger.NewExpense("t1", day(t, "2026-12-22"), nu, cop(t, "50000"), "food", "lunch")
	xfer, _ := ledger.NewTransfer("t2", day(t, "2026-12-23"), nu, card, cop(t, "10000"), "pay card")
	if err := s.AddTransaction(ctx, exp, "k1", "mcp", created); err != nil {
		t.Fatal(err)
	}
	if err := s.AddTransaction(ctx, xfer, "k2", "cli", created); err != nil {
		t.Fatal(err)
	}

	recs, err := s.Transactions(ctx)
	if err != nil || len(recs) != 2 {
		t.Fatalf("Transactions = %d, %v", len(recs), err)
	}
	r := recs[0]
	if r.ID != "t1" || r.Kind != ledger.Expense || r.Category != "food" || r.Key != "k1" || r.Source != "mcp" || !r.CreatedAt.Equal(created) {
		t.Fatalf("record = %+v", r)
	}
	if len(recs[1].Entries) != 2 || recs[1].Entries[0].AccountID != "nu" || recs[1].Entries[0].Amount.String() != "-10000.00" {
		t.Fatalf("transfer entries = %+v", recs[1].Entries)
	}
}

// R2.1 at the storage level: a repeated key is rejected by the database.
func TestDuplicateKeyIsRejectedAndFindable(t *testing.T) {
	ctx := context.Background()
	s, _ := open(t)
	nu, _ := seed(t, s)
	a, _ := ledger.NewExpense("t1", day(t, "2026-12-22"), nu, cop(t, "1000"), "food", "")
	b, _ := ledger.NewExpense("t2", day(t, "2026-12-22"), nu, cop(t, "1000"), "food", "")
	if err := s.AddTransaction(ctx, a, "same", "mcp", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := s.AddTransaction(ctx, b, "same", "mcp", time.Now()); !errors.Is(err, store.ErrExists) {
		t.Fatalf("duplicate key: %v, want ErrExists", err)
	}
	r, err := s.TransactionByKey(ctx, "same")
	if err != nil || r.ID != "t1" {
		t.Fatalf("ByKey = %+v, %v", r, err)
	}
	if _, err := s.TransactionByKey(ctx, "other"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing key: %v", err)
	}
}

// R2.3: the row stays, with the void time and reason.
func TestVoidKeepsRow(t *testing.T) {
	ctx := context.Background()
	s, _ := open(t)
	nu, _ := seed(t, s)
	tx, _ := ledger.NewExpense("t1", day(t, "2026-12-22"), nu, cop(t, "1000"), "food", "")
	if err := s.AddTransaction(ctx, tx, "k", "mcp", time.Now()); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)
	if err := s.VoidTransaction(ctx, "t1", "typo", at); err != nil {
		t.Fatal(err)
	}
	r, err := s.Transaction(ctx, "t1")
	if err != nil || !r.Voided() || r.VoidReason != "typo" || !r.VoidedAt.Equal(at) {
		t.Fatalf("after void: %+v, %v", r, err)
	}
	if err := s.VoidTransaction(ctx, "t1", "again", at); !errors.Is(err, ledger.ErrAlreadyVoided) {
		t.Fatalf("second void: %v", err)
	}
	if err := s.VoidTransaction(ctx, "zzz", "x", at); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown id: %v", err)
	}
}

func TestEntriesNeedKnownAccountAndCategory(t *testing.T) {
	ctx := context.Background()
	s, _ := open(t)
	nu, _ := seed(t, s)
	ghost := account(t, "ghost", ledger.Cash, "0")
	tx, _ := ledger.NewExpense("t1", day(t, "2026-12-22"), ghost, cop(t, "1000"), "food", "")
	if err := s.AddTransaction(ctx, tx, "k", "mcp", time.Now()); err == nil {
		t.Fatal("unknown account accepted")
	}
	tx, _ = ledger.NewExpense("t2", day(t, "2026-12-22"), nu, cop(t, "1000"), "nope", "")
	if err := s.AddTransaction(ctx, tx, "k2", "mcp", time.Now()); err == nil {
		t.Fatal("unknown category accepted")
	}
	if recs, _ := s.Transactions(ctx); len(recs) != 0 {
		t.Fatalf("partial writes left %d rows", len(recs))
	}
}

func TestAllowanceRulesCloseThePreviousOne(t *testing.T) {
	ctx := context.Background()
	s, _ := open(t)
	r1, _ := ledger.NewAllowanceRule(cop(t, "250000"), time.Tuesday, day(t, "2026-12-01"))
	r2, _ := ledger.NewAllowanceRule(cop(t, "300000"), time.Tuesday, day(t, "2026-12-29"))
	if err := s.AddAllowanceRule(ctx, r1); err != nil {
		t.Fatal(err)
	}
	if err := s.AddAllowanceRule(ctx, r2); err != nil {
		t.Fatal(err)
	}
	rules, err := s.AllowanceRules(ctx)
	if err != nil || len(rules) != 2 {
		t.Fatalf("rules = %+v, %v", rules, err)
	}
	if rules[0].EndsOn.String() != "2026-12-28" || !rules[1].EndsOn.IsZero() {
		t.Fatalf("ends: %s / %s", rules[0].EndsOn, rules[1].EndsOn)
	}
	if rules[1].Amount.String() != "300000.00" || rules[1].WeekStart != time.Tuesday {
		t.Fatalf("rule 2 = %+v", rules[1])
	}
	older, _ := ledger.NewAllowanceRule(cop(t, "1"), time.Tuesday, day(t, "2026-12-15"))
	if err := s.AddAllowanceRule(ctx, older); err == nil {
		t.Fatal("rule starting before the current one accepted")
	}
}
