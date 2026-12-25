package service

import (
	"context"
	"errors"
)

// void_record (DB-T5c): see specs/debts/design.md, Ledger interplay, Corrections.

// VoidRecordInput corrects a debt record. Kind is "debt_event" (ID is an event
// of a loan, card plan or informal debt) or "debt" (ID is a debt id). Reason is
// required.
type VoidRecordInput struct {
	Kind   string `json:"kind"`
	ID     string `json:"id"`
	Reason string `json:"reason"`

	IdempotencyKey string `json:"idempotency_key"`
	Source         string `json:"source"`
}

// VoidRecordResult is what void_record returns. On a replay of an idempotency
// key it carries the first response unchanged except Replayed.
type VoidRecordResult struct {
	Kind string `json:"kind"`
	// ID is the id of the voided event or debt; DebtID the debt it belongs to.
	ID           string `json:"id"`
	DebtID       string `json:"debt_id"`
	VoidedAt     string `json:"voided_at"`
	VoidReason   string `json:"void_reason"`
	VoidedSource string `json:"voided_source"`
	// PrincipalTransaction and CostTransaction are the transactions of a voided
	// event, OriginationTransaction the one of a voided informal debt, each
	// shown voided. Absent when the record had none.
	PrincipalTransaction   *TransactionView `json:"principal_transaction,omitempty"`
	CostTransaction        *TransactionView `json:"cost_transaction,omitempty"`
	OriginationTransaction *TransactionView `json:"origination_transaction,omitempty"`
	// Progress is the debt after voiding an event; it is absent for kind debt.
	Progress *DebtProgress `json:"progress,omitempty"`
	Replayed bool          `json:"replayed,omitempty"`
}

// VoidRecord is the DB-T5c stub: it compiles and writes nothing.
func (s *Service) VoidRecord(ctx context.Context, in VoidRecordInput) (*VoidRecordResult, error) {
	return nil, errors.New("service: void_record is not implemented")
}
