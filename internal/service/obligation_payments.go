package service

import (
	"context"
	"errors"
)

// errNotImplemented marks the BL-T5 stub; the implementation replaces every
// body in this file.
var errNotImplemented = errors.New("not implemented")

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
	return nil, errNotImplemented
}

// VoidObligationPayment voids the payment of an occurrence and, when the
// payment created its transaction, that transaction (R29.8).
func (s *Service) VoidObligationPayment(ctx context.Context, in VoidPaymentInput) (*PaymentResult, error) {
	return nil, errNotImplemented
}

// OccurrenceStatus is "paid" or "skipped" when the occurrence has a non-voided
// payment, else "overdue" when dueDate is before today and "pending" otherwise
// (R29.10). dueDate must be an occurrence of the obligation.
func (s *Service) OccurrenceStatus(ctx context.Context, obligationID, dueDate string) (string, error) {
	return "", errNotImplemented
}

// ListObligationPayments returns every payment of an obligation, voided ones
// included, oldest first.
func (s *Service) ListObligationPayments(ctx context.Context, obligationID string) ([]PaymentView, error) {
	return nil, errNotImplemented
}
