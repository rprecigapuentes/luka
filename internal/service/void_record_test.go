package service_test

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rprecigapuentes/luka/internal/service"
)

// DB-T5c: void_record for debt events and debts, and the guard of
// void_transaction. Every test runs on a SQLite file (int) with the fixtures
// of debts_test.go and debt_payments_test.go. The fixture clock reads
// 2026-12-23T03:00:00Z, which is what every voided_at must show.
//
// Settled design choices the tests rely on (the spec is silent or names no
// field): the input is `VoidRecordInput{Kind, ID, Reason, IdempotencyKey,
// Source}` with kind `debt_event` or `debt`; an unknown id, an id of the other
// kind, an empty or unknown kind and an empty reason are invalid_argument
// naming `id`, `kind` or `reason`; the result carries the kind, the id, the
// debt id, voided_at, void_reason and voided_source, the voided transactions
// (`PrincipalTransaction` and `CostTransaction` of an event,
// `OriginationTransaction` of an informal debt) and, for an event, the debt's
// progress after the void; void_record writes no transaction of its own, so it
// has no derived keys; the voided transactions keep the caller's reason inside
// their void_reason; the error text of a refusal carries the hint ("void_record"
// for a linked transaction, "plan" for a purchase, "later" for an event that
// is not the latest).

const voidAt = "2026-12-23T03:00:00Z"

func voidIn(kind, id, key string) service.VoidRecordInput {
	return service.VoidRecordInput{Kind: kind, ID: id, Reason: "entered twice", IdempotencyKey: key, Source: "mcp"}
}

func (f dbFix) voidRecord(t *testing.T, in service.VoidRecordInput) *service.VoidRecordResult {
	t.Helper()
	res, err := f.svc.VoidRecord(context.Background(), in)
	if err != nil {
		t.Fatalf("VoidRecord(%+v): %v", in, err)
	}
	return res
}

type voidCols struct{ At, Reason, Source sql.NullString }

// voidCols reads voided_at, void_reason and voided_source of a debt or event row.
func (f dbFix) voidCols(t *testing.T, table, id string) voidCols {
	t.Helper()
	var c voidCols
	if err := f.raw(t).QueryRow(`SELECT voided_at, void_reason, voided_source FROM `+table+` WHERE id = ?`, id).Scan(&c.At, &c.Reason, &c.Source); err != nil {
		t.Fatal(err)
	}
	return c
}

// wantVoided fails unless the row of table is voided at the fixture clock with that reason and source.
func (f dbFix) wantVoided(t *testing.T, table, id, reason, source string) {
	t.Helper()
	c := f.voidCols(t, table, id)
	if c.At.String != voidAt || c.Reason.String != reason || c.Source.String != source {
		t.Fatalf("%s %s: voided_at %v, void_reason %v, voided_source %v; want %s, %q, %q", table, id, c.At, c.Reason, c.Source, voidAt, reason, source)
	}
}

func (f dbFix) wantNotVoided(t *testing.T, table, id string) {
	t.Helper()
	if c := f.voidCols(t, table, id); c.At.Valid || c.Reason.Valid || c.Source.Valid {
		t.Fatalf("%s %s is voided: %+v", table, id, c)
	}
}

// wantTxVoided fails unless the stored transaction is voided at the fixture
// clock with a reason that contains the caller's reason.
func (f dbFix) wantTxVoided(t *testing.T, id, reason string) {
	t.Helper()
	v := f.tx(t, id)
	if v.VoidedAt != voidAt || !strings.Contains(v.VoidReason, reason) {
		t.Fatalf("transaction %s: voided_at %q, void_reason %q; want %s and a reason containing %q", id, v.VoidedAt, v.VoidReason, voidAt, reason)
	}
}

func (f dbFix) wantTxLive(t *testing.T, id string) {
	t.Helper()
	if v := f.tx(t, id); v.VoidedAt != "" || v.VoidReason != "" {
		t.Fatalf("transaction %s is voided: %+v", id, v)
	}
}

// wantReturnedVoided fails unless a result's transaction is the stored one, voided.
func (f dbFix) wantReturnedVoided(t *testing.T, got *service.TransactionView, id, reason string) {
	t.Helper()
	if got == nil || got.ID != id {
		t.Fatalf("returned transaction = %+v, want %s", got, id)
	}
	if got.VoidedAt != voidAt || !strings.Contains(got.VoidReason, reason) {
		t.Fatalf("returned transaction %s: voided_at %q, void_reason %q", id, got.VoidedAt, got.VoidReason)
	}
	if stored := f.tx(t, id); !reflect.DeepEqual(stored, *got) {
		t.Fatalf("returned %+v differs from stored %+v", *got, stored)
	}
}

func (f dbFix) voidRecords(t *testing.T) int {
	t.Helper()
	return int(f.val(t, `SELECT count(*) FROM idempotency_records WHERE operation = 'void_record'`).(int64))
}

func (f dbFix) closedOn(t *testing.T, debtID string) any {
	t.Helper()
	return f.val(t, `SELECT closed_on FROM debts WHERE id = ?`, debtID)
}

// wantMessage fails unless the error text contains every part (case-insensitive).
func wantMessage(t *testing.T, err error, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(p)) {
			t.Fatalf("error %q does not mention %q", err, p)
		}
	}
}

