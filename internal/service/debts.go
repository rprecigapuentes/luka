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
	"github.com/rprecigapuentes/luka/internal/decimal"
	"github.com/rprecigapuentes/luka/internal/ledger"
	"github.com/rprecigapuentes/luka/internal/money"
	"github.com/rprecigapuentes/luka/internal/store"
)

// ErrTooLarge means a free-text field is longer than its limit: names 200
// characters, notes 2,000 (too_large, R24.11). It is wrapped in a *FieldError
// naming the field, so errors.Is(err, ErrTooLarge) and fieldOf agree.
var ErrTooLarge = errors.New("service: value too large")

// DebtInput records one debt (R21.1-R21.4b, R22.1-R22.6b). Money is a decimal
// string in major units with at most two decimals ("50000.00"); rate is a
// percentage string ("28.5" is 28.5 percent: per year for ea and nmv, per month
// for em); dates are YYYY-MM-DD; name and counterparty count characters (200),
// notes too (2,000).
type DebtInput struct {
	// Kind is "loan", "card_plan" or "informal".
	Kind  string `json:"kind"`
	Name  string `json:"name,omitempty"`
	Notes string `json:"notes,omitempty"`
	// Account is the loan or credit card account of a loan or card plan, or
	// the owner's own account the money of an informal debt moved through.
	Account string `json:"account,omitempty"`
	// Principal is required for a loan and an informal debt; for a card plan
	// it defaults to the purchase amount and may only be smaller.
	Principal string `json:"principal,omitempty"`
	// Currency is COP, USD or EUR. It must equal the account's; a card plan
	// takes it from the purchase.
	Currency       string `json:"currency,omitempty"`
	Rate           string `json:"rate,omitempty"`
	RateConvention string `json:"rate_convention,omitempty"`
	// ScheduleKind is "french" (default); anything else is rejected in this phase.
	ScheduleKind        string `json:"schedule_kind,omitempty"`
	Installments        int    `json:"installments,omitempty"`
	FirstDueDate        string `json:"first_due_date,omitempty"`
	DueDay              int    `json:"due_day,omitempty"`
	InsuranceKind       string `json:"insurance_kind,omitempty"`
	InsuranceFixed      string `json:"insurance_fixed,omitempty"`
	InsurancePerMille   string `json:"insurance_per_mille,omitempty"`
	FeePerInstallment   string `json:"fee_per_installment,omitempty"`
	PurchaseTransaction string `json:"purchase_transaction_id,omitempty"`
	// Counterparty, Direction ("i_owe" or "owed_to_me") and OpenedOn are for informal debts.
	Counterparty string `json:"counterparty,omitempty"`
	Direction    string `json:"direction,omitempty"`
	OpenedOn     string `json:"opened_on,omitempty"`

	IdempotencyKey string `json:"idempotency_key"`
	Source         string `json:"source"`
}

// ScheduleSummary describes the computed schedule of a loan or card plan.
// Amounts are decimal strings; the schedule itself is never stored.
type ScheduleSummary struct {
	Installments int    `json:"installments"`
	FirstDueDate string `json:"first_due_date"`
	LastDueDate  string `json:"last_due_date"`
	// InstallmentAmount is the first installment's total (principal, interest,
	// insurance and fee); LastInstallmentAmount is the last one's.
	InstallmentAmount     string `json:"installment_amount"`
	LastInstallmentAmount string `json:"last_installment_amount"`
	TotalPrincipal        string `json:"total_principal"`
	TotalInterest         string `json:"total_interest"`
	TotalInsurance        string `json:"total_insurance"`
	TotalFees             string `json:"total_fees"`
	TotalToPay            string `json:"total_to_pay"`
}

