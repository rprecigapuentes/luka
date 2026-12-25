package ledger_test

import (
	"testing"

	"github.com/rprecigapuentes/luka/internal/ledger"
	"github.com/rprecigapuentes/luka/internal/money"
)

// R19.10: receivable and payable are ordinary account kinds for net worth.
// The sign of the balance decides whether an account is an asset or a debt,
// as for every account; the kind does not.
func TestNetWorthReceivablePayable(t *testing.T) {
	savings := account(t, "nu", ledger.Savings, "1000000")
	receivable := account(t, "receivable-cop", ledger.Receivable, "0")
	payable := account(t, "payable-cop", ledger.Payable, "0")
	if receivable.Kind != "receivable" || payable.Kind != "payable" {
		t.Fatalf("kinds are %q and %q", receivable.Kind, payable.Kind)
	}
	// Lending 500000 moves money into the receivable; borrowing 300000 moves
	// it out of the payable. Both are transfers.
	lend, err := ledger.NewTransfer("lend", day(t, "2026-12-10"), savings, receivable, cop(t, "500000"), "lent")
	if err != nil {
		t.Fatal(err)
	}
	borrow, err := ledger.NewTransfer("borrow", day(t, "2026-12-11"), payable, savings, cop(t, "300000"), "borrowed")
	if err != nil {
		t.Fatal(err)
	}
	txs := []ledger.Transaction{lend, borrow}
	accounts := []ledger.Account{savings, receivable, payable}
	for id, want := range map[string]string{"nu": "800000.00", "receivable-cop": "500000.00", "payable-cop": "-300000.00"} {
		for _, a := range accounts {
			if a.ID == id {
				if got := balance(t, a, txs); got != want {
					t.Errorf("balance of %s = %s, want %s", id, got, want)
				}
			}
		}
	}
	nw, err := ledger.NetWorth(accounts, txs)
	if err != nil {
		t.Fatal(err)
	}
	s := nw[money.COP]
	// Assets: savings 800000 + receivable 500000; debt: payable 300000.
	// Net worth is what it was before lending and borrowing: 1000000.
	if s.Assets.String() != "1300000.00" || s.Debt.String() != "300000.00" || s.NetWorth.String() != "1000000.00" {
		t.Errorf("summary = assets %s, debt %s, net %s", s.Assets, s.Debt, s.NetWorth)
	}
	if len(nw) != 1 {
		t.Errorf("%d currencies in the summary, want 1", len(nw))
	}

	// The kind never overrides the sign: a receivable that went negative is
	// debt, a payable that went positive is an asset.
	over, err := ledger.NewTransfer("over", day(t, "2026-12-12"), receivable, savings, cop(t, "700000"), "overpaid")
	if err != nil {
		t.Fatal(err)
	}
	back, err := ledger.NewTransfer("back", day(t, "2026-12-13"), savings, payable, cop(t, "400000"), "repaid more")
	if err != nil {
		t.Fatal(err)
	}
	txs = append(txs, over, back)
	nw, err = ledger.NetWorth(accounts, txs)
	if err != nil {
		t.Fatal(err)
	}
	s = nw[money.COP]
	// savings 800000+700000-400000 = 1100000; receivable -200000; payable +100000.
	if s.Assets.String() != "1200000.00" || s.Debt.String() != "200000.00" || s.NetWorth.String() != "1000000.00" {
		t.Errorf("after crossing zero: assets %s, debt %s, net %s", s.Assets, s.Debt, s.NetWorth)
	}

	// Each kind is its own currency summary entry like any other account.
	usd, err := money.Parse("10", money.USD)
	if err != nil {
		t.Fatal(err)
	}
	dollars, err := ledger.NewAccount("receivable-usd", "Receivable USD", ledger.Receivable, usd, day(t, "2026-12-01"))
	if err != nil {
		t.Fatal(err)
	}
	nw, err = ledger.NetWorth(append(accounts, dollars), txs)
	if err != nil {
		t.Fatal(err)
	}
	if got := nw[money.USD].Assets.String(); got != "10.00" || len(nw) != 2 {
		t.Errorf("usd assets = %s with %d currencies, want 10.00 and 2", got, len(nw))
	}
}

// R19.9/R19.11 (ledger side): NewAccount accepts the two system-managed kinds
// and still rejects anything else.
func TestNewAccountSystemKinds(t *testing.T) {
	for _, kind := range []ledger.AccountKind{ledger.Savings, ledger.Cash, ledger.CreditCard, ledger.Loan, ledger.Receivable, ledger.Payable} {
		if _, err := ledger.NewAccount("x", "X", kind, cop(t, "0"), day(t, "2026-12-01")); err != nil {
			t.Errorf("kind %q rejected: %v", kind, err)
		}
	}
	for _, kind := range []ledger.AccountKind{"", "piggy", "Receivable", "payables"} {
		if _, err := ledger.NewAccount("x", "X", kind, cop(t, "0"), day(t, "2026-12-01")); err == nil {
			t.Errorf("kind %q accepted", kind)
		}
	}
}
