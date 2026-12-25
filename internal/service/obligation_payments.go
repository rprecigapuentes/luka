package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/rprecigapuentes/luka/internal/bills"
	"github.com/rprecigapuentes/luka/internal/ledger"
	"github.com/rprecigapuentes/luka/internal/money"
	"github.com/rprecigapuentes/luka/internal/store"
)

const (
	opMarkPaid    = "mark_obligation_paid"
	opVoidPayment = "void_obligation_payment"
	// derivedKeyPrefix marks the idempotency key of the transaction a mark
	// creates, derived from the call's key (R29.2i).
	derivedKeyPrefix = "obligation-payment:"
	// hintWindowDays bounds the search for the nearest occurrence in an error hint.
	hintWindowDays = 1100
)

// Payment statuses and occurrence statuses (R29.10).
const (
	// PaymentPaid is the status of a payment that settled its occurrence (an
	// inflow confirmed as received has the same status).
	PaymentPaid = "paid"
	// PaymentSkipped is the status of a payment recorded with skip.
	PaymentSkipped = "skipped"
	// OccurrencePending is an unsettled occurrence due today or later.
	OccurrencePending = "pending"
	// OccurrenceOverdue is an unsettled occurrence due before today.
	OccurrenceOverdue = "overdue"
)

// MarkPaidInput settles one occurrence of an obligation: it links an existing
// transaction, creates the expense (or income, for an inflow) or skips it
// (R29.1-R29.7). Amounts are decimal strings in major units, dates YYYY-MM-DD.
type MarkPaidInput struct {
	ObligationID string `json:"obligation_id"`
	// DueDate is the occurrence's (weekend-adjusted) due date; it must be one
	// of the obligation's generated occurrences.
	DueDate string `json:"due_date"`
	// TransactionID links an existing non-voided expense (income for an inflow)
	// in the obligation's currency. Exclusive with PaidOn, and, when Skip is
	// set, with Amount.
	TransactionID string `json:"transaction_id,omitempty"`
	// Account pays the created transaction; default the obligation's account.
	Account string `json:"account,omitempty"`
	// Amount of the created transaction; default the fixed amount, required for
	// a variable obligation.
	Amount string `json:"amount,omitempty"`
	// Category of the created expense; default the obligation's. An inflow takes none.
	Category string `json:"category,omitempty"`
	// PaidOn dates the created transaction; default today (service clock).
	PaidOn string `json:"paid_on,omitempty"`
	// Skip records the occurrence as skipped: no transaction, no amount.
	Skip bool `json:"skip,omitempty"`

	IdempotencyKey string `json:"idempotency_key"`
	Source         string `json:"source"`
}

// VoidPaymentInput voids the non-voided payment of one occurrence (R29.8).
type VoidPaymentInput struct {
	ObligationID string `json:"obligation_id"`
	DueDate      string `json:"due_date"`
	// Reason is required and stored with the void.
	Reason string `json:"reason"`

	IdempotencyKey string `json:"idempotency_key"`
	Source         string `json:"source"`
}

// PaymentView is a stored obligation payment as adapters see it. Dates are
// YYYY-MM-DD, timestamps RFC 3339 UTC, ExpectedAmount a decimal string: the
// obligation's amount when the payment was recorded (R28.12b), not the amount
// of the transaction. Fields that do not apply are empty.
type PaymentView struct {
	ID             string `json:"id"`
	ObligationID   string `json:"obligation_id"`
	DueDate        string `json:"due_date"`
	Status         string `json:"status"` // PaymentPaid or PaymentSkipped
	ExpectedAmount string `json:"expected_amount"`
	PaidOn         string `json:"paid_on,omitempty"`
	TransactionID  string `json:"transaction_id,omitempty"`
	// CreatedTx is true when the payment created its transaction, so voiding
	// the payment voids it too.
	CreatedTx    bool   `json:"created_tx"`
	VoidedAt     string `json:"voided_at,omitempty"`
	VoidReason   string `json:"void_reason,omitempty"`
	VoidedSource string `json:"voided_source,omitempty"`
	CreatedAt    string `json:"created_at"`
	Source       string `json:"source"`
	Rev          int64  `json:"rev"`
}