// R21.13
func TestVoidDebtEventVoidsLinkedRows(t *testing.T) {
	ctx := context.Background()
	t.Run("principal and costs", func(t *testing.T) {
		f := debtSetup(t)
		before := f.totals(t, "COP")
		fixed := f.record(t, fixedLoanIn("fixed")).Debt.ID
		in := payIn(fixed, "p1")
		in.Date, in.Principal, in.Interest, in.Insurance, in.Fees, in.Account = "2026-12-20", "3170.52", "400.00", "15.00", "5.00", "nu"
		pay := f.pay(t, in)
		if b := f.balance(t, "nu"); b != "196409.48" {
			t.Fatalf("nu = %s after the payment, want 196409.48", b)
		}
		v := voidIn("debt_event", pay.Event.ID, "v1")
		v.Reason = "paid twice"
		res := f.voidRecord(t, v)
		if res.Replayed || res.Kind != "debt_event" || res.ID != pay.Event.ID || res.DebtID != fixed ||
			res.VoidedAt != voidAt || res.VoidReason != "paid twice" || res.VoidedSource != "mcp" || res.OriginationTransaction != nil {
			t.Fatalf("result = %+v", res)
		}
		f.wantReturnedVoided(t, res.PrincipalTransaction, pay.PrincipalTransaction.ID, "paid twice")
		f.wantReturnedVoided(t, res.CostTransaction, pay.CostTransaction.ID, "paid twice")
		f.wantVoided(t, "debt_events", pay.Event.ID, "paid twice", "mcp")
		f.wantTxVoided(t, pay.PrincipalTransaction.ID, "paid twice")
		f.wantTxVoided(t, pay.CostTransaction.ID, "paid twice")
		f.wantNotVoided(t, "debts", fixed)
		// Nothing is deleted.
		f.wantEvents(t, 1, 2)
		if a, b := f.balance(t, "nu"), f.balance(t, "loan"); a != "200000.00" || b != "0.00" {
			t.Fatalf("nu = %s, loan = %s after the void, want 200000.00 and 0.00", a, b)
		}
		if after := f.totals(t, "COP"); after != before {
			t.Fatalf("totals = %+v after the void, want %+v", after, before)
		}
		// The debt is as before the payment, costs to pay included (R21.15d).
		p := res.Progress
		if p == nil {
			t.Fatal("no progress in the result")
		}
		wantProgress(t, *p, "20000.00", 0, 6, "0.00")
		if p.InterestPaid != "0.00" || p.InterestToPay != "1423.10" || p.FeesToPay != "120.00" || p.ClosedOn != "" || p.LatestEventID != "" || p.NextDueDate != "2026-01-10" {
			t.Fatalf("progress = %+v", *p)
		}
	})
	t.Run("principal only", func(t *testing.T) {
		f := debtSetup(t)
		loan := f.record(t, loanIn("loan")).Debt.ID
		in := payIn(loan, "p1")
		in.Principal, in.Account = "100.00", "nu"
		pay := f.pay(t, in)
		res := f.voidRecord(t, voidIn("debt_event", pay.Event.ID, "v1"))
		if res.CostTransaction != nil {
			t.Fatalf("cost transaction = %+v, the payment had none", res.CostTransaction)
		}
		f.wantReturnedVoided(t, res.PrincipalTransaction, pay.PrincipalTransaction.ID, "entered twice")
		f.wantEvents(t, 1, 1)
		if b := f.balance(t, "nu"); b != "200000.00" {
			t.Fatalf("nu = %s, want 200000.00", b)
		}
	})
	t.Run("costs only", func(t *testing.T) {
		f := debtSetup(t)
		loan := f.record(t, loanIn("loan")).Debt.ID
		in := payIn(loan, "p1")
		in.Interest, in.Account = "50.00", "nu"
		pay := f.pay(t, in)
		res := f.voidRecord(t, voidIn("debt_event", pay.Event.ID, "v1"))
		if res.PrincipalTransaction != nil {
			t.Fatalf("principal transaction = %+v, the payment had none", res.PrincipalTransaction)
		}
		f.wantReturnedVoided(t, res.CostTransaction, pay.CostTransaction.ID, "entered twice")
		f.wantEvents(t, 1, 1)
		if b := f.balance(t, "nu"); b != "200000.00" {
			t.Fatalf("nu = %s, want 200000.00", b)
		}
		// A latest event without principal leaves the debt open and its closed_on empty.
		if got := f.closedOn(t, loan); got != nil {
			t.Fatalf("closed_on = %v", got)
		}
	})
	t.Run("no account", func(t *testing.T) {
		f := debtSetup(t)
		loan := f.record(t, loanIn("loan")).Debt.ID
		in := payIn(loan, "p1")
		in.Principal, in.Interest = "100.00", "5.00"
		pay := f.pay(t, in)
		res := f.voidRecord(t, voidIn("debt_event", pay.Event.ID, "v1"))
		if res.PrincipalTransaction != nil || res.CostTransaction != nil {
			t.Fatalf("result = %+v, the payment moved no money", res)
		}
		f.wantVoided(t, "debt_events", pay.Event.ID, "entered twice", "mcp")
		f.wantEvents(t, 1, 0)
		wantProgress(t, *res.Progress, "50000.00", 0, 12, "0.00")
	})
	t.Run("informal settlement", func(t *testing.T) {
		f := debtSetup(t)
		lent := f.record(t, informalIn("lent"))
		recv := f.ofKind(t, "receivable")[0].ID
		in := payIn(lent.Debt.ID, "s1")
		in.Principal, in.Account = "30000.00", "cash"
		set := f.pay(t, in)
		if a, b := f.balance(t, "cash"), f.balance(t, recv); a != "80000.00" || b != "70000.00" {
			t.Fatalf("cash = %s, receivable = %s after the settlement", a, b)
		}
		res := f.voidRecord(t, voidIn("debt_event", set.Event.ID, "v1"))
		f.wantReturnedVoided(t, res.PrincipalTransaction, set.PrincipalTransaction.ID, "entered twice")
		if res.CostTransaction != nil || res.OriginationTransaction != nil {
			t.Fatalf("result = %+v", res)
		}
		if a, b := f.balance(t, "cash"), f.balance(t, recv); a != "50000.00" || b != "100000.00" {
			t.Fatalf("cash = %s, receivable = %s after the void, want 50000.00 and 100000.00", a, b)
		}
		wantProgress(t, *res.Progress, "100000.00", 0, 1, "0.00")
		// The origination of the debt is not touched by voiding a settlement.
		f.wantTxLive(t, lent.Transaction.ID)
		f.wantNotVoided(t, "debts", lent.Debt.ID)
		f.wantEvents(t, 1, 2)
	})
	t.Run("nothing else is touched", func(t *testing.T) {
		f := debtSetup(t)
		loan := f.record(t, loanIn("loan")).Debt.ID
		a, b := payIn(loan, "a"), payIn(loan, "b")
		a.Principal, a.Interest, a.Account = "100.00", "5.00", "nu"
		b.Principal, b.Interest, b.Account = "200.00", "6.00", "nu"
		ra, rb := f.pay(t, a), f.pay(t, b)
		unrelated := f.expenseTx(t, "1000", "2026-12-20")
		if _, err := f.svc.VoidRecord(ctx, voidIn("debt_event", rb.Event.ID, "v1")); err != nil {
			t.Fatal(err)
		}
		f.wantNotVoided(t, "debt_events", ra.Event.ID)
		f.wantTxLive(t, ra.PrincipalTransaction.ID)
		f.wantTxLive(t, ra.CostTransaction.ID)
		f.wantTxLive(t, unrelated)
		f.wantTxVoided(t, rb.PrincipalTransaction.ID, "entered twice")
		f.wantTxVoided(t, rb.CostTransaction.ID, "entered twice")
	})
}

// R21.13b. Named TestVoidLinkedDebtTransactionRejected: TestVoidLinkedTransactionRejected is
// taken by the obligation payments tests of this package.
func TestVoidLinkedDebtTransactionRejected(t *testing.T) {
	ctx := context.Background()
	f := debtSetup(t)
	fixed := f.record(t, fixedLoanIn("fixed")).Debt.ID
	in := payIn(fixed, "p1")
	in.Principal, in.Interest, in.Account = "3170.52", "400.00", "nu"
	pay := f.pay(t, in)
	lent := f.record(t, informalIn("lent"))
	s := payIn(lent.Debt.ID, "s1")
	s.Principal, s.Account = "30000.00", "cash"
	set := f.pay(t, s)
	owed := f.record(t, f.informal(t, "owe", "Beto", "i_owe", "nu", "COP", "20000.00"))

	linked := map[string]string{
		"principal transfer of a payment":    pay.PrincipalTransaction.ID,
		"cost expense of a payment":          pay.CostTransaction.ID,
		"origination of an owed_to_me debt":  lent.Transaction.ID,
		"origination of an i_owe debt":       owed.Transaction.ID,
		"settlement transfer of an informal": set.PrincipalTransaction.ID,
	}
	dump := f.dumpTables(t)
	for name, id := range linked {
		_, err := f.svc.Void(ctx, service.VoidInput{ID: id, Reason: "oops", Source: "mcp"})
		if err == nil {
			t.Fatalf("%s: void_transaction succeeded", name)
		}
		wantPrecondition(t, err)
		wantMessage(t, err, "void_record")
		f.wantTxLive(t, id)
	}
	if got := f.dumpTables(t); got != dump {
		t.Fatal("a rejected void_transaction changed the database")
	}
	// Controls: a transaction no debt record owns can still be voided, and the
	// debt records themselves are untouched.
	free := f.expenseTx(t, "1000", "2026-12-20")
	if _, err := f.svc.Void(ctx, service.VoidInput{ID: free, Reason: "typo", Source: "mcp"}); err != nil {
		t.Fatalf("void_transaction on an unlinked expense: %v", err)
	}
	f.wantNotVoided(t, "debt_events", pay.Event.ID)
	f.wantNotVoided(t, "debts", lent.Debt.ID)
	// void_record is the way: it voids the linked rows, and then the origination of a debt with no events.
	f.voidRecord(t, voidIn("debt_event", set.Event.ID, "v-set"))
	f.voidRecord(t, voidIn("debt", lent.Debt.ID, "v-lent"))
	f.wantTxVoided(t, lent.Transaction.ID, "entered twice")
}

