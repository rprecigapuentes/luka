package service_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rprecigapuentes/luka/internal/service"
	"github.com/rprecigapuentes/luka/internal/store"
)

// The fixture clock reads 2026-12-22 in Bogotá. billDue is the first
// occurrence of bill(): overdue on that day. billNext is the second.
const (
	billDue  = "2026-12-15"
	billNext = "2027-01-15"
)

var keySeq atomic.Int64

// k returns a key never used before in this test binary.
func k(prefix string) string { return fmt.Sprintf("%s-%d", prefix, keySeq.Add(1)) }

// bill records a monthly outflow of 90000 COP due on the 15th from 2026-12-01,
// with account nu and category home, after mut changed the input.
func (f obFixture) bill(t *testing.T, mut func(*service.ObligationInput)) service.ObligationView {
	t.Helper()
	in := monthly(k("bill"))
	in.Account, in.Category, in.StartsOn = "nu", "home", "2026-12-01"
	if mut != nil {
		mut(&in)
	}
	return f.record(t, in)
}

// salary records a monthly inflow of 4500000 COP due on the 15th from 2026-12-01
// on account nu.
func (f obFixture) salary(t *testing.T) service.ObligationView {
	t.Helper()
	return f.record(t, service.ObligationInput{Name: "salary", Direction: "inflow", Amount: "4500000", Currency: "COP",
		Account: "nu", Frequency: "monthly", DueDay: ip(15), StartsOn: "2026-12-01", IdempotencyKey: k("sal"), Source: "mcp"})
}

func mp(obligation, due string) service.MarkPaidInput {
	return service.MarkPaidInput{ObligationID: obligation, DueDate: due, IdempotencyKey: k("mp"), Source: "mcp"}
}

func vp(obligation, due string) service.VoidPaymentInput {
	return service.VoidPaymentInput{ObligationID: obligation, DueDate: due, Reason: "entered by mistake", IdempotencyKey: k("vp"), Source: "mcp"}
}

func (f obFixture) mark(t *testing.T, in service.MarkPaidInput) *service.PaymentResult {
	t.Helper()
	res, err := f.svc.MarkObligationPaid(context.Background(), in)
	if err != nil {
		t.Fatalf("MarkObligationPaid(%+v): %v", in, err)
	}
	return res
}

func (f obFixture) voidPayment(t *testing.T, in service.VoidPaymentInput) *service.PaymentResult {
	t.Helper()
	res, err := f.svc.VoidObligationPayment(context.Background(), in)
	if err != nil {
		t.Fatalf("VoidObligationPayment(%+v): %v", in, err)
	}
	return res
}

func (f obFixture) payments(t *testing.T, id string) []service.PaymentView {
	t.Helper()
	p, err := f.svc.ListObligationPayments(context.Background(), id)
	if err != nil {
		t.Fatalf("ListObligationPayments(%s): %v", id, err)
	}
	return p
}

// live is the payments of an obligation that are not voided.
func (f obFixture) live(t *testing.T, id string) []service.PaymentView {
	t.Helper()
	var out []service.PaymentView
	for _, p := range f.payments(t, id) {
		if p.VoidedAt == "" {
			out = append(out, p)
		}
	}
	return out
}

func (f obFixture) txs(t *testing.T) []service.TransactionView {
	t.Helper()
	res, err := f.svc.ListTransactions(context.Background(), service.ListFilter{})
	if err != nil {
		t.Fatal(err)
	}
	return res.Transactions
}

func (f obFixture) tx(t *testing.T, id string) service.TransactionView {
	t.Helper()
	for _, v := range f.txs(t) {
		if v.ID == id {
			return v
		}
	}
	t.Fatalf("transaction %q not found", id)
	return service.TransactionView{}
}

