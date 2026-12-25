package store

import (
	"context"
	"database/sql"
)

// Read queries for debts_summary and the debts due source.

type EventRead struct {
	ID, Kind, Date                                string
	Seq                                           int64
	Principal, Interest, Insurance, Fees          int64
	PrincipalTx, CostTx, Notes, CreatedAt, Source string
}

type DebtRead struct {
	DebtRow
	Counterparty string
	Events       []EventRead
}

func (s *Store) DebtsRead(ctx context.Context) ([]DebtRead, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, `SELECT d.id, d.kind, d.account_id, d.direction, d.opened_on, d.principal, d.currency, d.rate, d.rate_convention,
 d.schedule_kind, d.installments, d.first_due_date, d.due_day, d.insurance_kind, d.insurance_fixed, d.insurance_per_mille, d.fee_per_installment,
 d.name, d.notes, d.created_at, d.source, d.closed_on, d.voided_at, c.name
 FROM debts d LEFT JOIN counterparties c ON c.id = d.counterparty_id ORDER BY d.created_at, d.rowid`)
	if err != nil {
		return nil, err
	}
	var out []DebtRead
	idx := map[string]int{}
	for rows.Next() {
		var d DebtRead
		var dir, opened, first, per, name, notes, closed, voided, cp sql.NullString
		var dueDay, insFixed sql.NullInt64
		if err := rows.Scan(&d.ID, &d.Kind, &d.AccountID, &dir, &opened, &d.Principal, &d.Currency, &d.Rate, &d.RateConvention, &d.ScheduleKind,
			&d.Installments, &first, &dueDay, &d.InsuranceKind, &insFixed, &per, &d.Fee, &name, &notes, &d.CreatedAt, &d.Source, &closed, &voided, &cp); err != nil {
			_ = rows.Close()
			return nil, err
		}
		d.Direction, d.OpenedOn, d.FirstDueDate, d.InsurancePerMille = dir.String, opened.String, first.String, per.String
		d.Name, d.Notes, d.ClosedOn, d.Voided, d.Counterparty = name.String, notes.String, closed.String, voided.Valid, cp.String
		d.DueDay = int(dueDay.Int64)
		if insFixed.Valid {
			v := insFixed.Int64
			d.InsuranceFixed = &v
		}
		idx[d.ID] = len(out)
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()
	er, err := tx.QueryContext(ctx, `SELECT id, debt_id, kind, on_date, seq, principal, interest, insurance, fees, principal_tx_id, cost_tx_id, notes, created_at, source
 FROM debt_events WHERE voided_at IS NULL ORDER BY seq`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = er.Close() }()
	for er.Next() {
		var e EventRead
		var debtID string
		var ptx, ctx2, notes sql.NullString
		if err := er.Scan(&e.ID, &debtID, &e.Kind, &e.Date, &e.Seq, &e.Principal, &e.Interest, &e.Insurance, &e.Fees, &ptx, &ctx2, &notes, &e.CreatedAt, &e.Source); err != nil {
			return nil, err
		}
		e.PrincipalTx, e.CostTx, e.Notes = ptx.String, ctx2.String, notes.String
		if i, ok := idx[debtID]; ok {
			out[i].Events = append(out[i].Events, e)
		}
	}
	return out, er.Err()
}
