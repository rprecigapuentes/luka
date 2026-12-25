package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// ErrIdempotencyMismatch means an idempotency key was already used for another
// operation or other input.
var ErrIdempotencyMismatch = errors.New("store: idempotency key reused with different input")

// Obligation is a stored obligation. Amounts are minor units; an empty string
// and a nil pointer both mean "not set" (NULL in the database).
type Obligation struct {
	ID, Kind, Direction, Name, Payee string
	AmountKind                       string
	Amount                           int64
	AmountMin, AmountMax             *int64
	Currency                         string
	AccountID, CategoryID            string
	Frequency                        string
	Interval, DueDay                 *int
	DueMonth, DueWeekday             *int
	WeekendRule, DueOn               string
	StartsOn, EndsOn                 string
	AutoDebit                        bool
	LateFee                          *int64
	Notes                            string
	CreatedAt, Source                string
	Rev                              int64
}

// AccountState is what an obligation needs to know about its account.
type AccountState struct {
	Currency string
	Kind     string
	Archived bool
}

const obligationCols = `id, kind, direction, name, payee, amount_kind, amount, amount_min, amount_max, currency,
 account_id, category_id, frequency, interval_n, due_day, due_month, due_weekday, weekend_rule, due_on,
 starts_on, ends_on, auto_debit, late_fee, notes, created_at, source, rev`

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func scanObligation(r scanner) (Obligation, error) {
	var o Obligation
	var payee, account, category, freq, dueOn, endsOn, notes sql.NullString
	var min, max, fee sql.NullInt64
	var interval, day, month, weekday sql.NullInt64
	err := r.Scan(&o.ID, &o.Kind, &o.Direction, &o.Name, &payee, &o.AmountKind, &o.Amount, &min, &max, &o.Currency,
		&account, &category, &freq, &interval, &day, &month, &weekday, &o.WeekendRule, &dueOn,
		&o.StartsOn, &endsOn, &o.AutoDebit, &fee, &notes, &o.CreatedAt, &o.Source, &o.Rev)
	if err != nil {
		return Obligation{}, err
	}
	o.Payee, o.AccountID, o.CategoryID, o.Frequency = payee.String, account.String, category.String, freq.String
	o.DueOn, o.EndsOn, o.Notes = dueOn.String, endsOn.String, notes.String
	o.AmountMin, o.AmountMax, o.LateFee = int64Ptr(min), int64Ptr(max), int64Ptr(fee)
	o.Interval, o.DueDay, o.DueMonth, o.DueWeekday = intPtr(interval), intPtr(day), intPtr(month), intPtr(weekday)
	return o, nil
}

func int64Ptr(n sql.NullInt64) *int64 {
	if !n.Valid {
		return nil
	}
	return &n.Int64
}

func intPtr(n sql.NullInt64) *int {
	if !n.Valid {
		return nil
	}
	v := int(n.Int64)
	return &v
}

func ptrArg[T any](p *T) any {
	if p == nil {
		return nil
	}
	return *p
}

// Obligation returns one obligation.
func (s *Store) Obligation(ctx context.Context, id string) (Obligation, error) {
	return getObligation(ctx, s.db, id)
}