func (f obFixture) balance(t *testing.T, account string) string {
	t.Helper()
	res, err := f.svc.Balances(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range res.Accounts {
		if a.ID == account {
			return a.Balance
		}
	}
	t.Fatalf("account %q not found", account)
	return ""
}

func (f obFixture) status(t *testing.T, id, due string) string {
	t.Helper()
	s, err := f.svc.OccurrenceStatus(context.Background(), id, due)
	if err != nil {
		t.Fatalf("OccurrenceStatus(%s, %s): %v", id, due, err)
	}
	return s
}

// expenseTx records a COP expense in category home on account nu and returns its id.
func (f obFixture) expenseTx(t *testing.T, amount, date string) string {
	t.Helper()
	res, err := f.svc.RecordExpense(context.Background(), service.ExpenseInput{Amount: amount, Account: "nu", Category: "home",
		Date: date, IdempotencyKey: k("exp"), Source: "mcp"})
	if err != nil {
		t.Fatal(err)
	}
	return res.Transaction.ID
}

func (f obFixture) incomeTx(t *testing.T, amount, date string) string {
	t.Helper()
	res, err := f.svc.RecordIncome(context.Background(), service.IncomeInput{Amount: amount, Account: "nu",
		Date: date, IdempotencyKey: k("inc"), Source: "mcp"})
	if err != nil {
		t.Fatal(err)
	}
	return res.Transaction.ID
}

// at is a second service over the same database whose clock reads at.
func (f obFixture) at(t *testing.T, at time.Time) *service.Service {
	t.Helper()
	var n atomic.Int64
	return service.New(f.db, service.WithClock(func() time.Time { return at }),
		service.WithIDs(func() string { return fmt.Sprintf("late%d", n.Add(1)) }))
}

func (f obFixture) raw(t *testing.T) *sql.DB {
	t.Helper()
	raw, err := sql.Open("sqlite", "file:"+filepath.ToSlash(f.path)+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	return raw
}

func (f obFixture) archive(t *testing.T, account string) {
	t.Helper()
	if _, err := f.raw(t).Exec(`UPDATE accounts SET archived_at = '2026-12-10T00:00:00Z' WHERE id = ?`, account); err != nil {
		t.Fatal(err)
	}
}

// wantUntouched fails unless the obligation has no payment and exactly
// wantTxs transactions exist: what a rejected mark must leave behind.
func (f obFixture) wantUntouched(t *testing.T, id string, wantTxs int) {
	t.Helper()
	if p := f.payments(t, id); len(p) != 0 {
		t.Fatalf("%d payments stored after a rejected call: %+v", len(p), p)
	}
	if n := len(f.txs(t)); n != wantTxs {
		t.Fatalf("%d transactions stored after a rejected call, want %d", n, wantTxs)
	}
}

func wantPrecondition(t *testing.T, err error) {
	t.Helper()
	if !errors.Is(err, service.ErrPreconditionFailed) {
		t.Fatalf("err = %v, want precondition_failed", err)
	}
}

func wantField(t *testing.T, err error, name string) {
	t.Helper()
	if got := fieldOf(err); got != name {
		t.Fatalf("err = %v, want invalid_argument naming %q", err, name)
	}
}

func (f obFixture) setAllowance(t *testing.T) {
	t.Helper()
	if _, err := f.svc.SetAllowance(context.Background(), service.AllowanceInput{Amount: "250000", Currency: "COP",
		WeekStartDay: "tuesday", StartsOn: "2026-12-22"}); err != nil {
		t.Fatal(err)
	}
}

// R29.1
func TestMarkPaidLinksTransaction(t *testing.T) {
	f := obSetup(t)
	ob := f.bill(t, nil)
	tid := f.expenseTx(t, "88000", "2026-12-14")
	before := f.balance(t, "nu")
	in := mp(ob.ID, billDue)
	in.TransactionID = tid
	res := f.mark(t, in)
	p := res.Payment
	if p.Status != "paid" || p.TransactionID != tid || p.CreatedTx || p.ObligationID != ob.ID || p.DueDate != billDue ||
		p.ID == "" || p.VoidedAt != "" || p.Source != "mcp" {
		t.Fatalf("payment = %+v", p)
	}
	if res.Transaction == nil || res.Transaction.ID != tid {
		t.Fatalf("transaction = %+v, want %s", res.Transaction, tid)
	}
	if res.Replayed {
		t.Fatal("first call reported as a replay")
	}
	if got := f.status(t, ob.ID, billDue); got != "paid" {
		t.Fatalf("status = %q, want paid", got)
	}
	if n := len(f.txs(t)); n != 1 {
		t.Fatalf("%d transactions, want only the linked one", n)
	}
	if after := f.balance(t, "nu"); after != before {
		t.Fatalf("balance %s -> %s: linking must write no money", before, after)
	}
	// An inflow links an existing income and is received.
	sal := f.salary(t)
	itx := f.incomeTx(t, "4500000", "2026-12-15")
	in = mp(sal.ID, billDue)
	in.TransactionID = itx
	res = f.mark(t, in)
	if res.Payment.Status != "paid" || res.Payment.TransactionID != itx || res.Payment.CreatedTx {
		t.Fatalf("inflow payment = %+v", res.Payment)
	}
	if got := f.status(t, sal.ID, billDue); got != "paid" {
		t.Fatalf("inflow status = %q, want paid", got)
	}
}

// R29.1b
func TestMarkPaidTransactionRules(t *testing.T) {
	ctx := context.Background()
	f := obSetup(t)
	out := f.bill(t, nil)
	sal := f.salary(t)
	voided := f.expenseTx(t, "90000", "2026-12-14")
	if _, err := f.svc.Void(ctx, service.VoidInput{ID: voided, Reason: "oops", Source: "mcp"}); err != nil {
		t.Fatal(err)
	}
	income := f.incomeTx(t, "90000", "2026-12-14")
	expense := f.expenseTx(t, "90000", "2026-12-14")
	usd, err := f.svc.RecordExpense(ctx, service.ExpenseInput{Amount: "5", Account: "usd", Category: "home", IdempotencyKey: k("usd"), Source: "mcp"})
	if err != nil {
		t.Fatal(err)
	}
	tr, err := f.svc.Transfer(ctx, service.TransferInput{Amount: "1000", From: "nu", To: "old", IdempotencyKey: k("tr"), Source: "mcp"})
	if err != nil {
		t.Fatal(err)
	}
	total := len(f.txs(t))
	for _, c := range []struct{ name, obligation, tx string }{
		{"voided expense", out.ID, voided},
		{"income for an outflow", out.ID, income},
		{"expense for an inflow", sal.ID, expense},
		{"voided income for an inflow", sal.ID, voided},
		{"other currency", out.ID, usd.Transaction.ID},
		{"transfer", out.ID, tr.Transaction.ID},
		{"unknown id", out.ID, "ghost"},
	} {
		in := mp(c.obligation, billDue)
		in.TransactionID = c.tx
		_, err := f.svc.MarkObligationPaid(ctx, in)
		if fieldOf(err) != "transaction_id" {
			t.Fatalf("%s: err = %v, want invalid_argument naming transaction_id", c.name, err)
		}
	}
	f.wantUntouched(t, out.ID, total)
	f.wantUntouched(t, sal.ID, total)
}

// R29.1c; run under -race.
func TestMarkPaidTransactionAlreadyLinked(t *testing.T) {
	f := obSetup(t)
	ob := f.bill(t, nil)
	other := f.bill(t, func(in *service.ObligationInput) { in.Name = "water" })
	tid := f.expenseTx(t, "90000", "2026-12-14")
	in := mp(ob.ID, billDue)
	in.TransactionID = tid
	f.mark(t, in)
	// Another occurrence of the same obligation, and another obligation.
	for _, target := range []service.MarkPaidInput{mp(ob.ID, billNext), mp(other.ID, billDue)} {
		target.TransactionID = tid
		_, err := f.svc.MarkObligationPaid(context.Background(), target)
		wantPrecondition(t, err)
	}
	if n := len(f.live(t, ob.ID)); n != 1 {
		t.Fatalf("%d live payments, want 1", n)
	}
	f.wantUntouched(t, other.ID, 1)
}

// R29.2
func TestMarkPaidCreatesExpense(t *testing.T) {
	f := obSetup(t)
	ob := f.bill(t, nil)
	res := f.mark(t, mp(ob.ID, billDue))
	p, tx := res.Payment, res.Transaction
	if p.Status != "paid" || !p.CreatedTx || p.TransactionID == "" || p.PaidOn != "2026-12-22" || p.ExpectedAmount != "90000.00" {
		t.Fatalf("payment = %+v", p)
	}
	if tx == nil || tx.ID != p.TransactionID || tx.Kind != "expense" || tx.Amount != "90000.00" || tx.Currency != "COP" ||
		tx.Category != "home" || tx.Date != "2026-12-22" || tx.Source != "mcp" || len(tx.Entries) != 1 || tx.Entries[0].Account != "nu" {
		t.Fatalf("transaction = %+v", tx)
	}
	if got := f.tx(t, p.TransactionID); got.Kind != "expense" || got.VoidedAt != "" {
		t.Fatalf("stored = %+v", got)
	}
	if b := f.balance(t, "nu"); b != "110000.00" {
		t.Fatalf("balance = %s, want 110000.00", b)
	}
	if got := f.status(t, ob.ID, billDue); got != "paid" {
		t.Fatalf("status = %q", got)
	}
	// paid_on dates the transaction.
	in := mp(ob.ID, billNext)
	in.PaidOn = "2026-12-20"
	res = f.mark(t, in)
	if res.Payment.PaidOn != "2026-12-20" || res.Transaction.Date != "2026-12-20" {
		t.Fatalf("paid_on ignored: %+v / %+v", res.Payment, res.Transaction)
	}
	// An inflow creates an income on the account.
	sal := f.salary(t)
	res = f.mark(t, mp(sal.ID, billDue))
	if res.Payment.Status != "paid" || !res.Payment.CreatedTx || res.Transaction == nil || res.Transaction.Kind != "income" ||
		res.Transaction.Amount != "4500000.00" || res.Transaction.Category != "" || res.Transaction.Entries[0].Account != "nu" ||
		res.Transaction.Date != "2026-12-22" {
		t.Fatalf("inflow result = %+v / %+v", res.Payment, res.Transaction)
	}
	if b := f.balance(t, "nu"); b != "4520000.00" { // 200000 - 90000 - 90000 + 4500000
		t.Fatalf("balance = %s, want 4520000.00", b)
	}
}

// R29.2b
func TestMarkPaidAmountRules(t *testing.T) {
	ctx := context.Background()
	f := obSetup(t)
	fixed := f.bill(t, nil)
	variable := f.bill(t, func(in *service.ObligationInput) {
		in.Name, in.AmountKind, in.Amount, in.AmountMin, in.AmountMax = "power", "variable", "90000", "60000", "150000"
	})
	// Fixed: default is the fixed amount; a given amount wins.
	if res := f.mark(t, mp(fixed.ID, billDue)); res.Transaction.Amount != "90000.00" {
		t.Fatalf("default amount = %s, want 90000.00", res.Transaction.Amount)
	}
	in := mp(fixed.ID, billNext)
	in.Amount = "85000.50"
	res := f.mark(t, in)
	if res.Transaction.Amount != "85000.50" || res.Payment.ExpectedAmount != "90000.00" {
		t.Fatalf("given amount: tx %s, expected %s", res.Transaction.Amount, res.Payment.ExpectedAmount)
	}
	// Variable: the amount is required.
	_, err := f.svc.MarkObligationPaid(ctx, mp(variable.ID, billDue))
	wantField(t, err, "amount")
	for _, bad := range []string{"0", "-5", "abc", "100.555"} {
		in := mp(variable.ID, billDue)
		in.Amount = bad
		_, err := f.svc.MarkObligationPaid(ctx, in)
		if fieldOf(err) != "amount" {
			t.Fatalf("amount %q: err = %v, want invalid_argument naming amount", bad, err)
		}
	}
	if n := len(f.payments(t, variable.ID)); n != 0 {
		t.Fatalf("%d payments after rejected calls", n)
	}
	in = mp(variable.ID, billDue)
	in.Amount = "123456"
	res = f.mark(t, in)
	if res.Transaction.Amount != "123456.00" || res.Payment.ExpectedAmount != "90000.00" {
		t.Fatalf("variable: tx %s, expected %s", res.Transaction.Amount, res.Payment.ExpectedAmount)
	}
}

// R29.2c
func TestMarkPaidNeedsAccount(t *testing.T) {
	ctx := context.Background()
	f := obSetup(t)
	bare := f.bill(t, func(in *service.ObligationInput) { in.Account = "" })
	_, err := f.svc.MarkObligationPaid(ctx, mp(bare.ID, billDue))
	wantField(t, err, "account")
	f.wantUntouched(t, bare.ID, 0)
	in := mp(bare.ID, billDue)
	in.Account = "old"
	res := f.mark(t, in)
	if res.Transaction.Entries[0].Account != "old" {
		t.Fatalf("paid from %s, want old", res.Transaction.Entries[0].Account)
	}
	// A given account wins over the obligation's.
	own := f.bill(t, nil)
	in = mp(own.ID, billDue)
	in.Account = "old"
	if res := f.mark(t, in); res.Transaction.Entries[0].Account != "old" {
		t.Fatalf("given account ignored: %+v", res.Transaction.Entries)
	}
	if res := f.mark(t, mp(own.ID, billNext)); res.Transaction.Entries[0].Account != "nu" {
		t.Fatalf("default account ignored: %+v", res.Transaction.Entries)
	}
	// An inflow without an account fails the same way.
	sal := f.record(t, service.ObligationInput{Name: "gig", Direction: "inflow", Amount: "100000", Currency: "COP",
		Frequency: "monthly", DueDay: ip(15), StartsOn: "2026-12-01", IdempotencyKey: k("gig"), Source: "mcp"})
	_, err = f.svc.MarkObligationPaid(ctx, mp(sal.ID, billDue))
	wantField(t, err, "account")
}

// R29.2e
func TestMarkPaidCategoryRules(t *testing.T) {
	ctx := context.Background()
	f := obSetup(t)
	none := f.bill(t, func(in *service.ObligationInput) { in.Category = "" })
	_, err := f.svc.MarkObligationPaid(ctx, mp(none.ID, billDue))
	wantField(t, err, "category")
	f.wantUntouched(t, none.ID, 0)
	in := mp(none.ID, billDue)
	in.Category = "ghost"
	_, err = f.svc.MarkObligationPaid(ctx, in)
	wantField(t, err, "category")
	f.wantUntouched(t, none.ID, 0)
	// Given category when the obligation has none.
	in = mp(none.ID, billDue)
	in.Category = "fun"
	if res := f.mark(t, in); res.Transaction.Category != "fun" {
		t.Fatalf("category = %q, want fun", res.Transaction.Category)
	}
	// The obligation's category by default, the given one over it.
	own := f.bill(t, nil)
	if res := f.mark(t, mp(own.ID, billDue)); res.Transaction.Category != "home" {
		t.Fatalf("category = %q, want home", res.Transaction.Category)
	}
	in = mp(own.ID, billNext)
	in.Category = "fun"
	if res := f.mark(t, in); res.Transaction.Category != "fun" {
		t.Fatalf("category = %q, want fun", res.Transaction.Category)
	}
	// An income has no category, and a category given for an inflow is refused.
	sal := f.salary(t)
	in = mp(sal.ID, billDue)
	in.Category = "home"
	_, err = f.svc.MarkObligationPaid(ctx, in)
	wantField(t, err, "category")
	res := f.mark(t, mp(sal.ID, billDue))
	if res.Transaction.Kind != "income" || res.Transaction.Category != "" {
		t.Fatalf("income = %+v", res.Transaction)
	}
}

// R29.2f
func TestMarkPaidAccountCurrencyAndArchived(t *testing.T) {
	ctx := context.Background()
	f := obSetup(t)
	ob := f.bill(t, nil)
	sal := f.salary(t)
	for _, c := range []struct{ name, account string }{{"other currency", "usd"}, {"unknown", "ghost"}} {
		for _, id := range []string{ob.ID, sal.ID} {
			in := mp(id, billDue)
			in.Account = c.account
			_, err := f.svc.MarkObligationPaid(ctx, in)
			if fieldOf(err) != "account" {
				t.Fatalf("%s: err = %v, want invalid_argument naming account", c.name, err)
			}
		}
	}
	f.archive(t, "old")
	in := mp(ob.ID, billDue)
	in.Account = "old"
	_, err := f.svc.MarkObligationPaid(ctx, in)
	wantField(t, err, "account")
	// The obligation's own account, archived after it was recorded.
	f.archive(t, "nu")
	for _, id := range []string{ob.ID, sal.ID} {
		_, err = f.svc.MarkObligationPaid(ctx, mp(id, billDue))
		wantField(t, err, "account")
	}
	f.wantUntouched(t, ob.ID, 0)
	f.wantUntouched(t, sal.ID, 0)
}

// R29.2g; run under -race.
func TestMarkPaidRacesVoidAndMark(t *testing.T) {
	ctx := context.Background()
	f := obSetup(t)
	// A transaction is voided while it is being linked: exactly one wins.
	for i := 0; i < 15; i++ {
		ob := f.record(t, service.ObligationInput{Kind: "one_off", Name: fmt.Sprintf("race%d", i), Amount: "1000", Currency: "COP",
			DueOn: billDue, Account: "nu", Category: "home", IdempotencyKey: k("race"), Source: "mcp"})
		tid := f.expenseTx(t, "1000", "2026-12-14")
		in := mp(ob.ID, billDue)
		in.TransactionID = tid
		var voidErr, markErr error
		var wg sync.WaitGroup
		start := make(chan struct{})
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			_, voidErr = f.svc.Void(ctx, service.VoidInput{ID: tid, Reason: "race", Source: "mcp"})
		}()
		go func() {
			defer wg.Done()
			<-start
			_, markErr = f.svc.MarkObligationPaid(ctx, in)
		}()
		close(start)
		wg.Wait()
		switch {
		case markErr == nil && errors.Is(voidErr, service.ErrPreconditionFailed):
			if f.tx(t, tid).VoidedAt != "" {
				t.Fatalf("round %d: the linked transaction was voided as well", i)
			}
			if n := len(f.live(t, ob.ID)); n != 1 {
				t.Fatalf("round %d: %d live payments, want 1", i, n)
			}
		case voidErr == nil && fieldOf(markErr) == "transaction_id":
			if f.tx(t, tid).VoidedAt == "" {
				t.Fatalf("round %d: void reported success but the transaction is live", i)
			}
			if n := len(f.payments(t, ob.ID)); n != 0 {
				t.Fatalf("round %d: %d payments linked a voided transaction", i, n)
			}
		default:
			t.Fatalf("round %d: void err = %v, mark err = %v; exactly one must win", i, voidErr, markErr)
		}
	}
	// Two marks of one occurrence with different keys: one payment, one expense.
	for i := 0; i < 10; i++ {
		ob := f.record(t, service.ObligationInput{Kind: "one_off", Name: fmt.Sprintf("dup%d", i), Amount: "1000", Currency: "COP",
			DueOn: billDue, Account: "nu", Category: "home", IdempotencyKey: k("dup"), Source: "mcp"})
		before := len(f.txs(t))
		errs := make([]error, 2)
		var wg sync.WaitGroup
		start := make(chan struct{})
		for j := range errs {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				_, errs[j] = f.svc.MarkObligationPaid(ctx, mp(ob.ID, billDue))
			}()
		}
		close(start)
		wg.Wait()
		ok := 0
		for _, err := range errs {
			if err == nil {
				ok++
			} else {
				wantPrecondition(t, err)
			}
		}
		if ok != 1 {
			t.Fatalf("round %d: %d marks succeeded, want 1 (%v)", i, ok, errs)
		}
		if n := len(f.live(t, ob.ID)); n != 1 {
			t.Fatalf("round %d: %d live payments", i, n)
		}
		if n := len(f.txs(t)); n != before+1 {
			t.Fatalf("round %d: %d expenses created, want 1", i, n-before)
		}
	}
	// One transaction linked to two occurrences at once: one wins.
	for i := 0; i < 10; i++ {
		ob := f.bill(t, func(in *service.ObligationInput) { in.Name = fmt.Sprintf("two%d", i) })
		tid := f.expenseTx(t, "1000", "2026-12-14")
		errs := make([]error, 2)
		var wg sync.WaitGroup
		start := make(chan struct{})
		for j, due := range []string{billDue, billNext} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				in := mp(ob.ID, due)
				in.TransactionID = tid
				_, errs[j] = f.svc.MarkObligationPaid(ctx, in)
			}()
		}
		close(start)
		wg.Wait()
		if (errs[0] == nil) == (errs[1] == nil) {
			t.Fatalf("round %d: errors %v, want exactly one success", i, errs)
		}
		for _, err := range errs {
			if err != nil {
				wantPrecondition(t, err)
			}
		}
		if n := len(f.live(t, ob.ID)); n != 1 {
			t.Fatalf("round %d: %d live payments", i, n)
		}
	}
}

