package service

import (
	"context"
	"errors"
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

// RecordDebt validates and stores a debt, idempotently by key. Stub: DB-T5a
// has tests only.
func (s *Service) RecordDebt(ctx context.Context, in DebtInput) (*DebtResult, error) {
	return nil, errors.New("service: RecordDebt is not implemented")
}
