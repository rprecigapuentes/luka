package ledger_test

import (
	"errors"
	"testing"
	"time"

	"github.com/rprecigapuentes/luka/internal/ledger"
	"github.com/rprecigapuentes/luka/internal/money"
)

func cop(t *testing.T, s string) money.Amount {
	t.Helper()
	a, err := money.Parse(s, money.COP)
	if err != nil {
		t.Fatalf("money.Parse(%q): %v", s, err)
	}
	return a
}

func day(t *testing.T, s string) ledger.Date {
	t.Helper()
	d, err := ledger.ParseDate(s)
	if err != nil {
		t.Fatalf("ParseDate(%q): %v", s, err)
	}
	return d
}

func account(t *testing.T, id string, kind ledger.AccountKind, opening string) ledger.Account {
	t.Helper()
	a, err := ledger.NewAccount(id, id, kind, cop(t, opening), day(t, "2026-12-01"))
	if err != nil {
		t.Fatalf("NewAccount(%s): %v", id, err)
	}
	return a
}

func totals(t *testing.T, txs []ledger.Transaction, from, to string) map[money.Currency]ledger.Total {
	t.Helper()
	tot, err := ledger.Totals(txs, day(t, from), day(t, to))
	if err != nil {
		t.Fatalf("Totals: %v", err)
	}
	return tot
}

func balance(t *testing.T, a ledger.Account, txs []ledger.Transaction) string {
	t.Helper()
	b, err := ledger.Balance(a, txs)
	if err != nil {
		t.Fatalf("Balance(%s): %v", a.ID, err)
	}
	return b.String()
}

// R1.1
func TestExpenseReducesBalance(t *testing.T) {
	nu := account(t, "nu", ledger.Savings, "200000")
	tx, err := ledger.NewExpense("t1", day(t, "2026-12-22"), nu, cop(t, "50000"), "delivery", "lunch")
	if err != nil {
		t.Fatal(err)
	}
	if got := balance(t, nu, []ledger.Transaction{tx}); got != "150000.00" {
		t.Errorf("balance = %s; want 150000.00", got)
	}
}

// R1.2
func TestIncomeIncreasesBalance(t *testing.T) {
	nu := account(t, "nu", ledger.Savings, "0")
	tx, err := ledger.NewIncome("t1", day(t, "2026-12-28"), nu, cop(t, "1000000"), "salary")
	if err != nil {
		t.Fatal(err)
	}
	if got := balance(t, nu, []ledger.Transaction{tx}); got != "1000000.00" {
		t.Errorf("balance = %s; want 1000000.00", got)
	}
}

// R1.3
func TestTransferLeavesTotalsUnchanged(t *testing.T) {
	nu := account(t, "nu", ledger.Savings, "500000")
	nequi := account(t, "nequi", ledger.Savings, "0")
	tx, err := ledger.NewTransfer("t1", day(t, "2026-12-22"), nu, nequi, cop(t, "100000"), "move")
	if err != nil {
		t.Fatal(err)
	}
	txs := []ledger.Transaction{tx}
	if got := balance(t, nu, txs); got != "400000.00" {
		t.Errorf("from balance = %s; want 400000.00", got)
	}
	if got := balance(t, nequi, txs); got != "100000.00" {
		t.Errorf("to balance = %s; want 100000.00", got)
	}
	tot := totals(t, txs, "2026-12-01", "2026-12-31")
	if len(tot) != 0 {
		t.Errorf("totals = %v; want none", tot)
	}
}

// R1.4
func TestCardPayment(t *testing.T) {
	savings := account(t, "bogota", ledger.Savings, "1000000")
	card := account(t, "nu-card", ledger.CreditCard, "-6559275.33")
	tx, err := ledger.NewTransfer("t1", day(t, "2026-12-28"), savings, card, cop(t, "300000"), "card payment")
	if err != nil {
		t.Fatal(err)
	}
	txs := []ledger.Transaction{tx}
	if got := balance(t, savings, txs); got != "700000.00" {
		t.Errorf("savings = %s; want 700000.00", got)
	}
	if got := balance(t, card, txs); got != "-6259275.33" {
		t.Errorf("card = %s; want -6259275.33", got)
	}
	if tot := totals(t, txs, "2026-12-01", "2026-12-31"); len(tot) != 0 {
		t.Errorf("totals = %v; want no expense", tot)
	}
}

