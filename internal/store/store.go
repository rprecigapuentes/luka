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
type Store struct {
	db *sql.DB
	// migrateHook injects failures after migration phases in package tests.
	migrateHook func(context.Context, *sql.Tx, string) error
}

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

func (s *Store) apply(ctx context.Context, version int, script string) (err error) {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, conn.Close()) }()
	if version == 4 || version == 8 {
		if _, err = conn.ExecContext(ctx, `PRAGMA foreign_keys=OFF`); err != nil {
			return err
		}
		defer func() {
			_, restoreErr := conn.ExecContext(context.Background(), `PRAGMA foreign_keys=ON`)
			err = errors.Join(err, restoreErr)
		}()
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	// Phase boundaries are part of the rebuild's failure-injection contract.
	var part strings.Builder
	for _, line := range strings.Split(script, "\n") {
		if strings.HasPrefix(line, "-- phase: ") {
			if _, err = tx.ExecContext(ctx, part.String()); err != nil {
				return err
			}
			part.Reset()
			if s.migrateHook != nil {
				if err = s.migrateHook(ctx, tx, strings.TrimPrefix(line, "-- phase: ")); err != nil {
					return err
				}
			}
		} else {
			part.WriteString(line)
			part.WriteByte('\n')
		}
	}
	if _, err = tx.ExecContext(ctx, part.String()); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE schema_meta SET version = ?`, version); err != nil {
		return err
	}
	if version >= 4 {
		rows, e := tx.QueryContext(ctx, `PRAGMA foreign_key_check`)
		if e != nil {
			return e
		}
		violated := rows.Next()
		e = rows.Err()
		closeErr := rows.Close()
		if e != nil || closeErr != nil {
			return errors.Join(e, closeErr)
		}
		if violated {
			return errors.New("store: migration foreign_key_check failed")
		}
	}
	return tx.Commit()
}

// BumpRevision advances the global revision inside the caller's write transaction.
// The caller stamps changed rows and commits or rolls back that same transaction.
func (s *Store) BumpRevision(ctx context.Context, tx *sql.Tx) (int64, error) {
	var rev int64
	err := tx.QueryRowContext(ctx, `UPDATE schema_meta SET revision=revision+1 RETURNING revision`).Scan(&rev)
	return rev, err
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
	if err := insertTransaction(ctx, tx, t, key, source, createdAt); err != nil {
		return err
	}
	return tx.Commit()
}

// dbtx is what *sql.DB and *sql.Tx share, so one body serves both.
type dbtx interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// insertTransaction writes a transaction and its entries through q; the caller
// owns the SQL transaction.
func insertTransaction(ctx context.Context, q dbtx, t ledger.Transaction, key, source string, createdAt time.Time) error {
	var cat any
	if t.Kind != ledger.Transfer && t.Category != "" {
		cat = t.Category
	}
	_, err := q.ExecContext(ctx,
		`INSERT INTO transactions (id, date, kind, description, idempotency_key, source, created_at, updated_at)
		 VALUES (?,?,?,?,?,?,?,?)`,
		t.ID, t.Date.String(), string(t.Kind), t.Description, key, source, createdAt.UTC().Format(time.RFC3339Nano), createdAt.UTC().Format(time.RFC3339Nano))
	if isUnique(err) {
		return fmt.Errorf("%w: transaction %s or key %q", ErrExists, t.ID, key)
	}
	if err != nil {
		return err
	}
	for _, e := range t.Entries {
		if _, err := q.ExecContext(ctx,
			`INSERT INTO entries (transaction_id, account_id, amount, currency, category_id) VALUES (?,?,?,?,?)`,
			t.ID, e.AccountID, e.Amount.Minor(), string(e.Amount.Currency()), cat); err != nil {
			return err
		}
	}
	return nil
}

const txCols = `id, date, kind, description, (SELECT e.category_id FROM entries e WHERE e.transaction_id=transactions.id ORDER BY e.id LIMIT 1), idempotency_key, source, voided_at, void_reason, created_at`

func (s *Store) loadEntries(ctx context.Context, recs []Record) error {
	return loadEntriesFrom(ctx, s.db, recs)
}

func loadEntriesFrom(ctx context.Context, q dbtx, recs []Record) error {
	idx := map[string]int{}
	for i, r := range recs {
		idx[r.ID] = i
	}
	rows, err := q.QueryContext(ctx, `SELECT transaction_id, account_id, amount, currency FROM entries ORDER BY id`)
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
	return recordsFrom(ctx, s.db, where, args...)
}

func recordsFrom(ctx context.Context, q dbtx, where string, args ...any) ([]Record, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+txCols+` FROM transactions `+where+` ORDER BY date, seq`, args...)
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
	if err := loadEntriesFrom(ctx, q, out); err != nil {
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
	return oneFrom(ctx, s.db, where, arg)
}

func oneFrom(ctx context.Context, q dbtx, where string, arg any) (Record, error) {
	recs, err := recordsFrom(ctx, q, where, arg)
	if err != nil {
		return Record{}, err
	}
	if len(recs) == 0 {
		return Record{}, fmt.Errorf("%w: transaction (%v)", ErrNotFound, arg)
	}
	return recs[0], nil
}

// ErrLinkedToPayment means a transaction is linked to a non-voided obligation
// payment and can only be voided by voiding that payment.
var ErrLinkedToPayment = errors.New("store: transaction is linked to an obligation payment")

// VoidTransaction marks a transaction voided; the row and entries stay. It
// refuses (ErrLinkedToPayment) a transaction linked to a non-voided obligation
// payment; the check and the void share one SQL transaction.
func (s *Store) VoidTransaction(ctx context.Context, id, reason string, at time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	rec, err := oneFrom(ctx, tx, "WHERE id = ?", id)
	if err != nil {
		return err
	}
	if _, err := rec.Void(reason, at); err != nil {
		return err
	}
	var linked int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM obligation_payments WHERE transaction_id = ? AND voided_at IS NULL`, id).Scan(&linked); err != nil {
		return err
	}
	if linked > 0 {
		return fmt.Errorf("%w: %s", ErrLinkedToPayment, id)
	}
	for _, c := range []struct {
		q   string
		err error
	}{
		{`SELECT count(*) FROM debt_events WHERE voided_at IS NULL AND (principal_tx_id = ?1 OR cost_tx_id = ?1)`, ErrLinkedToDebtEvent},
		{`SELECT count(*) FROM debts WHERE voided_at IS NULL AND origination_tx_id = ?1`, ErrLinkedToDebtOrigin},
		{`SELECT count(*) FROM debts WHERE voided_at IS NULL AND purchase_transaction_id = ?1`, ErrLinkedToPlanPurchase},
	} {
		var n int
		if err := tx.QueryRowContext(ctx, c.q, id).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return fmt.Errorf("%w: %s", c.err, id)
		}
	}
	if err := voidTransaction(ctx, tx, rec, reason, at); err != nil {
		return err
	}
	return tx.Commit()
}