// PaymentResult is what MarkObligationPaid and VoidObligationPayment return.
// Transaction is the linked transaction as the write left it (a voided one
// after VoidObligationPayment of a payment that created it); nil for a skip.
// On a replay it is the first response with Replayed set.
type PaymentResult struct {
	Payment     PaymentView      `json:"payment"`
	Transaction *TransactionView `json:"transaction,omitempty"`
	Replayed    bool             `json:"replayed,omitempty"`
}

// MarkObligationPaid settles an occurrence (R29.1-R29.7, R29.11).
func (s *Service) MarkObligationPaid(ctx context.Context, in MarkPaidInput) (*PaymentResult, error) {
	if err := checkWrite(in.IdempotencyKey, in.Source); err != nil {
		return nil, err
	}
	hash, err := requestHash(opMarkPaid, in)
	if err != nil {
		return nil, err
	}
	return s.writePayment(ctx, in.IdempotencyKey, opMarkPaid, hash, func(tx *store.ObligationTx) (PaymentResult, error) {
		return s.markPaid(tx, in)
	})
}

// VoidObligationPayment voids the payment of an occurrence and, when the
// payment created its transaction, that transaction (R29.8).
func (s *Service) VoidObligationPayment(ctx context.Context, in VoidPaymentInput) (*PaymentResult, error) {
	if err := checkWrite(in.IdempotencyKey, in.Source); err != nil {
		return nil, err
	}
	if in.Reason == "" {
		return nil, invalid("reason", "required")
	}
	hash, err := requestHash(opVoidPayment, in)
	if err != nil {
		return nil, err
	}
	return s.writePayment(ctx, in.IdempotencyKey, opVoidPayment, hash, func(tx *store.ObligationTx) (PaymentResult, error) {
		return s.voidPayment(tx, in)
	})
}

// OccurrenceStatus is "paid" or "skipped" when the occurrence has a non-voided
// payment, else "overdue" when dueDate is before today and "pending" otherwise
// (R29.10). dueDate must be an occurrence of the obligation.
func (s *Service) OccurrenceStatus(ctx context.Context, obligationID, dueDate string) (string, error) {
	ob, err := s.db.Obligation(ctx, obligationID)
	if errors.Is(err, store.ErrNotFound) {
		return "", field("obligation_id", err)
	}
	if err != nil {
		return "", err
	}
	due, err := checkOccurrence(ob, dueDate)
	if err != nil {
		return "", err
	}
	p, ok, err := s.db.LivePayment(ctx, ob.ID, due.String())
	if err != nil {
		return "", err
	}
	switch {
	case ok:
		return p.Status, nil
	case due.Before(s.Today()):
		return OccurrenceOverdue, nil
	}
	return OccurrencePending, nil
}

// ListObligationPayments returns every payment of an obligation, voided ones
// included, oldest first.
func (s *Service) ListObligationPayments(ctx context.Context, obligationID string) ([]PaymentView, error) {
	ob, err := s.db.Obligation(ctx, obligationID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, field("obligation_id", err)
	}
	if err != nil {
		return nil, err
	}
	ps, err := s.db.Payments(ctx, ob.ID)
	if err != nil {
		return nil, err
	}
	out := make([]PaymentView, len(ps))
	for i, p := range ps {
		out[i] = paymentView(p, money.Currency(ob.Currency))
	}
	return out, nil
}

// writePayment runs fn in the store's idempotent transaction and turns the
// stored response into a result; a replay returns the first response.
func (s *Service) writePayment(ctx context.Context, key, op, hash string, fn func(*store.ObligationTx) (PaymentResult, error)) (*PaymentResult, error) {
	resp, replayed, err := s.db.WriteObligation(ctx, key, op, hash, s.now(), func(tx *store.ObligationTx) ([]byte, error) {
		r, err := fn(tx)
		if err != nil {
			return nil, err
		}
		return json.Marshal(r)
	})
	if errors.Is(err, store.ErrIdempotencyMismatch) {
		return nil, fmt.Errorf("%w: key %q", ErrIdempotencyConflict, key)
	}
	if err != nil {
		return nil, err
	}
	var r PaymentResult
	if err := json.Unmarshal(resp, &r); err != nil {
		return nil, err
	}
	r.Replayed = replayed
	return &r, nil
}

