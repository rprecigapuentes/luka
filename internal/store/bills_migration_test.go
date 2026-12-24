package store

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/rprecigapuentes/luka/internal/ledger"
	"github.com/rprecigapuentes/luka/internal/money"
)

// billsPhases are the phase markers (`-- phase: <name>`) migration 0005 must
// carry, so failure can be injected after each of them (R26.3).
var billsPhases = []string{"obligations", "obligation_payments", "reminder_state", "indexes"}

var newBillsTables = []string{"obligations", "obligation_payments", "reminder_state"}

// v4 builds a version-4 database from the real scripts with synthetic rows and
// opens it the way Open does (foreign keys on) without migrating it further.
// prep statements run on the file before it is opened, with foreign keys off.
func v4(t *testing.T, prep ...string) *Store {
	t.Helper()
	s, path := v3(t)
	body, err := migrationFS.ReadFile("migrations/0004_data_api.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.apply(context.Background(), 4, string(body)); err != nil {
		t.Fatal(err)
	}
	mustSQL(t, s.db, `INSERT INTO import_batches VALUES ('batch','synthetic','2026-12-22T10:00:00Z',1,NULL,8);
 INSERT INTO balance_assertions VALUES (23,'a','2026-12-22',11800,'2026-12-23T10:00:00Z',8);
 INSERT INTO changes VALUES (42,8,'2026-12-23T10:00:00Z','transaction','expense','update','import','write','{"status":"posted"}','{"status":"pending"}');
 INSERT INTO idempotency_records VALUES ('synthetic-key','create','synthetic-hash',201,'{}','2026-12-22T10:00:00Z');
 UPDATE schema_meta SET revision=8,baseline=3`)
	mustSQL(t, s.db, "PRAGMA foreign_keys=OFF")
	for _, q := range prep {
		mustSQL(t, s.db, q)
	}
	if got := scalar(t, s, "SELECT version FROM schema_meta"); got != int64(4) {
		t.Fatalf("fixture version=%v, want 4", got)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	q := url.Values{}
	q.Add("_pragma", "foreign_keys(1)")
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path)+"?"+q.Encode())
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	out := &Store{db: db}
	t.Cleanup(func() { _ = out.Close() })
	return out
}

// billsStore is a version-4 fixture migrated to the newest schema.
func billsStore(t *testing.T) *Store {
	t.Helper()
	s := v4(t)
	if err := s.migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	return s
}

// dumpAll reads every row of every table except the schema version row.
func dumpAll(t *testing.T, s *Store) map[string][][]any {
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
	_ = rows.Close()
	out := map[string][][]any{}
	for _, name := range names {
		if name == "schema_meta" || name == "obligations" || name == "obligation_payments" || name == "reminder_state" {
			continue
		}
		r, err := s.db.Query("SELECT * FROM " + name + " ORDER BY 1")
		if err != nil {
			t.Fatal(err)
		}
		cs, _ := r.Columns()
		for r.Next() {
			vs := make([]any, len(cs))
			ps := make([]any, len(cs))
			for i := range vs {
				ps[i] = &vs[i]
			}
			if err := r.Scan(ps...); err != nil {
				t.Fatal(err)
			}
			out[name] = append(out[name], vs)
		}
		_ = r.Close()
	}
	out["schema_meta"] = [][]any{{scalar(t, s, "SELECT revision FROM schema_meta"), scalar(t, s, "SELECT baseline FROM schema_meta")}}
	return out
}

func tableExists(t *testing.T, s *Store, name string) bool {
	t.Helper()
	return scalar(t, s, fmt.Sprintf("SELECT count(*) FROM sqlite_master WHERE type='table' AND name='%s'", name)) == int64(1)
}

// R26.1
func TestMigrate4To5Bills(t *testing.T) {
	s := v4(t)
	if err := s.migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := scalar(t, s, "SELECT version FROM schema_meta"); got != int64(7) {
		t.Fatalf("version=%v, want 7", got)
	}
	for _, name := range newBillsTables {
		if !tableExists(t, s, name) {
			t.Errorf("table %s missing", name)
			continue
		}
		if got := scalar(t, s, "SELECT count(*) FROM "+name); got != int64(0) {
			t.Errorf("%s has %v rows, want 0", name, got)
		}
	}
	if got := scalar(t, s, "PRAGMA foreign_keys"); got != int64(1) {
		t.Fatalf("foreign keys=%v after migration, want 1", got)
	}
	// A second open is a no-op.
	if err := s.migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := scalar(t, s, "SELECT version FROM schema_meta"); got != int64(7) {
		t.Fatalf("version=%v after second migrate", got)
	}
}

