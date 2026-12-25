package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/rprecigapuentes/luka/internal/debt"
	"github.com/rprecigapuentes/luka/internal/ledger"
	"github.com/rprecigapuentes/luka/internal/money"
	"github.com/rprecigapuentes/luka/internal/store"
)

// Debt payments (record_debt_payment): see specs/debts/design.md, Ledger interplay.

type DebtPaymentInput struct {
	DebtID     string `json:"debt_id"`
	Date       string `json:"date,omitempty"`
	Principal  string `json:"principal,omitempty"`
	Interest   string `json:"interest,omitempty"`
	Insurance  string `json:"insurance,omitempty"`
	Fees       string `json:"fees,omitempty"`
	Account    string `json:"account,omitempty"`
	Notes      string `json:"notes,omitempty"`
	Prepayment bool   `json:"prepayment,omitempty"`
	Effect     string `json:"effect,omitempty"`

	IdempotencyKey string `json:"idempotency_key"`
	Source         string `json:"source"`
}

type DebtEventView struct {
	ID                     string `json:"id"`
	DebtID                 string `json:"debt_id"`
	Kind                   string `json:"kind"`
	Seq                    int64  `json:"seq"`
	Date                   string `json:"date"`
	Principal              string `json:"principal"`
	Interest               string `json:"interest"`
	Insurance              string `json:"insurance"`
	Fees                   string `json:"fees"`
	PrincipalTransactionID string `json:"principal_transaction_id,omitempty"`
	CostTransactionID      string `json:"cost_transaction_id,omitempty"`
	Notes                  string `json:"notes,omitempty"`
	CreatedAt              string `json:"created_at"`
	Source                 string `json:"source"`
}

type DebtProgress struct {
	RemainingPrincipal    string `json:"remaining_principal"`
	InstallmentsPaid      int    `json:"installments_paid"`
	InstallmentsRemaining int    `json:"installments_remaining"`
	Credit                string `json:"credit"`
	InterestPaid          string `json:"interest_paid"`
	InterestToPay         string `json:"interest_to_pay"`
	FeesToPay             string `json:"fees_to_pay"`
	NextDueDate           string `json:"next_due_date,omitempty"`
	NextDueAmount         string `json:"next_due_amount,omitempty"`
	ClosedOn              string `json:"closed_on,omitempty"`
	LatestEventID         string `json:"latest_event_id"`
}

type DebtPaymentResult struct {
	Event                DebtEventView    `json:"event"`
	Progress             DebtProgress     `json:"progress"`
	PrincipalTransaction *TransactionView `json:"principal_transaction,omitempty"`
	CostTransaction      *TransactionView `json:"cost_transaction,omitempty"`
	Replayed             bool             `json:"replayed,omitempty"`
}

const opRecordDebtPayment = "record_debt_payment"

func (s *Service) RecordDebtPayment(ctx context.Context, in DebtPaymentInput) (*DebtPaymentResult, error) {
	if err := checkWrite(in.IdempotencyKey, in.Source); err != nil {
		return nil, err
	}
	if strings.IndexFunc(in.Notes, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\t' && r != '\r' }) >= 0 {
		return nil, invalid("notes", "must not contain control characters")
	}
	if n := utf8.RuneCountInString(in.Notes); n > maxNotesRunes {
		return nil, &FieldError{Field: "notes", Err: fmt.Errorf("%w: at most %d characters; got %d", ErrTooLarge, maxNotesRunes, n)}
	}
	hash, err := requestHash(opRecordDebtPayment, in)
	if err != nil {
		return nil, err
	}
	resp, replayed, err := s.db.WriteObligation(ctx, in.IdempotencyKey, opRecordDebtPayment, hash, s.now(), func(tx *store.ObligationTx) ([]byte, error) {
		res, err := s.buildPayment(tx, in)
		if err != nil {
			return nil, err
		}
		return json.Marshal(res)
	})
	if errors.Is(err, store.ErrIdempotencyMismatch) {
		return nil, fmt.Errorf("%w: key %q", ErrIdempotencyConflict, in.IdempotencyKey)
	}
	if err != nil {
		return nil, err
	}
	var res DebtPaymentResult
	if err := json.Unmarshal(resp, &res); err != nil {
		return nil, err
	}
	res.Replayed = replayed
	return &res, nil
}