// R29.2h
func TestPaidOnWithTransactionRejected(t *testing.T) {
	ctx := context.Background()
	f := obSetup(t)
	ob := f.bill(t, nil)
	tid := f.expenseTx(t, "90000", "2026-12-14")
	in := mp(ob.ID, billDue)
	in.TransactionID, in.PaidOn = tid, "2026-12-14"
	_, err := f.svc.MarkObligationPaid(ctx, in)
	wantField(t, err, "paid_on")
	f.wantUntouched(t, ob.ID, 1)
	// A malformed paid_on is refused on its own.
	in = mp(ob.ID, billDue)
	in.PaidOn = "14/12/2026"
	_, err = f.svc.MarkObligationPaid(ctx, in)
	wantField(t, err, "paid_on")
	f.wantUntouched(t, ob.ID, 1)
}

// R29.2i
func TestMarkPaidReplayNoSecondTransaction(t *testing.T) {
	f := obSetup(t)
	ob := f.bill(t, nil)
	in := mp(ob.ID, billDue)
	first := f.mark(t, in)
	for i := 0; i < 3; i++ {
		again := f.mark(t, in)
		if !again.Replayed || again.Payment.ID != first.Payment.ID || again.Payment.TransactionID != first.Payment.TransactionID {
			t.Fatalf("replay %d = %+v, first %+v", i, again, first)
		}
	}
	if n := len(f.txs(t)); n != 1 {
		t.Fatalf("%d transactions after replays, want 1", n)
	}
	if b := f.balance(t, "nu"); b != "110000.00" {
		t.Fatalf("balance = %s, want 110000.00 (charged once)", b)
	}
	if n := len(f.payments(t, ob.ID)); n != 1 {
		t.Fatalf("%d payments, want 1", n)
	}
}

