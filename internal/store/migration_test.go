package store

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/rprecigapuentes/luka/internal/ledger"
	"github.com/rprecigapuentes/luka/internal/money"
)

func mustSQL(t *testing.T, db interface {
	Exec(string, ...any) (sql.Result, error)
}, query string, args ...any) {
	t.Helper()
	if _, err := db.Exec(query, args...); err != nil {
		t.Fatal(err)
	}
}
func v3(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "v3.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	t.Cleanup(func() { _ = s.Close() })
	for _, name := range []string{"0001_init.sql", "0002_allowance.sql", "0003_oauth.sql"} {
		body, err := migrationFS.ReadFile("migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		mustSQL(t, db, string(body))
	}
	mustSQL(t, db, `UPDATE schema_meta SET version=3;
 INSERT INTO accounts VALUES ('a','Synthetic','cash','COP',100000,'2026-12-01',NULL),('b','Synthetic card','credit_card','COP',0,'2026-12-01','2026-12-02T00:00:00Z');
 INSERT INTO categories VALUES ('food','Food',1,NULL),('salary','Salary',0,'2026-12-02T00:00:00Z');
 INSERT INTO transactions VALUES (7,'expense','2026-12-22','expense','Lunch','food','k1','mcp',NULL,NULL,'2026-12-22T10:00:00Z'),(9,'income','2026-12-22','income','Pay','salary','k2','cli',NULL,NULL,'2026-12-22T10:00:00Z'),(12,'transfer','2026-12-23','transfer','Move','food','k3','cli',NULL,NULL,'2026-12-22T10:00:00Z'),(15,'voided','2026-12-23','expense','Typo','food','k4','mcp','2026-12-23T10:00:00Z','typo','2026-12-22T10:00:00Z');
 INSERT INTO entries VALUES (11,'expense','a',-2000,'COP'),(17,'income','a',9000,'COP'),(20,'transfer','a',-1000,'COP'),(21,'transfer','b',1000,'COP'),(30,'voided','a',-90000,'COP');
 INSERT INTO allowance_rules VALUES (5,5000,'COP',2,'2026-12-01',NULL);
 INSERT INTO oauth_clients VALUES ('synthetic-client','Synthetic','[]','2026-12-22T10:00:00Z');
 INSERT INTO oauth_grants VALUES ('synthetic-family','synthetic-client','luka:read','https://example.test/mcp','2026-12-22T10:00:00Z',NULL);
 INSERT INTO oauth_tokens VALUES ('synthetic-hash','access','synthetic-family','2026-12-23T10:00:00Z',NULL);`)
	return s, path
}
func scalar(t *testing.T, s *Store, q string) any {
	t.Helper()
	var v any
	if err := s.db.QueryRow(q).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}
func logical(t *testing.T, s *Store, old bool) map[string][][]any {
	t.Helper()
	cols := map[string]string{"accounts": "id,name,kind,currency,opening,opening_date,archived_at", "categories": "id,name,in_allowance,archived_at", "transactions": "seq,id,date,kind,description,category_id,idempotency_key,source,voided_at,void_reason,created_at", "entries": "id,transaction_id,account_id,amount,currency", "allowance_rules": "id,amount,currency,week_start_day,starts_on,ends_on", "oauth_clients": "*", "oauth_grants": "*", "oauth_tokens": "*"}
	out := map[string][][]any{}
	for name, c := range cols {
		if old {
			c = "*"
		}
		rows, err := s.db.Query("SELECT " + c + " FROM " + name + " ORDER BY 1")
		if err != nil {
			t.Fatal(err)
		}
		cs, _ := rows.Columns()
		for rows.Next() {
			vs := make([]any, len(cs))
			ps := make([]any, len(cs))
			for i := range vs {
				ps[i] = &vs[i]
			}
			if err := rows.Scan(ps...); err != nil {
				t.Fatal(err)
			}
			out[name] = append(out[name], vs)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		_ = rows.Close()
	}
	return out
}
func migrateFixture(t *testing.T) *Store {
	t.Helper()
	s, _ := v3(t)
	if err := s.migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	return s
}

// R12.1
func TestMigrate3To4(t *testing.T) {
	s := migrateFixture(t)
	if got := scalar(t, s, "SELECT version FROM schema_meta"); got != int64(4) {
		t.Fatalf("version=%v, want 4", got)
	}
	for _, name := range []string{"accounts", "categories", "transactions", "entries", "allowance_rules", "import_batches", "balance_assertions", "changes", "idempotency_records", "preview_tokens", "api_tokens"} {
		if got := scalar(t, s, fmt.Sprintf("SELECT strict FROM pragma_table_list WHERE name='%s'", name)); got != int64(1) {
			t.Errorf("%s is not STRICT", name)
		}
	}
}

// R12.2
func TestMigrateKeepsRows(t *testing.T) {
	s, _ := v3(t)
	before := logical(t, s, true)
	if err := s.migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if after := logical(t, s, false); !reflect.DeepEqual(before, after) {
		t.Fatalf("rows changed: before=%v after=%v", before, after)
	}
}

// R12.3
func TestMigrateCopiesCategory(t *testing.T) {
	s := migrateFixture(t)
	for id, want := range map[string]string{"expense": "food", "income": "salary", "transfer": "", "voided": "food"} {
		rows, err := s.db.Query("SELECT coalesce(category_id,'') FROM entries WHERE transaction_id=?", id)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var got string
			if err := rows.Scan(&got); err != nil {
				t.Fatal(err)
			}
			if got != want {
				t.Errorf("%s category=%s want %s", id, got, want)
			}
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		_ = rows.Close()
	}
}

// R12.4
func TestMigrateSameFigures(t *testing.T) {
	s, _ := v3(t)
	ctx := context.Background()
	figures := func(legacy bool) any {
		accs, err := s.Accounts(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var rs []Record
		if legacy {
			rows, err := s.db.Query(`SELECT id,date,kind,description,category_id,idempotency_key,source,voided_at,void_reason,created_at FROM transactions ORDER BY date,seq`)
			if err != nil {
				t.Fatal(err)
			}
			for rows.Next() {
				r, err := scanRecord(rows)
				if err != nil {
					t.Fatal(err)
				}
				rs = append(rs, r)
			}
			_ = rows.Close()
			if err := s.loadEntries(ctx, rs); err != nil {
				t.Fatal(err)
			}
		} else {
			rs, err = s.Transactions(ctx)
			if err != nil {
				t.Fatal(err)
			}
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
	before := figures(true)
	if err := s.migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if after := figures(false); !reflect.DeepEqual(before, after) {
		t.Fatalf("figures changed: %v / %v", before, after)
	}
}

// R12.5: each rebuild phase must roll back both DDL and copied rows.
func TestMigrateRollsBackOnFailure(t *testing.T) {
	for _, phase := range []string{"import_batches", "categories", "transactions", "entries", "indexes", "accounts", "allowance_rules", "tables", "metadata"} {
		t.Run(phase, func(t *testing.T) {
			s, _ := v3(t)
			before := logical(t, s, true)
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
				t.Fatal("failure hook was not reached")
			}
			if got := scalar(t, s, "SELECT version FROM schema_meta"); got != int64(3) {
				t.Fatalf("version=%v", got)
			}
			if !reflect.DeepEqual(before, logical(t, s, true)) {
				t.Fatal("rollback changed content")
			}
			if got := scalar(t, s, "PRAGMA foreign_keys"); got != int64(1) {
				t.Fatalf("foreign keys not restored: %v", got)
			}
			// A retry must be able to rebuild, with no temporary tables left behind.
			s.migrateHook = nil
			if err := s.migrate(context.Background()); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// R12.6
func TestMigrateAbortsOnForeignKeyViolation(t *testing.T) {
	for _, column := range []string{"account_id", "transaction_id"} {
		t.Run(column, func(t *testing.T) {
			s, _ := v3(t)
			mustSQL(t, s.db, "UPDATE entries SET "+column+"='missing' WHERE id=11")
			before := logical(t, s, true)
			if err := s.migrate(context.Background()); err == nil {
				t.Fatal("foreign key violation committed")
			}
			if scalar(t, s, "SELECT version FROM schema_meta") != int64(3) || !reflect.DeepEqual(before, logical(t, s, true)) {
				t.Fatal("failed check changed database")
			}
		})
	}
}

// R12.7
func TestCategoryColumnKept(t *testing.T) {
	s := migrateFixture(t)
	if scalar(t, s, "SELECT category_id FROM transactions WHERE id='expense'") != "food" {
		t.Fatal("legacy category lost")
	}
	if scalar(t, s, "SELECT count(*) FROM pragma_index_info('transactions_category') WHERE name='category_id' AND seqno=0") != int64(1) {
		t.Fatal("legacy category index missing")
	}
}

// R12.7b
func TestCategoryColumnNeverWritten(t *testing.T) {
	s := migrateFixture(t)
	ctx := context.Background()
	a, err := s.Account(ctx, "a")
	if err != nil {
		t.Fatal(err)
	}
	d, _ := ledger.ParseDate("2026-12-24")
	for _, kind := range []ledger.Kind{ledger.Expense, ledger.Income, ledger.Transfer} {
		id := string(kind) + "-new"
		tr := ledger.Transaction{ID: id, Date: d, Kind: kind, Category: "food", Entries: []ledger.Entry{{AccountID: a.ID, Amount: money.FromMinor(-100, money.COP)}}}
		if kind == ledger.Transfer {
			tr.Entries = append(tr.Entries, ledger.Entry{AccountID: "b", Amount: money.FromMinor(100, money.COP)})
		}
		if err := s.AddTransaction(ctx, tr, id, "mcp", time.Now()); err != nil {
			t.Fatal(err)
		}
		var cat sql.NullString
		if err := s.db.QueryRow("SELECT category_id FROM transactions WHERE id=?", id).Scan(&cat); err != nil {
			t.Fatal(err)
		}
		if cat.Valid {
			t.Errorf("%s wrote transactions.category_id", kind)
		}
		var got string
		if err := s.db.QueryRow("SELECT coalesce(category_id,'') FROM entries WHERE transaction_id=? LIMIT 1", id).Scan(&got); err != nil {
			t.Fatal(err)
		}
		want := "food"
		if kind == ledger.Transfer {
			want = ""
		}
		if got != want {
			t.Errorf("%s entry category=%q want %q", kind, got, want)
		}
		rec, err := s.Transaction(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if rec.Category != want {
			t.Errorf("read category=%q want %q", rec.Category, want)
		}
	}
}

// R12.8
func TestForeignKeysOnEveryConnection(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "fk.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	s.db.SetMaxOpenConns(4)
	var conns []*sql.Conn
	defer func() {
		for _, c := range conns {
			_ = c.Close()
		}
	}()
	for i := 0; i < 4; i++ {
		c, err := s.db.Conn(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, c)
		var on int
		if err := c.QueryRowContext(context.Background(), "PRAGMA foreign_keys").Scan(&on); err != nil {
			t.Fatal(err)
		}
		if on != 1 {
			t.Errorf("connection %d foreign keys=%d", i, on)
		}
		if _, err := c.ExecContext(context.Background(), "INSERT INTO entries(transaction_id,account_id,amount,currency) VALUES ('ghost','ghost',1,'COP')"); err == nil {
			t.Fatal("connection accepted orphan")
		}
	}
}

// R12.8b
func TestTimestampFormat(t *testing.T) {
	s := migrateFixture(t)
	for _, table := range []string{"accounts", "transactions", "allowance_rules"} {
		rows, err := s.db.Query("SELECT updated_at FROM " + table)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var v string
			if err := rows.Scan(&v); err != nil {
				t.Fatal(err)
			}
			if _, err := time.Parse(time.RFC3339Nano, v); err != nil || !strings.HasSuffix(v, "Z") {
				t.Errorf("%s timestamp=%q", table, v)
			}
		}
		_ = rows.Close()
	}
}

// R12.8c
func TestDateFormat(t *testing.T) {
	s := migrateFixture(t)
	if scalar(t, s, "SELECT version FROM schema_meta") != int64(4) {
		t.Fatal("migration not applied")
	}
	for _, pair := range [][2]string{{"accounts", "opening_date"}, {"transactions", "date"}, {"allowance_rules", "starts_on"}} {
		rows, err := s.db.Query("SELECT " + pair[1] + " FROM " + pair[0])
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var v string
			if err := rows.Scan(&v); err != nil {
				t.Fatal(err)
			}
			if _, err := time.Parse("2006-01-02", v); err != nil {
				t.Errorf("date %q", v)
			}
		}
		_ = rows.Close()
	}
}

// R12.9
func TestForeignKeysIndexed(t *testing.T) {
	s := migrateFixture(t)
	rows, err := s.db.Query(`SELECT m.name,f."from" FROM sqlite_master m JOIN pragma_foreign_key_list(m.name) f WHERE m.type='table'`)
	if err != nil {
		t.Fatal(err)
	}
	var pairs [][2]string
	for rows.Next() {
		var p [2]string
		if err := rows.Scan(&p[0], &p[1]); err != nil {
			t.Fatal(err)
		}
		pairs = append(pairs, p)
	}
	_ = rows.Close()
	for _, p := range pairs {
		var n int
		if err := s.db.QueryRow(`SELECT count(*) FROM pragma_index_list(?) l JOIN pragma_index_info(l.name) i WHERE i.seqno=0 AND i.name=?`, p[0], p[1]).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			t.Errorf("unindexed FK %v", p)
		}
	}
}

// R12.9b
func TestFilterColumnsIndexed(t *testing.T) {
	s := migrateFixture(t)
	for table, cols := range map[string][]string{"transactions": {"date", "status", "category_id", "payee", "import_batch_id", "rev", "external_account_id"}, "entries": {"transaction_id", "account_id", "category_id", "rev"}, "categories": {"parent_id"}, "balance_assertions": {"account_id"}, "changes": {"rev", "entity"}} {
		for _, col := range cols {
			var n int
			if err := s.db.QueryRow(`SELECT count(*) FROM pragma_index_list(?) l JOIN pragma_index_info(l.name) i WHERE i.seqno=0 AND i.name=?`, table, col).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if n == 0 {
				t.Errorf("missing %s(%s) index", table, col)
			}
		}
	}
}