// Obligations lists every obligation in creation order.
func (s *Store) Obligations(ctx context.Context) ([]Obligation, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+obligationCols+` FROM obligations ORDER BY rowid`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Obligation
	for rows.Next() {
		o, err := scanObligation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

type queryRower interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func getObligation(ctx context.Context, q queryRower, id string) (Obligation, error) {
	o, err := scanObligation(q.QueryRowContext(ctx, `SELECT `+obligationCols+` FROM obligations WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Obligation{}, fmt.Errorf("%w: obligation %s", ErrNotFound, id)
	}
	return o, err
}

// ObligationTx is the write transaction handed to WriteObligation. Everything a
// write reads or changes goes through it, so the checks and the write are atomic.
type ObligationTx struct {
	ctx context.Context
	tx  *sql.Tx
}

// Obligation returns one obligation inside the transaction.
func (t *ObligationTx) Obligation(id string) (Obligation, error) {
	return getObligation(t.ctx, t.tx, id)
}

// Account returns the currency and archived state of an account.
func (t *ObligationTx) Account(id string) (AccountState, error) {
	var a AccountState
	var archived sql.NullString
	err := t.tx.QueryRowContext(t.ctx, `SELECT currency, kind, archived_at FROM accounts WHERE id = ?`, id).Scan(&a.Currency, &a.Kind, &archived)
	if errors.Is(err, sql.ErrNoRows) {
		return AccountState{}, fmt.Errorf("%w: account %s", ErrNotFound, id)
	}
	a.Archived = archived.Valid
	return a, err
}

// CategoryExists reports whether the category exists.
func (t *ObligationTx) CategoryExists(id string) (bool, error) {
	var n int
	err := t.tx.QueryRowContext(t.ctx, `SELECT count(*) FROM categories WHERE id = ?`, id).Scan(&n)
	return n > 0, err
}

// LatestPaymentDue returns the latest due date among the non-voided payments of
// an obligation, or "" when it has none.
func (t *ObligationTx) LatestPaymentDue(obligationID string) (string, error) {
	var d sql.NullString
	err := t.tx.QueryRowContext(t.ctx,
		`SELECT max(due_date) FROM obligation_payments WHERE obligation_id = ? AND voided_at IS NULL`, obligationID).Scan(&d)
	return d.String, err
}

// Insert stores a new obligation (rev 0).
func (t *ObligationTx) Insert(o Obligation) error {
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO obligations (`+obligationCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		o.ID, o.Kind, o.Direction, o.Name, nullStr(o.Payee), o.AmountKind, o.Amount, ptrArg(o.AmountMin), ptrArg(o.AmountMax), o.Currency,
		nullStr(o.AccountID), nullStr(o.CategoryID), nullStr(o.Frequency), ptrArg(o.Interval), ptrArg(o.DueDay), ptrArg(o.DueMonth),
		ptrArg(o.DueWeekday), o.WeekendRule, nullStr(o.DueOn), o.StartsOn, nullStr(o.EndsOn), o.AutoDebit, ptrArg(o.LateFee),
		nullStr(o.Notes), o.CreatedAt, o.Source, o.Rev)
	if isUnique(err) {
		return fmt.Errorf("%w: obligation %s", ErrExists, o.ID)
	}
	return err
}

// Update replaces the mutable fields of an obligation and adds one to its rev.
// The kind, creation time and source are never changed.
func (t *ObligationTx) Update(o Obligation) error {
	res, err := t.tx.ExecContext(t.ctx, `UPDATE obligations SET direction=?, name=?, payee=?, amount_kind=?, amount=?, amount_min=?,
 amount_max=?, currency=?, account_id=?, category_id=?, frequency=?, interval_n=?, due_day=?, due_month=?, due_weekday=?,
 weekend_rule=?, due_on=?, starts_on=?, ends_on=?, auto_debit=?, late_fee=?, notes=?, rev=rev+1 WHERE id = ?`,
		o.Direction, o.Name, nullStr(o.Payee), o.AmountKind, o.Amount, ptrArg(o.AmountMin), ptrArg(o.AmountMax), o.Currency,
		nullStr(o.AccountID), nullStr(o.CategoryID), nullStr(o.Frequency), ptrArg(o.Interval), ptrArg(o.DueDay), ptrArg(o.DueMonth),
		ptrArg(o.DueWeekday), o.WeekendRule, nullStr(o.DueOn), o.StartsOn, nullStr(o.EndsOn), o.AutoDebit, ptrArg(o.LateFee),
		nullStr(o.Notes), o.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: obligation %s", ErrNotFound, o.ID)
	}
	return nil
}

// WriteObligation runs fn in one SQL transaction together with the idempotency
// record of key. When key was already used for the same operation and request
// hash it returns the stored response and replayed = true without calling fn;
// for another operation or hash it returns ErrIdempotencyMismatch. Otherwise
// fn's response is stored under key and committed with fn's writes; if fn
// fails nothing is written. Callers must not touch the Store from inside fn.
func (s *Store) WriteObligation(ctx context.Context, key, operation, hash string, now time.Time,
	fn func(*ObligationTx) ([]byte, error)) (response []byte, replayed bool, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = tx.Rollback() }()
	var op, h, resp string
	err = tx.QueryRowContext(ctx, `SELECT operation, request_hash, response FROM idempotency_records WHERE key = ?`, key).Scan(&op, &h, &resp)
	switch {
	case err == nil:
		if op != operation || h != hash {
			return nil, false, fmt.Errorf("%w: %q", ErrIdempotencyMismatch, key)
		}
		return []byte(resp), true, nil
	case !errors.Is(err, sql.ErrNoRows):
		return nil, false, err
	}
	out, err := fn(&ObligationTx{ctx: ctx, tx: tx})
	if err != nil {
		return nil, false, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO idempotency_records (key, operation, request_hash, status, response, created_at) VALUES (?,?,?,?,?,?)`,
		key, operation, hash, 200, string(out), now.UTC().Format(time.RFC3339)); err != nil {
		return nil, false, err
	}
	if err := tx.Commit(); err != nil {
		return nil, false, err
	}
	return out, false, nil
}