func (s *Service) markPaid(tx *store.ObligationTx, in MarkPaidInput) (PaymentResult, error) {
	if in.Skip {
		switch {
		case in.TransactionID != "":
			return PaymentResult{}, invalid("transaction_id", "not allowed with skip")
		case in.Amount != "":
			return PaymentResult{}, invalid("amount", "not allowed with skip")
		case in.PaidOn != "":
			return PaymentResult{}, invalid("paid_on", "not allowed with skip")
		}
	}
	if in.TransactionID != "" && in.PaidOn != "" {
		return PaymentResult{}, invalid("paid_on", "not allowed with transaction_id: the transaction carries its own date")
	}
	ob, err := tx.Obligation(in.ObligationID)
	if errors.Is(err, store.ErrNotFound) {
		return PaymentResult{}, field("obligation_id", err)
	}
	if err != nil {
		return PaymentResult{}, err
	}
	due, err := checkOccurrence(ob, in.DueDate)
	if err != nil {
		return PaymentResult{}, err
	}
	if live, ok, err := tx.LivePayment(ob.ID, due.String()); err != nil {
		return PaymentResult{}, err
	} else if ok {
		return PaymentResult{}, fmt.Errorf("%w: the occurrence of %s is already %s; void its payment first with void_obligation_payment",
			ErrPreconditionFailed, due, live.Status)
	}
	now := s.now()
	p := store.Payment{ID: s.newID(), ObligationID: ob.ID, DueDate: due.String(), ExpectedAmount: ob.Amount,
		Status: PaymentPaid, CreatedAt: now.UTC().Format(time.RFC3339), Source: in.Source}
	var rec *store.Record
	switch {
	case in.Skip:
		p.Status = PaymentSkipped
	case in.TransactionID != "":
		r, err := linkable(tx, ob, in.TransactionID)
		if err != nil {
			return PaymentResult{}, err
		}
		p.TransactionID, p.PaidOn, rec = r.ID, r.Date.String(), &r
	default:
		r, err := s.createFor(tx, ob, in, now)
		if err != nil {
			return PaymentResult{}, err
		}
		p.TransactionID, p.PaidOn, p.CreatedTx, rec = r.ID, r.Date.String(), true, &r
	}
	if err := tx.InsertPayment(p); errors.Is(err, store.ErrExists) {
		return PaymentResult{}, fmt.Errorf("%w: the occurrence or the transaction is already linked", ErrPreconditionFailed)
	} else if err != nil {
		return PaymentResult{}, err
	}
	return paymentResult(p, money.Currency(ob.Currency), rec), nil
}

// linkable returns the existing transaction a mark may link: not voided, an
// expense (income for an inflow) in the obligation's currency, and not linked
// to another occurrence (R29.1b, R29.1c). It runs inside the write transaction.
func linkable(tx *store.ObligationTx, ob store.Obligation, id string) (store.Record, error) {
	r, err := tx.Transaction(id)
	if errors.Is(err, store.ErrNotFound) {
		return store.Record{}, invalid("transaction_id", "unknown transaction %q", id)
	}
	if err != nil {
		return store.Record{}, err
	}
	want := ledger.Expense
	if ob.Direction == "inflow" {
		want = ledger.Income
	}
	switch {
	case r.Voided():
		return store.Record{}, invalid("transaction_id", "transaction %q is voided", id)
	case r.Kind != want:
		return store.Record{}, invalid("transaction_id", "transaction %q is a %s; an %s obligation needs an %s", id, r.Kind, ob.Direction, want)
	case string(r.Amount().Currency()) != ob.Currency:
		return store.Record{}, invalid("transaction_id", "transaction %q is in %s, the obligation in %s", id, r.Amount().Currency(), ob.Currency)
	}
	if other, ok, err := tx.LinkedPayment(id); err != nil {
		return store.Record{}, err
	} else if ok {
		return store.Record{}, fmt.Errorf("%w: transaction %s is already linked to the occurrence of %s of obligation %s",
			ErrPreconditionFailed, id, other.DueDate, other.ObligationID)
	}
	return r, nil
}

