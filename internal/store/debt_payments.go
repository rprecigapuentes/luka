package store

import (
	"database/sql"
	"errors"
	"fmt"
	"math"

	"github.com/rprecigapuentes/luka/internal/debt"
)

// Debt payments (record_debt_payment): see specs/debts/design.md, Ledger interplay.

type DebtRow struct {
	Debt
	Voided   bool
	ClosedOn string
}

func (t *ObligationTx) DebtRow(id string) (DebtRow, error) {
	var d DebtRow
	var cp, dir, ptx, otx, opened, first, per, name, notes, closed, voided sql.NullString
	var dueDay, insFixed sql.NullInt64
	err := t.tx.QueryRowContext(t.ctx, `SELECT id, kind, account_id, counterparty_id, direction, purchase_transaction_id, origination_tx_id, opened_on,
 principal, currency, rate, rate_convention, schedule_kind, installments, first_due_date, due_day, insurance_kind, insurance_fixed,
 insurance_per_mille, fee_per_installment, name, notes, closed_on, voided_at FROM debts WHERE id = ?`, id).Scan(
		&d.ID, &d.Kind, &d.AccountID, &cp, &dir, &ptx, &otx, &opened, &d.Principal, &d.Currency, &d.Rate, &d.RateConvention, &d.ScheduleKind,
		&d.Installments, &first, &dueDay, &d.InsuranceKind, &insFixed, &per, &d.Fee, &name, &notes, &closed, &voided)
	if errors.Is(err, sql.ErrNoRows) {
		return d, fmt.Errorf("%w: debt %s", ErrNotFound, id)
	}
	if err != nil {
		return d, err
	}
	d.Direction, d.OpenedOn, d.FirstDueDate, d.InsurancePerMille = dir.String, opened.String, first.String, per.String
	d.OriginationTxID, d.PurchaseTxID, d.CounterpartyID = otx.String, ptx.String, cp.String
	d.DueDay = int(dueDay.Int64)
	if insFixed.Valid {
		v := insFixed.Int64
		d.InsuranceFixed = &v
	}
	d.ClosedOn, d.Voided = closed.String, voided.Valid
	return d, nil
}

func (t *ObligationTx) DebtEvents(debtID string) ([]debt.Event, int64, error) {
	rows, err := t.tx.QueryContext(t.ctx, `SELECT on_date, seq, principal, interest, insurance, fees FROM debt_events WHERE debt_id = ? AND voided_at IS NULL`, debtID)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()
	var out []debt.Event
	var interest int64
	for rows.Next() {
		var e debt.Event
		var seq int64
		if err := rows.Scan(&e.Date, &seq, &e.Principal, &e.Interest, &e.Insurance, &e.Fees); err != nil {
			return nil, 0, err
		}
		e.Seq = int(seq)
		if e.Interest > math.MaxInt64-interest {
			return nil, 0, ErrAmountOverflow
		}
		interest += e.Interest
		out = append(out, e)
	}
	return out, interest, rows.Err()
}

func (t *ObligationTx) LatestEventID(debtID string) (string, error) {
	var id string
	err := t.tx.QueryRowContext(t.ctx, `SELECT id FROM debt_events WHERE debt_id = ? AND voided_at IS NULL ORDER BY seq DESC LIMIT 1`, debtID).Scan(&id)
	return id, err
}

type EventRow struct {
	ID, DebtID, Kind, Date                        string
	Seq                                           int64
	Principal, Interest, Insurance, Fees          int64
	PrincipalTx, CostTx, Notes, CreatedAt, Source string
}

func (t *ObligationTx) InsertEvent(e EventRow) (int64, error) {
	var seq int64
	if err := t.tx.QueryRowContext(t.ctx, `SELECT coalesce(max(seq), 0) + 1 FROM debt_events`).Scan(&seq); err != nil {
		return 0, err
	}
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO debt_events (id, seq, debt_id, kind, on_date, principal, interest, insurance, fees, principal_tx_id, cost_tx_id, notes, created_at, source)
 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, e.ID, seq, e.DebtID, e.Kind, e.Date, e.Principal, e.Interest, e.Insurance, e.Fees, nullStr(e.PrincipalTx), nullStr(e.CostTx), nullStr(e.Notes), e.CreatedAt, e.Source)
	return seq, err
}

func (t *ObligationTx) CloseDebt(id, date string) error {
	_, err := t.tx.ExecContext(t.ctx, `UPDATE debts SET closed_on = ? WHERE id = ?`, date, id)
	return err
}

// ErrAmountOverflow means a total of stored amounts no longer fits an int64.
var ErrAmountOverflow = errors.New("store: total amount too large")

// ErrCategoryNotUsable means an existing category cannot hold system-written
// expenses (it counts in the allowance or is archived).
var ErrCategoryNotUsable = errors.New("store: category cannot be used for debt costs")

// EnsureCategory creates the category outside the allowance when it does not
// exist. An existing one is reused only when it is outside the allowance and not archived.
func (t *ObligationTx) EnsureCategory(id, name string) error {
	if _, err := t.tx.ExecContext(t.ctx, `INSERT OR IGNORE INTO categories (id, name, in_allowance) VALUES (?,?,0)`, id, name); err != nil {
		return err
	}
	var inAllowance int
	var archived sql.NullString
	if err := t.tx.QueryRowContext(t.ctx, `SELECT in_allowance, archived_at FROM categories WHERE id = ?`, id).Scan(&inAllowance, &archived); err != nil {
		return err
	}
	if inAllowance != 0 || archived.Valid {
		return fmt.Errorf("%w: %q counts in the allowance or is archived", ErrCategoryNotUsable, id)
	}
	return nil
}