// R1.5
func TestCardPurchaseCountsOnceAndIncreasesDebt(t *testing.T) {
	card := account(t, "rappi", ledger.CreditCard, "-1453204.88")
	tx, err := ledger.NewExpense("t1", day(t, "2026-12-22"), card, cop(t, "35000"), "delivery", "pizza")
	if err != nil {
		t.Fatal(err)
	}
	txs := []ledger.Transaction{tx}
	if got := balance(t, card, txs); got != "-1488204.88" {
		t.Errorf("card = %s; want -1488204.88", got)
	}
	tot := totals(t, txs, "2026-12-01", "2026-12-31")
	if got := tot[money.COP].Expense.String(); got != "35000.00" {
		t.Errorf("expense = %s; want 35000.00", got)
	}
	if !tot[money.COP].Income.IsZero() {
		t.Errorf("income = %s; want 0", tot[money.COP].Income)
	}
}

// R1.6 at the domain boundary
func TestRejectsNonPositive(t *testing.T) {
	nu := account(t, "nu", ledger.Savings, "0")
	nequi := account(t, "nequi", ledger.Savings, "0")
	for _, s := range []string{"0", "-1"} {
		if _, err := ledger.NewExpense("t", day(t, "2026-12-22"), nu, cop(t, s), "c", "d"); !errors.Is(err, money.ErrNotPositive) {
			t.Errorf("expense %s error = %v; want ErrNotPositive", s, err)
		}
		if _, err := ledger.NewIncome("t", day(t, "2026-12-22"), nu, cop(t, s), "d"); !errors.Is(err, money.ErrNotPositive) {
			t.Errorf("income %s error = %v; want ErrNotPositive", s, err)
		}
		if _, err := ledger.NewTransfer("t", day(t, "2026-12-22"), nu, nequi, cop(t, s), "d"); !errors.Is(err, money.ErrNotPositive) {
			t.Errorf("transfer %s error = %v; want ErrNotPositive", s, err)
		}
	}
}