func voidTransaction(ctx context.Context, q dbtx, rec Record, reason string, at time.Time) error {
	v, err := rec.Void(reason, at)
	if err != nil {
		return err
	}
	_, err = q.ExecContext(ctx, `UPDATE transactions SET voided_at = ?, void_reason = ? WHERE id = ? AND voided_at IS NULL`,
		v.VoidedAt.UTC().Format(time.RFC3339Nano), v.VoidReason, rec.ID)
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

// Snapshot contains the portable ledger state. Authentication and request state
// are deliberately absent; it is read in one SQL transaction.
type Snapshot struct {
	Revision int64
	Baseline int64
	Tables   map[string][]map[string]any
}

var snapshotTables = []string{"accounts", "categories", "import_batches", "transactions", "entries", "allowance_rules", "balance_assertions", "changes", "obligations", "obligation_payments", "counterparties", "debts", "debt_events"}

// Snapshot reads every stored field of the exportable tables consistently.
func (s *Store) Snapshot(ctx context.Context) (Snapshot, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Snapshot{}, err
	}
	defer func() { _ = tx.Rollback() }()
	out := Snapshot{Tables: map[string][]map[string]any{}}
	if err := tx.QueryRowContext(ctx, `SELECT revision,baseline FROM schema_meta`).Scan(&out.Revision, &out.Baseline); err != nil {
		return Snapshot{}, err
	}
	for _, name := range snapshotTables {
		rows, err := tx.QueryContext(ctx, "SELECT * FROM "+name+" ORDER BY rowid")
		if err != nil {
			return Snapshot{}, err
		}
		cols, err := rows.Columns()
		if err != nil {
			_ = rows.Close()
			return Snapshot{}, err
		}
		out.Tables[name] = []map[string]any{}
		for rows.Next() {
			vs := make([]any, len(cols))
			ps := make([]any, len(cols))
			for i := range vs {
				ps[i] = &vs[i]
			}
			if err := rows.Scan(ps...); err != nil {
				_ = rows.Close()
				return Snapshot{}, err
			}
			row := map[string]any{}
			for i, col := range cols {
				row[col] = vs[i]
			}
			out.Tables[name] = append(out.Tables[name], row)
		}
		err = rows.Err()
		closeErr := rows.Close()
		if err != nil || closeErr != nil {
			return Snapshot{}, errors.Join(err, closeErr)
		}
	}
	if err := tx.Commit(); err != nil {
		return Snapshot{}, err
	}
	return out, nil
}

