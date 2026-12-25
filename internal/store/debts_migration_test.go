package store

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/rprecigapuentes/luka/internal/ledger"
	"github.com/rprecigapuentes/luka/internal/money"
)

// The tests of DB-T3 at the store level: migration 0008 (R19.1-R19.9). Every
// value is synthetic. The version-7 database is built in code from the real
// scripts 0001 to 0007; there is no fixture file.

// debtPhases are the phase markers (`-- phase: <name>`) migration 0008 must
// carry, so failure can be injected after each of them (R19.3): the rebuilt
// accounts table, each new table, then the indexes.
var debtPhases = []string{"accounts", "counterparties", "debts", "debt_events", "indexes"}

var newDebtTables = []string{"counterparties", "debts", "debt_events"}

func isNewDebtTable(name string) bool {
	for _, n := range newDebtTables {
		if n == name {
			return true
		}
	}
	return false
}

// v7 is a version-7 database (every migration but 0008 applied) with the
// synthetic rows of the version-4 fixture and three api_tokens rows, opened the
// way Open does (foreign keys on).
func v7(t *testing.T) *Store {
	t.Helper()
	s := v6(t)
	body, err := migrationFS.ReadFile("migrations/0007_backup_acks.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.apply(context.Background(), 7, string(body)); err != nil {
		t.Fatal(err)
	}
	if got := scalar(t, s, "SELECT version FROM schema_meta"); got != int64(7) {
		t.Fatalf("fixture version=%v, want 7", got)
	}
	return s
}

// v7Rich adds rows that exercise every foreign key into accounts and every
// column of the accounts table: archived and revised accounts, a loan account
// with entries, an assertion and an obligation pointing at it.
func v7Rich(t *testing.T) *Store {
	t.Helper()
	s := v7(t)
	mustSQL(t, s.db, `INSERT INTO accounts(id,name,kind,currency,opening,opening_date,archived_at,rev,updated_at) VALUES
  ('sv','Synthetic savings','savings','USD',250000,'2026-11-01','2026-12-10T09:00:00Z',5,'2026-12-10T09:00:00.000Z'),
  ('ln','Synthetic loan account','loan','COP',-5000000,'2026-11-15',NULL,7,'2026-12-12T09:00:00.000Z');
 INSERT INTO transactions(id,date,kind,description,idempotency_key,source,created_at) VALUES
  ('pay','2026-12-12','transfer','Synthetic payment','k-pay','mcp','2026-12-12T10:00:00Z');
 INSERT INTO entries(transaction_id,account_id,amount,currency) VALUES ('pay','a',-30000,'COP'),('pay','ln',30000,'COP');
 INSERT INTO balance_assertions(account_id,on_date,amount,created_at,rev) VALUES ('ln','2026-12-12',-4970000,'2026-12-13T10:00:00Z',9);
 INSERT INTO obligations(id,kind,name,amount,amount_kind,currency,account_id,frequency,interval_n,due_day,starts_on,created_at,source) VALUES
  ('o1','recurring','Synthetic rent',90000,'fixed','COP','ln','monthly',1,5,'2026-12-01','2026-12-12T10:00:00Z','mcp')`)
	return s
}