// R29.2d
func TestMarkPaidAllowanceFollowsCategory(t *testing.T) {
	ctx := context.Background()
	f := obSetup(t)
	if err := f.svc.CreateCategory(ctx, service.CategoryInput{ID: "food", Name: "Food", InAllowance: true}); err != nil {
		t.Fatal(err)
	}
	f.setAllowance(t)
	spent := func() string {
		w, err := f.svc.WeekAllowance(ctx, "2026-12-22")
		if err != nil {
			t.Fatal(err)
		}
		return w.Spent
	}
	if spent() != "0.00" {
		t.Fatalf("spent = %s before any payment", spent())
	}
	outside := f.bill(t, nil) // category home: outside the allowance
	f.mark(t, mp(outside.ID, billDue))
	if got := spent(); got != "0.00" {
		t.Fatalf("spent = %s after a bill outside the allowance, want 0.00", got)
	}
	inside := f.bill(t, func(in *service.ObligationInput) { in.Name, in.Category, in.Amount = "groceries", "food", "40000" })
	res := f.mark(t, mp(inside.ID, billDue))
	if got := spent(); got != "40000.00" {
		t.Fatalf("spent = %s after a bill inside the allowance, want 40000.00", got)
	}
	if res.Transaction.Category != "food" {
		t.Fatalf("category = %q", res.Transaction.Category)
	}
	// A given category decides too.
	in := mp(outside.ID, billNext)
	in.Category, in.PaidOn = "food", "2026-12-22"
	f.mark(t, in)
	if got := spent(); got != "130000.00" {
		t.Fatalf("spent = %s, want 130000.00", got)
	}
}

// R29.3
func TestMarkPaidAtomic(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct{ name, table string }{{"ledger write fails", "entries"}, {"payment write fails", "obligation_payments"}} {
		t.Run(c.name, func(t *testing.T) {
			f := obSetup(t)
			ob := f.bill(t, nil)
			raw := f.raw(t)
			if _, err := raw.Exec(`CREATE TRIGGER inject_failure BEFORE INSERT ON ` + c.table +
				` BEGIN SELECT RAISE(ABORT, 'injected failure'); END`); err != nil {
				t.Fatal(err)
			}
			in := mp(ob.ID, billDue)
			if _, err := f.svc.MarkObligationPaid(ctx, in); err == nil {
				t.Fatal("mark succeeded with a failing write")
			}
			f.wantUntouched(t, ob.ID, 0)
			if b := f.balance(t, "nu"); b != "200000.00" {
				t.Fatalf("balance = %s after a failed mark, want 200000.00", b)
			}
			if got := f.status(t, ob.ID, billDue); got != "overdue" {
				t.Fatalf("status = %q after a failed mark", got)
			}
			// Nothing was stored under the key: the same call works once the failure is gone.
			if _, err := raw.Exec(`DROP TRIGGER inject_failure`); err != nil {
				t.Fatal(err)
			}
			res := f.mark(t, in)
			if res.Replayed || len(f.txs(t)) != 1 || len(f.live(t, ob.ID)) != 1 {
				t.Fatalf("retry = %+v, %d transactions", res, len(f.txs(t)))
			}
		})
	}
}

// R29.4
func TestMarkPaidNotAnOccurrence(t *testing.T) {
	ctx := context.Background()
	f := obSetup(t)
	ob := f.bill(t, func(in *service.ObligationInput) { in.EndsOn = "2027-02-01" })
	for _, c := range []struct{ due, hint string }{
		{"2026-12-17", billDue},
		{"2027-01-14", billNext},
		{"2027-03-15", billNext}, // after ends_on
	} {
		_, err := f.svc.MarkObligationPaid(ctx, mp(ob.ID, c.due))
		if fieldOf(err) != "due_date" || !strings.Contains(err.Error(), c.hint) {
			t.Fatalf("due %s: err = %v, want invalid_argument naming due_date and hinting %s", c.due, err, c.hint)
		}
	}
	for _, bad := range []string{"", "15/12/2026", "2026-13-01"} {
		_, err := f.svc.MarkObligationPaid(ctx, mp(ob.ID, bad))
		if fieldOf(err) != "due_date" {
			t.Fatalf("due %q: err = %v, want invalid_argument naming due_date", bad, err)
		}
	}
	f.wantUntouched(t, ob.ID, 0)
	// The weekend-adjusted date is the occurrence, the unadjusted one is not
	// (2027-05-15 is a Saturday; rule next moves it to Monday 2027-05-17).
	wk := f.bill(t, func(in *service.ObligationInput) { in.Name, in.WeekendRule = "weekend", "next" })
	_, err := f.svc.MarkObligationPaid(ctx, mp(wk.ID, "2027-05-15"))
	if fieldOf(err) != "due_date" || !strings.Contains(err.Error(), "2027-05-17") {
		t.Fatalf("err = %v, want invalid_argument naming due_date and hinting 2027-05-17", err)
	}
	f.mark(t, mp(wk.ID, "2027-05-17"))
	// An unknown obligation is not found.
	_, err = f.svc.MarkObligationPaid(ctx, mp("ghost", billDue))
	if err == nil || (!errors.Is(err, store.ErrNotFound) && fieldOf(err) != "obligation_id") {
		t.Fatalf("unknown obligation: err = %v", err)
	}
}

// R29.5
func TestMarkPaidTwiceRejected(t *testing.T) {
	ctx := context.Background()
	f := obSetup(t)
	ob := f.bill(t, nil)
	f.mark(t, mp(ob.ID, billDue))
	_, err := f.svc.MarkObligationPaid(ctx, mp(ob.ID, billDue))
	wantPrecondition(t, err)
	skip := mp(ob.ID, billDue)
	skip.Skip = true
	_, err = f.svc.MarkObligationPaid(ctx, skip)
	wantPrecondition(t, err)
	tid := f.expenseTx(t, "90000", "2026-12-14")
	link := mp(ob.ID, billDue)
	link.TransactionID = tid
	_, err = f.svc.MarkObligationPaid(ctx, link)
	wantPrecondition(t, err)
	// A skipped occurrence cannot be paid either.
	sk := f.bill(t, func(in *service.ObligationInput) { in.Name = "skipped" })
	skip = mp(sk.ID, billDue)
	skip.Skip = true
	f.mark(t, skip)
	_, err = f.svc.MarkObligationPaid(ctx, mp(sk.ID, billDue))
	wantPrecondition(t, err)
	if n := len(f.live(t, ob.ID)); n != 1 {
		t.Fatalf("%d live payments, want 1", n)
	}
	if n := len(f.txs(t)); n != 2 { // the created expense and tid
		t.Fatalf("%d transactions, want 2", n)
	}
}

// R29.6
func TestSkipOccurrence(t *testing.T) {
	f := obSetup(t)
	ob := f.bill(t, nil)
	before := f.balance(t, "nu")
	in := mp(ob.ID, billDue)
	in.Skip = true
	res := f.mark(t, in)
	p := res.Payment
	if p.Status != "skipped" || p.TransactionID != "" || p.CreatedTx || p.PaidOn != "" || p.ExpectedAmount != "90000.00" ||
		p.DueDate != billDue || res.Transaction != nil {
		t.Fatalf("skip = %+v / %+v", p, res.Transaction)
	}
	if got := f.status(t, ob.ID, billDue); got != "skipped" {
		t.Fatalf("status = %q, want skipped", got)
	}
	if n := len(f.txs(t)); n != 0 {
		t.Fatalf("%d transactions after a skip", n)
	}
	if after := f.balance(t, "nu"); after != before {
		t.Fatalf("balance %s -> %s", before, after)
	}
	// An inflow occurrence can be skipped too, with no account or category.
	gig := f.record(t, service.ObligationInput{Name: "gig", Direction: "inflow", Amount: "100000", Currency: "COP",
		Frequency: "monthly", DueDay: ip(15), StartsOn: "2026-12-01", IdempotencyKey: k("gig"), Source: "mcp"})
	in = mp(gig.ID, billDue)
	in.Skip = true
	if res := f.mark(t, in); res.Payment.Status != "skipped" {
		t.Fatalf("inflow skip = %+v", res.Payment)
	}
}

// R29.6b
func TestSkipRejectsTransaction(t *testing.T) {
	ctx := context.Background()
	f := obSetup(t)
	ob := f.bill(t, nil)
	tid := f.expenseTx(t, "90000", "2026-12-14")
	in := mp(ob.ID, billDue)
	in.Skip, in.TransactionID = true, tid
	_, err := f.svc.MarkObligationPaid(ctx, in)
	wantField(t, err, "transaction_id")
	in = mp(ob.ID, billDue)
	in.Skip, in.Amount = true, "90000"
	_, err = f.svc.MarkObligationPaid(ctx, in)
	wantField(t, err, "amount")
	f.wantUntouched(t, ob.ID, 1)
}

