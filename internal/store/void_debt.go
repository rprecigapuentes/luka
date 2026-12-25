package store

import (
	"database/sql"
	"errors"
	"fmt"
)

var (
	ErrLinkedToDebtEvent    = errors.New("store: transaction is linked to a debt event")
	ErrLinkedToDebtOrigin   = errors.New("store: transaction is the origination of an informal debt")
	ErrLinkedToPlanPurchase = errors.New("store: transaction is the purchase of a card plan")
)

type EventFull struct {
	EventRow
	Voided bool
}

func (t *ObligationTx) EventByID(id string) (EventFull, error) {
	var e EventFull
	var ptx, ctx2 sql.NullString
	err := t.tx.QueryRowContext(t.ctx, `SELECT id, debt_id, kind, on_date, seq, principal, interest, insurance, fees, principal_tx_id, cost_tx_id, voided_at IS NOT NULL
 FROM debt_events WHERE id = ?`, id).Scan(&e.ID, &e.DebtID, &e.Kind, &e.Date, &e.Seq, &e.Principal, &e.Interest, &e.Insurance, &e.Fees, &ptx, &ctx2, &e.Voided)
	if errors.Is(err, sql.ErrNoRows) {
		return e, fmt.Errorf("%w: event %s", ErrNotFound, id)
	}
	e.PrincipalTx, e.CostTx = ptx.String, ctx2.String
	return e, err
}

func (t *ObligationTx) LiveEvents(debtID string) (int, error) {
	var n int
	err := t.tx.QueryRowContext(t.ctx, `SELECT count(*) FROM debt_events WHERE debt_id = ? AND voided_at IS NULL`, debtID).Scan(&n)
	return n, err
}

func (t *ObligationTx) LatestLiveEventSeq(debtID string) (int64, error) {
	var n sql.NullInt64
	err := t.tx.QueryRowContext(t.ctx, `SELECT max(seq) FROM debt_events WHERE debt_id = ? AND voided_at IS NULL`, debtID).Scan(&n)
	return n.Int64, err
}

func (t *ObligationTx) VoidEvent(id, at, reason, source string) error {
	_, err := t.tx.ExecContext(t.ctx, `UPDATE debt_events SET voided_at = ?, void_reason = ?, voided_source = ? WHERE id = ? AND voided_at IS NULL`, at, reason, source, id)
	return err
}

func (t *ObligationTx) VoidDebt(id, at, reason, source string) error {
	_, err := t.tx.ExecContext(t.ctx, `UPDATE debts SET voided_at = ?, void_reason = ?, voided_source = ? WHERE id = ? AND voided_at IS NULL`, at, reason, source, id)
	return err
}

func (t *ObligationTx) ReopenDebt(id string) error {
	_, err := t.tx.ExecContext(t.ctx, `UPDATE debts SET closed_on = NULL WHERE id = ?`, id)
	return err
}