// R21.13c
func TestVoidOnlyLatestDebtEvent(t *testing.T) {
	ctx := context.Background()
	f := debtSetup(t)
	loan := f.record(t, loanIn("loan")).Debt.ID
	lent := f.record(t, informalIn("lent")).Debt.ID
	pay := func(key, date string) *service.DebtPaymentResult {
		in := payIn(loan, key)
		in.Date, in.Principal, in.Interest, in.Account = date, "100.00", "5.00", "nu"
		return f.pay(t, in)
	}
	// b has the earlier date and the higher seq: seq decides.
	a, b, c := pay("a", "2026-12-18"), pay("b", "2026-12-10"), pay("c", "2026-12-19")
	// Another debt's event has the highest seq of all: it does not make the loan's c any less the latest.
	s := payIn(lent, "s1")
	s.Principal, s.Account = "10.00", "nu"
	f.pay(t, s)

	dump := f.dumpTables(t)
	for name, id := range map[string]string{"first": a.Event.ID, "middle": b.Event.ID} {
		_, err := f.svc.VoidRecord(ctx, voidIn("debt_event", id, "v-"+name))
		if err == nil {
			t.Fatalf("voided the %s event while later ones exist", name)
		}
		wantPrecondition(t, err)
		wantMessage(t, err, "later")
	}
	if got := f.dumpTables(t); got != dump {
		t.Fatal("a rejected void_record changed the database (a failed call stores nothing, not even its key)")
	}
	// The rejected key was not stored: it works once the event is the latest.
	res := f.voidRecord(t, voidIn("debt_event", c.Event.ID, "v-c"))
	if res.Progress.LatestEventID != b.Event.ID {
		t.Fatalf("latest after voiding c = %q, want b (%s)", res.Progress.LatestEventID, b.Event.ID)
	}
	if _, err := f.svc.VoidRecord(ctx, voidIn("debt_event", a.Event.ID, "v-a")); err == nil {
		t.Fatal("voided a while b is still not voided")
	} else {
		wantPrecondition(t, err)
	}
	res = f.voidRecord(t, voidIn("debt_event", b.Event.ID, "v-b"))
	if res.Progress.LatestEventID != a.Event.ID {
		t.Fatalf("latest after voiding b = %q, want a", res.Progress.LatestEventID)
	}
	res = f.voidRecord(t, voidIn("debt_event", a.Event.ID, "v-a2"))
	wantProgress(t, *res.Progress, "50000.00", 0, 12, "0.00")
	if res.Progress.LatestEventID != "" {
		t.Fatalf("latest = %q after voiding every event", res.Progress.LatestEventID)
	}
	// The informal debt's event is untouched and is the latest of its own debt.
	rows := f.eventRows(t, "WHERE debt_id = ?", lent)
	if len(rows) != 1 || rows[0].VoidedAt.Valid {
		t.Fatalf("informal events = %+v", rows)
	}
	f.voidRecord(t, voidIn("debt_event", rows[0].ID, "v-s"))
}

// R21.13d
func TestVoidReopensDebt(t *testing.T) {
	ctx := context.Background()
	t.Run("loan closed by its last payment", func(t *testing.T) {
		f := debtSetup(t)
		loan := f.record(t, loanIn("loan")).Debt.ID
		in := payIn(loan, "all")
		in.Date, in.Principal, in.Account = "2026-12-20", "50000.00", "nu"
		pay := f.pay(t, in)
		if pay.Progress.ClosedOn != "2026-12-20" || f.closedOn(t, loan) != "2026-12-20" {
			t.Fatalf("setup: closed_on = %q / %v", pay.Progress.ClosedOn, f.closedOn(t, loan))
		}
		extra := payIn(loan, "extra")
		extra.Principal = "1.00"
		_, err := f.svc.RecordDebtPayment(ctx, extra)
		wantPrecondition(t, err)

		res := f.voidRecord(t, voidIn("debt_event", pay.Event.ID, "v1"))
		if got := f.closedOn(t, loan); got != nil {
			t.Fatalf("closed_on = %v after the void, want NULL", got)
		}
		wantProgress(t, *res.Progress, "50000.00", 0, 12, "0.00")
		if res.Progress.ClosedOn != "" || res.Progress.NextDueDate == "" {
			t.Fatalf("progress = %+v, want an open debt with a next due", *res.Progress)
		}
		// The debt takes payments again and closes again with the new date, not the old one.
		again := payIn(loan, "again")
		again.Date, again.Principal, again.Account = "2026-12-21", "50000.00", "nu"
		got := f.pay(t, again)
		if got.Progress.ClosedOn != "2026-12-21" || f.closedOn(t, loan) != "2026-12-21" {
			t.Fatalf("closed_on = %q / %v after closing again, want 2026-12-21", got.Progress.ClosedOn, f.closedOn(t, loan))
		}
	})
	t.Run("backdated closing payment", func(t *testing.T) {
		f := debtSetup(t)
		loan := f.record(t, loanIn("loan")).Debt.ID
		a, b := payIn(loan, "a"), payIn(loan, "b")
		a.Date, a.Principal, a.Account = "2026-12-20", "100.00", "nu"
		b.Date, b.Principal, b.Account = "2026-12-10", "49900.00", "nu"
		f.pay(t, a)
		closing := f.pay(t, b)
		if f.closedOn(t, loan) != "2026-12-10" {
			t.Fatalf("setup: closed_on = %v", f.closedOn(t, loan))
		}
		f.voidRecord(t, voidIn("debt_event", closing.Event.ID, "v1"))
		if got := f.closedOn(t, loan); got != nil {
			t.Fatalf("closed_on = %v after voiding a backdated closing payment, want NULL", got)
		}
	})
	t.Run("informal debt settled in full", func(t *testing.T) {
		f := debtSetup(t)
		lent := f.record(t, informalIn("lent")).Debt.ID
		s := payIn(lent, "s1")
		s.Date, s.Principal, s.Account = "2026-12-22", "100000.00", "nu"
		set := f.pay(t, s)
		if f.closedOn(t, lent) != "2026-12-22" {
			t.Fatalf("setup: closed_on = %v", f.closedOn(t, lent))
		}
		f.voidRecord(t, voidIn("debt_event", set.Event.ID, "v1"))
		if got := f.closedOn(t, lent); got != nil {
			t.Fatalf("closed_on = %v after the void, want NULL", got)
		}
		s2 := payIn(lent, "s2")
		s2.Principal, s2.Account = "100000.00", "nu"
		if got := f.pay(t, s2).Progress.RemainingPrincipal; got != "0.00" {
			t.Fatalf("remaining = %s", got)
		}
	})
	t.Run("card plan", func(t *testing.T) {
		f := debtSetup(t)
		plan := f.plan(t)
		all := payIn(plan, "all")
		all.Principal = "600000.00"
		pay := f.pay(t, all)
		if f.closedOn(t, plan) == nil {
			t.Fatal("setup: the plan is not closed")
		}
		res := f.voidRecord(t, voidIn("debt_event", pay.Event.ID, "v1"))
		if f.closedOn(t, plan) != nil || res.Progress.ClosedOn != "" || res.Progress.RemainingPrincipal != "600000.00" {
			t.Fatalf("closed_on = %v, progress = %+v", f.closedOn(t, plan), res.Progress)
		}
	})
}

