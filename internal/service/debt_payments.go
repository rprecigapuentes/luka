package service

import (
	"context"
	"errors"
)

// DebtPaymentInput records one payment on a loan or card plan, or one
// settlement of an informal debt (DB-T5b, R21.5-R21.8b, R21.22-R21.23).
// Money is a decimal string in major units with at most two decimals (an empty
// amount is zero); Date is YYYY-MM-DD and defaults to today in Bogotá.
type DebtPaymentInput struct {
	DebtID string `json:"debt_id"`
	Date   string `json:"date,omitempty"`
	// Principal, Interest, Insurance and Fees are the four parts of the
	// payment. An informal debt takes a principal only.
	Principal string `json:"principal,omitempty"`
	Interest  string `json:"interest,omitempty"`
	Insurance string `json:"insurance,omitempty"`
	Fees      string `json:"fees,omitempty"`
	// Account is the paying account of a loan or card payment (optional: without
	// it only the event is stored) and the paying or receiving account of an
	// informal settlement (required).
	Account string `json:"account,omitempty"`
	Notes   string `json:"notes,omitempty"`
	// Prepayment and Effect are deferred (R21.11c): setting either is rejected.
	Prepayment bool   `json:"prepayment,omitempty"`
	Effect     string `json:"effect,omitempty"`

	IdempotencyKey string `json:"idempotency_key"`
	Source         string `json:"source"`
}

// DebtEventView is a stored debt event as adapters see it.
type DebtEventView struct {
	ID     string `json:"id"`
	DebtID string `json:"debt_id"`
	// Kind is "payment" (loan, card plan) or "settlement" (informal).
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

// DebtProgress is the debt's state after a write, replayed from its non-voided
// events (R21.14-R21.15e). Amounts are decimal strings.
type DebtProgress struct {
	RemainingPrincipal    string `json:"remaining_principal"`
	InstallmentsPaid      int    `json:"installments_paid"`
	InstallmentsRemaining int    `json:"installments_remaining"`
	// Credit is principal paid beyond the installments it completed; it does
	// not change NextDueAmount.
	Credit        string `json:"credit"`
	InterestPaid  string `json:"interest_paid"`
	InterestToPay string `json:"interest_to_pay"`
	FeesToPay     string `json:"fees_to_pay"`
	// NextDueDate and NextDueAmount describe the first unpaid installment; both
	// are empty when the debt is closed or informal.
	NextDueDate   string `json:"next_due_date,omitempty"`
	NextDueAmount string `json:"next_due_amount,omitempty"`
	// ClosedOn is the date of the payment that took the principal to zero.
	ClosedOn string `json:"closed_on,omitempty"`
	// LatestEventID is the non-voided event with the highest seq (R21.21d).
	LatestEventID string `json:"latest_event_id"`
}

// DebtPaymentResult is what record_debt_payment returns. On a replay of an
// idempotency key it carries the first response unchanged except Replayed.
type DebtPaymentResult struct {
	Event    DebtEventView `json:"event"`
	Progress DebtProgress  `json:"progress"`
	// PrincipalTransaction is the transfer of the principal (nil without an
	// account or with zero principal); CostTransaction the one expense of
	// interest, insurance and fees (nil when they are zero).
	PrincipalTransaction *TransactionView `json:"principal_transaction,omitempty"`
	CostTransaction      *TransactionView `json:"cost_transaction,omitempty"`
	Replayed             bool             `json:"replayed,omitempty"`
}

// RecordDebtPayment is a stub: DB-T5b's tests are written against it and fail
// until the implementation lands.
func (s *Service) RecordDebtPayment(ctx context.Context, in DebtPaymentInput) (*DebtPaymentResult, error) {
	return nil, errors.New("record_debt_payment: not implemented")
}
