package export_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/rprecigapuentes/luka/internal/export"
	"github.com/rprecigapuentes/luka/internal/store"
)

// The tests of DB-T3 at the export level: format 4 (R25.1-R25.5). The rows
// are inserted by raw SQL helpers: the debts service does not exist yet. Every
// value is synthetic.

var debtTables = []string{"counterparties", "debts", "debt_events"}

// debtFixtureSQL adds, to the version-3 source of migrationSource (account
// 'a' in USD, category 'food', expense 't'), the accounts, transactions and
// debt rows of a loan, a card plan, a settled informal debt (owed to me) and a
// voided informal debt (I owe), with a payment, a prepayment, a settlement and
// a voided event. Amounts are minor units in the database.
const debtFixtureSQL = `
 INSERT INTO accounts(id,name,kind,currency,opening,opening_date,archived_at,rev,updated_at) VALUES
  ('ln','Synthetic loan account','loan','COP',-120000000,'2026-12-01',NULL,4,'2026-12-20T10:00:00.000Z'),
  ('cc','Synthetic card','credit_card','COP',0,'2026-12-01',NULL,1,'2026-12-20T10:00:00.000Z'),
  ('wallet','Synthetic wallet','cash','COP',10000000,'2026-12-01',NULL,2,'2026-12-20T10:00:00.000Z'),
  ('rec-cop','Receivable COP','receivable','COP',0,'2026-12-01',NULL,1,'2026-12-20T10:00:00.000Z'),
  ('pay-cop','Payable COP','payable','COP',0,'2026-12-01',NULL,1,'2026-12-20T10:00:00.000Z');
 INSERT INTO categories(id,name,in_allowance,rev) VALUES ('debt_costs','Debt costs',0,3);
 INSERT INTO transactions(id,date,kind,description,idempotency_key,source,created_at,voided_at,void_reason) VALUES
  ('buy','2026-12-10','expense','Synthetic purchase','k-buy','mcp','2026-12-10T10:00:00Z',NULL,NULL),
  ('orig','2026-12-01','transfer','Synthetic lending','k-orig','mcp','2026-12-01T10:00:00Z',NULL,NULL),
  ('orig2','2026-12-05','transfer','Synthetic borrowing','k-orig2','mcp','2026-12-05T10:00:00Z','2026-12-06T10:00:00Z','typo'),
  ('settle','2026-12-20','transfer','Synthetic settlement','k-settle','mcp','2026-12-20T10:00:00Z',NULL,NULL),
  ('pay1','2027-01-15','transfer','Synthetic payment','k-pay1','mcp','2027-01-15T10:00:00Z',NULL,NULL),
  ('cost1','2027-01-15','expense','Synthetic payment costs','k-cost1','mcp','2027-01-15T10:00:00Z',NULL,NULL);
 INSERT INTO entries(transaction_id,account_id,amount,currency,category_id) VALUES
  ('buy','cc',-9000000,'COP','food'),
  ('orig','wallet',-5000000,'COP',NULL),('orig','rec-cop',5000000,'COP',NULL),
  ('orig2','pay-cop',-200000,'COP',NULL),('orig2','wallet',200000,'COP',NULL),
  ('settle','rec-cop',-5000000,'COP',NULL),('settle','wallet',5000000,'COP',NULL),
  ('pay1','wallet',-7000000,'COP',NULL),('pay1','ln',7000000,'COP',NULL),
  ('cost1','wallet',-3153550,'COP','debt_costs');
 INSERT INTO counterparties(id,name,notes,source,rev) VALUES
  ('cp1','Synthetic Friend','Synthetic counterparty note','mcp',3),
  ('cp2','Synthetic Cousin',NULL,'cli',0);
 INSERT INTO debts(id,kind,account_id,counterparty_id,direction,purchase_transaction_id,origination_tx_id,opened_on,principal,currency,rate,rate_convention,schedule_kind,installments,first_due_date,due_day,insurance_kind,insurance_fixed,insurance_per_mille,fee_per_installment,name,notes,closed_on,voided_at,void_reason,voided_source,created_at,source,rev) VALUES
  ('d-loan','loan','ln',NULL,NULL,NULL,NULL,NULL,120000000,'COP','28.5','ea','french',12,'2027-01-15',15,'fixed',3550,NULL,150000,'Synthetic loan','Synthetic loan note',NULL,NULL,NULL,NULL,'2026-12-20T10:00:00Z','mcp',2),
  ('d-plan','card_plan','cc',NULL,NULL,'buy',NULL,NULL,9000000,'COP','0','em','french',6,'2027-01-31',31,'per_mille_balance',NULL,'0.5',0,'Synthetic plan',NULL,NULL,NULL,NULL,NULL,'2026-12-10T11:00:00Z','cli',0),
  ('d-inf','informal','wallet','cp1','owed_to_me',NULL,'orig','2026-12-01',5000000,'COP','0','em','french',1,NULL,NULL,'none',NULL,NULL,0,'Synthetic lent money','Synthetic informal note','2026-12-20',NULL,NULL,NULL,'2026-12-01T10:00:00Z','mcp',5),
  ('d-void','informal','wallet','cp2','i_owe',NULL,'orig2','2026-12-05',200000,'COP','0','em','french',1,NULL,NULL,'none',NULL,NULL,0,NULL,NULL,NULL,'2026-12-06T10:00:00Z','typo','mcp','2026-12-05T10:00:00Z','mcp',6);
 INSERT INTO debt_events(id,seq,debt_id,kind,on_date,principal,interest,insurance,fees,effect,principal_tx_id,cost_tx_id,voided_at,void_reason,voided_source,notes,created_at,source,rev) VALUES
  ('e-pay',1,'d-loan','payment','2027-01-15',7000000,3000000,3550,150000,NULL,'pay1','cost1',NULL,NULL,NULL,'Synthetic payment note','2027-01-15T10:00:00Z','mcp',1),
  ('e-pre',2,'d-loan','prepayment','2027-02-01',1000000,0,0,0,'reduce_term',NULL,NULL,NULL,NULL,NULL,NULL,'2027-02-01T10:00:00Z','cli',0),
  ('e-set',3,'d-inf','settlement','2026-12-20',5000000,0,0,0,NULL,'settle',NULL,NULL,NULL,NULL,NULL,'2026-12-20T10:00:00Z','mcp',2),
  ('e-void',4,'d-plan','payment','2027-01-31',1500000,0,0,0,NULL,NULL,NULL,'2027-02-01T09:00:00Z','wrong date','cli',NULL,'2027-01-31T10:00:00Z','cli',3);
 UPDATE schema_meta SET revision=8,baseline=3;`