// R29.7
func TestMarkPaidReplay(t *testing.T) {
	f := obSetup(t)
	ob := f.bill(t, nil)
	other := f.expenseTx(t, "90000", "2026-12-14")
	link := mp(ob.ID, billDue)
	link.TransactionID = other
	skip := mp(ob.ID, billNext)
	skip.Skip = true
	create := mp(f.bill(t, func(in *service.ObligationInput) { in.Name = "water" }).ID, billDue)
	for _, in := range []service.MarkPaidInput{link, skip, create} {
		first := f.mark(t, in)
		again := f.mark(t, in)
		if !again.Replayed || again.Payment.ID != first.Payment.ID || again.Payment.Status != first.Payment.Status ||
			again.Payment.TransactionID != first.Payment.TransactionID || again.Payment.ExpectedAmount != first.Payment.ExpectedAmount {
			t.Fatalf("replay = %+v, first %+v", again, first)
		}
	}
	// The replay returns the first response even after the payment was voided,
	// and writes nothing.
	f.voidPayment(t, vp(ob.ID, billNext))
	again := f.mark(t, skip)
	if !again.Replayed || again.Payment.VoidedAt != "" {
		t.Fatalf("replay after void = %+v, want the first response", again)
	}
	if got := f.status(t, ob.ID, billNext); got != "pending" {
		t.Fatalf("status = %q after a replay, the void must stand", got)
	}
	// A later day does not matter: paid_on defaults to today only on the first call.
	later := f.at(t, time.Date(2027, 1, 5, 15, 0, 0, 0, time.UTC))
	res, err := later.MarkObligationPaid(context.Background(), create)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Replayed || res.Payment.PaidOn != "2026-12-22" {
		t.Fatalf("replay on a later day = %+v", res.Payment)
	}
	if n := len(f.txs(t)); n != 2 { // other and the one created by create
		t.Fatalf("%d transactions, want 2", n)
	}
}

// R29.7b
func TestMarkPaidKeyConflict(t *testing.T) {
	ctx := context.Background()
	f := obSetup(t)
	ob := f.bill(t, nil)
	other := f.bill(t, func(in *service.ObligationInput) { in.Name = "water" })
	first := mp(ob.ID, billDue)
	f.mark(t, first)
	for name, mut := range map[string]func(*service.MarkPaidInput){
		"due date":   func(in *service.MarkPaidInput) { in.DueDate = billNext },
		"obligation": func(in *service.MarkPaidInput) { in.ObligationID = other.ID },
		"amount":     func(in *service.MarkPaidInput) { in.Amount = "1000" },
		"skip":       func(in *service.MarkPaidInput) { in.Skip = true },
		"account":    func(in *service.MarkPaidInput) { in.Account = "old" },
	} {
		in := first
		mut(&in)
		if _, err := f.svc.MarkObligationPaid(ctx, in); !errors.Is(err, service.ErrIdempotencyConflict) {
			t.Fatalf("%s: err = %v, want idempotency_conflict", name, err)
		}
	}
	// A key spent by another operation conflicts as well.
	rec := monthly("shared-key")
	f.record(t, rec)
	in := mp(ob.ID, billNext)
	in.IdempotencyKey = "shared-key"
	if _, err := f.svc.MarkObligationPaid(ctx, in); !errors.Is(err, service.ErrIdempotencyConflict) {
		t.Fatalf("key of record_obligation: err = %v, want idempotency_conflict", err)
	}
	if n := len(f.live(t, ob.ID)) + len(f.live(t, other.ID)); n != 1 {
		t.Fatalf("%d live payments, want 1", n)
	}
	if n := len(f.txs(t)); n != 1 {
		t.Fatalf("%d transactions, want 1", n)
	}
}

// R29.7c; run under -race.
func TestMarkPaidConcurrentKey(t *testing.T) {
	f := obSetup(t)
	ob := f.bill(t, nil)
	in := mp(ob.ID, billDue)
	const n = 8
	var wg sync.WaitGroup
	start := make(chan struct{})
	results := make([]*service.PaymentResult, n)
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			results[i], errs[i] = f.svc.MarkObligationPaid(context.Background(), in)
		}()
	}
	close(start)
	wg.Wait()
	fresh := 0
	for i := 0; i < n; i++ {
		if errs[i] != nil {
			t.Fatalf("call %d: %v", i, errs[i])
		}
		if results[i].Payment.ID != results[0].Payment.ID {
			t.Fatalf("call %d returned payment %s, call 0 returned %s", i, results[i].Payment.ID, results[0].Payment.ID)
		}
		if !results[i].Replayed {
			fresh++
		}
	}
	if fresh != 1 {
		t.Fatalf("%d calls reported the first write, want exactly 1", fresh)
	}
	if len(f.live(t, ob.ID)) != 1 || len(f.txs(t)) != 1 {
		t.Fatalf("%d payments, %d transactions, want 1 and 1", len(f.live(t, ob.ID)), len(f.txs(t)))
	}
}

// R29.8
func TestVoidPaymentVoidsCreatedExpense(t *testing.T) {
	f := obSetup(t)
	ob := f.bill(t, nil)
	paid := f.mark(t, mp(ob.ID, billDue))
	tid := paid.Payment.TransactionID
	res := f.voidPayment(t, vp(ob.ID, billDue))
	if res.Payment.ID != paid.Payment.ID || res.Payment.VoidedAt == "" || res.Replayed {
		t.Fatalf("void result = %+v", res)
	}
	if res.Transaction == nil || res.Transaction.ID != tid || res.Transaction.VoidedAt == "" {
		t.Fatalf("void result transaction = %+v", res.Transaction)
	}
	if got := f.tx(t, tid); got.VoidedAt == "" || got.VoidReason == "" {
		t.Fatalf("stored transaction = %+v, want voided with a reason", got)
	}
	if b := f.balance(t, "nu"); b != "200000.00" {
		t.Fatalf("balance = %s, want 200000.00", b)
	}
	// The same for an income created by a confirmed inflow.
	sal := f.salary(t)
	got := f.mark(t, mp(sal.ID, billDue))
	if b := f.balance(t, "nu"); b != "4700000.00" {
		t.Fatalf("balance = %s, want 4700000.00", b)
	}
	f.voidPayment(t, vp(sal.ID, billDue))
	if f.tx(t, got.Payment.TransactionID).VoidedAt == "" {
		t.Fatal("the created income is still live")
	}
	if b := f.balance(t, "nu"); b != "200000.00" {
		t.Fatalf("balance = %s, want 200000.00", b)
	}
}

// R29.8b
func TestVoidPaymentKeepsLinkedTransaction(t *testing.T) {
	f := obSetup(t)
	ob := f.bill(t, nil)
	tid := f.expenseTx(t, "90000", "2026-12-14")
	in := mp(ob.ID, billDue)
	in.TransactionID = tid
	f.mark(t, in)
	res := f.voidPayment(t, vp(ob.ID, billDue))
	if res.Payment.VoidedAt == "" || (res.Transaction != nil && res.Transaction.VoidedAt != "") {
		t.Fatalf("void result = %+v / %+v", res.Payment, res.Transaction)
	}
	if got := f.tx(t, tid); got.VoidedAt != "" {
		t.Fatalf("linked transaction voided: %+v", got)
	}
	if b := f.balance(t, "nu"); b != "110000.00" {
		t.Fatalf("balance = %s, want 110000.00", b)
	}
}

// R29.8c
func TestVoidPaymentReopens(t *testing.T) {
	f := obSetup(t)
	ob := f.bill(t, nil)
	first := f.mark(t, mp(ob.ID, billDue))
	f.mark(t, mp(ob.ID, billNext))
	f.voidPayment(t, vp(ob.ID, billDue))
	f.voidPayment(t, vp(ob.ID, billNext))
	if got := f.status(t, ob.ID, billDue); got != "overdue" {
		t.Fatalf("past occurrence status = %q, want overdue", got)
	}
	if got := f.status(t, ob.ID, billNext); got != "pending" {
		t.Fatalf("future occurrence status = %q, want pending", got)
	}
	// It can be marked again, with a new payment.
	again := f.mark(t, mp(ob.ID, billDue))
	if again.Payment.ID == first.Payment.ID || again.Payment.Status != "paid" || again.Payment.VoidedAt != "" {
		t.Fatalf("second payment = %+v", again.Payment)
	}
	all := f.payments(t, ob.ID)
	if len(all) != 3 || len(f.live(t, ob.ID)) != 1 {
		t.Fatalf("payments = %+v, want 3 with 1 live", all)
	}
	if b := f.balance(t, "nu"); b != "110000.00" {
		t.Fatalf("balance = %s, want 110000.00 (one live expense)", b)
	}
	// A skip is voided the same way.
	skip := mp(ob.ID, "2027-02-15")
	skip.Skip = true
	f.mark(t, skip)
	res := f.voidPayment(t, vp(ob.ID, "2027-02-15"))
	if res.Transaction != nil && res.Transaction.ID != "" {
		t.Fatalf("voiding a skip returned a transaction: %+v", res.Transaction)
	}
	if got := f.status(t, ob.ID, "2027-02-15"); got != "pending" {
		t.Fatalf("status = %q after voiding a skip", got)
	}
}

// R29.8i
func TestRelinkAfterVoid(t *testing.T) {
	f := obSetup(t)
	ob := f.bill(t, nil)
	tid := f.expenseTx(t, "90000", "2026-12-14")
	in := mp(ob.ID, billDue)
	in.TransactionID = tid
	f.mark(t, in)
	f.voidPayment(t, vp(ob.ID, billDue))
	// The freed transaction links to another occurrence, then (after another void) to the first again.
	in = mp(ob.ID, billNext)
	in.TransactionID = tid
	if res := f.mark(t, in); res.Payment.TransactionID != tid {
		t.Fatalf("relink = %+v", res.Payment)
	}
	f.voidPayment(t, vp(ob.ID, billNext))
	in = mp(ob.ID, billDue)
	in.TransactionID = tid
	if res := f.mark(t, in); res.Payment.TransactionID != tid {
		t.Fatalf("relink = %+v", res.Payment)
	}
	if n := len(f.live(t, ob.ID)); n != 1 {
		t.Fatalf("%d live payments, want 1", n)
	}
}