// R26.2
func TestMigrate5BillsKeepsRows(t *testing.T) {
	s := v4(t)
	before := dumpAll(t, s)
	if len(before["entries"]) == 0 || len(before["changes"]) != 1 || len(before["idempotency_records"]) != 1 {
		t.Fatalf("fixture is thin: %v", before)
	}
	if err := s.migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := scalar(t, s, "SELECT version FROM schema_meta"); got != int64(7) {
		t.Fatalf("version=%v, want 7", got)
	}
	if after := dumpAll(t, s); !reflect.DeepEqual(before, after) {
		t.Fatalf("rows changed: before=%v after=%v", before, after)
	}
}

// R26.3: failure after each phase leaves version 4 and the content unchanged.
func TestMigrate5BillsRollsBack(t *testing.T) {
	for _, phase := range billsPhases {
		t.Run(phase, func(t *testing.T) {
			s := v4(t)
			before := dumpAll(t, s)
			seen := false
			s.migrateHook = func(ctx context.Context, tx *sql.Tx, got string) error {
				if got != phase {
					return nil
				}
				seen = true
				_, err := tx.ExecContext(ctx, `SELECT missing_injected_function()`)
				return err
			}
			if err := s.migrate(context.Background()); err == nil {
				t.Fatal("injected failure committed")
			}
			if !seen {
				t.Fatalf("failure hook was not reached: migration 0005 has no `-- phase: %s` marker", phase)
			}
			if got := scalar(t, s, "SELECT version FROM schema_meta"); got != int64(4) {
				t.Fatalf("version=%v, want 4", got)
			}
			for _, name := range newBillsTables {
				if tableExists(t, s, name) {
					t.Errorf("table %s survived the rollback", name)
				}
			}
			if scalar(t, s, "SELECT count(*) FROM sqlite_master WHERE name LIKE 'obligation%' OR name LIKE 'reminder%'") != int64(0) {
				t.Error("objects of the failed migration survived")
			}
			if !reflect.DeepEqual(before, dumpAll(t, s)) {
				t.Fatal("rollback changed content")
			}
			if got := scalar(t, s, "PRAGMA foreign_keys"); got != int64(1) {
				t.Fatalf("foreign keys=%v, want 1", got)
			}
			// A retry must succeed.
			s.migrateHook = nil
			if err := s.migrate(context.Background()); err != nil {
				t.Fatal(err)
			}
			if got := scalar(t, s, "SELECT version FROM schema_meta"); got != int64(7) {
				t.Fatalf("version=%v after retry, want 7", got)
			}
		})
	}
}

// R26.4
func TestMigrate5BillsForeignKeyAbort(t *testing.T) {
	for _, column := range []string{"account_id", "transaction_id"} {
		t.Run(column, func(t *testing.T) {
			s := v4(t, "UPDATE entries SET "+column+"='missing' WHERE id=11")
			before := dumpAll(t, s)
			if err := s.migrate(context.Background()); err == nil {
				t.Fatal("foreign key violation committed")
			}
			if got := scalar(t, s, "SELECT version FROM schema_meta"); got != int64(4) {
				t.Fatalf("version=%v, want 4", got)
			}
			for _, name := range newBillsTables {
				if tableExists(t, s, name) {
					t.Errorf("table %s survived the abort", name)
				}
			}
			if !reflect.DeepEqual(before, dumpAll(t, s)) {
				t.Fatal("failed check changed the database")
			}
		})
	}
}

type fkRow struct{ table, from, ref, onDelete string }

func newTableFKs(t *testing.T, s *Store) []fkRow {
	t.Helper()
	var out []fkRow
	for _, name := range newBillsTables {
		rows, err := s.db.Query(`SELECT ?, "from", "table", on_delete FROM pragma_foreign_key_list(?) ORDER BY id`, name, name)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var r fkRow
			if err := rows.Scan(&r.table, &r.from, &r.ref, &r.onDelete); err != nil {
				t.Fatal(err)
			}
			out = append(out, r)
		}
		_ = rows.Close()
	}
	return out
}