// debtColumns are the columns the design names for each new table.
var debtColumns = map[string][]string{
	"counterparties": {"id", "name", "notes", "source", "rev"},
	"debts":          {"id", "kind", "account_id", "counterparty_id", "direction", "purchase_transaction_id", "origination_tx_id", "opened_on", "principal", "currency", "rate", "rate_convention", "schedule_kind", "installments", "first_due_date", "due_day", "insurance_kind", "insurance_fixed", "insurance_per_mille", "fee_per_installment", "name", "notes", "closed_on", "voided_at", "void_reason", "voided_source", "created_at", "source", "rev"},
	"debt_events":    {"id", "seq", "debt_id", "kind", "on_date", "principal", "interest", "insurance", "fees", "effect", "principal_tx_id", "cost_tx_id", "voided_at", "void_reason", "voided_source", "notes", "created_at", "source", "rev"},
}

// debtsSource is a database at the newest schema with the synthetic debts.
// The fixture is checked for foreign key integrity, so an import that fails
// can only fail on what a test changed.
func debtsSource(t *testing.T) (*store.Store, *sql.DB) {
	t.Helper()
	src, raw := migrationSource(t)
	rawExec(t, raw, debtFixtureSQL)
	rows, err := raw.Query("PRAGMA foreign_key_check")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for rows.Next() {
		n++
	}
	_ = rows.Close()
	if n != 0 {
		t.Fatalf("the fixture has %d foreign key violations", n)
	}
	// Every column of the three tables is filled in at least one row, so a
	// silently dropped field cannot go unnoticed.
	for table, cols := range debtColumns {
		for _, c := range cols {
			var filled int
			if err := raw.QueryRow(fmt.Sprintf("SELECT count(%s) FROM %s", c, table)).Scan(&filled); err != nil {
				t.Fatal(err)
			}
			if filled == 0 {
				t.Fatalf("fixture leaves %s.%s empty in every row", table, c)
			}
		}
	}
	return src, raw
}

func exportDebts(t *testing.T) (string, *store.Store, *sql.DB) {
	t.Helper()
	src, raw := debtsSource(t)
	dir := t.TempDir()
	if err := export.Export(context.Background(), src, dir, clock()); err != nil {
		t.Fatal(err)
	}
	return dir, src, raw
}

// openPair opens a database and a raw connection on the same file.
func openPair(t *testing.T, name string) (*store.Store, *sql.DB) {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	return db, raw
}