// R29.8d
func TestVoidPaymentTwice(t *testing.T) {
	ctx := context.Background()
	f := obSetup(t)
	ob := f.bill(t, nil)
	f.mark(t, mp(ob.ID, billDue))
	f.voidPayment(t, vp(ob.ID, billDue))
	_, err := f.svc.VoidObligationPayment(ctx, vp(ob.ID, billDue))
	wantPrecondition(t, err)
	// An occurrence that never had a payment has nothing to void.
	_, err = f.svc.VoidObligationPayment(ctx, vp(ob.ID, billNext))
	wantPrecondition(t, err)
	if n := len(f.payments(t, ob.ID)); n != 1 {
		t.Fatalf("%d payments, want 1", n)
	}
}

// R29.8e
func TestVoidPaymentStoresReason(t *testing.T) {
	ctx := context.Background()
	f := obSetup(t)
	ob := f.bill(t, nil)
	f.mark(t, mp(ob.ID, billDue))
	in := vp(ob.ID, billDue)
	in.Reason, in.Source = "paid twice by mistake", "agent"
	in.IdempotencyKey = k("vp")
	// reason and source are validated first.
	bad := in
	bad.Reason = ""
	_, err := f.svc.VoidObligationPayment(ctx, bad)
	wantField(t, err, "reason")
	bad = in
	bad.Source = "robot"
	_, err = f.svc.VoidObligationPayment(ctx, bad)
	wantField(t, err, "source")
	bad = in
	bad.IdempotencyKey = ""
	_, err = f.svc.VoidObligationPayment(ctx, bad)
	wantField(t, err, "idempotency_key")
	if n := len(f.live(t, ob.ID)); n != 1 {
		t.Fatalf("rejected voids changed the payment (%d live)", n)
	}
	res := f.voidPayment(t, in)
	for _, p := range []service.PaymentView{res.Payment, f.payments(t, ob.ID)[0]} {
		if p.VoidReason != "paid twice by mistake" || p.VoidedSource != "agent" || p.VoidedAt == "" {
			t.Fatalf("payment = %+v", p)
		}
	}
}

// R29.8f
func TestVoidPaymentReplay(t *testing.T) {
	f := obSetup(t)
	ob := f.bill(t, nil)
	f.mark(t, mp(ob.ID, billDue))
	in := vp(ob.ID, billDue)
	first := f.voidPayment(t, in)
	again := f.voidPayment(t, in)
	if !again.Replayed || again.Payment.ID != first.Payment.ID || again.Payment.VoidedAt != first.Payment.VoidedAt {
		t.Fatalf("replay = %+v, first %+v", again, first)
	}
	// A replay writes nothing: a new payment of the occurrence stays live.
	second := f.mark(t, mp(ob.ID, billDue))
	if res := f.voidPayment(t, in); !res.Replayed {
		t.Fatalf("second replay = %+v", res)
	}
	if got := f.status(t, ob.ID, billDue); got != "paid" {
		t.Fatalf("status = %q: a replayed void must not void the new payment", got)
	}
	if f.tx(t, second.Payment.TransactionID).VoidedAt != "" {
		t.Fatal("a replayed void voided the new transaction")
	}
}

// R29.8g
func TestVoidPaymentKeyConflict(t *testing.T) {
	ctx := context.Background()
	f := obSetup(t)
	ob := f.bill(t, nil)
	mark := mp(ob.ID, billDue)
	f.mark(t, mark)
	f.mark(t, mp(ob.ID, billNext))
	in := vp(ob.ID, billDue)
	f.voidPayment(t, in)
	for name, mut := range map[string]func(*service.VoidPaymentInput){
		"due date": func(v *service.VoidPaymentInput) { v.DueDate = billNext },
		"reason":   func(v *service.VoidPaymentInput) { v.Reason = "another reason" },
	} {
		again := in
		mut(&again)
		if _, err := f.svc.VoidObligationPayment(ctx, again); !errors.Is(err, service.ErrIdempotencyConflict) {
			t.Fatalf("%s: err = %v, want idempotency_conflict", name, err)
		}
	}
	// The key of a mark is not a void key, and the other way round.
	other := vp(ob.ID, billNext)
	other.IdempotencyKey = mark.IdempotencyKey
	if _, err := f.svc.VoidObligationPayment(ctx, other); !errors.Is(err, service.ErrIdempotencyConflict) {
		t.Fatalf("key of mark_obligation_paid: err = %v, want idempotency_conflict", err)
	}
	reuse := mp(ob.ID, billDue)
	reuse.IdempotencyKey = in.IdempotencyKey
	if _, err := f.svc.MarkObligationPaid(ctx, reuse); !errors.Is(err, service.ErrIdempotencyConflict) {
		t.Fatalf("key of void_obligation_payment: err = %v, want idempotency_conflict", err)
	}
	if got := f.status(t, ob.ID, billNext); got != "paid" {
		t.Fatalf("status = %q: a conflicting void must write nothing", got)
	}
}

// R29.8h; run under -race.
func TestVoidPaymentConcurrentKey(t *testing.T) {
	f := obSetup(t)
	ob := f.bill(t, nil)
	paid := f.mark(t, mp(ob.ID, billDue))
	in := vp(ob.ID, billDue)
	const n = 8
	var wg sync.WaitGroup
	start := make(chan struct{})
	results := make([]*service.PaymentResult, n)
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			results[i], errs[i] = f.svc.VoidObligationPayment(context.Background(), in)
		}()
	}
	close(start)
	wg.Wait()
	fresh := 0
	for i := 0; i < n; i++ {
		if errs[i] != nil {
			t.Fatalf("call %d: %v", i, errs[i])
		}
		if !results[i].Replayed {
			fresh++
		}
	}
	if fresh != 1 {
		t.Fatalf("%d calls reported the first write, want exactly 1", fresh)
	}
	if len(f.live(t, ob.ID)) != 0 || len(f.payments(t, ob.ID)) != 1 {
		t.Fatalf("payments = %+v, want one voided", f.payments(t, ob.ID))
	}
	if f.tx(t, paid.Payment.TransactionID).VoidedAt == "" {
		t.Fatal("created transaction not voided")
	}
}

// R29.9
func TestVoidLinkedTransactionRejected(t *testing.T) {
	ctx := context.Background()
	f := obSetup(t)
	ob := f.bill(t, nil)
	tid := f.expenseTx(t, "90000", "2026-12-14")
	in := mp(ob.ID, billDue)
	in.TransactionID = tid
	f.mark(t, in)
	created := f.mark(t, mp(ob.ID, billNext))
	for _, id := range []string{tid, created.Payment.TransactionID} {
		_, err := f.svc.Void(ctx, service.VoidInput{ID: id, Reason: "oops", Source: "mcp"})
		wantPrecondition(t, err)
		if !strings.Contains(err.Error(), "void_obligation_payment") {
			t.Fatalf("err = %v, want a hint to use void_obligation_payment", err)
		}
		if f.tx(t, id).VoidedAt != "" {
			t.Fatalf("transaction %s voided despite the rejection", id)
		}
	}
	// Once the payment is voided, a transaction it only linked can be voided.
	f.voidPayment(t, vp(ob.ID, billDue))
	if _, err := f.svc.Void(ctx, service.VoidInput{ID: tid, Reason: "oops", Source: "mcp"}); err != nil {
		t.Fatalf("void after the payment was voided: %v", err)
	}
	// A skipped occurrence links nothing, so other voids are unaffected.
	other := f.expenseTx(t, "1000", "2026-12-14")
	if _, err := f.svc.Void(ctx, service.VoidInput{ID: other, Reason: "oops", Source: "mcp"}); err != nil {
		t.Fatal(err)
	}
}

