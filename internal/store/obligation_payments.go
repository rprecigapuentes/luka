package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/rprecigapuentes/luka/internal/ledger"
)

// Payment is a stored obligation payment. ExpectedAmount is in minor units of
// the obligation's currency; empty strings mean "not set" (NULL).
type Payment struct {
	ID, ObligationID, DueDate string
	ExpectedAmount            int64
	Status                    string
	PaidOn, TransactionID     string
	CreatedTx                 bool
	VoidedAt, VoidReason      string
	VoidedSource              string
	CreatedAt, Source         string
	Rev                       int64
}

const paymentCols = `id, obligation_id, due_date, expected_amount, status, paid_on, transaction_id, created_tx,
 voided_at, void_reason, voided_source, created_at, source, rev`

func scanPayment(r scanner) (Payment, error) {
	var p Payment
	var paidOn, txID, voidedAt, reason, source sql.NullString
	if err := r.Scan(&p.ID, &p.ObligationID, &p.DueDate, &p.ExpectedAmount, &p.Status, &paidOn, &txID, &p.CreatedTx,
		&voidedAt, &reason, &source, &p.CreatedAt, &p.Source, &p.Rev); err != nil {
		return Payment{}, err
	}
	p.PaidOn, p.TransactionID = paidOn.String, txID.String
	p.VoidedAt, p.VoidReason, p.VoidedSource = voidedAt.String, reason.String, source.String
	return p, nil
}

// Payments lists every payment of an obligation, voided ones included, oldest first.
func (s *Store) Payments(ctx context.Context, obligationID string) ([]Payment, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+paymentCols+` FROM obligation_payments WHERE obligation_id = ? ORDER BY rowid`, obligationID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Payment
	for rows.Next() {
		p, err := scanPayment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// LivePayment returns the non-voided payment of an occurrence; ok is false
// when there is none.
func (s *Store) LivePayment(ctx context.Context, obligationID, dueDate string) (p Payment, ok bool, err error) {
	return livePayment(ctx, s.db, obligationID, dueDate)
}

func livePayment(ctx context.Context, q dbtx, obligationID, dueDate string) (Payment, bool, error) {
	p, err := scanPayment(q.QueryRowContext(ctx, `SELECT `+paymentCols+` FROM obligation_payments
 WHERE obligation_id = ? AND due_date = ? AND voided_at IS NULL`, obligationID, dueDate))
	if errors.Is(err, sql.ErrNoRows) {
		return Payment{}, false, nil
	}
	return p, err == nil, err
}

// LivePayment returns the non-voided payment of an occurrence inside the transaction.
func (t *ObligationTx) LivePayment(obligationID, dueDate string) (Payment, bool, error) {
	return livePayment(t.ctx, t.tx, obligationID, dueDate)
}

// LinkedPayment returns the non-voided payment that links a transaction; ok is
// false when there is none.
func (t *ObligationTx) LinkedPayment(transactionID string) (Payment, bool, error) {
	p, err := scanPayment(t.tx.QueryRowContext(t.ctx, `SELECT `+paymentCols+` FROM obligation_payments
 WHERE transaction_id = ? AND voided_at IS NULL`, transactionID))
	if errors.Is(err, sql.ErrNoRows) {
		return Payment{}, false, nil
	}
	return p, err == nil, err
}

// InsertPayment stores a payment (rev 0). A second non-voided payment for the
// occurrence, or for the same transaction, returns ErrExists.
func (t *ObligationTx) InsertPayment(p Payment) error {
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO obligation_payments (`+paymentCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		p.ID, p.ObligationID, p.DueDate, p.ExpectedAmount, p.Status, nullStr(p.PaidOn), nullStr(p.TransactionID), p.CreatedTx,
		nullStr(p.VoidedAt), nullStr(p.VoidReason), nullStr(p.VoidedSource), p.CreatedAt, p.Source, p.Rev)
	if isUnique(err) {
		return fmt.Errorf("%w: payment of %s due %s", ErrExists, p.ObligationID, p.DueDate)
	}
	return err
}

// VoidPayment marks a non-voided payment voided and adds one to its rev.
func (t *ObligationTx) VoidPayment(id, at, reason, source string) error {
	res, err := t.tx.ExecContext(t.ctx, `UPDATE obligation_payments SET voided_at = ?, void_reason = ?, voided_source = ?, rev = rev+1
 WHERE id = ? AND voided_at IS NULL`, at, reason, source, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: live payment %s", ErrNotFound, id)
	}
	return nil
}

// Transaction returns one transaction inside the write transaction.
func (t *ObligationTx) Transaction(id string) (Record, error) {
	return oneFrom(t.ctx, t.tx, "WHERE id = ?", id)
}

// LedgerAccount returns the account as the ledger needs it to build a transaction.
func (t *ObligationTx) LedgerAccount(id string) (ledger.Account, error) {
	a, err := scanAccount(t.tx.QueryRowContext(t.ctx, `SELECT `+accountCols+` FROM accounts WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return ledger.Account{}, fmt.Errorf("%w: account %s", ErrNotFound, id)
	}
	return a, err
}

// AddTransaction stores a ledger transaction and its entries inside the write
// transaction, so it commits or rolls back with the rest of the write. A
// repeated id or idempotency key returns ErrExists.
func (t *ObligationTx) AddTransaction(tr ledger.Transaction, key, source string, createdAt time.Time) error {
	return insertTransaction(t.ctx, t.tx, tr, key, source, createdAt)
}

// VoidTransaction voids a transaction inside the write transaction. Unlike
// Store.VoidTransaction it does not refuse a linked one: voiding the payment
// that created the transaction is its one legitimate caller.
func (t *ObligationTx) VoidTransaction(id, reason string, at time.Time) error {
	rec, err := t.Transaction(id)
	if err != nil {
		return err
	}
	return voidTransaction(t.ctx, t.tx, rec, reason, at)
}

// ViewData reads, in one read-only transaction (one consistent snapshot),
// every obligation and the non-voided payments whose due date is in
// [from, to] (YYYY-MM-DD, inclusive). It writes nothing.
func (s *Store) ViewData(ctx context.Context, from, to string) ([]Obligation, []Payment, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback() }()
	obRows, err := tx.QueryContext(ctx, `SELECT `+obligationCols+` FROM obligations ORDER BY rowid`)
	if err != nil {
		return nil, nil, err
	}
	var obs []Obligation
	for obRows.Next() {
		o, err := scanObligation(obRows)
		if err != nil {
			_ = obRows.Close()
			return nil, nil, err
		}
		obs = append(obs, o)
	}
	err = obRows.Err()
	if cerr := obRows.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return nil, nil, err
	}
	pRows, err := tx.QueryContext(ctx, `SELECT `+paymentCols+` FROM obligation_payments
 WHERE voided_at IS NULL AND due_date >= ? AND due_date <= ? ORDER BY rowid`, from, to)
	if err != nil {
		return nil, nil, err
	}
	var ps []Payment
	for pRows.Next() {
		p, err := scanPayment(pRows)
		if err != nil {
			_ = pRows.Close()
			return nil, nil, err
		}
		ps = append(ps, p)
	}
	err = pRows.Err()
	if cerr := pRows.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return nil, nil, err
	}
	return obs, ps, tx.Commit()
}