// tableDump reads every column of every row, sorted, from a raw connection.
func tableDump(t *testing.T, raw *sql.DB, table string) []string {
	t.Helper()
	rows, err := raw.Query("SELECT * FROM " + table)
	if err != nil {
		t.Fatalf("%s: %v", table, err)
	}
	defer func() { _ = rows.Close() }()
	cols, _ := rows.Columns()
	var out []string
	for rows.Next() {
		vs := make([]any, len(cols))
		ps := make([]any, len(cols))
		for i := range vs {
			ps[i] = &vs[i]
		}
		if err := rows.Scan(ps...); err != nil {
			t.Fatal(err)
		}
		var parts []string
		for i, c := range cols {
			parts = append(parts, fmt.Sprintf("%s=%T:%v", c, vs[i], vs[i]))
		}
		sort.Strings(parts)
		out = append(out, strings.Join(parts, "|"))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	sort.Strings(out)
	return out
}

func count(t *testing.T, raw *sql.DB, table string) int {
	t.Helper()
	var n int
	if err := raw.QueryRow("SELECT count(*) FROM " + table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// R25.1
func TestExportFormat4Tables(t *testing.T) {
	dir, _, raw := exportDebts(t)
	m := readManifest(t, dir)
	if m["format"] != float64(4) || m["schema_version"] != float64(8) {
		t.Fatalf("format=%v schema_version=%v, want 4 and 8", m["format"], m["schema_version"])
	}
	tables := m["tables"].(map[string]any)
	for name, rows := range map[string]int{"counterparties": 2, "debts": 4, "debt_events": 4} {
		info, ok := tables[name].(map[string]any)
		if !ok || info["rows"] != float64(rows) || info["file"] != name+".json" {
			t.Errorf("manifest %s = %v, want %d rows in %s.json", name, tables[name], rows, name)
		}
		if got := len(readRows(t, dir, name)); got != rows {
			t.Errorf("%s.json has %d rows, want %d", name, got, rows)
		}
	}
	if len(tables) != 13 {
		t.Errorf("manifest lists %d tables, want 13", len(tables))
	}
	for _, name := range []string{"accounts", "categories", "transactions", "entries", "allowance_rules", "import_batches", "balance_assertions", "changes", "obligations", "obligation_payments"} {
		if _, ok := tables[name]; !ok {
			t.Errorf("manifest lost table %s", name)
		}
	}

	debts := byID(readRows(t, dir, "debts"))
	for id, want := range map[string]map[string]any{
		"d-loan": {"kind": "loan", "account_id": "ln", "counterparty_id": nil, "direction": nil, "purchase_transaction_id": nil, "origination_tx_id": nil, "opened_on": nil,
			"principal": "1200000.00", "currency": "COP", "rate": "28.5", "rate_convention": "ea", "schedule_kind": "french", "installments": float64(12),
			"first_due_date": "2027-01-15", "due_day": float64(15), "insurance_kind": "fixed", "insurance_fixed": "35.50", "insurance_per_mille": nil,
			"fee_per_installment": "1500.00", "name": "Synthetic loan", "notes": "Synthetic loan note", "closed_on": nil, "voided_at": nil, "void_reason": nil,
			"voided_source": nil, "created_at": "2026-12-20T10:00:00Z", "source": "mcp", "rev": float64(2)},
		"d-plan": {"kind": "card_plan", "account_id": "cc", "purchase_transaction_id": "buy", "principal": "90000.00", "rate": "0", "rate_convention": "em",
			"installments": float64(6), "first_due_date": "2027-01-31", "due_day": float64(31), "insurance_kind": "per_mille_balance", "insurance_fixed": nil,
			"insurance_per_mille": "0.5", "fee_per_installment": "0.00", "name": "Synthetic plan", "notes": nil, "source": "cli", "rev": float64(0)},
		"d-inf": {"kind": "informal", "account_id": "wallet", "counterparty_id": "cp1", "direction": "owed_to_me", "origination_tx_id": "orig", "opened_on": "2026-12-01",
			"principal": "50000.00", "first_due_date": nil, "due_day": nil, "insurance_kind": "none", "closed_on": "2026-12-20", "rev": float64(5)},
		"d-void": {"kind": "informal", "counterparty_id": "cp2", "direction": "i_owe", "origination_tx_id": "orig2", "principal": "2000.00",
			"voided_at": "2026-12-06T10:00:00Z", "void_reason": "typo", "voided_source": "mcp", "rev": float64(6)},
	} {
		row, ok := debts[id]
		if !ok {
			t.Errorf("debts.json has no %s", id)
			continue
		}
		for col, v := range want {
			if row[col] != v {
				t.Errorf("%s.%s = %v (%T), want %v", id, col, row[col], row[col], v)
			}
		}
	}
	events := byID(readRows(t, dir, "debt_events"))
	for id, want := range map[string]map[string]any{
		"e-pay": {"seq": float64(1), "debt_id": "d-loan", "kind": "payment", "on_date": "2027-01-15", "principal": "70000.00", "interest": "30000.00",
			"insurance": "35.50", "fees": "1500.00", "effect": nil, "principal_tx_id": "pay1", "cost_tx_id": "cost1", "notes": "Synthetic payment note", "source": "mcp", "rev": float64(1)},
		"e-pre":  {"seq": float64(2), "kind": "prepayment", "principal": "10000.00", "interest": "0.00", "insurance": "0.00", "fees": "0.00", "effect": "reduce_term", "principal_tx_id": nil, "cost_tx_id": nil},
		"e-set":  {"seq": float64(3), "debt_id": "d-inf", "kind": "settlement", "principal": "50000.00", "principal_tx_id": "settle"},
		"e-void": {"seq": float64(4), "debt_id": "d-plan", "principal": "15000.00", "voided_at": "2027-02-01T09:00:00Z", "void_reason": "wrong date", "voided_source": "cli", "rev": float64(3)},
	} {
		row, ok := events[id]
		if !ok {
			t.Errorf("debt_events.json has no %s", id)
			continue
		}
		for col, v := range want {
			if row[col] != v {
				t.Errorf("%s.%s = %v (%T), want %v", id, col, row[col], row[col], v)
			}
		}
	}
	cps := byID(readRows(t, dir, "counterparties"))
	if cp := cps["cp1"]; cp["name"] != "Synthetic Friend" || cp["notes"] != "Synthetic counterparty note" || cp["source"] != "mcp" || cp["rev"] != float64(3) {
		t.Errorf("cp1 = %v", cp)
	}
	if cp := cps["cp2"]; cp["notes"] != nil || cp["source"] != "cli" {
		t.Errorf("cp2 = %v", cp)
	}
	// The system-managed account kinds travel with the accounts.
	kinds := map[string]any{}
	for id, a := range byID(readRows(t, dir, "accounts")) {
		kinds[id] = a["kind"]
	}
	if kinds["rec-cop"] != "receivable" || kinds["pay-cop"] != "payable" {
		t.Errorf("account kinds = %v", kinds)
	}
	// Every stored column is exported (guards against a silently dropped field).
	for _, name := range debtTables {
		rows, err := raw.Query("SELECT * FROM " + name + " LIMIT 1")
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := rows.Columns()
		_ = rows.Close()
		exported := readRows(t, dir, name)[0]
		for _, c := range cols {
			if _, ok := exported[c]; !ok {
				t.Errorf("%s.json misses column %s", name, c)
			}
		}
		if len(exported) != len(cols) {
			t.Errorf("%s.json has %d keys for %d columns", name, len(exported), len(cols))
		}
	}
}

// R25.2
func TestRoundTripDebts(t *testing.T) {
	ctx := context.Background()
	dir, src, srcRaw := exportDebts(t)
	dst, dstRaw := openPair(t, "debts-copy.db")
	if err := export.Import(ctx, dst, dir); err != nil {
		t.Fatal(err)
	}
	for table, n := range map[string]int{"counterparties": 2, "debts": 4, "debt_events": 4} {
		if got := count(t, dstRaw, table); got != n {
			t.Fatalf("%s has %d rows after import, want %d", table, got, n)
		}
	}
	// Every column of every row of every exported table, read from the files
	// of the databases and not through the importer's own snapshot.
	for _, table := range []string{"accounts", "categories", "transactions", "entries", "counterparties", "debts", "debt_events", "obligations"} {
		if want, got := tableDump(t, srcRaw, table), tableDump(t, dstRaw, table); !reflect.DeepEqual(want, got) {
			t.Errorf("%s differs after the round trip:\nwant %v\ngot  %v", table, want, got)
		}
	}
	before, err := src.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	after, err := dst.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, table := range debtTables {
		if len(before.Tables[table]) == 0 {
			t.Errorf("snapshot has no %s rows", table)
		}
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("stored fields differ: before=%v after=%v", before, after)
	}
	// The copy is a normal source: a second export is byte-identical.
	out := t.TempDir()
	if err := export.Export(ctx, dst, out, clock()); err != nil {
		t.Fatal(err)
	}
	a, b := listFiles(t, dir), listFiles(t, out)
	if len(a) != 15 || len(b) != 15 {
		t.Errorf("exports have %d and %d files, want 15 (manifest, checksums, 13 tables)", len(a), len(b))
	}
	for name, body := range a {
		if b[name] != body {
			t.Errorf("%s differs after a round trip\n%s\n%s", name, body, b[name])
		}
	}
	// The imported database has intact references and enforces them.
	rows, err := dstRaw.Query("PRAGMA foreign_key_check")
	if err != nil {
		t.Fatal(err)
	}
	if rows.Next() {
		t.Error("the imported database has foreign key violations")
	}
	_ = rows.Close()
}

// downgrade turns a format-4 export directory into an older one: the manifest
// loses the dropped tables and carries the given format and schema version,
// the dropped files go, and so does checksums.json (older exports had none, or
// a different one).
func downgrade(t *testing.T, dir string, format, schema int, drop ...string) {
	t.Helper()
	m := readManifest(t, dir)
	m["format"] = format
	m["schema_version"] = schema
	for _, name := range drop {
		delete(m["tables"].(map[string]any), name)
		if err := os.Remove(filepath.Join(dir, name+".json")); err != nil {
			t.Fatal(err)
		}
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "checksums.json")); err != nil {
		t.Fatal(err)
	}
}

// R25.3
func TestImportOlderFormatsDebts(t *testing.T) {
	ctx := context.Background()
	check := func(t *testing.T, dir string, wantObligations int) {
		t.Helper()
		dst, raw := openPair(t, "older.db")
		if err := export.Import(ctx, dst, dir); err != nil {
			t.Fatal(err)
		}
		for _, table := range debtTables {
			if n := count(t, raw, table); n != 0 {
				t.Errorf("%s has %d rows after an older import, want 0", table, n)
			}
		}
		if n := count(t, raw, "obligations"); n != wantObligations {
			t.Errorf("obligations has %d rows, want %d", n, wantObligations)
		}
		if n := count(t, raw, "accounts"); n == 0 {
			t.Error("the older export imported no accounts")
		}
		// The imported database is a normal format-4 source afterwards, and its
		// export imports again.
		out := t.TempDir()
		if err := export.Export(ctx, dst, out, clock()); err != nil {
			t.Fatal(err)
		}
		m := readManifest(t, out)
		if m["format"] != float64(4) {
			t.Errorf("re-export is format %v, want 4", m["format"])
		}
		for _, name := range debtTables {
			info, ok := m["tables"].(map[string]any)[name].(map[string]any)
			if !ok || info["rows"] != float64(0) {
				t.Errorf("re-export manifest %s = %v, want 0 rows", name, m["tables"].(map[string]any)[name])
			}
			if got := readRows(t, out, name); len(got) != 0 {
				t.Errorf("re-export %s has %d rows", name, len(got))
			}
		}
		if err := export.Import(ctx, openStore(t, "again.db"), out); err != nil {
			t.Fatalf("the re-export does not import: %v", err)
		}
	}
	t.Run("format 1", func(t *testing.T) { check(t, "testdata/format1", 0) })
	t.Run("format 2", func(t *testing.T) {
		src, _ := billsSource(t)
		dir := t.TempDir()
		if err := export.Export(ctx, src, dir, clock()); err != nil {
			t.Fatal(err)
		}
		downgrade(t, dir, 2, 4, "counterparties", "debts", "debt_events", "obligations", "obligation_payments")
		check(t, dir, 0)
	})
	t.Run("format 3", func(t *testing.T) {
		src, _ := billsSource(t)
		dir := t.TempDir()
		if err := export.Export(ctx, src, dir, clock()); err != nil {
			t.Fatal(err)
		}
		downgrade(t, dir, 3, 7, "counterparties", "debts", "debt_events")
		check(t, dir, 5)
	})
	t.Run("format 3 with checksums", func(t *testing.T) {
		// A real format-3 archive carries its checksums.json, which lists no
		// debt file; it must still verify and import.
		src, _ := billsSource(t)
		dir := t.TempDir()
		if err := export.Export(ctx, src, dir, clock()); err != nil {
			t.Fatal(err)
		}
		m := readManifest(t, dir)
		m["format"], m["schema_version"] = 3, 7
		for _, name := range debtTables {
			delete(m["tables"].(map[string]any), name)
			if err := os.Remove(filepath.Join(dir, name+".json")); err != nil {
				t.Fatal(err)
			}
		}
		writeManifestAndChecksums(t, dir, m)
		check(t, dir, 5)
	})
	t.Run("format 5 is refused", func(t *testing.T) {
		dir, _, _ := exportDebts(t)
		m := readManifest(t, dir)
		m["format"] = 5
		b, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "manifest.json"), b, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(dir, "checksums.json")); err != nil {
			t.Fatal(err)
		}
		dst, raw := openPair(t, "future.db")
		if err := export.Import(ctx, dst, dir); err == nil {
			t.Fatal("format 5 accepted")
		}
		if n := count(t, raw, "accounts"); n != 0 {
			t.Errorf("a refused import left %d accounts", n)
		}
	})
}