// R29.10
func TestOccurrenceStatus(t *testing.T) {
	ctx := context.Background()
	f := obSetup(t)
	mk := func(name, due string) service.ObligationView {
		return f.record(t, service.ObligationInput{Kind: "one_off", Name: name, Amount: "1000", Currency: "COP", DueOn: due,
			Account: "nu", Category: "home", IdempotencyKey: k("st"), Source: "mcp"})
	}
	yesterday, today, tomorrow := mk("y", "2026-12-21"), mk("t", "2026-12-22"), mk("m", "2026-12-23")
	for _, c := range []struct {
		ob   service.ObligationView
		due  string
		want string
	}{{yesterday, "2026-12-21", "overdue"}, {today, "2026-12-22", "pending"}, {tomorrow, "2026-12-23", "pending"}} {
		if got := f.status(t, c.ob.ID, c.due); got != c.want {
			t.Fatalf("%s due %s: status = %q, want %s", c.ob.Name, c.due, got, c.want)
		}
	}
	f.mark(t, mp(yesterday.ID, "2026-12-21"))
	skip := mp(today.ID, "2026-12-22")
	skip.Skip = true
	f.mark(t, skip)
	if got := f.status(t, yesterday.ID, "2026-12-21"); got != "paid" {
		t.Fatalf("status = %q, want paid", got)
	}
	if got := f.status(t, today.ID, "2026-12-22"); got != "skipped" {
		t.Fatalf("status = %q, want skipped", got)
	}
	f.voidPayment(t, vp(yesterday.ID, "2026-12-21"))
	f.voidPayment(t, vp(today.ID, "2026-12-22"))
	if got := f.status(t, yesterday.ID, "2026-12-21"); got != "overdue" {
		t.Fatalf("status = %q after the void, want overdue", got)
	}
	if got := f.status(t, today.ID, "2026-12-22"); got != "pending" {
		t.Fatalf("status = %q after the void, want pending", got)
	}
	// The clock decides: a day later the same occurrence is overdue.
	later := f.at(t, time.Date(2026, 12, 24, 15, 0, 0, 0, time.UTC))
	got, err := later.OccurrenceStatus(ctx, today.ID, "2026-12-22")
	if err != nil || got != "overdue" {
		t.Fatalf("a day later: status = %q, err = %v, want overdue", got, err)
	}
	// Not an occurrence, not an obligation.
	if _, err := f.svc.OccurrenceStatus(ctx, today.ID, "2026-12-25"); fieldOf(err) != "due_date" {
		t.Fatalf("err = %v, want invalid_argument naming due_date", err)
	}
	if _, err := f.svc.OccurrenceStatus(ctx, "ghost", "2026-12-22"); err == nil {
		t.Fatal("unknown obligation accepted")
	}
}

// R29.11b
func TestNoIncomeWithoutConfirmation(t *testing.T) {
	ctx := context.Background()
	f := obSetup(t)
	sal := f.salary(t)
	f.update(t, service.UpdateObligationInput{ID: sal.ID, Notes: sp("raise pending"), IdempotencyKey: k("u"), Source: "mcp"})
	// Weeks after the due date nothing has been written.
	later := f.at(t, time.Date(2027, 2, 20, 15, 0, 0, 0, time.UTC))
	if got, err := later.OccurrenceStatus(ctx, sal.ID, billDue); err != nil || got != "overdue" {
		t.Fatalf("status = %q, %v, want overdue", got, err)
	}
	if n := len(f.txs(t)); n != 0 {
		t.Fatalf("%d transactions without confirmation", n)
	}
	if b := f.balance(t, "nu"); b != "200000.00" {
		t.Fatalf("balance = %s", b)
	}
	skip := mp(sal.ID, billDue)
	skip.Skip = true
	f.mark(t, skip)
	if n := len(f.txs(t)); n != 0 {
		t.Fatalf("%d transactions after a skip", n)
	}
	// Confirming writes the income.
	f.mark(t, mp(sal.ID, billNext))
	txs := f.txs(t)
	if len(txs) != 1 || txs[0].Kind != "income" {
		t.Fatalf("transactions = %+v, want one income", txs)
	}
}