// R21.17
func TestVoidDebtTombstone(t *testing.T) {
	for _, c := range []struct {
		name string
		mk   func(t *testing.T, f dbFix) string
	}{
		{"loan", func(t *testing.T, f dbFix) string { return f.record(t, loanIn("loan")).Debt.ID }},
		{"card plan", func(t *testing.T, f dbFix) string { return f.plan(t) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := debtSetup(t)
			debtID := c.mk(t, f)
			v := voidIn("debt", debtID, "v1")
			v.Reason, v.Source = "recorded by mistake", "cli"
			res := f.voidRecord(t, v)
			if res.Replayed || res.Kind != "debt" || res.ID != debtID || res.DebtID != debtID || res.VoidedAt != voidAt ||
				res.VoidReason != "recorded by mistake" || res.VoidedSource != "cli" {
				t.Fatalf("result = %+v", res)
			}
			if res.PrincipalTransaction != nil || res.CostTransaction != nil || res.OriginationTransaction != nil || res.Progress != nil {
				t.Fatalf("result = %+v, a debt with no events has no transactions and no progress", res)
			}
			f.wantVoided(t, "debts", debtID, "recorded by mistake", "cli")
			// Corrections never delete.
			if n := f.rows(t, "debts"); n != 1 {
				t.Fatalf("%d debts stored, want 1", n)
			}
		})
	}
	t.Run("only voided events", func(t *testing.T) {
		f := debtSetup(t)
		loan := f.record(t, loanIn("loan")).Debt.ID
		in := payIn(loan, "p1")
		in.Principal, in.Account = "100.00", "nu"
		pay := f.pay(t, in)
		f.voidRecord(t, voidIn("debt_event", pay.Event.ID, "v1"))
		f.voidRecord(t, voidIn("debt", loan, "v2"))
		f.wantVoided(t, "debts", loan, "entered twice", "mcp")
		f.wantEvents(t, 1, 1)
	})
}

// R21.17h
func TestVoidInformalDebtVoidsOrigination(t *testing.T) {
	for _, c := range []struct {
		direction, system, account, system0 string
	}{
		{"owed_to_me", "receivable", "100000.00", "100000.00"},
		{"i_owe", "payable", "300000.00", "-100000.00"},
	} {
		t.Run(c.direction, func(t *testing.T) {
			f := debtSetup(t)
			before := f.totals(t, "COP")
			in := f.informal(t, "open", "Ana", c.direction, "nu", "COP", "100000.00")
			rec := f.record(t, in)
			sys := f.ofKind(t, c.system)[0].ID
			if a, b := f.balance(t, "nu"), f.balance(t, sys); a != c.account || b != c.system0 {
				t.Fatalf("setup: nu = %s, %s = %s", a, c.system, b)
			}
			res := f.voidRecord(t, voidIn("debt", rec.Debt.ID, "v1"))
			f.wantReturnedVoided(t, res.OriginationTransaction, rec.Transaction.ID, "entered twice")
			f.wantVoided(t, "debts", rec.Debt.ID, "entered twice", "mcp")
			f.wantTxVoided(t, rec.Transaction.ID, "entered twice")
			if a, b := f.balance(t, "nu"), f.balance(t, sys); a != "200000.00" || b != "0.00" {
				t.Fatalf("nu = %s, %s = %s after the void, want 200000.00 and 0.00", a, c.system, b)
			}
			if after := f.totals(t, "COP"); after != before {
				t.Fatalf("totals = %+v, want %+v", after, before)
			}
			// Nothing is deleted: the debt, the counterparty and the transaction stay.
			f.wantStored(t, 1, 1, 1)
		})
	}
	t.Run("after its settlement was voided", func(t *testing.T) {
		f := debtSetup(t)
		rec := f.record(t, informalIn("lent"))
		s := payIn(rec.Debt.ID, "s1")
		s.Principal, s.Account = "40000.00", "cash"
		set := f.pay(t, s)
		f.voidRecord(t, voidIn("debt_event", set.Event.ID, "v1"))
		res := f.voidRecord(t, voidIn("debt", rec.Debt.ID, "v2"))
		f.wantReturnedVoided(t, res.OriginationTransaction, rec.Transaction.ID, "entered twice")
		if a, b, c := f.balance(t, "nu"), f.balance(t, "cash"), f.balance(t, f.ofKind(t, "receivable")[0].ID); a != "200000.00" || b != "50000.00" || c != "0.00" {
			t.Fatalf("nu = %s, cash = %s, receivable = %s, want every balance as before the debt", a, b, c)
		}
	})
}

// R21.17g
func TestVoidAlreadyVoidedRejected(t *testing.T) {
	ctx := context.Background()
	t.Run("event", func(t *testing.T) {
		f := debtSetup(t)
		loan := f.record(t, loanIn("loan")).Debt.ID
		in := payIn(loan, "p1")
		in.Principal, in.Account = "100.00", "nu"
		pay := f.pay(t, in)
		f.voidRecord(t, voidIn("debt_event", pay.Event.ID, "v1"))
		dump := f.dumpTables(t)
		again := voidIn("debt_event", pay.Event.ID, "v2")
		again.Reason, again.Source = "another reason", "cli"
		_, err := f.svc.VoidRecord(ctx, again)
		wantPrecondition(t, err)
		f.wantVoided(t, "debt_events", pay.Event.ID, "entered twice", "mcp")
		if got := f.dumpTables(t); got != dump {
			t.Fatal("a rejected void_record changed the database")
		}
	})
	t.Run("debt", func(t *testing.T) {
		f := debtSetup(t)
		loan := f.record(t, loanIn("loan")).Debt.ID
		f.voidRecord(t, voidIn("debt", loan, "v1"))
		dump := f.dumpTables(t)
		again := voidIn("debt", loan, "v2")
		again.Reason, again.Source = "another reason", "cli"
		_, err := f.svc.VoidRecord(ctx, again)
		wantPrecondition(t, err)
		f.wantVoided(t, "debts", loan, "entered twice", "mcp")
		if got := f.dumpTables(t); got != dump {
			t.Fatal("a rejected void_record changed the database")
		}
	})
	t.Run("informal debt keeps its origination reason", func(t *testing.T) {
		f := debtSetup(t)
		rec := f.record(t, informalIn("lent"))
		f.voidRecord(t, voidIn("debt", rec.Debt.ID, "v1"))
		again := voidIn("debt", rec.Debt.ID, "v2")
		again.Reason = "another reason"
		_, err := f.svc.VoidRecord(ctx, again)
		wantPrecondition(t, err)
		f.wantTxVoided(t, rec.Transaction.ID, "entered twice")
		if v := f.tx(t, rec.Transaction.ID); strings.Contains(v.VoidReason, "another reason") {
			t.Fatalf("origination void_reason = %q, it must keep the first reason", v.VoidReason)
		}
	})
}