// debtState reads every row of every table except the new ones and the
// schema version, as sorted strings, so a table rebuild that keeps the values
// compares equal whatever the physical order or column order.
func debtState(t *testing.T, s *Store) map[string][]string {
	t.Helper()
	rows, err := s.db.Query(`SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		names = append(names, n)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	_ = rows.Close()
	out := map[string][]string{}
	for _, name := range names {
		if isNewDebtTable(name) {
			continue
		}
		r, err := s.db.Query("SELECT * FROM " + name)
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := r.Columns()
		out[name] = []string{}
		for r.Next() {
			vs := make([]any, len(cols))
			ps := make([]any, len(cols))
			for i := range vs {
				ps[i] = &vs[i]
			}
			if err := r.Scan(ps...); err != nil {
				t.Fatal(err)
			}
			var parts []string
			for i, c := range cols {
				if name == "schema_meta" && c == "version" {
					continue
				}
				parts = append(parts, fmt.Sprintf("%s=%T:%v", c, vs[i], vs[i]))
			}
			sort.Strings(parts)
			out[name] = append(out[name], strings.Join(parts, "|"))
		}
		if err := r.Err(); err != nil {
			t.Fatal(err)
		}
		_ = r.Close()
		sort.Strings(out[name])
	}
	return out
}

// schemaSQL lists every schema object with its SQL text, to prove a rolled
// back migration left the old definitions (the old accounts check included).
func schemaSQL(t *testing.T, s *Store) []string {
	t.Helper()
	rows, err := s.db.Query(`SELECT type || ':' || name || ':' || tbl_name || ':' || coalesce(sql,'') FROM sqlite_master ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		out = append(out, n)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func fkViolations(t *testing.T, s *Store) int {
	t.Helper()
	rows, err := s.db.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	n := 0
	for rows.Next() {
		n++
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return n
}

func wantFKOn(t *testing.T, s *Store, when string) {
	t.Helper()
	if got := scalar(t, s, "PRAGMA foreign_keys"); got != int64(1) {
		t.Fatalf("foreign keys=%v %s, want 1", got, when)
	}
}

func wantNoDebtTables(t *testing.T, s *Store) {
	t.Helper()
	for _, name := range newDebtTables {
		if tableExists(t, s, name) {
			t.Errorf("table %s exists", name)
		}
	}
	if got := scalar(t, s, "SELECT count(*) FROM sqlite_master WHERE tbl_name IN ('counterparties','debts','debt_events')"); got != int64(0) {
		t.Errorf("%v objects of the new tables exist", got)
	}
}

func rejectsReceivable(t *testing.T, s *Store) {
	t.Helper()
	if _, err := s.db.Exec(`INSERT INTO accounts(id,name,kind,currency,opening,opening_date) VALUES ('probe','Probe','receivable','COP',0,'2026-12-01')`); err == nil {
		mustSQL(t, s.db, `DELETE FROM accounts WHERE id='probe'`)
		t.Fatal("the accounts table accepts the kind receivable")
	}
}

// R19.1
func TestMigrate7To8(t *testing.T) {
	t.Run("migrate", func(t *testing.T) {
		s := v7Rich(t)
		rejectsReceivable(t, s) // control: version 7 does not know the kind
		if err := s.migrate(context.Background()); err != nil {
			t.Fatal(err)
		}
		if got := scalar(t, s, "SELECT version FROM schema_meta"); got != int64(8) {
			t.Fatalf("version=%v, want 8", got)
		}
		for _, name := range newDebtTables {
			if !tableExists(t, s, name) {
				t.Fatalf("table %s missing", name)
			}
			if got := scalar(t, s, fmt.Sprintf("SELECT strict FROM pragma_table_list WHERE name='%s'", name)); got != int64(1) {
				t.Errorf("%s is not STRICT", name)
			}
			if got := scalar(t, s, "SELECT count(*) FROM "+name); got != int64(0) {
				t.Errorf("%s starts with %v rows", name, got)
			}
		}
		if n := fkViolations(t, s); n != 0 {
			t.Errorf("%d foreign key violations after the migration", n)
		}
		if got := scalar(t, s, "PRAGMA integrity_check"); got != "ok" {
			t.Errorf("integrity_check = %v", got)
		}
		wantFKOn(t, s, "after migration")
		// A second pass changes nothing.
		before := debtState(t, s)
		if err := s.migrate(context.Background()); err != nil {
			t.Fatal(err)
		}
		if got := scalar(t, s, "SELECT version FROM schema_meta"); got != int64(8) || !reflect.DeepEqual(before, debtState(t, s)) {
			t.Fatalf("a second migrate changed the database (version %v)", got)
		}
	})
	t.Run("only the new tables and their indexes are added", func(t *testing.T) {
		s := v7Rich(t)
		before := schemaObjects(t, s)
		if err := s.migrate(context.Background()); err != nil {
			t.Fatal(err)
		}
		after := schemaObjects(t, s)
		have := map[string]bool{}
		for _, o := range after {
			have[o] = true
		}
		for _, o := range before {
			if !have[o] {
				t.Errorf("object %s was lost", o)
			}
		}
		known := map[string]bool{}
		for _, o := range before {
			known[o] = true
		}
		rows, err := s.db.Query(`SELECT type || ':' || name, tbl_name FROM sqlite_master`)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var obj, tbl string
			if err := rows.Scan(&obj, &tbl); err != nil {
				t.Fatal(err)
			}
			if !known[obj] && !isNewDebtTable(tbl) {
				t.Errorf("new object %s belongs to table %s", obj, tbl)
			}
		}
	})
	t.Run("Open migrates a version-7 file and a fresh file", func(t *testing.T) {
		s := v7Rich(t)
		path := scalar(t, s, "SELECT file FROM pragma_database_list WHERE name='main'").(string)
		before := debtState(t, s)
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		o, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = o.Close() }()
		if got := scalar(t, o, "SELECT version FROM schema_meta"); got != int64(8) {
			t.Fatalf("version=%v after Open, want 8", got)
		}
		if !reflect.DeepEqual(before, debtState(t, o)) {
			t.Fatal("Open changed existing rows")
		}
		wantFKOn(t, o, "after Open")
		fresh := openMigrated(t)
		if got := scalar(t, fresh, "SELECT version FROM schema_meta"); got != int64(8) {
			t.Fatalf("fresh version=%v, want 8", got)
		}
		for _, name := range newDebtTables {
			if !tableExists(t, fresh, name) {
				t.Errorf("fresh database lacks %s", name)
			}
		}
	})
}

// R19.2
func TestMigrate5KeepsRows(t *testing.T) {
	s := v7Rich(t)
	before := debtState(t, s)
	accountColumns := columnsOf(t, s, "accounts")
	if len(before["accounts"]) != 4 || len(before["entries"]) < 6 || len(before["obligations"]) != 1 ||
		len(before["balance_assertions"]) != 2 || len(before["changes"]) != 1 || len(before["idempotency_records"]) != 1 ||
		len(before["api_tokens"]) != 3 || len(before["oauth_tokens"]) != 1 {
		t.Fatalf("fixture is thin: %v", before)
	}
	if err := s.migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := scalar(t, s, "SELECT version FROM schema_meta"); got != int64(8) {
		t.Fatalf("version=%v, want 8", got)
	}
	after := debtState(t, s)
	for name, rows := range before {
		if !reflect.DeepEqual(rows, after[name]) {
			t.Errorf("table %s changed:\nbefore %v\nafter  %v", name, rows, after[name])
		}
	}
	if len(after) != len(before) {
		t.Errorf("tables differ: before %d after %d", len(before), len(after))
	}
	if got := columnsOf(t, s, "accounts"); !reflect.DeepEqual(got, accountColumns) {
		t.Errorf("accounts columns changed: before %v after %v", accountColumns, got)
	}
}

// R19.3: failure after each phase leaves version 7 and the content unchanged,
// the old accounts definition included, and a retry succeeds.
func TestMigrate5RollsBack(t *testing.T) {
	for _, phase := range debtPhases {
		t.Run(phase, func(t *testing.T) {
			s := v7Rich(t)
			before := debtState(t, s)
			schema := schemaSQL(t, s)
			seen := false
			s.migrateHook = func(ctx context.Context, tx *sql.Tx, got string) error {
				if got != phase {
					return nil
				}
				seen = true
				_, err := tx.ExecContext(ctx, `SELECT missing_injected_function()`)
				return err
			}
			err := s.migrate(context.Background())
			if err == nil {
				t.Fatal("injected failure committed")
			}
			if !strings.Contains(err.Error(), "0008") {
				t.Errorf("error %q does not name migration 0008", err)
			}
			if !seen {
				t.Fatalf("failure hook was not reached: migration 0008 has no `-- phase: %s` marker", phase)
			}
			if got := scalar(t, s, "SELECT version FROM schema_meta"); got != int64(7) {
				t.Fatalf("version=%v, want 7", got)
			}
			wantNoDebtTables(t, s)
			if got := schemaSQL(t, s); !reflect.DeepEqual(got, schema) {
				t.Fatalf("schema changed:\nbefore %v\nafter  %v", schema, got)
			}
			if !reflect.DeepEqual(before, debtState(t, s)) {
				t.Fatal("rollback changed content")
			}
			rejectsReceivable(t, s)
			wantFKOn(t, s, "after the failure")
			if n := fkViolations(t, s); n != 0 {
				t.Errorf("%d foreign key violations after the rollback", n)
			}
			// A retry must succeed and keep every row.
			s.migrateHook = nil
			if err := s.migrate(context.Background()); err != nil {
				t.Fatal(err)
			}
			if got := scalar(t, s, "SELECT version FROM schema_meta"); got != int64(8) {
				t.Fatalf("version=%v after retry, want 8", got)
			}
			if !reflect.DeepEqual(before, debtState(t, s)) {
				t.Fatal("the retry changed content")
			}
			for _, name := range newDebtTables {
				if !tableExists(t, s, name) {
					t.Errorf("table %s missing after the retry", name)
				}
			}
		})
	}
}

// danglingRows are rows made to point at nothing before the migration runs;
// each must abort it (R19.4). They cover the children of accounts that the
// rebuild drops and recreates and the keys of the other tables.
var danglingRows = map[string]string{
	"entries.account_id":               "UPDATE entries SET account_id='missing' WHERE id=11",
	"entries.transaction_id":           "UPDATE entries SET transaction_id='missing' WHERE id=11",
	"obligations.account_id":           "UPDATE obligations SET account_id='missing' WHERE id='o1'",
	"balance_assertions.account_id":    "UPDATE balance_assertions SET account_id='missing' WHERE rowid=(SELECT min(rowid) FROM balance_assertions)",
	"transactions.external_account_id": "UPDATE transactions SET external_id='x', external_account_id='missing' WHERE id='pay'",
}

// R19.4
func TestMigrate5ForeignKeyAbort(t *testing.T) {
	for name, damage := range danglingRows {
		t.Run(name, func(t *testing.T) {
			s := v7Rich(t)
			mustSQL(t, s.db, "PRAGMA foreign_keys=OFF")
			mustSQL(t, s.db, damage)
			mustSQL(t, s.db, "PRAGMA foreign_keys=ON")
			before := debtState(t, s)
			schema := schemaSQL(t, s)
			err := s.migrate(context.Background())
			if err == nil {
				t.Fatal("foreign key violation committed")
			}
			if got := scalar(t, s, "SELECT version FROM schema_meta"); got != int64(7) {
				t.Fatalf("version=%v, want 7", got)
			}
			wantNoDebtTables(t, s)
			if got := schemaSQL(t, s); !reflect.DeepEqual(got, schema) {
				t.Fatalf("schema changed after the abort:\nbefore %v\nafter  %v", schema, got)
			}
			if !reflect.DeepEqual(before, debtState(t, s)) {
				t.Fatal("failed check changed the database")
			}
			wantFKOn(t, s, "after the abort")
			// Repairing the row lets the same store migrate.
			mustSQL(t, s.db, "PRAGMA foreign_keys=OFF")
			repair := map[string]string{
				"entries.account_id":               "UPDATE entries SET account_id='a' WHERE id=11",
				"entries.transaction_id":           "UPDATE entries SET transaction_id='expense' WHERE id=11",
				"obligations.account_id":           "UPDATE obligations SET account_id='ln' WHERE id='o1'",
				"balance_assertions.account_id":    "UPDATE balance_assertions SET account_id='a' WHERE account_id='missing'",
				"transactions.external_account_id": "UPDATE transactions SET external_id=NULL, external_account_id=NULL WHERE id='pay'",
			}[name]
			mustSQL(t, s.db, repair)
			mustSQL(t, s.db, "PRAGMA foreign_keys=ON")
			if err := s.migrate(context.Background()); err != nil {
				t.Fatalf("migration after the repair: %v", err)
			}
			if got := scalar(t, s, "SELECT version FROM schema_meta"); got != int64(8) {
				t.Fatalf("version=%v after repair, want 8", got)
			}
			wantFKOn(t, s, "after the repaired migration")
		})
	}
}

type debtFK struct{ table, from, ref, onDelete string }

func debtTableFKs(t *testing.T, s *Store) []debtFK {
	t.Helper()
	var out []debtFK
	for _, name := range newDebtTables {
		rows, err := s.db.Query(`SELECT ?, "from", "table", on_delete FROM pragma_foreign_key_list(?) ORDER BY id`, name, name)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var r debtFK
			if err := rows.Scan(&r.table, &r.from, &r.ref, &r.onDelete); err != nil {
				t.Fatal(err)
			}
			out = append(out, r)
		}
		_ = rows.Close()
	}
	return out
}