func sha256Hex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// writeManifestAndChecksums rewrites manifest.json and a matching
// checksums.json listing every file of the directory.
func writeManifestAndChecksums(t *testing.T, dir string, manifest map[string]any) {
	t.Helper()
	b, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), append(b, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	sums := map[string]map[string]any{}
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if f.Name() == "checksums.json" {
			continue
		}
		body, err := os.ReadFile(filepath.Join(dir, f.Name()))
		if err != nil {
			t.Fatal(err)
		}
		sums[f.Name()] = map[string]any{"sha256": sha256Hex(body), "bytes": len(body)}
	}
	cb, err := json.MarshalIndent(sums, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "checksums.json"), append(cb, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
}

// rewrite changes one table file of an export and removes checksums.json, so
// the importer reads the edited file instead of failing on its checksum: a
// rejection can then only come from the rows themselves.
func rewrite(t *testing.T, dir, table string, f func([]map[string]any) []map[string]any) {
	t.Helper()
	editTable(t, dir, table, f)
	if err := os.Remove(filepath.Join(dir, "checksums.json")); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

func setRow(table, id string, kv map[string]any) func(*testing.T, string) {
	return func(t *testing.T, dir string) {
		t.Helper()
		found := false
		rewrite(t, dir, table, func(rows []map[string]any) []map[string]any {
			for _, r := range rows {
				if r["id"] == id {
					found = true
					for k, v := range kv {
						r[k] = v
					}
				}
			}
			return rows
		})
		if !found {
			t.Fatalf("no %s row %s in the export", table, id)
		}
	}
}

func copyRow(table, id string, kv map[string]any) func(*testing.T, string) {
	return func(t *testing.T, dir string) {
		t.Helper()
		found := false
		rewrite(t, dir, table, func(rows []map[string]any) []map[string]any {
			for _, r := range rows {
				if r["id"] == id {
					found = true
					c := map[string]any{}
					for k, v := range r {
						c[k] = v
					}
					for k, v := range kv {
						c[k] = v
					}
					return append(rows, c)
				}
			}
			return rows
		})
		if !found {
			t.Fatalf("no %s row %s in the export", table, id)
		}
	}
}

// R25.4: imported rows pass the domain rules, and an invalid row rejects the
// whole import, leaving nothing behind.
func TestImportValidatesDebtRows(t *testing.T) {
	ctx := context.Background()
	good, _, _ := exportDebts(t)
	// Control: the untouched export imports, also with its checksums removed
	// and a table rewritten unchanged, so the cases below fail on their change.
	if err := export.Import(ctx, openStore(t, "control.db"), good); err != nil {
		t.Fatalf("valid export rejected: %v", err)
	}
	same := copyDir(t, good)
	for _, table := range debtTables {
		rewrite(t, same, table, func(rows []map[string]any) []map[string]any { return rows })
	}
	dst, raw := openPair(t, "control-rewritten.db")
	if err := export.Import(ctx, dst, same); err != nil {
		t.Fatalf("a rewritten but valid export was rejected: %v", err)
	}
	if n := count(t, raw, "debts"); n != 4 {
		t.Fatalf("control import has %d debts, want 4", n)
	}

	cases := map[string]func(*testing.T, string){}
	add := func(group string, table, id string, rows map[string]map[string]any) {
		for name, kv := range rows {
			cases[group+": "+name] = setRow(table, id, kv)
		}
	}
	// Rate convention and rate.
	add("rate", "debts", "d-loan", map[string]map[string]any{
		"convention outside the set": {"rate_convention": "apr"},
		"empty convention":           {"rate_convention": ""},
		"null convention":            {"rate_convention": nil},
		"negative":                   {"rate": "-1"},
		"above 500":                  {"rate": "501"},
		"nine decimals":              {"rate": "28.123456789"},
		"not a number":               {"rate": "abc"},
		"empty":                      {"rate": ""},
		"null":                       {"rate": nil},
		"a JSON number":              {"rate": 28.5},
		"scientific notation":        {"rate": "2.85e1"},
	})
	// Kinds and enumerations.
	add("kinds", "debts", "d-loan", map[string]map[string]any{
		"debt kind":      {"kind": "mortgage"},
		"null kind":      {"kind": nil},
		"schedule kind":  {"schedule_kind": "bullet"},
		"insurance kind": {"insurance_kind": "other"},
		"currency":       {"currency": "GBP"},
		"installments 0": {"installments": 0},
		"installments 601": {
			"installments": 601},
		"due day 0":  {"due_day": 0},
		"due day 32": {"due_day": 32},
	})
	add("kinds", "debts", "d-inf", map[string]map[string]any{"direction outside the set": {"direction": "sideways"}})
	add("kinds", "debt_events", "e-pay", map[string]map[string]any{"event kind": {"kind": "refund"}})
	add("kinds", "debt_events", "e-pre", map[string]map[string]any{"effect outside the set": {"effect": "reduce_everything"}, "prepayment without effect": {"effect": nil}})
	// Decimal scales and non-negative amounts.
	add("amounts", "debts", "d-loan", map[string]map[string]any{
		"principal with three decimals": {"principal": "1200000.001"},
		"principal zero":                {"principal": "0.00"},
		"principal negative":            {"principal": "-5.00"},
		"principal as a JSON number":    {"principal": 1200000},
		"principal null":                {"principal": nil},
		"principal not a number":        {"principal": "lots"},
		"fee with three decimals":       {"fee_per_installment": "1.001"},
		"fee negative":                  {"fee_per_installment": "-1.00"},
		"fee null":                      {"fee_per_installment": nil},
		"fixed insurance 3 decimals":    {"insurance_fixed": "35.505"},
		"fixed insurance negative":      {"insurance_fixed": "-1.00"},
	})
	add("amounts", "debts", "d-plan", map[string]map[string]any{
		"per mille with five decimals": {"insurance_per_mille": "0.50001"},
		"per mille negative":           {"insurance_per_mille": "-0.5"},
		"per mille not a number":       {"insurance_per_mille": "half"},
	})
	add("amounts", "debt_events", "e-pay", map[string]map[string]any{
		"principal negative":         {"principal": "-1.00"},
		"interest negative":          {"interest": "-0.01"},
		"insurance negative":         {"insurance": "-1.00"},
		"fees negative":              {"fees": "-1.00"},
		"principal with 3 decimals":  {"principal": "70000.001"},
		"interest with 3 decimals":   {"interest": "30000.005"},
		"insurance with 3 decimals":  {"insurance": "35.555"},
		"fees with 3 decimals":       {"fees": "1500.001"},
		"interest as a JSON number":  {"interest": 30000},
		"fees null":                  {"fees": nil},
		"principal not a number":     {"principal": "seven"},
		"insurance as a JSON number": {"insurance": 35},
	})
	// Kind-specific columns.
	add("columns", "debts", "d-loan", map[string]map[string]any{
		"loan with a counterparty":     {"counterparty_id": "cp1"},
		"loan with a direction":        {"direction": "i_owe"},
		"loan with an origination":     {"origination_tx_id": "orig"},
		"loan with opened_on":          {"opened_on": "2026-12-01"},
		"loan with a purchase":         {"purchase_transaction_id": "buy"},
		"loan without a first due":     {"first_due_date": nil},
		"loan without a due day":       {"due_day": nil},
		"fixed insurance under none":   {"insurance_kind": "none"},
		"per mille under fixed":        {"insurance_per_mille": "0.5"},
		"loan without an account":      {"account_id": nil},
		"loan with an unknown account": {"account_id": "ghost"},
	})
	add("columns", "debts", "d-plan", map[string]map[string]any{
		"plan without a purchase":     {"purchase_transaction_id": nil},
		"plan with a counterparty":    {"counterparty_id": "cp1"},
		"plan with an unknown buy":    {"purchase_transaction_id": "ghost"},
		"plan without a first due":    {"first_due_date": nil},
		"fixed insurance under mille": {"insurance_fixed": "1.00"},
	})
	add("columns", "debts", "d-inf", map[string]map[string]any{
		"informal without a counterparty": {"counterparty_id": nil},
		"informal with an unknown party":  {"counterparty_id": "ghost"},
		"informal without a direction":    {"direction": nil},
		"informal without opened_on":      {"opened_on": nil},
		"informal without an origination": {"origination_tx_id": nil},
		"informal with an unknown origin": {"origination_tx_id": "ghost"},
		"informal with a first due date":  {"first_due_date": "2027-01-15"},
		"informal with a due day":         {"due_day": 5},
		"informal with a purchase":        {"purchase_transaction_id": "buy"},
		"informal without an account":     {"account_id": nil},
	})
	add("void", "debts", "d-void", map[string]map[string]any{
		"reason missing": {"void_reason": nil},
		"reason empty":   {"void_reason": ""},
		"source missing": {"voided_source": nil},
	})
	add("void", "debt_events", "e-void", map[string]map[string]any{
		"reason missing": {"void_reason": nil},
		"reason empty":   {"void_reason": ""},
		"source missing": {"voided_source": nil},
	})
	// Dates and timestamps.
	add("format", "debts", "d-loan", map[string]map[string]any{"first due date": {"first_due_date": "soon"}, "created_at": {"created_at": "yesterday"}, "closed_on": {"closed_on": "2026-13-45"}, "empty first due date": {"first_due_date": ""}, "empty closed_on": {"closed_on": ""}})
	add("format", "debts", "d-inf", map[string]map[string]any{"opened_on": {"opened_on": "yesterday"}, "empty opened_on": {"opened_on": ""}})
	add("format", "debt_events", "e-pay", map[string]map[string]any{"on_date": {"on_date": "2027-13-45"}, "empty on_date": {"on_date": ""}, "created_at": {"created_at": "never"}})
	// References.
	add("references", "debt_events", "e-pay", map[string]map[string]any{
		"unknown debt":         {"debt_id": "ghost"},
		"unknown principal tx": {"principal_tx_id": "ghost"},
		"unknown cost tx":      {"cost_tx_id": "ghost"},
	})
	// Uniqueness.
	add("unique", "counterparties", "cp2", map[string]map[string]any{"duplicate name": {"name": "Synthetic Friend"}, "missing name": {"name": nil}})
	cases["unique: duplicate debt id"] = copyRow("debts", "d-loan", nil)
	cases["unique: duplicate event id"] = copyRow("debt_events", "e-pay", map[string]any{"seq": 99})
	cases["unique: duplicate event seq"] = copyRow("debt_events", "e-pay", map[string]any{"id": "e-copy"})
	cases["unique: duplicate counterparty id"] = copyRow("counterparties", "cp1", map[string]any{"name": "Another"})

	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			dir := copyDir(t, good)
			mutate(t, dir)
			dst, raw := openPair(t, "bad-debts.db")
			err := export.Import(ctx, dst, dir)
			if err == nil {
				t.Fatal("invalid row accepted")
			}
			if strings.Contains(err.Error(), "checksum") {
				t.Fatalf("rejected for its checksum, not for the row: %v", err)
			}
			for _, table := range []string{"accounts", "transactions", "entries", "counterparties", "debts", "debt_events"} {
				if n := count(t, raw, table); n != 0 {
					t.Fatalf("a rejected import left %d rows in %s", n, table)
				}
			}
		})
	}
	if len(cases) < 90 {
		t.Errorf("only %d invalid-row cases", len(cases))
	}
}