// createFor creates the expense (or income, for an inflow) of a mark inside the
// write transaction, with the ledger's own constructors and rules (R29.2).
func (s *Service) createFor(tx *store.ObligationTx, ob store.Obligation, in MarkPaidInput, now time.Time) (store.Record, error) {
	inflow := ob.Direction == "inflow"
	accID := in.Account
	if accID == "" {
		accID = ob.AccountID
	}
	if accID == "" {
		return store.Record{}, invalid("account", "required: the obligation has no account; give one")
	}
	st, err := tx.Account(accID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return store.Record{}, invalid("account", "unknown account %q", accID)
	case err != nil:
		return store.Record{}, err
	case st.Kind == string(ledger.Receivable) || st.Kind == string(ledger.Payable):
		return store.Record{}, invalid("account", "account %q is system-managed; informal debts move its money", accID)
	case st.Archived:
		return store.Record{}, invalid("account", "account %q is archived", accID)
	case st.Currency != ob.Currency:
		return store.Record{}, invalid("account", "account %q is in %s, the obligation in %s", accID, st.Currency, ob.Currency)
	}
	category := ""
	if inflow {
		if in.Category != "" {
			return store.Record{}, invalid("category", "an inflow takes no category")
		}
	} else {
		if category = in.Category; category == "" {
			category = ob.CategoryID
		}
		if category == "" {
			return store.Record{}, invalid("category", "required: the obligation has no category; give one")
		}
		ok, err := tx.CategoryExists(category)
		if err != nil {
			return store.Record{}, err
		}
		if !ok {
			return store.Record{}, invalid("category", "unknown category %q", category)
		}
	}
	cur := money.Currency(ob.Currency)
	var amt money.Amount
	switch {
	case in.Amount != "":
		if amt, err = amount("amount", in.Amount, cur); err != nil {
			return store.Record{}, err
		}
	case ob.AmountKind == "variable":
		return store.Record{}, invalid("amount", "required for a variable obligation")
	default:
		amt = money.FromMinor(ob.Amount, cur)
	}
	date, err := s.date("paid_on", in.PaidOn)
	if err != nil {
		return store.Record{}, err
	}
	acc, err := tx.LedgerAccount(accID)
	if err != nil {
		return store.Record{}, err
	}
	var lt ledger.Transaction
	if inflow {
		lt, err = ledger.NewIncome(s.newID(), date, acc, amt, ob.Name)
	} else {
		lt, err = ledger.NewExpense(s.newID(), date, acc, amt, category, ob.Name)
	}
	if err != nil {
		return store.Record{}, field("amount", err)
	}
	if err := tx.AddTransaction(lt, derivedKeyPrefix+in.IdempotencyKey, in.Source, now); err != nil {
		return store.Record{}, err
	}
	return tx.Transaction(lt.ID)
}

func (s *Service) voidPayment(tx *store.ObligationTx, in VoidPaymentInput) (PaymentResult, error) {
	ob, err := tx.Obligation(in.ObligationID)
	if errors.Is(err, store.ErrNotFound) {
		return PaymentResult{}, field("obligation_id", err)
	}
	if err != nil {
		return PaymentResult{}, err
	}
	due, err := ledger.ParseDate(in.DueDate)
	if err != nil {
		return PaymentResult{}, invalid("due_date", "want YYYY-MM-DD, got %q", in.DueDate)
	}
	p, ok, err := tx.LivePayment(ob.ID, due.String())
	if err != nil {
		return PaymentResult{}, err
	}
	if !ok {
		return PaymentResult{}, fmt.Errorf("%w: the occurrence of %s of obligation %s has no payment to void", ErrPreconditionFailed, due, ob.ID)
	}
	now := s.now()
	at := now.UTC().Format(time.RFC3339)
	if err := tx.VoidPayment(p.ID, at, in.Reason, in.Source); err != nil {
		return PaymentResult{}, err
	}
	p.VoidedAt, p.VoidReason, p.VoidedSource, p.Rev = at, in.Reason, in.Source, p.Rev+1
	var rec *store.Record
	if p.TransactionID != "" {
		r, err := tx.Transaction(p.TransactionID)
		if err != nil {
			return PaymentResult{}, err
		}
		if p.CreatedTx && !r.Voided() {
			if err := tx.VoidTransaction(r.ID, "obligation payment voided: "+in.Reason, now); err != nil {
				return PaymentResult{}, err
			}
			if r, err = tx.Transaction(r.ID); err != nil {
				return PaymentResult{}, err
			}
		}
		rec = &r
	}
	return paymentResult(p, money.Currency(ob.Currency), rec), nil
}

