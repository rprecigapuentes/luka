// Package store is Luka's SQLite adapter. It keeps all data in one file the
// owner chooses, applies embedded migrations on open, and uses a pure-Go driver
// so the binary builds without CGO. Amounts are stored as integer minor units.
package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/rprecigapuentes/luka/internal/ledger"
	"github.com/rprecigapuentes/luka/internal/money"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

// Errors matched with errors.Is.
var (
	ErrNotFound = errors.New("store: not found")
	ErrExists   = errors.New("store: already exists")
)

// Store is a handle on one SQLite database file.
type Store struct{ db *sql.DB }

// Open creates the file (and its directory) if needed and migrates it to the
// newest schema.
func Open(path string) (*Store, error) {
	if path == "" {
		return nil, errors.New("store: database path is required")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("store: create directory: %w", err)
	}
	q := url.Values{}
	q.Add("_pragma", "foreign_keys(1)")
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "journal_mode(WAL)")
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path)+"?"+q.Encode())
	if err != nil {
		return nil, fmt.Errorf("store: open: %w", err)
	}
	// One owner, small data: a single connection avoids writer contention.
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	if err := s.migrate(context.Background()); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

// Close releases the database.
func (s *Store) Close() error { return s.db.Close() }

func (s *Store) migrate(ctx context.Context) error {
	entries, err := fs.ReadDir(migrationFS, "migrations")
	if err != nil {
		return err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	cur, err := s.SchemaVersion(ctx)
	if err != nil {
		return err
	}
	for _, name := range names {
		v, err := strconv.Atoi(strings.SplitN(name, "_", 2)[0])
		if err != nil {
			return fmt.Errorf("store: migration %q has no numeric prefix", name)
		}
		if v <= cur {
			continue
		}
		body, err := migrationFS.ReadFile("migrations/" + name)
		if err != nil {
			return err
		}
		if err := s.apply(ctx, v, string(body)); err != nil {
			return fmt.Errorf("store: migration %s: %w", name, err)
		}
	}
	return nil
}

func (s *Store) apply(ctx context.Context, version int, script string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, script); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE schema_meta SET version = ?`, version); err != nil {
		return err
	}
	return tx.Commit()
}

// SchemaVersion is the number of the last applied migration (0 on an empty file).
func (s *Store) SchemaVersion(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type='table' AND name='schema_meta'`).Scan(&n)
	if err != nil || n == 0 {
		return 0, err
	}
	var v int
	if err := s.db.QueryRowContext(ctx, `SELECT version FROM schema_meta`).Scan(&v); err != nil {
		return 0, err
	}
	return v, nil
}

func isUnique(err error) bool {
	var se *sqlite.Error
	if errors.As(err, &se) {
		c := se.Code()
		return c == sqlite3.SQLITE_CONSTRAINT_UNIQUE || c == sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY
	}
	return false
}

// Category groups expenses; only categories in the allowance reduce it.
type Category struct {
	ID          string
	Name        string
	InAllowance bool
}

// AddAccount stores a new account.
func (s *Store) AddAccount(ctx context.Context, a ledger.Account) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO accounts (id, name, kind, currency, opening, opening_date) VALUES (?,?,?,?,?,?)`,
		a.ID, a.Name, string(a.Kind), string(a.Currency()), a.Opening.Minor(), a.OpeningDate.String())
	if isUnique(err) {
		return fmt.Errorf("%w: account %s", ErrExists, a.ID)
	}
	return err
}

type scanner interface{ Scan(...any) error }

func scanAccount(r scanner) (ledger.Account, error) {
	var id, name, kind, cur, date string
	var opening int64
	if err := r.Scan(&id, &name, &kind, &cur, &opening, &date); err != nil {
		return ledger.Account{}, err
	}
	d, err := ledger.ParseDate(date)
	if err != nil {
		return ledger.Account{}, err
	}
	return ledger.Account{ID: id, Name: name, Kind: ledger.AccountKind(kind),
		Opening: money.FromMinor(opening, money.Currency(cur)), OpeningDate: d}, nil
}

const accountCols = `id, name, kind, currency, opening, opening_date`

// Account returns one account.
func (s *Store) Account(ctx context.Context, id string) (ledger.Account, error) {
	a, err := scanAccount(s.db.QueryRowContext(ctx, `SELECT `+accountCols+` FROM accounts WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return ledger.Account{}, fmt.Errorf("%w: account %s", ErrNotFound, id)
	}
	return a, err
}