func parts(in DebtPaymentInput, cur money.Currency) (p, i, ins, f money.Amount, err error) {
	for _, x := range []struct {
		name, v string
		dst     *money.Amount
	}{{"principal", in.Principal, &p}, {"interest", in.Interest, &i}, {"insurance", in.Insurance, &ins}, {"fees", in.Fees, &f}} {
		a := money.Zero(cur)
		if x.v != "" {
			if a, err = money.Parse(x.v, cur); err != nil {
				return p, i, ins, f, field(x.name, err)
			}
			if a.IsNegative() {
				return p, i, ins, f, invalid(x.name, "must not be negative")
			}
		}
		*x.dst = a
	}
	return
}

func (s *Service) buildPayment(tx *store.ObligationTx, in DebtPaymentInput) (*DebtPaymentResult, error) {
	if in.Prepayment {
		return nil, invalid("prepayment", "prepayments are not supported yet")
	}
	if in.Effect != "" {
		return nil, invalid("effect", "prepayments are not supported yet")
	}
	if in.DebtID == "" {
		return nil, invalid("debt_id", "required")
	}
	d, err := tx.DebtRow(in.DebtID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, invalid("debt_id", "unknown debt %q", in.DebtID)
	}
	if err != nil {
		return nil, err
	}
	cur := money.Currency(d.Currency)
	pr, ir, insr, fr, err := parts(in, cur)
	if err != nil {
		return nil, err
	}
	date, err := s.date("date", in.Date)
	if err != nil {
		return nil, err
	}
	informal := d.Kind == "informal"
	if informal {
		switch {
		case in.Account == "":
			return nil, invalid("account", "required for an informal settlement")
		case !pr.IsPositive():
			return nil, invalid("principal", "must be above zero")
		case !ir.IsZero():
			return nil, invalid("interest", "an informal debt takes no costs")
		case !insr.IsZero():
			return nil, invalid("insurance", "an informal debt takes no costs")
		case !fr.IsZero():
			return nil, invalid("fees", "an informal debt takes no costs")
		}
	} else if pr.IsZero() && ir.IsZero() && insr.IsZero() && fr.IsZero() {
		return nil, invalid("principal", "at least one amount must be above zero")
	}
	if d.Voided {
		return nil, fmt.Errorf("%w: debt %s is voided", ErrPreconditionFailed, d.ID)
	}
	evs, _, err := tx.DebtEvents(d.ID)
	if err != nil {
		return nil, err
	}
	var paid int64
	for _, e := range evs {
		paid += e.Principal
	}
	remaining := d.Principal - paid
	if remaining <= 0 {
		return nil, fmt.Errorf("%w: debt %s is closed", ErrPreconditionFailed, d.ID)
	}
	if pr.Minor() > remaining {
		return nil, fmt.Errorf("%w: principal %s exceeds the remaining %s", ErrPreconditionFailed, pr, money.FromMinor(remaining, cur))
	}
	var acc ledger.Account
	if in.Account != "" {
		acc, err = tx.LedgerAccount(in.Account)
		if errors.Is(err, store.ErrNotFound) {
			return nil, invalid("account", "unknown account %q", in.Account)
		}
		if err != nil {
			return nil, err
		}
		switch acc.Kind {
		case ledger.Receivable, ledger.Payable:
			return nil, invalid("account", "account %q is system-managed", in.Account)
		case ledger.Loan, ledger.CreditCard:
			if informal {
				return nil, invalid("account", "an informal settlement moves money through your own account, not a %s account", acc.Kind)
			}
		}
		if acc.Currency() != cur {
			return nil, invalid("account", "account %s is in %s, the debt in %s", acc.ID, acc.Currency(), cur)
		}
	}
	now := s.now()
	ev := store.EventRow{ID: s.newID(), DebtID: d.ID, Kind: "payment", Date: date.String(), Principal: pr.Minor(), Interest: ir.Minor(),
		Insurance: insr.Minor(), Fees: fr.Minor(), Notes: in.Notes, CreatedAt: now.UTC().Format(time.RFC3339), Source: in.Source}
	if informal {
		ev.Kind = "settlement"
	}
	res := &DebtPaymentResult{}
	if in.Account != "" && pr.IsPositive() {
		debtAcc, err := tx.LedgerAccount(d.AccountID)
		if err != nil {
			return nil, err
		}
		var from, to ledger.Account
		switch {
		case !informal:
			from, to = acc, debtAcc
		default:
			sys, ok, err := tx.SharedAccount(map[string]string{"owed_to_me": "receivable", "i_owe": "payable"}[d.Direction], d.Currency)
			if err != nil {
				return nil, err
			}
			if !ok {
				return nil, errors.New("system account missing")
			}
			if d.Direction == "owed_to_me" {
				from, to = sys, acc
			} else {
				from, to = acc, sys
			}
		}
		lt, err := ledger.NewTransfer(s.newID(), date, from, to, pr, "Debt payment")
		if err != nil {
			return nil, field("account", err)
		}
		if err := tx.AddTransaction(lt, in.IdempotencyKey+":principal", in.Source, now); err != nil {
			if errors.Is(err, store.ErrExists) {
				return nil, fmt.Errorf("%w: the key's principal slot is already used by another write", store.ErrIdempotencyMismatch)
			}
			return nil, err
		}
		ev.PrincipalTx = lt.ID
		rec, err := tx.Transaction(lt.ID)
		if err != nil {
			return nil, err
		}
		v := view(rec)
		res.PrincipalTransaction = &v
	}
	costs, err := ir.Add(insr)
	if err == nil {
		costs, err = costs.Add(fr)
	}
	if err != nil {
		return nil, invalid("interest", "%v", err)
	}
	if in.Account != "" && costs.IsPositive() {
		if err := tx.EnsureCategory("debt_costs", "Debt costs"); err != nil {
			if errors.Is(err, store.ErrCategoryNotUsable) {
				return nil, fmt.Errorf("%w: the category debt_costs already exists but counts in the allowance or is archived; rename or fix it first", ErrPreconditionFailed)
			}
			return nil, err
		}
		lt, err := ledger.NewExpense(s.newID(), date, acc, costs, "debt_costs", "Debt costs")
		if err != nil {
			return nil, field("account", err)
		}
		if err := tx.AddTransaction(lt, in.IdempotencyKey+":costs", in.Source, now); err != nil {
			if errors.Is(err, store.ErrExists) {
				return nil, fmt.Errorf("%w: the key's costs slot is already used by another write", store.ErrIdempotencyMismatch)
			}
			return nil, err
		}
		ev.CostTx = lt.ID
		rec, err := tx.Transaction(lt.ID)
		if err != nil {
			return nil, err
		}
		v := view(rec)
		res.CostTransaction = &v
	}
	seq, err := tx.InsertEvent(ev)
	if err != nil {
		return nil, err
	}
	ev.Seq = seq
	// State by replay, including this event.
	all, interestPaid, err := tx.DebtEvents(d.ID)
	if errors.Is(err, store.ErrAmountOverflow) {
		return nil, invalid("interest", "the total interest paid on this debt would be too large")
	}
	if err != nil {
		return nil, err
	}
	terms := debt.Terms{Principal: d.Principal, Installments: d.Installments, FirstDue: d.FirstDueDate, DueDay: d.DueDay,
		InsuranceKind: d.InsuranceKind, InsurancePerMille: d.InsurancePerMille, Fee: d.Fee}
	if d.InsuranceFixed != nil {
		terms.InsuranceFixed = *d.InsuranceFixed
	}
	if informal {
		terms.FirstDue, terms.DueDay, terms.Installments = d.OpenedOn, 1, 1
	}
	conv := debt.Convention(d.RateConvention)
	terms.Rate, err = debt.ParseRate(d.Rate, conv)
	if err != nil {
		return nil, err
	}
	sched, err := debt.Schedule(terms)
	if err != nil {
		return nil, err
	}
	st := debt.Replay(sched, all)
	closedOn := d.ClosedOn
	if st.RemainingPrincipal == 0 && closedOn == "" {
		closedOn = date.String()
		if err := tx.CloseDebt(d.ID, closedOn); err != nil {
			return nil, err
		}
	}
	latest, err := tx.LatestEventID(d.ID)
	if err != nil {
		return nil, err
	}
	res.Event = DebtEventView{ID: ev.ID, DebtID: d.ID, Kind: ev.Kind, Seq: seq, Date: ev.Date, Principal: minorStr(ev.Principal, cur),
		Interest: minorStr(ev.Interest, cur), Insurance: minorStr(ev.Insurance, cur), Fees: minorStr(ev.Fees, cur),
		PrincipalTransactionID: ev.PrincipalTx, CostTransactionID: ev.CostTx, Notes: ev.Notes, CreatedAt: ev.CreatedAt, Source: ev.Source}
	res.Progress = DebtProgress{RemainingPrincipal: minorStr(st.RemainingPrincipal, cur), InstallmentsPaid: st.Paid, InstallmentsRemaining: st.Remaining,
		Credit: minorStr(st.Credit, cur), InterestPaid: minorStr(interestPaid, cur), InterestToPay: minorStr(st.InterestToPay, cur),
		FeesToPay: minorStr(st.FeesToPay, cur), ClosedOn: closedOn, LatestEventID: latest}
	if st.Next != nil && !informal {
		res.Progress.NextDueDate, res.Progress.NextDueAmount = st.Next.Due, minorStr(st.Next.Total, cur)
	}
	return res, nil
}