// DebtView is a stored debt as adapters see it. Fields that do not apply are empty.
type DebtView struct {
	ID                     string `json:"id"`
	Kind                   string `json:"kind"`
	Name                   string `json:"name,omitempty"`
	Notes                  string `json:"notes,omitempty"`
	Account                string `json:"account"`
	Counterparty           string `json:"counterparty,omitempty"`
	Direction              string `json:"direction,omitempty"`
	PurchaseTransactionID  string `json:"purchase_transaction_id,omitempty"`
	OriginationTransaction string `json:"origination_transaction_id,omitempty"`
	OpenedOn               string `json:"opened_on,omitempty"`
	Principal              string `json:"principal"`
	Currency               string `json:"currency"`
	Rate                   string `json:"rate"`
	RateConvention         string `json:"rate_convention"`
	ScheduleKind           string `json:"schedule_kind"`
	Installments           int    `json:"installments"`
	FirstDueDate           string `json:"first_due_date,omitempty"`
	DueDay                 int    `json:"due_day,omitempty"`
	InsuranceKind          string `json:"insurance_kind"`
	InsuranceFixed         string `json:"insurance_fixed,omitempty"`
	InsurancePerMille      string `json:"insurance_per_mille,omitempty"`
	FeePerInstallment      string `json:"fee_per_installment"`
	CreatedAt              string `json:"created_at"`
	Source                 string `json:"source"`
}

// DebtResult is what record_debt returns. On a replay of an idempotency key it
// carries the first response unchanged except Replayed.
type DebtResult struct {
	Debt DebtView `json:"debt"`
	// Schedule is set for a loan and a card plan.
	Schedule *ScheduleSummary `json:"schedule,omitempty"`
	// Transaction is the origination transfer of an informal debt.
	Transaction *TransactionView `json:"transaction,omitempty"`
	Replayed    bool             `json:"replayed,omitempty"`
}

const opRecordDebt = "record_debt"