func debtFKNames(fks []debtFK) []string {
	var out []string
	for _, r := range fks {
		out = append(out, r.table+"."+r.from+"->"+r.ref)
	}
	sort.Strings(out)
	return out
}

var wantDebtFKs = []string{
	"debt_events.cost_tx_id->transactions",
	"debt_events.debt_id->debts",
	"debt_events.principal_tx_id->transactions",
	"debts.account_id->accounts",
	"debts.counterparty_id->counterparties",
	"debts.origination_tx_id->transactions",
	"debts.purchase_transaction_id->transactions",
}

func migratedDebts(t *testing.T) *Store {
	t.Helper()
	s := v7Rich(t)
	if err := s.migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	return s
}

// R19.5: the key column leads a plain (non-partial) index, so deleting a
// parent row does not scan.
func TestMigrate5ForeignKeysIndexed(t *testing.T) {
	s := migratedDebts(t)
	fks := debtTableFKs(t, s)
	if got := debtFKNames(fks); !reflect.DeepEqual(got, wantDebtFKs) {
		t.Fatalf("foreign keys=%v, want %v", got, wantDebtFKs)
	}
	for _, fk := range fks {
		var n int
		if err := s.db.QueryRow(`SELECT count(*) FROM pragma_index_list(?) l JOIN pragma_index_info(l.name) i WHERE i.seqno=0 AND i.name=? AND l.partial=0`, fk.table, fk.from).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			t.Errorf("no plain index leading with %s(%s)", fk.table, fk.from)
		}
	}
	// The event history is read by debt and date.
	var n int
	if err := s.db.QueryRow(`SELECT count(*) FROM pragma_index_list('debt_events') l WHERE l.partial=0 AND
 (SELECT group_concat(name) FROM (SELECT name FROM pragma_index_info(l.name) ORDER BY seqno)) = 'debt_id,on_date'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n == 0 {
		t.Error("no index on debt_events(debt_id, on_date)")
	}
}

// R19.7
func TestMigrate5ConstraintsDeclared(t *testing.T) {
	s := migratedDebts(t)
	for _, name := range newDebtTables {
		if got := scalar(t, s, fmt.Sprintf("SELECT count(*) FROM pragma_table_info('%s') WHERE pk>0", name)); got != int64(1) {
			t.Errorf("%s has %v primary key columns, want 1", name, got)
		}
		if got := scalar(t, s, fmt.Sprintf("SELECT name || ':' || type FROM pragma_table_info('%s') WHERE pk=1", name)); got != "id:TEXT" {
			t.Errorf("%s primary key is %v, want id:TEXT", name, got)
		}
	}
	required := map[string][]string{
		"counterparties": {"name", "source", "rev"},
		"debts":          {"kind", "principal", "currency", "rate", "rate_convention", "schedule_kind", "installments", "insurance_kind", "fee_per_installment", "created_at", "source", "rev"},
		"debt_events":    {"seq", "debt_id", "kind", "on_date", "principal", "interest", "insurance", "fees", "created_at", "source", "rev"},
	}
	for table, cols := range required {
		for _, col := range cols {
			var notNull int
			if err := s.db.QueryRow(`SELECT "notnull" FROM pragma_table_info(?) WHERE name=?`, table, col).Scan(&notNull); err != nil {
				t.Errorf("%s.%s: %v", table, col, err)
				continue
			}
			if notNull != 1 {
				t.Errorf("%s.%s is nullable", table, col)
			}
		}
	}
	for _, table := range newDebtTables {
		var def any
		if err := s.db.QueryRow(`SELECT dflt_value FROM pragma_table_info(?) WHERE name='rev'`, table).Scan(&def); err != nil || def != "0" {
			t.Errorf("%s.rev default = %v (%v), want 0", table, def, err)
		}
	}
	var def any
	if err := s.db.QueryRow(`SELECT dflt_value FROM pragma_table_info('debts') WHERE name='fee_per_installment'`).Scan(&def); err != nil || def != "0" {
		t.Errorf("debts.fee_per_installment default = %v (%v), want 0", def, err)
	}
	fks := debtTableFKs(t, s)
	if got := debtFKNames(fks); !reflect.DeepEqual(got, wantDebtFKs) {
		t.Fatalf("foreign keys=%v, want %v", got, wantDebtFKs)
	}
	for _, fk := range fks {
		if fk.onDelete != "RESTRICT" {
			t.Errorf("%s.%s ON DELETE %s, want RESTRICT", fk.table, fk.from, fk.onDelete)
		}
	}
	// Behavior: the parents of live debt rows cannot be deleted. Each parent is
	// a row nothing else references, so only the debt tables can refuse.
	mustSQL(t, s.db, `INSERT INTO accounts(id,name,kind,currency,opening,opening_date) VALUES ('only-debt','Only debts','loan','COP',0,'2026-12-01');
 INSERT INTO transactions(id,date,kind,idempotency_key,source,created_at) VALUES
  ('tx-buy','2026-12-01','expense','kb','mcp','2026-12-01T10:00:00Z'),
  ('tx-orig','2026-12-01','transfer','ko','mcp','2026-12-01T10:00:00Z'),
  ('tx-prin','2026-12-01','transfer','kp','mcp','2026-12-01T10:00:00Z'),
  ('tx-cost','2026-12-01','expense','kc','mcp','2026-12-01T10:00:00Z')`)
	mustInsert(t, s, "counterparties", counterpartyRow(nil))
	mustInsert(t, s, "debts", planRow(map[string]any{"account_id": "only-debt", "purchase_transaction_id": "tx-buy"}))
	mustInsert(t, s, "debts", informalRow(map[string]any{"account_id": "a", "origination_tx_id": "tx-orig"}))
	mustInsert(t, s, "debt_events", eventRow(map[string]any{"debt_id": "d-plan", "principal_tx_id": "tx-prin", "cost_tx_id": "tx-cost"}))
	for _, q := range []string{
		"DELETE FROM accounts WHERE id='only-debt'",
		"DELETE FROM counterparties WHERE id='cp1'",
		"DELETE FROM transactions WHERE id='tx-buy'",
		"DELETE FROM transactions WHERE id='tx-orig'",
		"DELETE FROM transactions WHERE id='tx-prin'",
		"DELETE FROM transactions WHERE id='tx-cost'",
		"DELETE FROM debts WHERE id='d-plan'",
	} {
		if _, err := s.db.Exec(q); err == nil {
			t.Errorf("%s succeeded, want a foreign key failure", q)
		}
	}
	if got := scalar(t, s, "SELECT count(*) FROM debts"); got != int64(2) {
		t.Errorf("%v debts left, want 2", got)
	}
}

// R19.8: foreign keys read 1 on the same store after success and after every
// injected failure, because the rebuild of accounts runs with them off.
func TestMigrate5ForeignKeysRestored(t *testing.T) {
	enforced := func(t *testing.T, s *Store) {
		t.Helper()
		wantFKOn(t, s, "")
		if _, err := s.db.Exec("INSERT INTO entries(transaction_id,account_id,amount,currency) VALUES ('ghost','ghost',1,'COP')"); err == nil {
			t.Fatal("the store accepted an orphan entry: foreign keys are not enforced")
		}
	}
	t.Run("success", func(t *testing.T) {
		s := v7Rich(t)
		if err := s.migrate(context.Background()); err != nil {
			t.Fatal(err)
		}
		enforced(t, s)
	})
	for _, phase := range debtPhases {
		t.Run("failure after "+phase, func(t *testing.T) {
			s := v7Rich(t)
			seen := false
			s.migrateHook = func(ctx context.Context, tx *sql.Tx, got string) error {
				if got != phase {
					return nil
				}
				seen = true
				return fmt.Errorf("injected failure after %s", phase)
			}
			if err := s.migrate(context.Background()); err == nil {
				t.Fatal("injected failure committed")
			}
			if !seen {
				t.Fatalf("migration 0008 has no `-- phase: %s` marker", phase)
			}
			enforced(t, s)
		})
	}
	t.Run("foreign key check abort", func(t *testing.T) {
		s := v7Rich(t)
		mustSQL(t, s.db, "PRAGMA foreign_keys=OFF")
		mustSQL(t, s.db, danglingRows["entries.account_id"])
		mustSQL(t, s.db, "PRAGMA foreign_keys=ON")
		if err := s.migrate(context.Background()); err == nil {
			t.Fatal("foreign key violation committed")
		}
		enforced(t, s)
	})
}

// R19.9
func TestMigrate5AccountKinds(t *testing.T) {
	ctx := context.Background()
	s := v7Rich(t)
	rejectsReceivable(t, s)
	figures := func() map[string]string {
		accs, err := s.Accounts(ctx)
		if err != nil {
			t.Fatal(err)
		}
		recs, err := s.Transactions(ctx)
		if err != nil {
			t.Fatal(err)
		}
		txs := make([]ledger.Transaction, len(recs))
		for i, r := range recs {
			txs[i] = r.Transaction
		}
		out := map[string]string{}
		for _, a := range accs {
			bal, err := ledger.Balance(a, txs)
			if err != nil {
				t.Fatal(err)
			}
			out[a.ID] = fmt.Sprintf("%s|%s|%s|%s|%s|%s", a.Name, a.Kind, a.Currency(), a.Opening, a.OpeningDate, bal)
		}
		return out
	}
	before := figures()
	if len(before) != 4 {
		t.Fatalf("fixture has %d accounts, want 4: %v", len(before), before)
	}
	if err := s.migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if after := figures(); !reflect.DeepEqual(before, after) {
		t.Fatalf("accounts changed:\nbefore %v\nafter  %v", before, after)
	}
	if got := scalar(t, s, "SELECT count(*) FROM sqlite_master WHERE sql LIKE '%accounts_new%' OR sql LIKE '%accounts_old%'"); got != int64(0) {
		t.Errorf("%v schema objects still mention a temporary accounts table", got)
	}
	// All six kinds are accepted, in every currency, and nothing else is.
	zero := func(c money.Currency) money.Amount { return money.FromMinor(0, c) }
	date, err := ledger.ParseDate("2026-12-01")
	if err != nil {
		t.Fatal(err)
	}
	kinds := []ledger.AccountKind{ledger.Savings, ledger.Cash, ledger.CreditCard, ledger.Loan, ledger.Receivable, ledger.Payable}
	for _, cur := range []money.Currency{money.COP, money.USD, money.EUR} {
		for _, kind := range kinds {
			a := ledger.Account{ID: fmt.Sprintf("new-%s-%s", kind, cur), Name: string(kind), Kind: kind, Opening: zero(cur), OpeningDate: date}
			if err := s.AddAccount(ctx, a); err != nil {
				t.Errorf("kind %s in %s rejected: %v", kind, cur, err)
				continue
			}
			got, err := s.Account(ctx, a.ID)
			if err != nil || got.Kind != kind || got.Currency() != cur {
				t.Errorf("read back %s: %+v, %v", a.ID, got, err)
			}
		}
	}
	for _, bad := range []string{"checking", "", "Receivable", "payables"} {
		if _, err := s.db.Exec(`INSERT INTO accounts(id,name,kind,currency,opening,opening_date) VALUES ('bad','Bad',?,'COP',0,'2026-12-01')`, bad); err == nil {
			t.Errorf("kind %q accepted", bad)
			mustSQL(t, s.db, `DELETE FROM accounts WHERE id='bad'`)
		}
	}
	// The new accounts work as parents of entries: a lending moves money in.
	lend := ledger.Transaction{ID: "lend", Date: date, Kind: ledger.Transfer, Entries: []ledger.Entry{
		{AccountID: "a", Amount: money.FromMinor(-5000, money.COP)},
		{AccountID: "new-receivable-COP", Amount: money.FromMinor(5000, money.COP)},
	}}
	if err := s.AddTransaction(ctx, lend, "k-lend", "mcp", time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	if n := fkViolations(t, s); n != 0 {
		t.Errorf("%d foreign key violations after use", n)
	}
	// Orphans are still refused: the children still point at `accounts`.
	if _, err := s.db.Exec("INSERT INTO entries(transaction_id,account_id,amount,currency) VALUES ('lend','ghost',1,'COP')"); err == nil {
		t.Error("an entry for an unknown account was accepted")
	}
}

type figuresResult struct {
	Balances map[string]string
	Totals   map[money.Currency]ledger.Total
	Weeks    []ledger.AllowanceReport
}

// R19.6
func TestMigrate7SameFigures(t *testing.T) {
	s := v7(t)
	ctx := context.Background()
	figures := func() figuresResult {
		accs, err := s.Accounts(ctx)
		if err != nil {
			t.Fatal(err)
		}
		rs, err := s.Transactions(ctx)
		if err != nil {
			t.Fatal(err)
		}
		txs := make([]ledger.Transaction, len(rs))
		for i, r := range rs {
			txs[i] = r.Transaction
		}
		balances := map[string]string{}
		for _, acc := range accs {
			bal, err := ledger.Balance(acc, txs)
			if err != nil {
				t.Fatal(err)
			}
			balances[acc.ID] = bal.String()
		}
		from, _ := ledger.ParseDate("2026-12-01")
		to, _ := ledger.ParseDate("2026-12-31")
		totals, err := ledger.Totals(txs, from, to)
		if err != nil {
			t.Fatal(err)
		}
		rules, err := s.AllowanceRules(ctx)
		if err != nil {
			t.Fatal(err)
		}
		weeks := []ledger.AllowanceReport{}
		for _, date := range []string{"2026-12-22", "2026-12-29"} {
			d, _ := ledger.ParseDate(date)
			week, err := ledger.Allowance(rules[0], txs, func(c string) bool { return c == "food" }, d)
			if err != nil {
				t.Fatal(err)
			}
			weeks = append(weeks, week)
		}
		if balances["a"] != "1060.00" || balances["b"] != "10.00" || totals[money.COP].Income.String() != "90.00" || totals[money.COP].Expense.String() != "20.00" || weeks[0].Spent.String() != "20.00" {
			t.Fatalf("unexpected figures: %v %v %v", balances, totals, weeks)
		}
		return figuresResult{balances, totals, weeks}
	}
	before := figures()
	if err := s.migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if got := scalar(t, s, "SELECT version FROM schema_meta"); got != int64(8) {
		t.Fatalf("version=%v, want 8", got)
	}
	if after := figures(); !reflect.DeepEqual(before, after) {
		t.Fatalf("figures changed: %v / %v", before, after)
	}
}

// Valid rows for the new tables, with overrides; a nil override stores NULL.

func withOverrides(row, over map[string]any) map[string]any {
	for k, v := range over {
		row[k] = v
	}
	return row
}

func counterpartyRow(over map[string]any) map[string]any {
	return withOverrides(map[string]any{"id": "cp1", "name": "Synthetic Friend", "source": "mcp", "rev": 0}, over)
}

func loanRow(over map[string]any) map[string]any {
	return withOverrides(map[string]any{
		"id": "d-loan", "kind": "loan", "account_id": "ln", "principal": 120000000, "currency": "COP",
		"rate": "28.5", "rate_convention": "ea", "schedule_kind": "french", "installments": 12,
		"first_due_date": "2027-01-15", "due_day": 15, "insurance_kind": "none", "fee_per_installment": 0,
		"created_at": "2026-12-22T10:00:00Z", "source": "mcp", "rev": 0,
	}, over)
}

func planRow(over map[string]any) map[string]any {
	return withOverrides(map[string]any{
		"id": "d-plan", "kind": "card_plan", "account_id": "b", "purchase_transaction_id": "expense",
		"principal": 9000000, "currency": "COP", "rate": "0", "rate_convention": "em", "schedule_kind": "french",
		"installments": 6, "first_due_date": "2027-01-31", "due_day": 31, "insurance_kind": "none", "fee_per_installment": 0,
		"created_at": "2026-12-22T10:00:00Z", "source": "mcp", "rev": 0,
	}, over)
}

func informalRow(over map[string]any) map[string]any {
	return withOverrides(map[string]any{
		"id": "d-inf", "kind": "informal", "account_id": "a", "counterparty_id": "cp1", "direction": "owed_to_me",
		"origination_tx_id": "income", "opened_on": "2026-12-01",
		"principal": 5000000, "currency": "COP", "rate": "0", "rate_convention": "em", "schedule_kind": "french",
		"installments": 1, "insurance_kind": "none", "fee_per_installment": 0,
		"created_at": "2026-12-01T10:00:00Z", "source": "mcp", "rev": 0,
	}, over)
}

func eventRow(over map[string]any) map[string]any {
	return withOverrides(map[string]any{
		"id": "e1", "seq": 1, "debt_id": "d-loan", "kind": "payment", "on_date": "2027-01-15",
		"principal": 7000000, "interest": 3000000, "insurance": 3550, "fees": 150000,
		"created_at": "2027-01-15T10:00:00Z", "source": "mcp", "rev": 0,
	}, over)
}

// resetDebts empties the debt tables (counterparty cp1 stays) so each case
// starts from the same state.
func resetDebts(t *testing.T, s *Store) {
	t.Helper()
	mustSQL(t, s.db, "DELETE FROM debt_events")
	mustSQL(t, s.db, "DELETE FROM debts")
}

func debtCase(t *testing.T, s *Store, table string, row map[string]any, ok bool, why string, parents ...map[string]any) {
	t.Helper()
	resetDebts(t, s)
	for _, p := range parents {
		mustInsert(t, s, "debts", p)
	}
	err := insert(s, table, row)
	if ok && err != nil {
		t.Errorf("%s: valid row rejected: %v", why, err)
	}
	if !ok && err == nil {
		t.Errorf("%s: invalid row accepted", why)
	}
}

// The CHECK constraints of the design's "Constraints (R19.7)" paragraph and
// of the table definitions, one by one.
func TestDebtTableChecks(t *testing.T) {
	s := migratedDebts(t)
	mustInsert(t, s, "counterparties", counterpartyRow(nil))
	voided := map[string]any{"voided_at": "2026-12-23T10:00:00Z", "void_reason": "typo", "voided_source": "mcp"}

	valid := map[string]map[string]any{
		"loan":                    loanRow(nil),
		"loan with fixed insur.":  loanRow(map[string]any{"insurance_kind": "fixed", "insurance_fixed": 3550, "fee_per_installment": 150000}),
		"loan with per mille":     loanRow(map[string]any{"insurance_kind": "per_mille_balance", "insurance_per_mille": "0.5"}),
		"constant principal":      loanRow(map[string]any{"schedule_kind": "constant_principal"}),
		"600 installments":        loanRow(map[string]any{"installments": 600}),
		"card plan":               planRow(nil),
		"informal":                informalRow(nil),
		"informal i_owe":          informalRow(map[string]any{"direction": "i_owe"}),
		"voided informal":         informalRow(voided),
		"closed informal":         informalRow(map[string]any{"closed_on": "2026-12-20"}),
		"usd and eur":             loanRow(map[string]any{"currency": "USD"}),
		"name and notes":          loanRow(map[string]any{"name": "Synthetic", "notes": "Synthetic note"}),
		"rate with 40 characters": loanRow(map[string]any{"rate": strings.Repeat("1", 40)}),
		"due day 1":               loanRow(map[string]any{"due_day": 1}),
		"em convention and nmv":   loanRow(map[string]any{"rate_convention": "nmv"}),
		"voided loan":             loanRow(voided),
		"voided card plan":        planRow(voided),
	}
	for why, row := range valid {
		debtCase(t, s, "debts", row, true, why)
	}

	invalid := map[string]map[string]any{
		"currency outside the set":        loanRow(map[string]any{"currency": "GBP"}),
		"principal zero":                  loanRow(map[string]any{"principal": 0}),
		"principal negative":              loanRow(map[string]any{"principal": -1}),
		"installments zero":               loanRow(map[string]any{"installments": 0}),
		"installments 601":                loanRow(map[string]any{"installments": 601}),
		"due day 0":                       loanRow(map[string]any{"due_day": 0}),
		"due day 32":                      loanRow(map[string]any{"due_day": 32}),
		"rate convention outside the set": loanRow(map[string]any{"rate_convention": "apr"}),
		"schedule kind outside the set":   loanRow(map[string]any{"schedule_kind": "bullet"}),
		"insurance kind outside the set":  loanRow(map[string]any{"insurance_kind": "other"}),
		"kind outside the set":            loanRow(map[string]any{"kind": "mortgage"}),
		"negative fee":                    loanRow(map[string]any{"fee_per_installment": -1}),
		"rate over 40 characters":         loanRow(map[string]any{"rate": strings.Repeat("1", 41)}),
		"per mille over 40 characters":    loanRow(map[string]any{"insurance_kind": "per_mille_balance", "insurance_per_mille": strings.Repeat("1", 41)}),
		"loan without first due date":     loanRow(map[string]any{"first_due_date": nil}),
		"loan without due day":            loanRow(map[string]any{"due_day": nil}),
		"card plan without first due":     planRow(map[string]any{"first_due_date": nil}),
		"card plan without due day":       planRow(map[string]any{"due_day": nil}),
		"card plan without purchase":      planRow(map[string]any{"purchase_transaction_id": nil}),
		"card plan without account":       planRow(map[string]any{"account_id": nil}),
		"loan without account":            loanRow(map[string]any{"account_id": nil}),
		"loan with a counterparty":        loanRow(map[string]any{"counterparty_id": "cp1"}),
		"loan with a direction":           loanRow(map[string]any{"direction": "i_owe"}),
		"loan with opened_on":             loanRow(map[string]any{"opened_on": "2026-12-01"}),
		"loan with an origination":        loanRow(map[string]any{"origination_tx_id": "income"}),
		"loan with a purchase":            loanRow(map[string]any{"purchase_transaction_id": "expense"}),
		"card plan with a counterparty":   planRow(map[string]any{"counterparty_id": "cp1"}),
		"card plan with a direction":      planRow(map[string]any{"direction": "i_owe"}),
		"informal without counterparty":   informalRow(map[string]any{"counterparty_id": nil}),
		"informal without direction":      informalRow(map[string]any{"direction": nil}),
		"direction outside the set":       informalRow(map[string]any{"direction": "sideways"}),
		"informal without opened_on":      informalRow(map[string]any{"opened_on": nil}),
		"informal without origination":    informalRow(map[string]any{"origination_tx_id": nil}),
		"informal without account":        informalRow(map[string]any{"account_id": nil}),
		"informal with a first due date":  informalRow(map[string]any{"first_due_date": "2027-01-15"}),
		"informal with a due day":         informalRow(map[string]any{"due_day": 5}),
		"informal with a purchase":        informalRow(map[string]any{"purchase_transaction_id": "expense"}),
		"void without reason":             informalRow(map[string]any{"voided_at": "2026-12-23T10:00:00Z", "voided_source": "mcp"}),
		"void with an empty reason":       informalRow(map[string]any{"voided_at": "2026-12-23T10:00:00Z", "void_reason": "", "voided_source": "mcp"}),
		"void without source":             informalRow(map[string]any{"voided_at": "2026-12-23T10:00:00Z", "void_reason": "typo"}),
		"reason without void":             informalRow(map[string]any{"void_reason": "typo"}),
		"source without void":             informalRow(map[string]any{"voided_source": "mcp"}),
		"unknown account":                 loanRow(map[string]any{"account_id": "ghost"}),
		"unknown counterparty":            informalRow(map[string]any{"counterparty_id": "ghost"}),
		"unknown purchase":                planRow(map[string]any{"purchase_transaction_id": "ghost"}),
		"unknown origination":             informalRow(map[string]any{"origination_tx_id": "ghost"}),
		"missing created_at":              loanRow(map[string]any{"created_at": nil}),
		"missing source":                  loanRow(map[string]any{"source": nil}),
	}
	for why, row := range invalid {
		debtCase(t, s, "debts", row, false, why)
	}
	resetDebts(t, s)
	mustInsert(t, s, "debts", loanRow(nil))
	if err := insert(s, "debts", loanRow(nil)); err == nil {
		t.Error("duplicate debt id accepted")
	}

	parent := loanRow(nil)
	validEvents := map[string]map[string]any{
		"payment":                eventRow(nil),
		"settlement":             eventRow(map[string]any{"kind": "settlement"}),
		"prepayment with effect": eventRow(map[string]any{"kind": "prepayment", "effect": "reduce_term"}),
		"reduce installment":     eventRow(map[string]any{"kind": "prepayment", "effect": "reduce_installment"}),
		"zero costs":             eventRow(map[string]any{"interest": 0, "insurance": 0, "fees": 0}),
		"linked transactions":    eventRow(map[string]any{"principal_tx_id": "income", "cost_tx_id": "transfer"}),
		"voided event":           eventRow(voided),
	}
	for why, row := range validEvents {
		debtCase(t, s, "debt_events", row, true, why, parent)
	}
	invalidEvents := map[string]map[string]any{
		"kind outside the set":        eventRow(map[string]any{"kind": "refund"}),
		"effect outside the set":      eventRow(map[string]any{"kind": "prepayment", "effect": "reduce_everything"}),
		"prepayment without effect":   eventRow(map[string]any{"kind": "prepayment"}),
		"negative principal":          eventRow(map[string]any{"principal": -1}),
		"negative interest":           eventRow(map[string]any{"interest": -1}),
		"negative insurance":          eventRow(map[string]any{"insurance": -1}),
		"negative fees":               eventRow(map[string]any{"fees": -1}),
		"missing principal":           eventRow(map[string]any{"principal": nil}),
		"missing interest":            eventRow(map[string]any{"interest": nil}),
		"missing insurance":           eventRow(map[string]any{"insurance": nil}),
		"missing fees":                eventRow(map[string]any{"fees": nil}),
		"missing debt":                eventRow(map[string]any{"debt_id": nil}),
		"missing kind":                eventRow(map[string]any{"kind": nil}),
		"missing date":                eventRow(map[string]any{"on_date": nil}),
		"missing seq":                 eventRow(map[string]any{"seq": nil}),
		"unknown debt":                eventRow(map[string]any{"debt_id": "ghost"}),
		"unknown principal tx":        eventRow(map[string]any{"principal_tx_id": "ghost"}),
		"unknown cost tx":             eventRow(map[string]any{"cost_tx_id": "ghost"}),
		"void without reason":         eventRow(map[string]any{"voided_at": "2026-12-23T10:00:00Z", "voided_source": "mcp"}),
		"void with an empty reason":   eventRow(map[string]any{"voided_at": "2026-12-23T10:00:00Z", "void_reason": "", "voided_source": "mcp"}),
		"void without source":         eventRow(map[string]any{"voided_at": "2026-12-23T10:00:00Z", "void_reason": "typo"}),
		"reason without void":         eventRow(map[string]any{"void_reason": "typo"}),
		"missing created_at":          eventRow(map[string]any{"created_at": nil}),
		"missing source":              eventRow(map[string]any{"source": nil}),
		"text where a number belongs": eventRow(map[string]any{"principal": "seven"}),
	}
	for why, row := range invalidEvents {
		debtCase(t, s, "debt_events", row, false, why, parent)
	}
	resetDebts(t, s)
	mustInsert(t, s, "debts", parent)
	mustInsert(t, s, "debt_events", eventRow(nil))
	if err := insert(s, "debt_events", eventRow(map[string]any{"id": "e2"})); err == nil {
		t.Error("a second event with the same seq was accepted")
	}
	if err := insert(s, "debt_events", eventRow(map[string]any{"seq": 2})); err == nil {
		t.Error("a second event with the same id was accepted")
	}
	mustInsert(t, s, "debt_events", eventRow(map[string]any{"id": "e2", "seq": 2}))

	if err := insert(s, "counterparties", counterpartyRow(map[string]any{"id": "cp2"})); err == nil {
		t.Error("two counterparties with the same name were accepted")
	}
	if err := insert(s, "counterparties", counterpartyRow(map[string]any{"id": "cp2", "name": "Another"})); err != nil {
		t.Errorf("a second counterparty was rejected: %v", err)
	}
	if err := insert(s, "counterparties", counterpartyRow(map[string]any{"id": "cp3", "name": nil})); err == nil {
		t.Error("a counterparty without a name was accepted")
	}
	if err := insert(s, "counterparties", counterpartyRow(map[string]any{"id": "cp3", "name": "Third", "source": nil})); err == nil {
		t.Error("a counterparty without a source was accepted")
	}
}