// RestoreSnapshot atomically restores a validated portable snapshot into an
// empty ledger, preserving row identifiers, revisions and historical fields.
func (s *Store) RestoreSnapshot(ctx context.Context, data Snapshot) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `PRAGMA defer_foreign_keys=ON`); err != nil {
		return err
	}
	if data.Baseline < 1 || data.Revision < data.Baseline {
		return errors.New("store: invalid snapshot revision or baseline")
	}
	maxRev := data.Revision
	for _, name := range snapshotTables {
		var count int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM "+name).Scan(&count); err != nil {
			return err
		}
		if count != 0 {
			return errors.New("store: import needs an empty database")
		}
	}
	for _, name := range snapshotTables {
		rows, ok := data.Tables[name]
		if !ok {
			return fmt.Errorf("store: missing snapshot table %s", name)
		}
		// Obtain trusted column names from SQLite, never interpolate input keys.
		schema, err := tx.QueryContext(ctx, "SELECT * FROM "+name+" LIMIT 0")
		if err != nil {
			return err
		}
		cols, err := schema.Columns()
		_ = schema.Close()
		if err != nil {
			return err
		}
		allowed := map[string]bool{}
		for _, col := range cols {
			allowed[col] = true
		}
		for _, row := range rows {
			for key := range row {
				if !allowed[key] {
					return fmt.Errorf("store: unknown %s field %s", name, key)
				}
			}
			names := []string{}
			args := []any{}
			marks := []string{}
			for _, col := range cols {
				if val, ok := row[col]; ok {
					names = append(names, col)
					args = append(args, val)
					marks = append(marks, "?")
				}
			}
			if len(names) == 0 {
				return fmt.Errorf("store: empty %s row", name)
			}
			if rev, ok := row["rev"].(int64); ok && rev > maxRev {
				maxRev = rev
			}
			if _, err := tx.ExecContext(ctx, "INSERT INTO "+name+" ("+strings.Join(names, ",")+") VALUES ("+strings.Join(marks, ",")+")", args...); err != nil {
				return fmt.Errorf("store: restore %s: %w", name, err)
			}
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE schema_meta SET revision=?,baseline=?`, maxRev, data.Baseline); err != nil {
		return err
	}
	return tx.Commit()
}
