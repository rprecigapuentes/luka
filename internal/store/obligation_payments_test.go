package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/rprecigapuentes/luka/internal/ledger"
	"github.com/rprecigapuentes/luka/internal/money"
	"github.com/rprecigapuentes/luka/internal/store"
)

func paymentFixture(t *testing.T) (*store.Store, ledger.Account) {
	t.Helper()
	s, _ := open(t)
	ctx := context.Background()
	day, err := ledger.ParseDate("2026-12-01")
	if err != nil {
		t.Fatal(err)
	}
	acc, err := ledger.NewAccount("nu", "Nu", ledger.Savings, money.FromMinor(0, money.COP), day)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AddAccount(ctx, acc); err != nil {
		t.Fatal(err)
	}
	if err := s.AddCategory(ctx, store.Category{ID: "home", Name: "Home"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.WriteObligation(ctx, "seed", "op", "h", time.Now(), func(tx *store.ObligationTx) ([]byte, error) {
		return nil, tx.Insert(oneObligation("ob1"))
	}); err != nil {
		t.Fatal(err)
	}
	return s, acc
}

func expenseOf(t *testing.T, acc ledger.Account, id string) ledger.Transaction {
	t.Helper()
	day, err := ledger.ParseDate("2026-12-10")
	if err != nil {
		t.Fatal(err)
	}
	tr, err := ledger.NewExpense(id, day, acc, money.FromMinor(500000, money.COP), "home", "")
	if err != nil {
		t.Fatal(err)
	}
	return tr
}

// The transaction-scoped ledger helpers write with the rest of the write: a
// failing fn leaves neither the transaction nor the payment.
func TestObligationTxLedgerHelpersAreAtomic(t *testing.T) {
	s, acc := paymentFixture(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	boom := errors.New("boom")
	_, _, err := s.WriteObligation(ctx, "k1", "op", "h", now, func(tx *store.ObligationTx) ([]byte, error) {
		la, err := tx.LedgerAccount("nu")
		if err != nil || la.ID != "nu" || la.Currency() != money.COP {
			t.Fatalf("LedgerAccount = %+v, %v", la, err)
		}
		if _, err := tx.LedgerAccount("ghost"); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("unknown account: %v", err)
		}
		if err := tx.AddTransaction(expenseOf(t, acc, "t1"), "dk1", "mcp", now); err != nil {
			return nil, err
		}
		rec, err := tx.Transaction("t1")
		if err != nil || rec.ID != "t1" || len(rec.Entries) != 1 || rec.Category != "home" {
			t.Fatalf("Transaction inside the write = %+v, %v", rec, err)
		}
		if err := tx.AddTransaction(expenseOf(t, acc, "t2"), "dk1", "mcp", now); !errors.Is(err, store.ErrExists) {
			t.Fatalf("repeated key: %v, want ErrExists", err)
		}
		return nil, boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if _, err := s.Transaction(ctx, "t1"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("transaction survived a failed write: %v", err)
	}
}

// Payments: the live-occurrence and live-transaction uniqueness, voiding,
// and the guard of Store.VoidTransaction.
func TestPaymentsAndVoidGuard(t *testing.T) {
	s, acc := paymentFixture(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	pay := func(id, due, txID string) store.Payment {
		return store.Payment{ID: id, ObligationID: "ob1", DueDate: due, ExpectedAmount: 9000000, Status: "paid",
			PaidOn: "2026-12-10", TransactionID: txID, CreatedAt: "2026-12-22T10:00:00Z", Source: "mcp"}
	}
	if _, _, err := s.WriteObligation(ctx, "k1", "op", "h", now, func(tx *store.ObligationTx) ([]byte, error) {
		if err := tx.AddTransaction(expenseOf(t, acc, "t1"), "dk1", "mcp", now); err != nil {
			return nil, err
		}
		return nil, tx.InsertPayment(pay("p1", "2026-12-15", "t1"))
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.VoidTransaction(ctx, "t1", "oops", now); !errors.Is(err, store.ErrLinkedToPayment) {
		t.Fatalf("void of a linked transaction: %v, want ErrLinkedToPayment", err)
	}
	if rec, err := s.Transaction(ctx, "t1"); err != nil || rec.Voided() {
		t.Fatalf("linked transaction = %+v, %v", rec, err)
	}
	if p, ok, err := s.LivePayment(ctx, "ob1", "2026-12-15"); err != nil || !ok || p.ID != "p1" || p.TransactionID != "t1" {
		t.Fatalf("LivePayment = %+v, %v, %v", p, ok, err)
	}
	if _, ok, err := s.LivePayment(ctx, "ob1", "2027-01-15"); err != nil || ok {
		t.Fatalf("LivePayment of a free occurrence = %v, %v", ok, err)
	}
	// The unique indexes back the service's checks.
	_, _, err := s.WriteObligation(ctx, "k2", "op", "h", now, func(tx *store.ObligationTx) ([]byte, error) {
		skipped := pay("p2", "2026-12-15", "")
		skipped.Status, skipped.PaidOn = "skipped", ""
		if err := tx.InsertPayment(skipped); !errors.Is(err, store.ErrExists) {
			t.Fatalf("second live payment of an occurrence: %v, want ErrExists", err)
		}
		if err := tx.InsertPayment(pay("p3", "2027-01-15", "t1")); !errors.Is(err, store.ErrExists) {
			t.Fatalf("second live link of a transaction: %v, want ErrExists", err)
		}
		if lp, ok, err := tx.LinkedPayment("t1"); err != nil || !ok || lp.ID != "p1" {
			t.Fatalf("LinkedPayment = %+v, %v, %v", lp, ok, err)
		}
		if err := tx.VoidPayment("p1", "2026-12-22T11:00:00Z", "mistake", "cli"); err != nil {
			return nil, err
		}
		if err := tx.VoidPayment("p1", "2026-12-22T11:00:00Z", "again", "cli"); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("void of a voided payment: %v, want ErrNotFound", err)
		}
		if _, ok, err := tx.LinkedPayment("t1"); err != nil || ok {
			t.Fatalf("LinkedPayment after the void = %v, %v", ok, err)
		}
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	all, err := s.Payments(ctx, "ob1")
	if err != nil || len(all) != 1 || all[0].VoidedAt == "" || all[0].VoidReason != "mistake" || all[0].VoidedSource != "cli" || all[0].Rev != 1 {
		t.Fatalf("Payments = %+v, %v", all, err)
	}
	// Freed by the void, the transaction can be voided like any other.
	if err := s.VoidTransaction(ctx, "t1", "oops", now); err != nil {
		t.Fatalf("void after the payment was voided: %v", err)
	}
	// Inside a write the guard-free void is available for the payment that created it.
	if _, _, err := s.WriteObligation(ctx, "k3", "op", "h", now, func(tx *store.ObligationTx) ([]byte, error) {
		if err := tx.AddTransaction(expenseOf(t, acc, "t9"), "dk9", "mcp", now); err != nil {
			return nil, err
		}
		if err := tx.InsertPayment(pay("p9", "2027-02-15", "t9")); err != nil {
			return nil, err
		}
		return nil, tx.VoidTransaction("t9", "payment voided", now)
	}); err != nil {
		t.Fatal(err)
	}
	if rec, err := s.Transaction(ctx, "t9"); err != nil || !rec.Voided() {
		t.Fatalf("t9 = %+v, %v", rec, err)
	}
}

func TestViewDataReadsLivePaymentsInWindow(t *testing.T) {
	s, acc := paymentFixture(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	add := func(key, id, due string) {
		t.Helper()
		_, _, err := s.WriteObligation(ctx, key, "op", "h", now, func(tx *store.ObligationTx) ([]byte, error) {
			return nil, tx.InsertPayment(store.Payment{ID: id, ObligationID: "ob1", DueDate: due, ExpectedAmount: 100,
				Status: "skipped", CreatedAt: "2026-12-22T10:00:00Z", Source: "mcp"})
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	_ = acc
	add("k1", "p1", "2026-12-10")
	add("k2", "p2", "2026-12-20")
	add("k3", "p3", "2027-01-10")
	if _, _, err := s.WriteObligation(ctx, "k4", "op", "h", now, func(tx *store.ObligationTx) ([]byte, error) {
		return nil, tx.VoidPayment("p2", "2026-12-22T10:00:00Z", "oops", "mcp")
	}); err != nil {
		t.Fatal(err)
	}
	obs, ps, err := s.ViewData(ctx, "2026-12-01", "2026-12-31")
	if err != nil {
		t.Fatal(err)
	}
	if len(obs) != 1 || obs[0].ID != "ob1" {
		t.Fatalf("obligations = %+v", obs)
	}
	if len(ps) != 1 || ps[0].ID != "p1" {
		t.Fatalf("payments = %+v, want only the live one inside the window", ps)
	}
}