// R21.17b
func TestVoidDebtWithEventsRejected(t *testing.T) {
	ctx := context.Background()
	f := debtSetup(t)
	loan := f.record(t, loanIn("loan")).Debt.ID
	in := payIn(loan, "p1")
	in.Principal, in.Account = "100.00", "nu"
	pay := f.pay(t, in)
	lent := f.record(t, informalIn("lent"))
	s := payIn(lent.Debt.ID, "s1")
	s.Principal, s.Account = "100.00", "nu"
	f.pay(t, s)

	dump := f.dumpTables(t)
	for _, id := range []string{loan, lent.Debt.ID} {
		_, err := f.svc.VoidRecord(ctx, voidIn("debt", id, "v-"+id))
		wantPrecondition(t, err)
	}
	if got := f.dumpTables(t); got != dump {
		t.Fatal("a rejected void_record changed the database")
	}
	f.wantNotVoided(t, "debts", loan)
	f.wantNotVoided(t, "debts", lent.Debt.ID)
	f.wantTxLive(t, lent.Transaction.ID)
	// With its only event voided, the debt can be voided.
	f.voidRecord(t, voidIn("debt_event", pay.Event.ID, "v-ev"))
	f.voidRecord(t, voidIn("debt", loan, "v-loan"))
	f.wantVoided(t, "debts", loan, "entered twice", "mcp")
}

// R21.17e
func TestVoidEventStoresReason(t *testing.T) {
	f := debtSetup(t)
	loan := f.record(t, loanIn("loan")).Debt.ID
	in := payIn(loan, "p1")
	in.Principal, in.Source = "100.00", "agent"
	pay := f.pay(t, in)
	v := voidIn("debt_event", pay.Event.ID, "v1")
	v.Reason, v.Source = "paid twice by mistake", "cli"
	res := f.voidRecord(t, v)
	f.wantVoided(t, "debt_events", pay.Event.ID, "paid twice by mistake", "cli")
	if res.VoidReason != "paid twice by mistake" || res.VoidedSource != "cli" || res.VoidedAt != voidAt {
		t.Fatalf("result = %+v", res)
	}
	// The event keeps who wrote it.
	row := f.eventRows(t, "WHERE id = ?", pay.Event.ID)[0]
	if row.Source != "agent" || row.Kind != "payment" || row.Principal != 10000 {
		t.Fatalf("stored event = %+v", row)
	}
}

// R21.17f
func TestVoidRecordKeyConflict(t *testing.T) {
	ctx := context.Background()
	f := debtSetup(t)
	loan := f.record(t, loanIn("loan")).Debt.ID
	a, b := payIn(loan, "a"), payIn(loan, "b")
	a.Principal, a.Account = "100.00", "nu"
	b.Principal, b.Account = "200.00", "nu"
	ra, rb := f.pay(t, a), f.pay(t, b)
	first := f.voidRecord(t, voidIn("debt_event", rb.Event.ID, "v1"))
	dump := f.dumpTables(t)

	for name, mut := range map[string]func(*service.VoidRecordInput){
		"another reason": func(in *service.VoidRecordInput) { in.Reason = "other reason" },
		"another id":     func(in *service.VoidRecordInput) { in.ID = ra.Event.ID }, // would be allowed now
		"another kind":   func(in *service.VoidRecordInput) { in.Kind, in.ID = "debt", loan },
	} {
		in := voidIn("debt_event", rb.Event.ID, "v1")
		mut(&in)
		_, err := f.svc.VoidRecord(ctx, in)
		if !errors.Is(err, service.ErrIdempotencyConflict) {
			t.Errorf("%s: err = %v, want ErrIdempotencyConflict", name, err)
		}
	}
	if got := f.dumpTables(t); got != dump {
		t.Fatal("a conflicting call changed the database")
	}
	f.wantNotVoided(t, "debt_events", ra.Event.ID)
	// The first call's response is still what the key returns.
	again := f.voidRecord(t, voidIn("debt_event", rb.Event.ID, "v1"))
	again.Replayed = false
	if !reflect.DeepEqual(first, again) {
		t.Fatalf("replay = %+v, first = %+v", again, first)
	}
	// A key belongs to one operation: payments and voids cannot share one.
	if _, err := f.svc.VoidRecord(ctx, voidIn("debt_event", ra.Event.ID, "a")); !errors.Is(err, service.ErrIdempotencyConflict) {
		t.Errorf("void_record with the key of a payment: err = %v, want ErrIdempotencyConflict", err)
	}
	p := payIn(loan, "v1")
	p.Principal = "1.00"
	if _, err := f.svc.RecordDebtPayment(ctx, p); !errors.Is(err, service.ErrIdempotencyConflict) {
		t.Errorf("payment with the key of a void_record: err = %v, want ErrIdempotencyConflict", err)
	}
	f.wantNotVoided(t, "debt_events", ra.Event.ID)
	f.wantEvents(t, 2, 2)
}

// R21.17c
func TestVoidRecordIdempotent(t *testing.T) {
	f := debtSetup(t)
	fixed := f.record(t, fixedLoanIn("fixed")).Debt.ID
	a, b := payIn(fixed, "a"), payIn(fixed, "b")
	a.Principal, a.Interest, a.Account = "3170.52", "400.00", "nu"
	b.Principal, b.Interest, b.Account = "3233.93", "336.59", "nu"
	ra, rb := f.pay(t, a), f.pay(t, b)
	in := voidIn("debt_event", rb.Event.ID, "v1")
	first := f.voidRecord(t, in)
	if first.Replayed {
		t.Fatal("first call marked as a replay")
	}
	// A replay hours later does not void again and does not stamp a new time.
	later := f.at(t, time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC))
	second, err := later.VoidRecord(context.Background(), in)
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	if !second.Replayed {
		t.Fatal("replay not marked")
	}
	second.Replayed = false
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("replay = %+v\nfirst  = %+v", second, first)
	}
	f.wantVoided(t, "debt_events", rb.Event.ID, "entered twice", "mcp")
	f.wantTxVoided(t, rb.PrincipalTransaction.ID, "entered twice")
	if n := f.voidRecords(t); n != 1 {
		t.Fatalf("%d void_record keys stored, want 1", n)
	}
	// Whatever happened since: the debt's state changed, the key still returns the first response.
	f.voidRecord(t, voidIn("debt_event", ra.Event.ID, "v2"))
	third := f.voidRecord(t, in)
	third.Replayed = false
	if !reflect.DeepEqual(first, third) {
		t.Fatalf("replay after another void = %+v\nfirst = %+v", third, first)
	}
	f.wantEvents(t, 2, 4)
}

