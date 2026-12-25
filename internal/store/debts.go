package store

import (
	"database/sql"
	"errors"
	"fmt"

	"github.com/rprecigapuentes/luka/internal/ledger"
)

// Debt is a stored debt (reference implementation, DB-T5a).
type Debt struct {
	ID, Kind, AccountID, CounterpartyID, Direction string
	PurchaseTxID, OriginationTxID, OpenedOn        string
	Principal                                      int64
	Currency, Rate, RateConvention, ScheduleKind   string
	Installments                                   int
	FirstDueDate                                   string
	DueDay                                         int
	InsuranceKind                                  string
	InsuranceFixed                                 *int64
	InsurancePerMille                              string
	Fee                                            int64
	Name, Notes, CreatedAt, Source                 string
}

// Purchase is what a card plan needs to know about its purchase.
type Purchase struct {
	Kind         string
	Voided, Pend bool
	AccountID    string
	Currency     string
	Amount       int64
	AccountKind  string
}

// AccountKind returns an account's kind.
func (t *ObligationTx) AccountKind(id string) (string, error) {
	var k string
	err := t.tx.QueryRowContext(t.ctx, `SELECT kind FROM accounts WHERE id = ?`, id).Scan(&k)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("%w: account %s", ErrNotFound, id)
	}
	return k, err
}

// SharedAccount returns the system account of a kind and currency, if any.
func (t *ObligationTx) SharedAccount(kind, currency string) (ledger.Account, bool, error) {
	a, err := scanAccount(t.tx.QueryRowContext(t.ctx, `SELECT `+accountCols+` FROM accounts WHERE kind = ? AND currency = ? ORDER BY rowid LIMIT 1`, kind, currency))
	if errors.Is(err, sql.ErrNoRows) {
		return ledger.Account{}, false, nil
	}
	return a, err == nil, err
}

// AddAccount stores an account inside the write transaction.
func (t *ObligationTx) AddAccount(a ledger.Account) error {
	_, err := t.tx.ExecContext(t.ctx,
		`INSERT INTO accounts (id, name, kind, currency, opening, opening_date) VALUES (?,?,?,?,?,?)`,
		a.ID, a.Name, string(a.Kind), string(a.Currency()), a.Opening.Minor(), a.OpeningDate.String())
	if isUnique(err) {
		return fmt.Errorf("%w: account %s", ErrExists, a.ID)
	}
	return err
}

// CounterpartyID returns the id of the counterparty with that name.
func (t *ObligationTx) CounterpartyID(name string) (string, bool, error) {
	var id string
	err := t.tx.QueryRowContext(t.ctx, `SELECT id FROM counterparties WHERE name = ?`, name).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return id, err == nil, err
}

// InsertCounterparty stores a counterparty.
func (t *ObligationTx) InsertCounterparty(id, name, source string) error {
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO counterparties (id, name, source) VALUES (?,?,?)`, id, name, source)
	return err
}

// Purchase describes a transaction as the purchase of a card plan.
func (t *ObligationTx) Purchase(id string) (Purchase, error) {
	var p Purchase
	var voided sql.NullString
	var status string
	err := t.tx.QueryRowContext(t.ctx, `SELECT kind, voided_at, status FROM transactions WHERE id = ?`, id).Scan(&p.Kind, &voided, &status)
	if errors.Is(err, sql.ErrNoRows) {
		return Purchase{}, fmt.Errorf("%w: transaction %s", ErrNotFound, id)
	}
	if err != nil {
		return Purchase{}, err
	}
	p.Voided, p.Pend = voided.Valid, status == "pending"
	var amount int64
	err = t.tx.QueryRowContext(t.ctx, `SELECT e.account_id, e.currency, -e.amount, a.kind FROM entries e JOIN accounts a ON a.id = e.account_id WHERE e.transaction_id = ? ORDER BY e.id LIMIT 1`, id).
		Scan(&p.AccountID, &p.Currency, &amount, &p.AccountKind)
	p.Amount = amount
	return p, err
}

// PlannedPrincipal is the principal of the non-voided card plans on a purchase.
func (t *ObligationTx) PlannedPrincipal(purchaseID string) (int64, error) {
	var n int64
	err := t.tx.QueryRowContext(t.ctx, `SELECT coalesce(sum(principal), 0) FROM debts WHERE purchase_transaction_id = ? AND voided_at IS NULL`, purchaseID).Scan(&n)
	return n, err
}

// InsertDebt stores a debt.
func (t *ObligationTx) InsertDebt(d Debt) error {
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO debts (id, kind, account_id, counterparty_id, direction, purchase_transaction_id, origination_tx_id,
 opened_on, principal, currency, rate, rate_convention, schedule_kind, installments, first_due_date, due_day, insurance_kind, insurance_fixed,
 insurance_per_mille, fee_per_installment, name, notes, created_at, source) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		d.ID, d.Kind, d.AccountID, nullStr(d.CounterpartyID), nullStr(d.Direction), nullStr(d.PurchaseTxID), nullStr(d.OriginationTxID),
		nullStr(d.OpenedOn), d.Principal, d.Currency, d.Rate, d.RateConvention, d.ScheduleKind, d.Installments, nullStr(d.FirstDueDate),
		func() any {
			if d.DueDay == 0 {
				return nil
			}
			return d.DueDay
		}(), d.InsuranceKind, ptrArg(d.InsuranceFixed), nullStr(d.InsurancePerMille), d.Fee, nullStr(d.Name), nullStr(d.Notes), d.CreatedAt, d.Source)
	return err
}