func sortedFKs(rs []fkRow) []string {
	var out []string
	for _, r := range rs {
		out = append(out, r.table+"."+r.from+"->"+r.ref)
	}
	sort.Strings(out)
	return out
}

var wantBillsFKs = []string{"obligation_payments.obligation_id->obligations", "obligation_payments.transaction_id->transactions", "obligations.account_id->accounts", "obligations.category_id->categories"}

// R26.5: the key column leads a plain (non-partial) index, so deleting a parent row does not scan.
func TestMigrate5BillsForeignKeysIndexed(t *testing.T) {
	s := billsStore(t)
	fks := newTableFKs(t, s)
	if got := sortedFKs(fks); !reflect.DeepEqual(got, wantBillsFKs) {
		t.Fatalf("foreign keys=%v, want %v", got, wantBillsFKs)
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
}

// R26.6
func TestBillsPrimaryKeys(t *testing.T) {
	s := billsStore(t)
	for _, name := range newBillsTables {
		if !tableExists(t, s, name) {
			t.Fatalf("table %s missing", name)
		}
		if got := scalar(t, s, fmt.Sprintf("SELECT strict FROM pragma_table_list WHERE name='%s'", name)); got != int64(1) {
			t.Errorf("%s is not STRICT", name)
		}
		if got := scalar(t, s, fmt.Sprintf("SELECT count(*) FROM pragma_table_info('%s') WHERE pk>0", name)); got != int64(1) {
			t.Errorf("%s has %v primary key columns, want 1", name, got)
		}
		if got := scalar(t, s, fmt.Sprintf("SELECT name FROM pragma_table_info('%s') WHERE pk=1", name)); got != "id" {
			t.Errorf("%s primary key is %v, want id", name, got)
		}
	}
}

// R26.6b
func TestBillsNotNull(t *testing.T) {
	s := billsStore(t)
	required := map[string][]string{
		"obligations":         {"kind", "direction", "name", "amount", "amount_kind", "currency", "weekend_rule", "starts_on", "auto_debit", "created_at", "source", "rev"},
		"obligation_payments": {"obligation_id", "due_date", "expected_amount", "status", "created_tx", "created_at", "source", "rev"},
		"reminder_state":      {"attempts"},
	}
	for table, cols := range required {
		for _, col := range cols {
			var notNull int
			err := s.db.QueryRow(`SELECT "notnull" FROM pragma_table_info(?) WHERE name=?`, table, col).Scan(&notNull)
			if err != nil {
				t.Errorf("%s.%s: %v", table, col, err)
				continue
			}
			if notNull != 1 {
				t.Errorf("%s.%s is nullable", table, col)
			}
		}
	}
}

// R26.6c
func TestBillsRestrict(t *testing.T) {
	s := billsStore(t)
	fks := newTableFKs(t, s)
	if got := sortedFKs(fks); !reflect.DeepEqual(got, wantBillsFKs) {
		t.Fatalf("foreign keys=%v, want %v", got, wantBillsFKs)
	}
	for _, fk := range fks {
		if fk.onDelete != "RESTRICT" {
			t.Errorf("%s.%s ON DELETE %s, want RESTRICT", fk.table, fk.from, fk.onDelete)
		}
	}
	// Behavior: parents of live rows cannot be deleted.
	mustSQL(t, s.db, `INSERT INTO accounts(id,name,kind,currency,opening,opening_date) VALUES ('c','Unused','cash','COP',0,'2026-12-01');
 INSERT INTO categories(id,name) VALUES ('bills','Bills')`)
	mustInsert(t, s, "obligations", obligation(map[string]any{"id": "o1", "account_id": "c", "category_id": "bills"}))
	mustInsert(t, s, "obligation_payments", payment(map[string]any{"id": "p1", "obligation_id": "o1", "transaction_id": "expense"}))
	for _, q := range []string{"DELETE FROM accounts WHERE id='c'", "DELETE FROM categories WHERE id='bills'", "DELETE FROM obligations WHERE id='o1'", "DELETE FROM transactions WHERE id='expense'"} {
		if _, err := s.db.Exec(q); err == nil {
			t.Errorf("%s succeeded, want a foreign key failure", q)
		}
	}
}

// R26.7
func TestMigrate5BillsSameFigures(t *testing.T) {
	s := v4(t)
	ctx := context.Background()
	figures := func() any {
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
		return []any{balances, totals, weeks}
	}
	before := figures()
	if err := s.migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if got := scalar(t, s, "SELECT version FROM schema_meta"); got != int64(7) {
		t.Fatalf("version=%v, want 7", got)
	}
	if after := figures(); !reflect.DeepEqual(before, after) {
		t.Fatalf("figures changed: %v / %v", before, after)
	}
}

// obligation returns a valid monthly outflow row with the given overrides; a nil
// override stores NULL.
func obligation(over map[string]any) map[string]any {
	row := map[string]any{
		"id": "o1", "kind": "recurring", "direction": "outflow", "name": "Synthetic rent", "amount": 100000,
		"amount_kind": "fixed", "currency": "COP", "account_id": "a", "category_id": "food",
		"frequency": "monthly", "interval_n": 1, "due_day": 5, "weekend_rule": "none",
		"starts_on": "2026-12-01", "auto_debit": 0, "created_at": "2026-12-22T10:00:00Z", "source": "mcp", "rev": 0,
	}
	for k, v := range over {
		row[k] = v
	}
	return row
}

func oneOff(over map[string]any) map[string]any {
	row := obligation(map[string]any{"id": "oo", "kind": "one_off", "frequency": nil, "interval_n": nil, "due_day": nil, "due_on": "2026-12-31"})
	for k, v := range over {
		row[k] = v
	}
	return row
}

// payment returns a valid paid, non-voided payment of o1 with the given overrides.
func payment(over map[string]any) map[string]any {
	row := map[string]any{
		"id": "p1", "obligation_id": "o1", "due_date": "2026-12-05", "expected_amount": 100000, "status": "paid",
		"paid_on": "2026-12-05", "transaction_id": "expense", "created_tx": 0,
		"created_at": "2026-12-22T10:00:00Z", "source": "mcp", "rev": 0,
	}
	for k, v := range over {
		row[k] = v
	}
	return row
}

func skipped(over map[string]any) map[string]any {
	row := payment(map[string]any{"id": "ps", "status": "skipped", "paid_on": nil, "transaction_id": nil})
	for k, v := range over {
		row[k] = v
	}
	return row
}

func voidedPayment(over map[string]any) map[string]any {
	row := payment(map[string]any{"voided_at": "2026-12-23T10:00:00Z", "void_reason": "wrong", "voided_source": "mcp"})
	for k, v := range over {
		row[k] = v
	}
	return row
}

func insert(s *Store, table string, row map[string]any) error {
	var cols, marks []string
	var args []any
	for k := range row {
		cols = append(cols, k)
	}
	sort.Strings(cols)
	for _, c := range cols {
		marks = append(marks, "?")
		args = append(args, row[c])
	}
	_, err := s.db.Exec("INSERT INTO "+table+" ("+strings.Join(cols, ",")+") VALUES ("+strings.Join(marks, ",")+")", args...)
	return err
}

func mustInsert(t *testing.T, s *Store, table string, row map[string]any) {
	t.Helper()
	if err := insert(s, table, row); err != nil {
		t.Fatalf("insert into %s: %v", table, err)
	}
}

// expect inserts the row after clearing the table and reports a mismatch with
// the wanted outcome. Each case starts from empty bills tables.
func expect(t *testing.T, s *Store, table string, row map[string]any, ok bool, why string) {
	t.Helper()
	mustSQL(t, s.db, "DELETE FROM obligation_payments")
	mustSQL(t, s.db, "DELETE FROM obligations")
	err := insert(s, table, row)
	if ok && err != nil {
		t.Errorf("%s: valid row rejected: %v", why, err)
	}
	if !ok && err == nil {
		t.Errorf("%s: invalid row accepted", why)
	}
}

// R26.8
func TestObligationChecks(t *testing.T) {
	s := billsStore(t)
	valid := map[string]map[string]any{
		"monthly":        obligation(nil),
		"weekly":         obligation(map[string]any{"frequency": "weekly", "due_day": nil, "due_weekday": 2, "interval_n": 2}),
		"yearly":         obligation(map[string]any{"frequency": "yearly", "due_day": 29, "due_month": 2}),
		"one_off":        oneOff(nil),
		"variable":       obligation(map[string]any{"amount_kind": "variable", "amount_min": 90000, "amount_max": 110000}),
		"inflow":         obligation(map[string]any{"direction": "inflow"}),
		"previous":       obligation(map[string]any{"weekend_rule": "previous"}),
		"next":           obligation(map[string]any{"weekend_rule": "next"}),
		"usd":            obligation(map[string]any{"currency": "USD"}),
		"eur":            obligation(map[string]any{"currency": "EUR"}),
		"no account":     obligation(map[string]any{"account_id": nil, "category_id": nil}),
		"late fee zero":  obligation(map[string]any{"late_fee": 0}),
		"interval max":   obligation(map[string]any{"interval_n": 60}),
		"day boundaries": obligation(map[string]any{"due_day": 31}),
	}
	for name, row := range valid {
		expect(t, s, "obligations", row, true, name)
	}
	invalid := map[string]map[string]any{
		"kind":                   obligation(map[string]any{"kind": "daily"}),
		"direction":              obligation(map[string]any{"direction": "sideways"}),
		"frequency":              obligation(map[string]any{"frequency": "daily"}),
		"amount kind":            obligation(map[string]any{"amount_kind": "range"}),
		"weekend rule":           obligation(map[string]any{"weekend_rule": "later"}),
		"currency":               obligation(map[string]any{"currency": "XXX"}),
		"zero amount":            obligation(map[string]any{"amount": 0}),
		"negative amount":        obligation(map[string]any{"amount": -1}),
		"interval zero":          obligation(map[string]any{"interval_n": 0}),
		"interval 61":            obligation(map[string]any{"interval_n": 61}),
		"due day 0":              obligation(map[string]any{"due_day": 0}),
		"due day 32":             obligation(map[string]any{"due_day": 32}),
		"due month 0":            obligation(map[string]any{"frequency": "yearly", "due_month": 0}),
		"due month 13":           obligation(map[string]any{"frequency": "yearly", "due_month": 13}),
		"weekday 7":              obligation(map[string]any{"frequency": "weekly", "due_day": nil, "due_weekday": 7}),
		"weekday -1":             obligation(map[string]any{"frequency": "weekly", "due_day": nil, "due_weekday": -1}),
		"negative late fee":      obligation(map[string]any{"late_fee": -1}),
		"auto debit 2":           obligation(map[string]any{"auto_debit": 2}),
		"recurring no frequency": obligation(map[string]any{"frequency": nil}),
		"recurring no interval":  obligation(map[string]any{"interval_n": nil}),
		"monthly no due day":     obligation(map[string]any{"due_day": nil}),
		"yearly no due month":    obligation(map[string]any{"frequency": "yearly"}),
		"weekly no weekday":      obligation(map[string]any{"frequency": "weekly", "due_day": nil}),
		"recurring with due_on":  obligation(map[string]any{"due_on": "2026-12-31"}),
		"one_off no due_on":      oneOff(map[string]any{"due_on": nil}),
		"one_off frequency":      oneOff(map[string]any{"frequency": "monthly"}),
		"one_off interval":       oneOff(map[string]any{"interval_n": 1}),
		"one_off due day":        oneOff(map[string]any{"due_day": 5}),
		"no starts_on":           obligation(map[string]any{"starts_on": nil}),
		"no name":                obligation(map[string]any{"name": nil}),
	}
	for name, row := range invalid {
		expect(t, s, "obligations", row, false, name)
	}
}

// R26.8b
func TestInflowChecks(t *testing.T) {
	s := billsStore(t)
	expect(t, s, "obligations", obligation(map[string]any{"direction": "inflow"}), true, "plain inflow")
	expect(t, s, "obligations", obligation(map[string]any{"direction": "inflow", "late_fee": 500}), false, "inflow with late fee")
	expect(t, s, "obligations", obligation(map[string]any{"direction": "inflow", "late_fee": 0}), false, "inflow with zero late fee")
	expect(t, s, "obligations", obligation(map[string]any{"direction": "inflow", "auto_debit": 1}), false, "inflow with auto_debit")
	expect(t, s, "obligations", obligation(map[string]any{"direction": "outflow", "late_fee": 500, "auto_debit": 1}), true, "outflow with both")
}

// R26.9
func TestPaymentUniquePerOccurrence(t *testing.T) {
	s := billsStore(t)
	mustInsert(t, s, "obligations", obligation(nil))
	mustInsert(t, s, "obligations", obligation(map[string]any{"id": "o2"}))
	mustInsert(t, s, "obligation_payments", payment(nil))
	if err := insert(s, "obligation_payments", payment(map[string]any{"id": "p2", "transaction_id": "income"})); err == nil {
		t.Error("second paid payment of the same occurrence accepted")
	}
	if err := insert(s, "obligation_payments", skipped(map[string]any{"id": "p3"})); err == nil {
		t.Error("skip of an already paid occurrence accepted")
	}
	mustInsert(t, s, "obligation_payments", payment(map[string]any{"id": "p4", "due_date": "2027-01-05", "transaction_id": "income"}))
	mustInsert(t, s, "obligation_payments", skipped(map[string]any{"id": "p5", "obligation_id": "o2"}))
	// Voiding frees the occurrence; voided rows do not collide with each other.
	mustSQL(t, s.db, "UPDATE obligation_payments SET voided_at='2026-12-23T10:00:00Z',void_reason='wrong',voided_source='mcp' WHERE id='p1'")
	mustInsert(t, s, "obligation_payments", skipped(map[string]any{"id": "p6"}))
	mustInsert(t, s, "obligation_payments", voidedPayment(map[string]any{"id": "p7", "transaction_id": "transfer"}))
}

// R26.9b
func TestPaymentUniquePerTransaction(t *testing.T) {
	s := billsStore(t)
	mustInsert(t, s, "obligations", obligation(nil))
	mustInsert(t, s, "obligation_payments", payment(nil))
	if err := insert(s, "obligation_payments", payment(map[string]any{"id": "p2", "due_date": "2027-01-05"})); err == nil {
		t.Fatal("one transaction linked to two live payments")
	}
	// Skipped payments carry no transaction: any number of them coexist.
	mustInsert(t, s, "obligation_payments", skipped(map[string]any{"id": "s1", "due_date": "2027-02-05"}))
	mustInsert(t, s, "obligation_payments", skipped(map[string]any{"id": "s2", "due_date": "2027-03-05"}))
	// A void frees the transaction for another payment.
	mustSQL(t, s.db, "UPDATE obligation_payments SET voided_at='2026-12-23T10:00:00Z',void_reason='wrong',voided_source='mcp' WHERE id='p1'")
	mustInsert(t, s, "obligation_payments", payment(map[string]any{"id": "p2", "due_date": "2027-01-05"}))
	if err := insert(s, "obligation_payments", payment(map[string]any{"id": "p3", "due_date": "2027-04-05"})); err == nil {
		t.Fatal("transaction linked again while its payment is live")
	}
}

// Design, Constraints: shapes the payment table enforces.
func TestPaymentShapeChecks(t *testing.T) {
	s := billsStore(t)
	mustInsert(t, s, "obligations", obligation(nil))
	// Reset the payments between cases; the obligation stays.
	try := func(name string, row map[string]any, ok bool) {
		t.Helper()
		mustSQL(t, s.db, "DELETE FROM obligation_payments")
		err := insert(s, "obligation_payments", row)
		if ok && err != nil {
			t.Errorf("%s: valid row rejected: %v", name, err)
		}
		if !ok && err == nil {
			t.Errorf("%s: invalid row accepted", name)
		}
	}
	try("paid", payment(nil), true)
	try("skipped", skipped(nil), true)
	try("voided", voidedPayment(nil), true)
	try("created tx", payment(map[string]any{"created_tx": 1}), true)
	try("status", payment(map[string]any{"status": "pending"}), false)
	try("skipped with transaction", skipped(map[string]any{"transaction_id": "expense"}), false)
	try("paid without transaction", payment(map[string]any{"transaction_id": nil}), false)
	try("voided_at only", payment(map[string]any{"voided_at": "2026-12-23T10:00:00Z"}), false)
	try("void_reason only", payment(map[string]any{"void_reason": "wrong"}), false)
	try("voided_source only", payment(map[string]any{"voided_source": "mcp"}), false)
	try("voided without source", voidedPayment(map[string]any{"voided_source": nil}), false)
	try("voided without reason", voidedPayment(map[string]any{"void_reason": nil}), false)
	try("voided without timestamp", voidedPayment(map[string]any{"voided_at": nil}), false)
	try("unknown obligation", payment(map[string]any{"obligation_id": "ghost"}), false)
	try("unknown transaction", payment(map[string]any{"transaction_id": "ghost"}), false)
	try("no due date", payment(map[string]any{"due_date": nil}), false)
}

// R26.9c
func TestAmountChecks(t *testing.T) {
	s := billsStore(t)
	v := func(over map[string]any) map[string]any {
		row := obligation(map[string]any{"amount_kind": "variable", "amount_min": 90000, "amount_max": 110000})
		for k, val := range over {
			row[k] = val
		}
		return row
	}
	expect(t, s, "obligations", obligation(nil), true, "fixed")
	expect(t, s, "obligations", v(nil), true, "variable with bounds")
	expect(t, s, "obligations", v(map[string]any{"amount_min": nil}), true, "variable with max only")
	expect(t, s, "obligations", v(map[string]any{"amount_max": nil}), true, "variable with min only")
	expect(t, s, "obligations", v(map[string]any{"amount_min": nil, "amount_max": nil}), true, "variable without bounds")
	expect(t, s, "obligations", v(map[string]any{"amount_min": 100000, "amount_max": 100000}), true, "amount equal to both bounds")
	expect(t, s, "obligations", obligation(map[string]any{"amount_min": 90000}), false, "fixed with amount_min")
	expect(t, s, "obligations", obligation(map[string]any{"amount_max": 110000}), false, "fixed with amount_max")
	expect(t, s, "obligations", v(map[string]any{"amount_min": 100001}), false, "amount_min above amount")
	expect(t, s, "obligations", v(map[string]any{"amount_max": 99999}), false, "amount above amount_max")
	expect(t, s, "obligations", v(map[string]any{"amount_min": 120000, "amount_max": 110000}), false, "min above max")
	mustInsert(t, s, "obligations", obligation(nil))
	for _, n := range []int{1, 100000} {
		mustSQL(t, s.db, "DELETE FROM obligation_payments")
		if err := insert(s, "obligation_payments", payment(map[string]any{"expected_amount": n})); err != nil {
			t.Errorf("expected_amount %d rejected: %v", n, err)
		}
	}
	for _, n := range []int{0, -1} {
		mustSQL(t, s.db, "DELETE FROM obligation_payments")
		if err := insert(s, "obligation_payments", payment(map[string]any{"expected_amount": n})); err == nil {
			t.Errorf("expected_amount %d accepted", n)
		}
	}
}

// R26.10
func TestReminderStateTable(t *testing.T) {
	s := billsStore(t)
	if !tableExists(t, s, "reminder_state") {
		t.Fatal("table reminder_state missing")
	}
	rows, err := s.db.Query(`SELECT name FROM pragma_table_info('reminder_state') ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	var cols []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			t.Fatal(err)
		}
		cols = append(cols, c)
	}
	_ = rows.Close()
	if want := []string{"attempt_day", "attempts", "id", "last_run_on", "next_attempt_at"}; !reflect.DeepEqual(cols, want) {
		t.Fatalf("columns=%v, want %v", cols, want)
	}
	if got := scalar(t, s, "SELECT count(*) FROM reminder_state"); got != int64(0) {
		t.Fatalf("%v rows at creation, want 0", got)
	}
	mustSQL(t, s.db, "INSERT INTO reminder_state(id) VALUES (1)")
	if got := scalar(t, s, "SELECT attempts FROM reminder_state"); got != int64(0) {
		t.Fatalf("attempts default=%v, want 0", got)
	}
	for _, q := range []string{
		"INSERT INTO reminder_state(id) VALUES (2)",
		"INSERT INTO reminder_state(id) VALUES (1)",
		"INSERT INTO reminder_state(id) VALUES (0)",
		"UPDATE reminder_state SET attempts=-1",
		"UPDATE reminder_state SET id=2",
	} {
		if _, err := s.db.Exec(q); err == nil {
			t.Errorf("%s accepted", q)
		}
	}
	mustSQL(t, s.db, "UPDATE reminder_state SET last_run_on='2026-12-22',attempt_day='2026-12-23',attempts=3,next_attempt_at='2026-12-23T11:00:00Z'")
	if got := scalar(t, s, "SELECT count(*) FROM reminder_state"); got != int64(1) {
		t.Fatalf("%v rows, want 1", got)
	}
}