func sameKeyVoid(t *testing.T, f dbFix) (service.VoidRecordInput, string) {
	t.Helper()
	fixed := f.record(t, fixedLoanIn("fixed")).Debt.ID
	p := payIn(fixed, "p1")
	p.Principal, p.Interest, p.Account = "3170.52", "400.00", "nu"
	return voidIn("debt_event", f.pay(t, p).Event.ID, "same"), fixed
}

// R21.17c; run under -race.
func TestVoidRecordConcurrentKey(t *testing.T) {
	f := debtSetup(t)
	in, _ := sameKeyVoid(t, f)
	const n = 8
	var wg sync.WaitGroup
	start := make(chan struct{})
	results := make([]*service.VoidRecordResult, n)
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			results[i], errs[i] = f.svc.VoidRecord(context.Background(), in)
		}()
	}
	close(start)
	wg.Wait()
	fresh := 0
	for i := 0; i < n; i++ {
		if errs[i] != nil {
			t.Fatalf("call %d: %v", i, errs[i])
		}
		if results[i].ID != in.ID {
			t.Fatalf("call %d returned %+v", i, results[i])
		}
		if !results[i].Replayed {
			fresh++
		}
	}
	if fresh != 1 {
		t.Fatalf("%d calls reported the first write, want exactly 1", fresh)
	}
	f.wantVoided(t, "debt_events", in.ID, "entered twice", "mcp")
	f.wantEvents(t, 1, 2)
	if n := f.voidRecords(t); n != 1 {
		t.Fatalf("%d void_record keys stored, want 1", n)
	}
}

// Two different keys racing to void one event: one wins, the rest are refused.
func TestVoidRecordConcurrentDistinctKeys(t *testing.T) {
	f := debtSetup(t)
	in, _ := sameKeyVoid(t, f)
	const n = 6
	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			c := in
			c.IdempotencyKey = k("race")
			_, errs[i] = f.svc.VoidRecord(context.Background(), c)
		}()
	}
	close(start)
	wg.Wait()
	won := 0
	for i, err := range errs {
		switch {
		case err == nil:
			won++
		case !errors.Is(err, service.ErrPreconditionFailed):
			t.Fatalf("call %d: %v, want precondition_failed", i, err)
		}
	}
	if won != 1 {
		t.Fatalf("%d calls voided the event, want exactly 1", won)
	}
	f.wantVoided(t, "debt_events", in.ID, "entered twice", "mcp")
	f.wantEvents(t, 1, 2)
}

// Input rules: each names its field and writes nothing, not even the key.
func TestVoidRecordInputsValidated(t *testing.T) {
	ctx := context.Background()
	f := debtSetup(t)
	loan := f.record(t, loanIn("loan")).Debt.ID
	in := payIn(loan, "p1")
	in.Principal, in.Account = "100.00", "nu"
	pay := f.pay(t, in)
	dump := f.dumpTables(t)
	for name, c := range map[string]struct {
		mut   func(*service.VoidRecordInput)
		field string
	}{
		"no kind":            {func(i *service.VoidRecordInput) { i.Kind = "" }, "kind"},
		"unknown kind":       {func(i *service.VoidRecordInput) { i.Kind = "transaction" }, "kind"},
		"no id":              {func(i *service.VoidRecordInput) { i.ID = "" }, "id"},
		"unknown event":      {func(i *service.VoidRecordInput) { i.ID = "ghost" }, "id"},
		"debt id as event":   {func(i *service.VoidRecordInput) { i.ID = loan }, "id"},
		"event id as debt":   {func(i *service.VoidRecordInput) { i.Kind = "debt" }, "id"},
		"no reason":          {func(i *service.VoidRecordInput) { i.Reason = "" }, "reason"},
		"no key":             {func(i *service.VoidRecordInput) { i.IdempotencyKey = "" }, "idempotency_key"},
		"no source":          {func(i *service.VoidRecordInput) { i.Source = "" }, "source"},
		"carrier-pigeon src": {func(i *service.VoidRecordInput) { i.Source = "carrier-pigeon" }, "source"},
	} {
		v := voidIn("debt_event", pay.Event.ID, "v-in")
		c.mut(&v)
		_, err := f.svc.VoidRecord(ctx, v)
		if err == nil || fieldOf(err) != c.field {
			t.Errorf("%s: err = %v, want invalid_argument naming %q", name, err, c.field)
		}
	}
	if got := f.dumpTables(t); got != dump {
		t.Fatal("a rejected call changed the database")
	}
	// The key was never stored: the valid call with it writes.
	if res := f.voidRecord(t, voidIn("debt_event", pay.Event.ID, "v-in")); res.Replayed {
		t.Fatal("a rejected call stored its key")
	}
}

// R21.15d, the 'voided event is skipped' half, with void_record instead of raw SQL.
func TestCostsToPayAfterVoidRecord(t *testing.T) {
	f := debtSetup(t)
	fixed := f.record(t, fixedLoanIn("fixed")).Debt.ID
	p1 := payIn(fixed, "q1")
	p1.Principal, p1.Interest, p1.Insurance, p1.Fees = "3170.52", "400.00", "15.00", "5.00"
	f.pay(t, p1)
	p2 := payIn(fixed, "q2")
	p2.Principal, p2.Interest, p2.Insurance, p2.Fees = "3233.93", "336.59", "15.00", "5.00"
	r2 := f.pay(t, p2)
	if r2.Progress.InterestToPay != "686.51" || r2.Progress.FeesToPay != "80.00" || r2.Progress.RemainingPrincipal != "13595.55" {
		t.Fatalf("before the void: %+v", r2.Progress)
	}
	res := f.voidRecord(t, voidIn("debt_event", r2.Event.ID, "v1"))
	got := res.Progress
	if got.InterestPaid != "400.00" || got.InterestToPay != "1023.10" || got.FeesToPay != "100.00" {
		t.Fatalf("progress in the void result = %+v, want interest paid 400.00, to pay 1023.10, fees to pay 100.00", *got)
	}
	wantProgress(t, *got, "16829.48", 1, 5, "0.00")
	p3 := payIn(fixed, "q3")
	p3.Principal, p3.Interest, p3.Insurance, p3.Fees = "3000.00", "100.00", "15.00", "5.00"
	r3 := f.pay(t, p3).Progress
	// Only events 1 and 3 count: interest 500.00 paid, insurance and fees 40.00 paid, principal 6170.52.
	if r3.InterestPaid != "500.00" || r3.InterestToPay != "923.10" || r3.FeesToPay != "80.00" || r3.RemainingPrincipal != "13829.48" {
		t.Fatalf("after the void: %+v, want interest paid 500.00, to pay 923.10, fees to pay 80.00, remaining 13829.48", r3)
	}
	wantProgress(t, r3, "13829.48", 1, 5, "3000.00")
}