// R1.7: a transaction's currency must match its account's.
func TestCurrencyMustMatchAccount(t *testing.T) {
	nu := account(t, "nu", ledger.Savings, "0")
	usd, _ := money.Parse("10", money.USD)
	if _, err := ledger.NewExpense("t", day(t, "2026-12-22"), nu, usd, "c", "d"); !errors.Is(err, money.ErrCurrencyMismatch) {
		t.Errorf("error = %v; want ErrCurrencyMismatch", err)
	}
	wallet, err := ledger.NewAccount("w", "wallet", ledger.Cash, money.Zero(money.USD), day(t, "2026-12-01"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ledger.NewTransfer("t", day(t, "2026-12-22"), nu, wallet, cop(t, "10"), "d"); !errors.Is(err, money.ErrCurrencyMismatch) {
		t.Errorf("cross-currency transfer error = %v; want ErrCurrencyMismatch", err)
	}
}

func TestTransferNeedsTwoAccounts(t *testing.T) {
	nu := account(t, "nu", ledger.Savings, "100")
	if _, err := ledger.NewTransfer("t", day(t, "2026-12-22"), nu, nu, cop(t, "10"), "d"); !errors.Is(err, ledger.ErrSameAccount) {
		t.Errorf("error = %v; want ErrSameAccount", err)
	}
}

// R1.8
func TestOpeningBalanceIsNotIncome(t *testing.T) {
	nu := account(t, "nu", ledger.Savings, "902254.93")
	if got := balance(t, nu, nil); got != "902254.93" {
		t.Errorf("balance = %s; want 902254.93", got)
	}
	if tot := totals(t, nil, "2026-01-01", "2026-12-31"); len(tot) != 0 {
		t.Errorf("totals = %v; want none", tot)
	}
}

func TestAccountValidation(t *testing.T) {
	d := day(t, "2026-12-01")
	if _, err := ledger.NewAccount("", "x", ledger.Savings, cop(t, "0"), d); !errors.Is(err, ledger.ErrInvalid) {
		t.Errorf("empty id error = %v; want ErrInvalid", err)
	}
	if _, err := ledger.NewAccount("x", "", ledger.Savings, cop(t, "0"), d); !errors.Is(err, ledger.ErrInvalid) {
		t.Errorf("empty name error = %v; want ErrInvalid", err)
	}
	if _, err := ledger.NewAccount("x", "x", ledger.AccountKind("stocks"), cop(t, "0"), d); !errors.Is(err, ledger.ErrInvalid) {
		t.Errorf("bad kind error = %v; want ErrInvalid", err)
	}
	if _, err := ledger.NewAccount("x", "x", ledger.Savings, money.Amount{}, d); !errors.Is(err, money.ErrCurrency) {
		t.Errorf("zero-value amount error = %v; want ErrCurrency", err)
	}
}

// R2.2 and R2.3
func TestVoid(t *testing.T) {
	nu := account(t, "nu", ledger.Savings, "200000")
	tx, err := ledger.NewExpense("t1", day(t, "2026-12-22"), nu, cop(t, "50000"), "delivery", "typo")
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 22, 20, 0, 0, 0, time.UTC)
	voided, err := tx.Void("entered twice", at)
	if err != nil {
		t.Fatal(err)
	}
	txs := []ledger.Transaction{voided}
	if got := balance(t, nu, txs); got != "200000.00" {
		t.Errorf("balance after void = %s; want 200000.00", got)
	}
	if tot := totals(t, txs, "2026-12-01", "2026-12-31"); len(tot) != 0 {
		t.Errorf("totals after void = %v; want none", tot)
	}
	if !voided.Voided() || voided.VoidReason != "entered twice" || !voided.VoidedAt.Equal(at) {
		t.Errorf("voided row = %+v; want reason and time kept", voided)
	}
	if voided.ID != tx.ID || len(voided.Entries) != len(tx.Entries) {
		t.Error("void must keep the row and its entries")
	}
	if tx.Voided() {
		t.Error("Void must not modify the original value")
	}
	if _, err := voided.Void("again", at); !errors.Is(err, ledger.ErrAlreadyVoided) {
		t.Errorf("double void error = %v; want ErrAlreadyVoided", err)
	}
	if _, err := tx.Void("", at); !errors.Is(err, ledger.ErrInvalid) {
		t.Errorf("empty reason error = %v; want ErrInvalid", err)
	}
}

func TestTotalsWindowAndKinds(t *testing.T) {
	nu := account(t, "nu", ledger.Savings, "0")
	in, _ := ledger.NewIncome("a", day(t, "2026-12-28"), nu, cop(t, "4600000"), "salary")
	ex1, _ := ledger.NewExpense("b", day(t, "2026-12-22"), nu, cop(t, "35000"), "delivery", "x")
	ex2, _ := ledger.NewExpense("c", day(t, "2027-01-02"), nu, cop(t, "20000"), "taxi", "outside window")
	tot := totals(t, []ledger.Transaction{in, ex1, ex2}, "2026-12-01", "2026-12-31")
	if got := tot[money.COP].Income.String(); got != "4600000.00" {
		t.Errorf("income = %s", got)
	}
	if got := tot[money.COP].Expense.String(); got != "35000.00" {
		t.Errorf("expense = %s; the January expense must be excluded", got)
	}
}

func TestNetWorth(t *testing.T) {
	nu := account(t, "nu", ledger.Savings, "902254.93")
	nequi := account(t, "nequi", ledger.Savings, "391530.19")
	card := account(t, "nu-card", ledger.CreditCard, "-6559275.33")
	loan := account(t, "bogota-loan", ledger.Loan, "-5802154")
	nw, err := ledger.NetWorth([]ledger.Account{nu, nequi, card, loan}, nil)
	if err != nil {
		t.Fatal(err)
	}
	s := nw[money.COP]
	if s.Assets.String() != "1293785.12" || s.Debt.String() != "12361429.33" || s.NetWorth.String() != "-11067644.21" {
		t.Errorf("summary = assets %s, debt %s, net %s", s.Assets, s.Debt, s.NetWorth)
	}
}

func TestParseDate(t *testing.T) {
	for _, bad := range []string{"", "2026-13-01", "2026-02-30", "22/12/2026", "2026-12-22T10:00:00Z"} {
		if _, err := ledger.ParseDate(bad); !errors.Is(err, ledger.ErrInvalid) {
			t.Errorf("ParseDate(%q) error = %v; want ErrInvalid", bad, err)
		}
	}
	d := day(t, "2026-12-22")
	if d.String() != "2026-12-22" {
		t.Errorf("String = %q", d.String())
	}
	if !d.Before(day(t, "2026-12-23")) || d.After(day(t, "2026-12-23")) {
		t.Error("date ordering is wrong")
	}
}

func TestTotalsOverflowIsAnError(t *testing.T) {
	nu := account(t, "nu", ledger.Savings, "0")
	huge := money.FromMinor(1<<62, money.COP)
	a, _ := ledger.NewIncome("a", day(t, "2026-12-01"), nu, huge, "x")
	b, _ := ledger.NewIncome("b", day(t, "2026-12-02"), nu, huge, "y")
	if _, err := ledger.Totals([]ledger.Transaction{a, b}, day(t, "2026-12-01"), day(t, "2026-12-31")); !errors.Is(err, money.ErrOverflow) {
		t.Errorf("error = %v; want ErrOverflow", err)
	}
}