// RecordDebt validates and stores a debt, idempotently by key (reference implementation).
func (s *Service) RecordDebt(ctx context.Context, in DebtInput) (*DebtResult, error) {
	if err := checkWrite(in.IdempotencyKey, in.Source); err != nil {
		return nil, err
	}
	// Names are trimmed; control characters are refused (notes may hold newlines and tabs).
	in.Name, in.Counterparty = strings.TrimSpace(in.Name), strings.TrimSpace(in.Counterparty)
	for _, t := range []struct{ name, v string }{{"name", in.Name}, {"counterparty", in.Counterparty}} {
		if strings.IndexFunc(t.v, unicode.IsControl) >= 0 {
			return nil, invalid(t.name, "must not contain control characters")
		}
	}
	if strings.IndexFunc(in.Notes, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\t' && r != '\r' }) >= 0 {
		return nil, invalid("notes", "must not contain control characters")
	}
	for _, t := range []struct {
		name, v string
		max     int
	}{{"name", in.Name, maxNameRunes}, {"counterparty", in.Counterparty, maxNameRunes}, {"notes", in.Notes, maxNotesRunes}} {
		if n := utf8.RuneCountInString(t.v); n > t.max {
			return nil, &FieldError{Field: t.name, Err: fmt.Errorf("%w: at most %d characters; got %d", ErrTooLarge, t.max, n)}
		}
	}
	hash, err := requestHash(opRecordDebt, in)
	if err != nil {
		return nil, err
	}
	resp, replayed, err := s.db.WriteObligation(ctx, in.IdempotencyKey, opRecordDebt, hash, s.now(), func(tx *store.ObligationTx) ([]byte, error) {
		res, err := s.buildDebt(tx, in)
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
	var res DebtResult
	if err := json.Unmarshal(resp, &res); err != nil {
		return nil, err
	}
	res.Replayed = replayed
	return &res, nil
}

func minorStr(n int64, c money.Currency) string { return money.FromMinor(n, c).String() }

func (s *Service) buildDebt(tx *store.ObligationTx, in DebtInput) (*DebtResult, error) {
	switch in.Kind {
	case "loan", "card_plan", "informal":
	default:
		return nil, invalid("kind", "must be loan, card_plan or informal; got %q", in.Kind)
	}
	d := store.Debt{ID: s.newID(), Kind: in.Kind, Name: in.Name, Notes: in.Notes,
		CreatedAt: s.now().UTC().Format(time.RFC3339), Source: in.Source, ScheduleKind: "french"}
	if in.Account == "" {
		return nil, invalid("account", "required")
	}
	acc, err := tx.LedgerAccount(in.Account)
	if errors.Is(err, store.ErrNotFound) {
		return nil, invalid("account", "unknown account %q", in.Account)
	}
	if err != nil {
		return nil, err
	}
	d.AccountID = acc.ID
	kind := string(acc.Kind)
	var cur money.Currency
	if in.Currency != "" {
		if cur, err = money.ParseCurrency(in.Currency); err != nil {
			return nil, field("currency", err)
		}
	}
	res := &DebtResult{}
	var terms debt.Terms
	switch in.Kind {
	case "informal":
		if in.Counterparty == "" {
			return nil, invalid("counterparty", "required")
		}
		if in.Direction != "i_owe" && in.Direction != "owed_to_me" {
			return nil, invalid("direction", "must be i_owe or owed_to_me; got %q", in.Direction)
		}
		if in.OpenedOn == "" {
			return nil, invalid("opened_on", "required")
		}
		opened, err := ledger.ParseDate(in.OpenedOn)
		if err != nil {
			return nil, invalid("opened_on", "want YYYY-MM-DD, got %q", in.OpenedOn)
		}
		switch kind {
		case "loan", "credit_card", "receivable", "payable":
			return nil, invalid("account", "an informal debt moves money through your own account, not a %s account", kind)
		}
		if cur == "" {
			cur = acc.Currency()
		}
		if cur != acc.Currency() {
			return nil, invalid("account", "account %s is in %s, the debt in %s", acc.ID, acc.Currency(), cur)
		}
		principal, err := money.ParsePositive(in.Principal, cur)
		if err != nil {
			return nil, field("principal", err)
		}
		d.Principal, d.Currency, d.Rate, d.RateConvention, d.Installments, d.InsuranceKind = principal.Minor(), string(cur), "0", "em", 1, "none"
		d.OpenedOn, d.Direction = in.OpenedOn, in.Direction
		cpID, ok, err := tx.CounterpartyID(in.Counterparty)
		if err != nil {
			return nil, err
		}
		if !ok {
			cpID = s.newID()
			if err := tx.InsertCounterparty(cpID, in.Counterparty, in.Source); err != nil {
				return nil, err
			}
		}
		d.CounterpartyID = cpID
		sysKind, title := ledger.Receivable, "Receivable"
		if in.Direction == "i_owe" {
			sysKind, title = ledger.Payable, "Payable"
		}
		sys, ok, err := tx.SharedAccount(string(sysKind), string(cur))
		if err != nil {
			return nil, err
		}
		if !ok {
			sys, err = ledger.NewAccount(s.newID(), fmt.Sprintf("%s %s", title, cur), sysKind, money.Zero(cur), opened)
			if err != nil {
				return nil, err
			}
			if err := tx.AddAccount(sys); err != nil {
				return nil, err
			}
		}
		from, to := acc, sys
		if in.Direction == "i_owe" {
			from, to = sys, acc
		}
		tr, err := ledger.NewTransfer(s.newID(), opened, from, to, principal, "Informal debt")
		if err != nil {
			return nil, err
		}
		if err := tx.AddTransaction(tr, in.IdempotencyKey+":origination", in.Source, s.now()); err != nil {
			if errors.Is(err, store.ErrExists) {
				return nil, fmt.Errorf("%w: the key's origination slot is already used by another write", store.ErrIdempotencyMismatch)
			}
			return nil, err
		}
		d.OriginationTxID = tr.ID
		rec, err := tx.Transaction(tr.ID)
		if err != nil {
			return nil, err
		}
		v := view(rec)
		res.Transaction = &v
	default:
		if in.Kind == "loan" && kind != "loan" && kind != "credit_card" || in.Kind == "card_plan" && kind != "credit_card" {
			return nil, invalid("account", "a %s needs a loan or credit card account, got %s", in.Kind, kind)
		}
		var principal money.Amount
		if in.Kind == "card_plan" {
			if in.PurchaseTransaction == "" {
				return nil, invalid("purchase_transaction_id", "required")
			}
			p, err := tx.Purchase(in.PurchaseTransaction)
			if errors.Is(err, store.ErrNotFound) {
				return nil, invalid("purchase_transaction_id", "unknown transaction %q", in.PurchaseTransaction)
			}
			if err != nil {
				return nil, err
			}
			if p.Kind != "expense" || p.Voided || p.Pend || p.AccountKind != "credit_card" {
				return nil, invalid("purchase_transaction_id", "must be a posted, non-voided expense on a credit card account")
			}
			if p.AccountID != acc.ID {
				return nil, invalid("account", "the plan's account must be the purchase's account %s", p.AccountID)
			}
			cur = money.Currency(p.Currency)
			purchase := money.FromMinor(p.Amount, cur)
			principal = purchase
			if in.Principal != "" {
				if principal, err = money.ParsePositive(in.Principal, cur); err != nil {
					return nil, field("principal", err)
				}
			}
			if principal.Minor() > p.Amount {
				return nil, invalid("principal", "the financed amount cannot exceed the purchase %s", purchase)
			}
			planned, err := tx.PlannedPrincipal(in.PurchaseTransaction)
			if err != nil {
				return nil, err
			}
			if planned+principal.Minor() > p.Amount {
				return nil, fmt.Errorf("%w: plans on purchase %s would exceed its amount", ErrPreconditionFailed, in.PurchaseTransaction)
			}
			d.PurchaseTxID = in.PurchaseTransaction
		} else {
			if cur == "" {
				cur = acc.Currency()
			}
			if cur != acc.Currency() {
				return nil, invalid("account", "account %s is in %s, the debt in %s", acc.ID, acc.Currency(), cur)
			}
			if principal, err = money.ParsePositive(in.Principal, cur); err != nil {
				return nil, field("principal", err)
			}
		}
		d.Principal, d.Currency = principal.Minor(), string(cur)
		terms, err = s.debtTerms(in, cur, principal)
		if err != nil {
			return nil, err
		}
		d.Rate, d.RateConvention, d.Installments = in.Rate, in.RateConvention, in.Installments
		d.FirstDueDate, d.DueDay, d.InsuranceKind = in.FirstDueDate, in.DueDay, terms.InsuranceKind
		if terms.InsuranceKind == "fixed" {
			n := terms.InsuranceFixed
			d.InsuranceFixed = &n
		}
		d.InsurancePerMille, d.Fee = terms.InsurancePerMille, terms.Fee
		sched, err := debt.Schedule(terms)
		if err != nil {
			return nil, scheduleError(err)
		}
		res.Schedule = summarize(sched, cur)
	}
	if err := tx.InsertDebt(d); err != nil {
		return nil, err
	}
	res.Debt = debtView(d, in.Counterparty)
	return res, nil
}

// scheduleError turns debt's "field: message" errors into a FieldError.
func scheduleError(err error) error {
	name, msg, ok := strings.Cut(err.Error(), ": ")
	if !ok {
		return err
	}
	switch name {
	case "fee":
		name = "fee_per_installment"
	case "first_due":
		name = "first_due_date"
	}
	return invalid(name, "%s", msg)
}

func (s *Service) debtTerms(in DebtInput, cur money.Currency, principal money.Amount) (debt.Terms, error) {
	t := debt.Terms{ScheduleKind: in.ScheduleKind, Principal: principal.Minor(), Installments: in.Installments,
		FirstDue: in.FirstDueDate, DueDay: in.DueDay, InsuranceKind: in.InsuranceKind}
	switch in.ScheduleKind {
	case "", "french":
	default:
		return t, invalid("schedule_kind", "only french is supported; got %q", in.ScheduleKind)
	}
	switch in.RateConvention {
	case "ea", "nmv", "em":
	default:
		return t, invalid("rate_convention", "must be ea, nmv or em; got %q", in.RateConvention)
	}
	rate, err := debt.ParseRate(in.Rate, debt.Convention(in.RateConvention))
	if err != nil {
		return t, invalid("rate", "%v", err)
	}
	t.Rate = rate
	switch t.InsuranceKind {
	case "":
		t.InsuranceKind = "none"
	case "none", "fixed", "per_mille_balance":
	default:
		return t, invalid("insurance_kind", "must be none, fixed or per_mille_balance; got %q", in.InsuranceKind)
	}
	if in.InsuranceFixed != "" {
		if t.InsuranceKind != "fixed" {
			return t, invalid("insurance_fixed", "only with insurance_kind fixed")
		}
		a, err := money.Parse(in.InsuranceFixed, cur)
		if err != nil || a.IsNegative() {
			return t, invalid("insurance_fixed", "want a non-negative amount with at most two decimals")
		}
		t.InsuranceFixed = a.Minor()
	} else if t.InsuranceKind == "fixed" {
		return t, invalid("insurance_fixed", "required with insurance_kind fixed")
	}
	if in.InsurancePerMille != "" {
		if t.InsuranceKind != "per_mille_balance" {
			return t, invalid("insurance_per_mille", "only with insurance_kind per_mille_balance")
		}
		r, err := decimal.Parse(in.InsurancePerMille, 4)
		if err != nil || r.Sign() < 0 {
			return t, invalid("insurance_per_mille", "want a non-negative decimal with at most 4 decimals")
		}
		t.InsurancePerMille = in.InsurancePerMille
	} else if t.InsuranceKind == "per_mille_balance" {
		return t, invalid("insurance_per_mille", "required with insurance_kind per_mille_balance")
	}
	if in.FeePerInstallment != "" {
		a, err := money.Parse(in.FeePerInstallment, cur)
		if err != nil || a.IsNegative() {
			return t, invalid("fee_per_installment", "want a non-negative amount with at most two decimals")
		}
		t.Fee = a.Minor()
	}
	return t, nil
}

func summarize(sched []debt.Installment, cur money.Currency) *ScheduleSummary {
	var princ, interest, ins, fees, total int64
	for _, i := range sched {
		princ += i.Principal
		interest += i.Interest
		ins += i.Insurance
		fees += i.Fee
		total += i.Total
	}
	first, last := sched[0], sched[len(sched)-1]
	return &ScheduleSummary{Installments: len(sched), FirstDueDate: first.Due, LastDueDate: last.Due,
		InstallmentAmount: minorStr(first.Total, cur), LastInstallmentAmount: minorStr(last.Total, cur),
		TotalPrincipal: minorStr(princ, cur), TotalInterest: minorStr(interest, cur), TotalInsurance: minorStr(ins, cur),
		TotalFees: minorStr(fees, cur), TotalToPay: minorStr(total, cur)}
}

func debtView(d store.Debt, counterparty string) DebtView {
	cur := money.Currency(d.Currency)
	v := DebtView{ID: d.ID, Kind: d.Kind, Name: d.Name, Notes: d.Notes, Account: d.AccountID, Counterparty: counterparty,
		Direction: d.Direction, PurchaseTransactionID: d.PurchaseTxID, OriginationTransaction: d.OriginationTxID,
		OpenedOn: d.OpenedOn, Principal: minorStr(d.Principal, cur), Currency: d.Currency, Rate: d.Rate,
		RateConvention: d.RateConvention, ScheduleKind: d.ScheduleKind, Installments: d.Installments,
		FirstDueDate: d.FirstDueDate, DueDay: d.DueDay, InsuranceKind: d.InsuranceKind, InsurancePerMille: d.InsurancePerMille,
		FeePerInstallment: minorStr(d.Fee, cur), CreatedAt: d.CreatedAt, Source: d.Source}
	if d.InsuranceFixed != nil {
		v.InsuranceFixed = minorStr(*d.InsuranceFixed, cur)
	}
	return v
}