// R29.13
func TestUnconfirmedInflowNotCounted(t *testing.T) {
	ctx := context.Background()
	f := obSetup(t)
	f.setAllowance(t)
	balances := func(svc *service.Service) *service.BalancesResult {
		res, err := svc.Balances(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	week := func(svc *service.Service) service.AllowanceView {
		w, err := svc.WeekAllowance(ctx, "2026-12-22")
		if err != nil {
			t.Fatal(err)
		}
		return w
	}
	beforeBal, beforeWeek := balances(f.svc), week(f.svc)
	f.salary(t)
	f.record(t, service.ObligationInput{Name: "bonus", Direction: "inflow", Kind: "one_off", Amount: "1000000", Currency: "COP",
		DueOn: "2026-12-20", Account: "nu", IdempotencyKey: k("bonus"), Source: "mcp"})
	later := f.at(t, time.Date(2027, 1, 20, 15, 0, 0, 0, time.UTC))
	for name, svc := range map[string]*service.Service{"today": f.svc, "a month later": later} {
		if got := balances(svc); !reflect.DeepEqual(got, beforeBal) {
			t.Fatalf("%s: balances = %+v, want %+v", name, got, beforeBal)
		}
		if got := week(svc); !reflect.DeepEqual(got, beforeWeek) {
			t.Fatalf("%s: week allowance = %+v, want %+v", name, got, beforeWeek)
		}
	}
	if b := balances(f.svc).Totals["COP"]; b.NetWorth != beforeBal.Totals["COP"].NetWorth {
		t.Fatalf("net worth moved: %+v", b)
	}
}

// R29.14
func TestConfirmedInflowIsOrdinaryIncome(t *testing.T) {
	ctx := context.Background()
	f := obSetup(t)
	f.setAllowance(t)
	weekBefore, err := f.svc.WeekAllowance(ctx, "2026-12-22")
	if err != nil {
		t.Fatal(err)
	}
	netBefore, err := f.svc.Balances(ctx)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := f.svc.RecordIncome(ctx, service.IncomeInput{Amount: "4500000", Account: "nu", IdempotencyKey: k("inc"), Source: "mcp"})
	if err != nil {
		t.Fatal(err)
	}
	sal := f.salary(t)
	res := f.mark(t, mp(sal.ID, billDue))
	got := f.tx(t, res.Payment.TransactionID)
	ref := f.tx(t, plain.Transaction.ID)
	if got.Kind != "income" || got.Kind != ref.Kind || got.Amount != ref.Amount || got.Currency != ref.Currency ||
		got.Category != ref.Category || len(got.Entries) != len(ref.Entries) || got.Entries[0] != ref.Entries[0] || got.Date != ref.Date {
		t.Fatalf("confirmed income %+v differs from an ordinary one %+v", got, ref)
	}
	lst, err := f.svc.ListTransactions(ctx, service.ListFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if lst.Totals["COP"].Income != "9000000.00" || lst.Totals["COP"].Expense != "0.00" {
		t.Fatalf("totals = %+v, want income 9000000.00", lst.Totals["COP"])
	}
	netAfter, err := f.svc.Balances(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if b := f.balance(t, "nu"); b != "9200000.00" {
		t.Fatalf("balance = %s, want 9200000.00", b)
	}
	if netAfter.Totals["COP"].NetWorth == netBefore.Totals["COP"].NetWorth {
		t.Fatal("net worth did not move")
	}
	// The allowance reacts to an income as it does to the ordinary one: not at all.
	if w, err := f.svc.WeekAllowance(ctx, "2026-12-22"); err != nil || w != weekBefore {
		t.Fatalf("week allowance = %+v, %v, want %+v", w, err, weekBefore)
	}
}

// R29.11 and R29.12
func TestNoTransactionWithoutMarkPaid(t *testing.T) {
	ctx := context.Background()
	f := obSetup(t)
	auto := f.bill(t, func(in *service.ObligationInput) { in.Name, in.AutoDebit = "autopay", true })
	f.salary(t)
	f.record(t, oneOff(k("oo")))
	f.update(t, service.UpdateObligationInput{ID: auto.ID, Amount: sp("95000"), Notes: sp("changed"), IdempotencyKey: k("u"), Source: "mcp"})
	f.update(t, service.UpdateObligationInput{ID: auto.ID, AutoDebit: bp(false), IdempotencyKey: k("u"), Source: "mcp"})
	if _, err := f.svc.ListObligations(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.GetObligation(ctx, auto.ID); err != nil {
		t.Fatal(err)
	}
	// Days after the due dates nothing was debited, auto-debit or not.
	later := f.at(t, time.Date(2027, 2, 20, 15, 0, 0, 0, time.UTC))
	for _, due := range []string{billDue, billNext, "2027-02-15"} {
		if got, err := later.OccurrenceStatus(ctx, auto.ID, due); err != nil || got != "overdue" {
			t.Fatalf("auto-debit %s: status = %q, %v, want overdue", due, got, err)
		}
	}
	if n := len(f.txs(t)); n != 0 {
		t.Fatalf("%d transactions written by obligation calls", n)
	}
	if b := f.balance(t, "nu"); b != "200000.00" {
		t.Fatalf("balance = %s", b)
	}
	// A skip writes none either.
	skip := mp(auto.ID, billDue)
	skip.Skip = true
	f.mark(t, skip)
	if n := len(f.txs(t)); n != 0 {
		t.Fatalf("%d transactions after a skip", n)
	}
	// The existing tools keep writing what their callers ask for.
	if _, err := f.svc.RecordExpense(ctx, service.ExpenseInput{Amount: "1000", Account: "nu", Category: "home", IdempotencyKey: k("e"), Source: "mcp"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.RecordIncome(ctx, service.IncomeInput{Amount: "2000", Account: "nu", IdempotencyKey: k("i"), Source: "mcp"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Transfer(ctx, service.TransferInput{Amount: "3000", From: "nu", To: "old", IdempotencyKey: k("t"), Source: "mcp"}); err != nil {
		t.Fatal(err)
	}
	if n := len(f.txs(t)); n != 3 {
		t.Fatalf("%d transactions, want the 3 written by the finance tools", n)
	}
}

// R28.12b
func TestPaymentStoresExpectedAmount(t *testing.T) {
	f := obSetup(t)
	ob := f.bill(t, func(in *service.ObligationInput) {
		in.AmountKind, in.AmountMin, in.AmountMax = "variable", "60000", "150000"
	})
	in := mp(ob.ID, billDue)
	in.Amount = "95000"
	if res := f.mark(t, in); res.Payment.ExpectedAmount != "90000.00" || res.Transaction.Amount != "95000.00" {
		t.Fatalf("expected %s, paid %s", res.Payment.ExpectedAmount, res.Transaction.Amount)
	}
	f.update(t, service.UpdateObligationInput{ID: ob.ID, Amount: sp("100000"), IdempotencyKey: k("u"), Source: "mcp"})
	skip := mp(ob.ID, billNext)
	skip.Skip = true
	if res := f.mark(t, skip); res.Payment.ExpectedAmount != "100000.00" {
		t.Fatalf("expected amount of the payment after the update = %s, want 100000.00", res.Payment.ExpectedAmount)
	}
	if got := f.payments(t, ob.ID); len(got) != 2 || got[0].ExpectedAmount != "90000.00" || got[1].ExpectedAmount != "100000.00" {
		t.Fatalf("payments = %+v", got)
	}
}

// R28.12d
func TestPaidAmountUnchangedByUpdate(t *testing.T) {
	f := obSetup(t)
	ob := f.bill(t, nil)
	paid := f.mark(t, mp(ob.ID, billDue))
	f.update(t, service.UpdateObligationInput{ID: ob.ID, Amount: sp("120000"), IdempotencyKey: k("u"), Source: "mcp"})
	if got := f.get(t, ob.ID).Amount; got != "120000.00" {
		t.Fatalf("obligation amount = %s", got)
	}
	ps := f.payments(t, ob.ID)
	if len(ps) != 1 || ps[0].ExpectedAmount != "90000.00" || ps[0].ID != paid.Payment.ID {
		t.Fatalf("payments = %+v, want the amount stored at payment time", ps)
	}
	if got := f.tx(t, paid.Payment.TransactionID).Amount; got != "90000.00" {
		t.Fatalf("transaction amount = %s", got)
	}
}

// R28.12c
func TestEndsOnCannotErasePaidHistory(t *testing.T) {
	ctx := context.Background()
	f := obSetup(t)
	ob := f.bill(t, nil)
	f.mark(t, mp(ob.ID, billDue))
	setEnd := func(id, v string) error {
		_, err := f.svc.UpdateObligation(ctx, service.UpdateObligationInput{ID: id, EndsOn: sp(v), IdempotencyKey: k("u"), Source: "mcp"})
		return err
	}
	err := setEnd(ob.ID, "2026-12-14")
	wantPrecondition(t, err)
	if !strings.Contains(err.Error(), "ends_on") {
		t.Fatalf("err = %v, want it to name ends_on", err)
	}
	if got := f.get(t, ob.ID).EndsOn; got != "" {
		t.Fatalf("ends_on = %q after a rejected update", got)
	}
	if err := setEnd(ob.ID, "2026-12-15"); err != nil { // on the due date is fine
		t.Fatal(err)
	}
	wantPrecondition(t, setEnd(ob.ID, "2026-12-10"))
	// A skipped occurrence counts as history too.
	sk := f.bill(t, func(in *service.ObligationInput) { in.Name = "skipped" })
	skip := mp(sk.ID, billDue)
	skip.Skip = true
	f.mark(t, skip)
	wantPrecondition(t, setEnd(sk.ID, "2026-12-14"))
	// Once the payment is voided there is no history to protect.
	f.voidPayment(t, vp(ob.ID, billDue))
	if err := setEnd(ob.ID, "2026-12-10"); err != nil {
		t.Fatalf("ends_on after the void: %v", err)
	}
}

// R28.13
func TestScheduleFieldsLockedAfterPayment(t *testing.T) {
	ctx := context.Background()
	f := obSetup(t)
	yearly := func(in *service.ObligationInput) {
		in.Frequency, in.DueDay, in.DueMonth = "yearly", ip(15), ip(12)
	}
	weekly := func(in *service.ObligationInput) { in.Frequency, in.DueDay, in.DueWeekday = "weekly", nil, ip(2) }
	bare := func(in *service.ObligationInput) { in.Account, in.Category = "", "" }
	for _, c := range []struct {
		name  string
		base  func(*service.ObligationInput)
		due   string
		patch service.UpdateObligationInput
	}{
		{"frequency", nil, billDue, service.UpdateObligationInput{Frequency: sp("weekly"), DueWeekday: ip(2)}},
		{"interval", nil, billDue, service.UpdateObligationInput{Interval: ip(2)}},
		{"due_day", nil, billDue, service.UpdateObligationInput{DueDay: ip(20)}},
		{"due_month", yearly, billDue, service.UpdateObligationInput{DueMonth: ip(11)}},
		{"due_weekday", weekly, billDue, service.UpdateObligationInput{DueWeekday: ip(3)}},
		{"weekend_rule", nil, billDue, service.UpdateObligationInput{WeekendRule: sp("next")}},
		{"starts_on", nil, billDue, service.UpdateObligationInput{StartsOn: sp("2026-11-20")}},
		{"currency", bare, billDue, service.UpdateObligationInput{Currency: sp("USD")}},
		{"direction", bare, billDue, service.UpdateObligationInput{Direction: sp("inflow")}},
	} {
		base := c.base
		ob := f.bill(t, func(in *service.ObligationInput) {
			in.Name = c.name
			if base != nil {
				base(in)
			}
		})
		in := mp(ob.ID, c.due)
		in.Account, in.Category = "nu", "home"
		f.mark(t, in)
		patch := c.patch
		patch.ID, patch.IdempotencyKey, patch.Source = ob.ID, k("u"), "mcp"
		_, err := f.svc.UpdateObligation(ctx, patch)
		if !errors.Is(err, service.ErrPreconditionFailed) || !strings.Contains(err.Error(), "ends_on") {
			t.Fatalf("%s: err = %v, want precondition_failed with a hint to use ends_on", c.name, err)
		}
		if got := f.get(t, ob.ID); got.Rev != ob.Rev || !reflect.DeepEqual(got, ob) {
			t.Fatalf("%s: obligation changed by a rejected update: %+v", c.name, got)
		}
		// The same change is allowed once the payment is voided.
		f.voidPayment(t, vp(ob.ID, c.due))
		patch.IdempotencyKey = k("u")
		if _, err := f.svc.UpdateObligation(ctx, patch); err != nil {
			t.Fatalf("%s after the void: %v", c.name, err)
		}
	}
	// A one-off's due date is locked too.
	oo := f.record(t, service.ObligationInput{Kind: "one_off", Name: "invoice", Amount: "1000", Currency: "COP", DueOn: billDue,
		Account: "nu", Category: "home", IdempotencyKey: k("oo"), Source: "mcp"})
	f.mark(t, mp(oo.ID, billDue))
	_, err := f.svc.UpdateObligation(ctx, service.UpdateObligationInput{ID: oo.ID, DueOn: sp("2026-12-16"), IdempotencyKey: k("u"), Source: "mcp"})
	wantPrecondition(t, err)
	// Descriptive and amount fields stay editable after a payment.
	ob := f.bill(t, func(in *service.ObligationInput) { in.Name = "editable" })
	f.mark(t, mp(ob.ID, billDue))
	f.update(t, service.UpdateObligationInput{ID: ob.ID, Name: sp("fiber"), Payee: sp("ISP"), Amount: sp("99000"), Notes: sp("n"),
		AutoDebit: bp(true), LateFee: sp("5000"), IdempotencyKey: k("u"), Source: "mcp"})
}

// The code auditor's finding: a replay must return the stored response on a
// later day, so validation that depends on the clock cannot run before the
// idempotency lookup.
func TestRecordObligationReplayAfterClockAdvance(t *testing.T) {
	ctx := context.Background()
	f := obSetup(t)
	in := monthly("replay-later")
	in.EndsOn = "2026-12-30" // starts_on defaults to today, 2026-12-22
	first, err := f.svc.RecordObligation(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if first.Obligation.StartsOn != "2026-12-22" {
		t.Fatalf("starts_on = %q, want the default 2026-12-22", first.Obligation.StartsOn)
	}
	later := f.at(t, time.Date(2027, 1, 5, 15, 0, 0, 0, time.UTC)) // starts_on would now default after ends_on
	again, err := later.RecordObligation(ctx, in)
	if err != nil {
		t.Fatalf("replay on a later day: %v, want the first response", err)
	}
	if !again.Replayed || again.Obligation.ID != first.Obligation.ID || again.Obligation.StartsOn != "2026-12-22" {
		t.Fatalf("replay = %+v, first %+v", again, first)
	}
	if f.count(t) != 1 {
		t.Fatalf("stored %d obligations, want 1", f.count(t))
	}
	// The same key with other input still conflicts on the later day.
	other := in
	other.Amount = "95000"
	if _, err := later.RecordObligation(ctx, other); !errors.Is(err, service.ErrIdempotencyConflict) {
		t.Fatalf("err = %v, want idempotency_conflict", err)
	}
}