// R25.5
func TestExportExcludesIdempotencyAndSecrets(t *testing.T) {
	ctx := context.Background()
	src, raw := debtsSource(t)
	rawExec(t, raw, `
 INSERT INTO idempotency_records VALUES ('marker-debt-key','record_debt','marker-request-hash',200,'{"debt":"d-loan","note":"marker-response-body"}','2026-12-20T10:00:00Z');
 INSERT INTO api_tokens (id,hash,scope,created_at) VALUES ('marker-token-id','marker-api-hash','export','2026-12-20T10:00:00Z');
 INSERT INTO preview_tokens VALUES ('marker-preview-hash','import','marker-input-hash','write','2026-12-30T10:00:00Z',NULL);
 INSERT INTO oauth_clients VALUES ('marker-oauth-client','Synthetic','[]','2026-12-22T10:00:00Z');
 INSERT INTO oauth_grants VALUES ('marker-family','marker-oauth-client','luka:read','https://example.test/mcp','2026-12-22T10:00:00Z',NULL);
 INSERT INTO oauth_tokens VALUES ('marker-oauth-token-hash','access','marker-family','2026-12-23T10:00:00Z',NULL);
 INSERT INTO backup_acks (machine,archive_sha256,verified_at,created_at) VALUES ('marker-machine','marker-sha','2026-12-20T10:00:00Z','2026-12-20T10:00:01Z');
 INSERT INTO served_exports VALUES ('marker-served','2026-12-20T10:00:00Z');
 INSERT INTO reminder_state(id,last_run_on,attempt_day,attempts,next_attempt_at) VALUES (1,'2026-12-22','2026-12-23',2,'2026-12-23T11:00:00Z');`)
	dir := t.TempDir()
	if err := export.Export(ctx, src, dir, clock()); err != nil {
		t.Fatal(err)
	}
	if readManifest(t, dir)["format"] != float64(4) {
		t.Fatal("not a format 4 export")
	}
	files := listFiles(t, dir)
	want := []string{"checksums.json", "manifest.json"}
	for _, name := range []string{"accounts", "categories", "transactions", "entries", "allowance_rules", "import_batches", "balance_assertions", "changes", "obligations", "obligation_payments", "counterparties", "debts", "debt_events"} {
		want = append(want, name+".json")
	}
	sort.Strings(want)
	var got []string
	for name := range files {
		got = append(got, name)
	}
	sort.Strings(got)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("files = %v, want %v", got, want)
	}
	tables := readManifest(t, dir)["tables"].(map[string]any)
	for _, name := range []string{"idempotency_records", "api_tokens", "preview_tokens", "oauth_clients", "oauth_grants", "oauth_tokens", "backup_acks", "served_exports", "reminder_state", "schema_meta"} {
		if _, ok := tables[name]; ok {
			t.Errorf("manifest lists %s", name)
		}
	}
	for name, body := range files {
		if strings.Contains(body, "marker-") {
			t.Errorf("a secret or idempotency marker is exported in %s", name)
		}
		for _, bad := range []string{"idempotency_records", "request_hash", "attempt_day", "next_attempt_at", "archive_sha256"} {
			if strings.Contains(body, bad) {
				t.Errorf("%s mentions %s", name, bad)
			}
		}
	}
	// The debt rows carry no idempotency or token column.
	for _, name := range []string{"counterparties", "debts", "debt_events"} {
		for _, row := range readRows(t, dir, name) {
			for k := range row {
				lower := strings.ToLower(k)
				if strings.Contains(lower, "idempot") || strings.Contains(lower, "token") || strings.Contains(lower, "secret") {
					t.Errorf("%s exports the column %s", name, k)
				}
			}
		}
	}
	// An import brings back the debts and none of the secrets, and its own
	// export is clean too.
	dst, dstRaw := openPair(t, "no-secrets.db")
	if err := export.Import(ctx, dst, dir); err != nil {
		t.Fatal(err)
	}
	if n := count(t, dstRaw, "debts"); n != 4 {
		t.Errorf("%d debts imported, want 4", n)
	}
	for _, table := range []string{"idempotency_records", "api_tokens", "preview_tokens", "oauth_clients", "oauth_grants", "oauth_tokens", "backup_acks", "served_exports", "reminder_state"} {
		if n := count(t, dstRaw, table); n != 0 {
			t.Errorf("%s has %d rows after an import", table, n)
		}
	}
	out := t.TempDir()
	if err := export.Export(ctx, dst, out, clock()); err != nil {
		t.Fatal(err)
	}
	for name, body := range listFiles(t, out) {
		if strings.Contains(body, "marker-") {
			t.Errorf("a marker is in the re-export %s", name)
		}
	}
}