// R21.21d, the 'voided event is skipped' half, with void_record instead of raw SQL.
func TestLatestEventSkipsVoidedByVoidRecord(t *testing.T) {
	f := debtSetup(t)
	loan := f.record(t, loanIn("loan")).Debt.ID
	a := payIn(loan, "a")
	a.Date, a.Principal = "2026-12-20", "100.00"
	ra := f.pay(t, a)
	b := payIn(loan, "b")
	b.Date, b.Principal = "2026-12-10", "100.00"
	rb := f.pay(t, b)
	res := f.voidRecord(t, voidIn("debt_event", rb.Event.ID, "v1"))
	if res.Progress.LatestEventID != ra.Event.ID {
		t.Fatalf("latest after voiding b = %q, want a (%s)", res.Progress.LatestEventID, ra.Event.ID)
	}
	// A voided event is never the latest, and seq keeps growing past it.
	c := payIn(loan, "c")
	c.Principal = "100.00"
	rc := f.pay(t, c)
	if rc.Progress.LatestEventID != rc.Event.ID || rc.Event.Seq <= rb.Event.Seq {
		t.Fatalf("latest = %q, seq %d after the void; b had seq %d", rc.Progress.LatestEventID, rc.Event.Seq, rb.Event.Seq)
	}
	res = f.voidRecord(t, voidIn("debt_event", rc.Event.ID, "v2"))
	if res.Progress.LatestEventID != ra.Event.ID {
		t.Fatalf("latest after voiding c = %q, want a", res.Progress.LatestEventID)
	}
}

// R21.19 with void_record: a payment on a debt it voided is rejected before writing anything.
func TestPaymentOnDebtVoidedByVoidRecord(t *testing.T) {
	f := debtSetup(t)
	loan := f.record(t, loanIn("loan")).Debt.ID
	lent := f.record(t, informalIn("lent")).Debt.ID
	f.voidRecord(t, voidIn("debt", loan, "v1"))
	f.voidRecord(t, voidIn("debt", lent, "v2"))
	dump := f.dumpTables(t)
	in := payIn(loan, "p1")
	in.Principal, in.Interest, in.Account = "100.00", "5.00", "nu"
	_, err := f.svc.RecordDebtPayment(context.Background(), in)
	wantPrecondition(t, err)
	s := payIn(lent, "s1")
	s.Principal, s.Account = "100.00", "nu"
	_, err = f.svc.RecordDebtPayment(context.Background(), s)
	wantPrecondition(t, err)
	if got := f.dumpTables(t); got != dump {
		t.Fatal("a rejected payment changed the database")
	}
	if f.hasCategory(t, "debt_costs") {
		t.Fatal("a rejected payment created the debt_costs category")
	}
}

// R21.19b with void_record: the stored response of a payment is returned even though its event and debt are voided.
func TestReplayAfterDebtVoidedByVoidRecord(t *testing.T) {
	f := debtSetup(t)
	loan := f.record(t, loanIn("loan")).Debt.ID
	in := payIn(loan, "p1")
	in.Principal, in.Interest, in.Account = "100.00", "5.00", "nu"
	first := f.pay(t, in)
	f.voidRecord(t, voidIn("debt_event", first.Event.ID, "v1"))
	f.voidRecord(t, voidIn("debt", loan, "v2"))
	second, err := f.svc.RecordDebtPayment(context.Background(), in)
	if err != nil {
		t.Fatalf("replay after the event and the debt were voided: %v", err)
	}
	if !second.Replayed {
		t.Fatal("replay not marked")
	}
	second.Replayed = false
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("replay = %+v\nfirst  = %+v", second, first)
	}
	f.wantEvents(t, 1, 2)
}

// R21.18
func TestVoidPlanPurchaseRejected(t *testing.T) {
	ctx := context.Background()
	f := debtSetup(t)
	purchase := f.purchase(t, "card", "600000.00")
	planA := planIn("planA", "card", purchase)
	planA.Principal = "300000.00"
	planB := planIn("planB", "card", purchase)
	planB.Principal = "300000.00"
	a, b := f.record(t, planA).Debt.ID, f.record(t, planB).Debt.ID
	refused := func(what string) {
		t.Helper()
		dump := f.dumpTables(t)
		_, err := f.svc.Void(ctx, service.VoidInput{ID: purchase, Reason: "oops", Source: "mcp"})
		if err == nil {
			t.Fatalf("%s: void_transaction on the purchase succeeded", what)
		}
		wantPrecondition(t, err)
		wantMessage(t, err, "plan")
		f.wantTxLive(t, purchase)
		if got := f.dumpTables(t); got != dump {
			t.Fatalf("%s: a rejected void_transaction changed the database", what)
		}
	}
	refused("open plans")
	// A closed plan still counts.
	all := payIn(a, "all")
	all.Principal = "300000.00"
	if f.pay(t, all).Progress.ClosedOn == "" {
		t.Fatal("setup: plan A is not closed")
	}
	refused("a closed plan and an open one")
	f.voidRecord(t, voidIn("debt", b, "vb"))
	refused("a closed plan, the other one voided")
	// With its event and then the plan voided, no plan holds the purchase.
	f.voidRecord(t, voidIn("debt_event", f.eventRows(t, "WHERE debt_id = ?", a)[0].ID, "va-ev"))
	refused("an open plan again")
	f.voidRecord(t, voidIn("debt", a, "va"))
	if _, err := f.svc.Void(ctx, service.VoidInput{ID: purchase, Reason: "oops", Source: "mcp"}); err != nil {
		t.Fatalf("void_transaction on the purchase of voided plans: %v", err)
	}
	f.wantTxVoided(t, purchase, "oops")
}

// R21.18b
func TestVoidPlanKeepsPurchase(t *testing.T) {
	f := debtSetup(t)
	purchase := f.purchase(t, "card", "600000.00")
	plan := f.record(t, planIn("plan", "card", purchase)).Debt.ID
	before := f.tx(t, purchase)
	dumpTx := f.dumpTables(t, "transactions", "entries")
	res := f.voidRecord(t, voidIn("debt", plan, "v1"))
	if res.PrincipalTransaction != nil || res.CostTransaction != nil || res.OriginationTransaction != nil {
		t.Fatalf("result = %+v: voiding a plan voids no transaction", res)
	}
	if got := f.tx(t, purchase); !reflect.DeepEqual(got, before) {
		t.Fatalf("purchase = %+v after the plan was voided, was %+v", got, before)
	}
	if got := f.dumpTables(t, "transactions", "entries"); got != dumpTx {
		t.Fatal("voiding the plan changed the ledger")
	}
	if b := f.balance(t, "card"); b != "-600000.00" {
		t.Fatalf("card = %s, want -600000.00", b)
	}
	// The purchase is free again: a new plan may finance all of it.
	again := f.record(t, planIn("plan2", "card", purchase))
	if again.Debt.Principal != "600000.00" {
		t.Fatalf("second plan principal = %s", again.Debt.Principal)
	}
	f.wantNotVoided(t, "debts", again.Debt.ID)
}