func paymentResult(p store.Payment, cur money.Currency, rec *store.Record) PaymentResult {
	r := PaymentResult{Payment: paymentView(p, cur)}
	if rec != nil {
		v := view(*rec)
		r.Transaction = &v
	}
	return r
}

func paymentView(p store.Payment, cur money.Currency) PaymentView {
	return PaymentView{ID: p.ID, ObligationID: p.ObligationID, DueDate: p.DueDate, Status: p.Status,
		ExpectedAmount: money.FromMinor(p.ExpectedAmount, cur).String(), PaidOn: p.PaidOn, TransactionID: p.TransactionID,
		CreatedTx: p.CreatedTx, VoidedAt: p.VoidedAt, VoidReason: p.VoidReason, VoidedSource: p.VoidedSource,
		CreatedAt: p.CreatedAt, Source: p.Source, Rev: p.Rev}
}

// ruleOf is the bills rule of a stored obligation.
func ruleOf(o store.Obligation) bills.Rule {
	n := func(p *int) int {
		if p == nil {
			return 0
		}
		return *p
	}
	return bills.Rule{OneOff: o.Kind == "one_off", Frequency: bills.Frequency(o.Frequency), Interval: n(o.Interval),
		DueDay: n(o.DueDay), DueMonth: n(o.DueMonth), DueWeekday: n(o.DueWeekday), WeekendRule: bills.WeekendRule(o.WeekendRule),
		StartsOn: o.StartsOn, EndsOn: o.EndsOn, DueOn: o.DueOn}
}

// checkOccurrence parses due and requires it to be an occurrence of the
// obligation (R29.4); the error names due_date and hints the nearest one.
func checkOccurrence(o store.Obligation, due string) (ledger.Date, error) {
	d, err := ledger.ParseDate(due)
	if err != nil {
		return ledger.Date{}, invalid("due_date", "want YYYY-MM-DD, got %q", due)
	}
	rule := ruleOf(o)
	occ, err := bills.Occurrences(rule, d.String(), d.String())
	if err != nil {
		return ledger.Date{}, err
	}
	if len(occ) > 0 {
		return d, nil
	}
	if near := nearestOccurrence(rule, d); near != "" {
		return ledger.Date{}, invalid("due_date", "%s is not an occurrence of this obligation; the nearest is %s", d, near)
	}
	return ledger.Date{}, invalid("due_date", "%s is not an occurrence of this obligation", d)
}

// nearestOccurrence returns the occurrence closest to d within the hint window
// (the earlier one on a tie), or "" when there is none.
func nearestOccurrence(r bills.Rule, d ledger.Date) string {
	occ, err := bills.Occurrences(r, d.AddDays(-hintWindowDays).String(), d.AddDays(hintWindowDays).String())
	if err != nil {
		return ""
	}
	at, err := time.Parse(time.DateOnly, d.String())
	if err != nil {
		return ""
	}
	best, bestGap := "", -1
	for _, o := range occ {
		od, err := time.Parse(time.DateOnly, o)
		if err != nil {
			continue
		}
		gap := int(od.Sub(at).Hours() / 24)
		if gap < 0 {
			gap = -gap
		}
		if bestGap < 0 || gap < bestGap {
			best, bestGap = o, gap
		}
	}
	return best
}