// Accounts lists every account in creation order.
func (s *Store) Accounts(ctx context.Context) ([]ledger.Account, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+accountCols+` FROM accounts ORDER BY rowid`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []ledger.Account
	for rows.Next() {
		a, err := scanAccount(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// AddCategory stores a new category.
func (s *Store) AddCategory(ctx context.Context, c Category) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO categories (id, name, in_allowance) VALUES (?,?,?)`, c.ID, c.Name, c.InAllowance)
	if isUnique(err) {
		return fmt.Errorf("%w: category %s", ErrExists, c.ID)
	}
	return err
}

// Categories lists every category in creation order.
func (s *Store) Categories(ctx context.Context) ([]Category, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, in_allowance FROM categories ORDER BY rowid`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Category
	for rows.Next() {
		var c Category
		if err := rows.Scan(&c.ID, &c.Name, &c.InAllowance); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// Record is a stored transaction with its bookkeeping.
type Record struct {
	ledger.Transaction
	Key       string
	Source    string
	CreatedAt time.Time
}

// AddTransaction stores a transaction and its entries atomically. A repeated
// idempotency key or id returns ErrExists and writes nothing.
func (s *Store) AddTransaction(ctx context.Context, t ledger.Transaction, key, source string, createdAt time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var cat any
	if t.Category != "" {
		cat = t.Category
	}
	_, err = tx.ExecContext(ctx,
		`INSERT INTO transactions (id, date, kind, description, category_id, idempotency_key, source, created_at)
		 VALUES (?,?,?,?,?,?,?,?)`,
		t.ID, t.Date.String(), string(t.Kind), t.Description, cat, key, source, createdAt.UTC().Format(time.RFC3339Nano))
	if isUnique(err) {
		return fmt.Errorf("%w: transaction %s or key %q", ErrExists, t.ID, key)
	}
	if err != nil {
		return err
	}
	for _, e := range t.Entries {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO entries (transaction_id, account_id, amount, currency) VALUES (?,?,?,?)`,
			t.ID, e.AccountID, e.Amount.Minor(), string(e.Amount.Currency())); err != nil {
			return err
		}
	}
	return tx.Commit()
}

const txCols = `id, date, kind, description, category_id, idempotency_key, source, voided_at, void_reason, created_at`

func (s *Store) loadEntries(ctx context.Context, recs []Record) error {
	idx := map[string]int{}
	for i, r := range recs {
		idx[r.ID] = i
	}
	rows, err := s.db.QueryContext(ctx, `SELECT transaction_id, account_id, amount, currency FROM entries ORDER BY id`)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var tid, acc, cur string
		var amt int64
		if err := rows.Scan(&tid, &acc, &amt, &cur); err != nil {
			return err
		}
		if i, ok := idx[tid]; ok {
			recs[i].Entries = append(recs[i].Entries, ledger.Entry{AccountID: acc, Amount: money.FromMinor(amt, money.Currency(cur))})
		}
	}
	return rows.Err()
}

func scanRecord(r scanner) (Record, error) {
	var rec Record
	var date, kind, created string
	var cat, voidedAt, reason sql.NullString
	if err := r.Scan(&rec.ID, &date, &kind, &rec.Description, &cat, &rec.Key, &rec.Source, &voidedAt, &reason, &created); err != nil {
		return Record{}, err
	}
	d, err := ledger.ParseDate(date)
	if err != nil {
		return Record{}, err
	}
	rec.Date, rec.Kind, rec.Category = d, ledger.Kind(kind), cat.String
	if rec.CreatedAt, err = time.Parse(time.RFC3339Nano, created); err != nil {
		return Record{}, err
	}
	if voidedAt.Valid {
		if rec.VoidedAt, err = time.Parse(time.RFC3339Nano, voidedAt.String); err != nil {
			return Record{}, err
		}
		rec.VoidReason = reason.String
	}
	return rec, nil
}

func (s *Store) records(ctx context.Context, where string, args ...any) ([]Record, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+txCols+` FROM transactions `+where+` ORDER BY date, seq`, args...)
	if err != nil {
		return nil, err
	}
	var out []Record
	for rows.Next() {
		r, err := scanRecord(rows)
		if err != nil {
			_ = rows.Close()
			return nil, err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := s.loadEntries(ctx, out); err != nil {
		return nil, err
	}
	return out, nil
}

// Transactions lists every transaction (voided ones included) by date, then creation.
func (s *Store) Transactions(ctx context.Context) ([]Record, error) {
	return s.records(ctx, "")
}

// Transaction returns one transaction by id.
func (s *Store) Transaction(ctx context.Context, id string) (Record, error) {
	return s.one(ctx, "WHERE id = ?", id)
}

// TransactionByKey returns the transaction stored under an idempotency key.
func (s *Store) TransactionByKey(ctx context.Context, key string) (Record, error) {
	return s.one(ctx, "WHERE idempotency_key = ?", key)
}

func (s *Store) one(ctx context.Context, where string, arg any) (Record, error) {
	recs, err := s.records(ctx, where, arg)
	if err != nil {
		return Record{}, err
	}
	if len(recs) == 0 {
		return Record{}, fmt.Errorf("%w: transaction (%v)", ErrNotFound, arg)
	}
	return recs[0], nil
}

// VoidTransaction marks a transaction voided; the row and entries stay.
func (s *Store) VoidTransaction(ctx context.Context, id, reason string, at time.Time) error {
	rec, err := s.Transaction(ctx, id)
	if err != nil {
		return err
	}
	v, err := rec.Void(reason, at)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE transactions SET voided_at = ?, void_reason = ? WHERE id = ? AND voided_at IS NULL`,
		v.VoidedAt.UTC().Format(time.RFC3339Nano), v.VoidReason, id)
	return err
}

// AddAllowanceRule stores a rule and closes the open one the day before it
// starts. A rule must start after the open rule's start.
func (s *Store) AddAllowanceRule(ctx context.Context, r ledger.AllowanceRule) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var id int64
	var startsOn string
	err = tx.QueryRowContext(ctx, `SELECT id, starts_on FROM allowance_rules WHERE ends_on IS NULL`).Scan(&id, &startsOn)
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return err
	default:
		if startsOn >= r.StartsOn.String() { // ISO dates compare as text
			return fmt.Errorf("%w: new allowance must start after the current one (%s)", ledger.ErrInvalid, startsOn)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE allowance_rules SET ends_on = ? WHERE id = ?`, r.StartsOn.AddDays(-1).String(), id); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO allowance_rules (amount, currency, week_start_day, starts_on) VALUES (?,?,?,?)`,
		r.Amount.Minor(), string(r.Amount.Currency()), int(r.WeekStart), r.StartsOn.String()); err != nil {
		return err
	}
	return tx.Commit()
}

// AllowanceRules lists every rule, oldest first.
func (s *Store) AllowanceRules(ctx context.Context) ([]ledger.AllowanceRule, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT amount, currency, week_start_day, starts_on, ends_on FROM allowance_rules ORDER BY starts_on`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []ledger.AllowanceRule
	for rows.Next() {
		var minor int64
		var cur, starts string
		var day int
		var ends sql.NullString
		if err := rows.Scan(&minor, &cur, &day, &starts, &ends); err != nil {
			return nil, err
		}
		r := ledger.AllowanceRule{Amount: money.FromMinor(minor, money.Currency(cur)), WeekStart: time.Weekday(day)}
		if r.StartsOn, err = ledger.ParseDate(starts); err != nil {
			return nil, err
		}
		if ends.Valid {
			if r.EndsOn, err = ledger.ParseDate(ends.String); err != nil {
				return nil, err
			}
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// IsEmpty reports whether the database holds no accounts, categories,
// transactions or allowance rules.
func (s *Store) IsEmpty(ctx context.Context) (bool, error) {
	for _, table := range []string{"accounts", "categories", "transactions", "allowance_rules"} {
		var n int
		if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM `+table).Scan(&n); err != nil {
			return false, err
		}
		if n > 0 {
			return false, nil
		}
	}
	return true, nil
}
