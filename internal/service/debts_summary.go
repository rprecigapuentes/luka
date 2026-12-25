package service

import (
	"context"
	"errors"

	"github.com/rprecigapuentes/luka/internal/bills"
)

// DB-T6 stub: the types and signatures of debts_summary and of the debts due
// source, with no behavior yet (specs/debts/requirements.md R23).

// DebtsSummaryInput is the input of debts_summary. DebtID is optional and
// narrows the summary to one debt; ResponseFormat is "concise" (the default)
// or "detailed".
type DebtsSummaryInput struct {
	DebtID         string `json:"debt_id,omitempty"`
	ResponseFormat string `json:"response_format,omitempty"`
}

// DebtCurrencyTotals is one currency's totals over the whole filter. TotalOwed
// is remaining principal plus interest to pay of the debts the owner owes
// (never owed_to_me informal debts); FeesToPay is separate (R23.2c).
type DebtCurrencyTotals struct {
	TotalOwed     string `json:"total_owed"`
	Principal     string `json:"principal"`
	InterestToPay string `json:"interest_to_pay"`
	FeesToPay     string `json:"fees_to_pay"`
	OwedToMe      string `json:"owed_to_me"`
}

// DebtSummaryRow is one debt. Next due date, next due amount and projected
// payoff date are null for a closed or informal debt (R23.2b). Notes and
// Events are set only in the detailed format (R24.7c, R24.7d).
type DebtSummaryRow struct {
	ID                    string          `json:"id"`
	Kind                  string          `json:"kind"`
	Name                  string          `json:"name,omitempty"`
	Currency              string          `json:"currency"`
	Counterparty          string          `json:"counterparty,omitempty"`
	Direction             string          `json:"direction,omitempty"`
	Principal             string          `json:"principal"`
	RemainingPrincipal    string          `json:"remaining_principal"`
	InterestToPay         string          `json:"interest_to_pay"`
	FeesToPay             string          `json:"fees_to_pay"`
	NextDueDate           *string         `json:"next_due_date"`
	NextDueAmount         *string         `json:"next_due_amount"`
	InstallmentsPaid      int             `json:"installments_paid"`
	InstallmentsRemaining int             `json:"installments_remaining"`
	ProjectedPayoffDate   *string         `json:"projected_payoff_date"`
	ClosedOn              string          `json:"closed_on,omitempty"`
	Notes                 string          `json:"notes,omitempty"`
	Events                []DebtEventView `json:"events,omitempty"`
}

// CounterpartyBalance is the net outstanding informal principal with one
// counterparty in one currency; Amount is never negative, Direction says who
// owes (R23.1b).
type CounterpartyBalance struct {
	Counterparty string `json:"counterparty"`
	Currency     string `json:"currency"`
	Direction    string `json:"direction"`
	Amount       string `json:"amount"`
}

// DebtsSummaryResult is the answer of debts_summary. Totals are per currency
// over the whole filter; the tool layer cuts Debts at 100 rows and sets
// Remaining and Hint (R24.7, R24.7b).
type DebtsSummaryResult struct {
	Totals         map[string]DebtCurrencyTotals `json:"totals"`
	Debts          []DebtSummaryRow              `json:"debts"`
	Counterparties []CounterpartyBalance         `json:"counterparties"`
	Remaining      int                           `json:"remaining"`
	Hint           string                        `json:"hint,omitempty"`
}

// DebtsSummary reports the debts (stub).
func (s *Service) DebtsSummary(_ context.Context, _ DebtsSummaryInput) (*DebtsSummaryResult, error) {
	return nil, errors.New("debts_summary: not implemented")
}

// debtsSource is the due source of loans and card plans, registered by New
// (stub: reports nothing).
type debtsSource struct{ svc *Service }

var _ bills.DueSource = (*debtsSource)(nil)
var _ bills.Named = (*debtsSource)(nil)

// SourceName is the name the views show in warnings.
func (*debtsSource) SourceName() string { return "debts" }

// Due returns every installment due in [from, to] (stub: none).
func (*debtsSource) Due(_ context.Context, _, _ string) ([]bills.Item, error) { return nil, nil }