// R24.9
func TestDebtWritesRecordSource(t *testing.T) {
	f := debtSetup(t)
	src := func(table, id string) string {
		t.Helper()
		return f.val(t, `SELECT source FROM `+table+` WHERE id = ?`, id).(string)
	}
	// record_debt: the debt, the counterparty and the origination transfer.
	lent := informalIn("lent")
	lent.Source = "cli"
	rec := f.record(t, lent)
	cp := f.val(t, `SELECT source FROM counterparties`).(string)
	if got := src("debts", rec.Debt.ID); got != "cli" || cp != "cli" || rec.Debt.Source != "cli" || rec.Transaction.Source != "cli" {
		t.Fatalf("debt %q, counterparty %q, view %q, origination %q, want cli everywhere", got, cp, rec.Debt.Source, rec.Transaction.Source)
	}
	loanDebt := loanIn("loan")
	loanDebt.Source = "import"
	loan := f.record(t, loanDebt).Debt.ID
	if got := src("debts", loan); got != "import" {
		t.Fatalf("loan source = %q", got)
	}
	// record_debt_payment: the event and its transactions.
	in := payIn(loan, "p1")
	in.Principal, in.Interest, in.Account, in.Source = "100.00", "5.00", "nu", "agent"
	pay := f.pay(t, in)
	if got := src("debt_events", pay.Event.ID); got != "agent" || pay.Event.Source != "agent" {
		t.Fatalf("event source = %q / %q", got, pay.Event.Source)
	}
	// void_record: the voided_source of the event and of the debt is the voiding call's, the writer's source stays.
	ev := voidIn("debt_event", pay.Event.ID, "v1")
	ev.Source = "rest"
	f.voidRecord(t, ev)
	f.wantVoided(t, "debt_events", pay.Event.ID, "entered twice", "rest")
	if got := src("debt_events", pay.Event.ID); got != "agent" {
		t.Fatalf("event source = %q after the void, want agent", got)
	}
	dv := voidIn("debt", loan, "v2")
	dv.Source = "cli"
	f.voidRecord(t, dv)
	f.wantVoided(t, "debts", loan, "entered twice", "cli")
	if got := src("debts", loan); got != "import" {
		t.Fatalf("debt source = %q after the void, want import", got)
	}
	iv := voidIn("debt", rec.Debt.ID, "v3")
	iv.Source = "agent"
	f.voidRecord(t, iv)
	f.wantVoided(t, "debts", rec.Debt.ID, "entered twice", "agent")
	if got := src("debts", rec.Debt.ID); got != "cli" {
		t.Fatalf("informal debt source = %q after the void, want cli", got)
	}
	if got := f.val(t, `SELECT source FROM counterparties`).(string); got != "cli" {
		t.Fatalf("counterparty source = %q after the void, want cli", got)
	}
}

// R24.10: a call that fails after partly writing leaves every table as it was,
// and the same call works once the failure is gone.
func TestDebtWritesAtomic(t *testing.T) {
	ctx := context.Background()
	type trig struct{ name, sql string }
	for _, op := range []struct {
		name  string
		setup func(t *testing.T) (dbFix, func() (replayed bool, err error))
		trigs []trig
	}{
		{"void_record of a closing event", func(t *testing.T) (dbFix, func() (bool, error)) {
			f := debtSetup(t)
			fixed := f.record(t, fixedLoanIn("fixed")).Debt.ID
			in := payIn(fixed, "p1")
			in.Date, in.Principal, in.Interest, in.Account = "2026-12-20", "20000.00", "400.00", "nu"
			ev := f.pay(t, in).Event.ID
			if f.closedOn(t, fixed) == nil {
				t.Fatal("setup: the debt is not closed")
			}
			return f, func() (bool, error) {
				r, err := f.svc.VoidRecord(ctx, voidIn("debt_event", ev, "v1"))
				if err != nil {
					return false, err
				}
				return r.Replayed, nil
			}
		}, []trig{
			{"event update fails", `BEFORE UPDATE ON debt_events`},
			{"transfer void fails", `BEFORE UPDATE ON transactions WHEN OLD.kind = 'transfer'`},
			{"expense void fails", `BEFORE UPDATE ON transactions WHEN OLD.kind = 'expense'`},
			{"reopening the debt fails", `BEFORE UPDATE ON debts`},
			{"idempotency record fails", `BEFORE INSERT ON idempotency_records WHEN NEW.operation = 'void_record'`},
		}},
		{"void_record of an informal debt", func(t *testing.T) (dbFix, func() (bool, error)) {
			f := debtSetup(t)
			lent := f.record(t, informalIn("lent")).Debt.ID
			return f, func() (bool, error) {
				r, err := f.svc.VoidRecord(ctx, voidIn("debt", lent, "v1"))
				if err != nil {
					return false, err
				}
				return r.Replayed, nil
			}
		}, []trig{
			{"origination void fails", `BEFORE UPDATE ON transactions`},
			{"debt update fails", `BEFORE UPDATE ON debts`},
			{"idempotency record fails", `BEFORE INSERT ON idempotency_records WHEN NEW.operation = 'void_record'`},
		}},
		{"record_debt_payment", func(t *testing.T) (dbFix, func() (bool, error)) {
			f := debtSetup(t)
			fixed := f.record(t, fixedLoanIn("fixed")).Debt.ID
			in := payIn(fixed, "p1")
			in.Date, in.Principal, in.Interest, in.Account = "2026-12-20", "20000.00", "400.00", "nu"
			return f, func() (bool, error) {
				r, err := f.svc.RecordDebtPayment(ctx, in)
				if err != nil {
					return false, err
				}
				return r.Replayed, nil
			}
		}, []trig{
			{"ledger entries fail", `BEFORE INSERT ON entries`},
			{"expense fails after the transfer", `BEFORE INSERT ON transactions WHEN NEW.kind = 'expense'`},
			{"category creation fails", `BEFORE INSERT ON categories`},
			{"event write fails", `BEFORE INSERT ON debt_events`},
			{"closing the debt fails", `BEFORE UPDATE ON debts`},
			{"idempotency record fails", `BEFORE INSERT ON idempotency_records WHEN NEW.operation = 'record_debt_payment'`},
		}},
		{"record_debt", func(t *testing.T) (dbFix, func() (bool, error)) {
			f := debtSetup(t)
			return f, func() (bool, error) {
				r, err := f.svc.RecordDebt(ctx, informalIn("lent"))
				if err != nil {
					return false, err
				}
				return r.Replayed, nil
			}
		}, []trig{
			{"ledger entries fail", `BEFORE INSERT ON entries`},
			{"debt write fails", `BEFORE INSERT ON debts`},
			{"counterparty write fails", `BEFORE INSERT ON counterparties`},
			{"system account creation fails", `BEFORE INSERT ON accounts`},
			{"idempotency record fails", `BEFORE INSERT ON idempotency_records WHEN NEW.operation = 'record_debt'`},
		}},
	} {
		for _, tr := range op.trigs {
			t.Run(op.name+"/"+tr.name, func(t *testing.T) {
				f, call := op.setup(t)
				before := f.dumpTables(t)
				raw := f.raw(t)
				if _, err := raw.Exec(`CREATE TRIGGER inject_failure ` + tr.sql + ` BEGIN SELECT RAISE(ABORT, 'injected failure'); END`); err != nil {
					t.Fatal(err)
				}
				if _, err := call(); err == nil {
					t.Fatal("the call succeeded with a failing write")
				}
				if after := f.dumpTables(t); after != before {
					t.Fatalf("the failed call left rows behind:\nbefore:\n%s\nafter:\n%s", before, after)
				}
				if _, err := raw.Exec(`DROP TRIGGER inject_failure`); err != nil {
					t.Fatal(err)
				}
				// Nothing was stored under the key: the same call writes once the failure is gone.
				replayed, err := call()
				if err != nil {
					t.Fatalf("retry: %v", err)
				}
				if replayed {
					t.Fatal("the retry replayed a response that was never stored")
				}
				if f.dumpTables(t) == before {
					t.Fatal("the retry wrote nothing")
				}
			})
		}
	}
}
