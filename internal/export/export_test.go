package export_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"github.com/rprecigapuentes/luka/internal/money"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/rprecigapuentes/luka/internal/export"
	"github.com/rprecigapuentes/luka/internal/service"
	"github.com/rprecigapuentes/luka/internal/store"
)

var clock = func() time.Time { return time.Date(2026, 12, 29, 15, 0, 0, 0, time.UTC) }

func openStore(t *testing.T, name string) *store.Store {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), name))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// populated builds a database with every kind of row, from synthetic data only.
func populated(t *testing.T) (*store.Store, *service.Service) {
	t.Helper()
	ctx := context.Background()
	db := openStore(t, "src.db")
	svc := service.New(db, service.WithClock(clock))
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, a := range []service.AccountInput{
		{ID: "main", Name: "Main", Kind: "savings", Currency: "COP", Opening: "500000", OpeningDate: "2026-12-01"},
		{ID: "card", Name: "Card", Kind: "credit_card", Currency: "COP", Opening: "-120000.50", OpeningDate: "2026-12-01"},
		{ID: "usd", Name: "Dollars", Kind: "cash", Currency: "USD", Opening: "40", OpeningDate: "2026-12-01"},
	} {
		_, err := svc.CreateAccount(ctx, a)
		must(err)
	}
	must(svc.CreateCategory(ctx, service.CategoryInput{ID: "food", Name: "Food", InAllowance: true}))
	must(svc.CreateCategory(ctx, service.CategoryInput{ID: "rent", Name: "Rent"}))
	_, err := svc.SetAllowance(ctx, service.AllowanceInput{Amount: "250000", Currency: "COP", WeekStartDay: "tuesday", StartsOn: "2026-12-15"})
	must(err)
	_, err = svc.SetAllowance(ctx, service.AllowanceInput{Amount: "300000", Currency: "COP", WeekStartDay: "tuesday", StartsOn: "2026-12-22"})
	must(err)
	_, err = svc.RecordIncome(ctx, service.IncomeInput{Amount: "1000000", Account: "main", Description: "salary", Date: "2026-12-05", IdempotencyKey: "i1", Source: "cli"})
	must(err)
	_, err = svc.RecordExpense(ctx, service.ExpenseInput{Amount: "35000", Account: "card", Category: "food", Description: "delivery", Date: "2026-12-23", IdempotencyKey: "e1", Source: "mcp"})
	must(err)
	wrong, err := svc.RecordExpense(ctx, service.ExpenseInput{Amount: "999999", Account: "main", Category: "rent", Description: "typo", Date: "2026-12-24", IdempotencyKey: "e2", Source: "mcp"})
	must(err)
	_, err = svc.Void(ctx, service.VoidInput{ID: wrong.Transaction.ID, Reason: "wrong amount", Source: "mcp"})
	must(err)
	_, err = svc.Transfer(ctx, service.TransferInput{Amount: "50000", From: "main", To: "card", Date: "2026-12-26", IdempotencyKey: "x1", Source: "mcp"})
	must(err)
	return db, svc
}

func snapshot(t *testing.T, svc *service.Service) map[string]any {
	t.Helper()
	ctx := context.Background()
	bal, err := svc.Balances(ctx)
	if err != nil {
		t.Fatal(err)
	}
	list, err := svc.ListTransactions(ctx, service.ListFilter{})
	if err != nil {
		t.Fatal(err)
	}
	week, err := svc.WeekAllowance(ctx, "2026-12-28")
	if err != nil {
		t.Fatal(err)
	}
	return map[string]any{"balances": bal, "transactions": list, "week": week}
}

// R5.1
func TestExportWritesOneFilePerTableAndAManifest(t *testing.T) {
	ctx := context.Background()
	db, _ := populated(t)
	dir := filepath.Join(t.TempDir(), "out")
	if err := export.Export(ctx, db, dir, clock()); err != nil {
		t.Fatal(err)
	}
	var m export.Manifest
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	version, _ := db.SchemaVersion(ctx)
	if m.SchemaVersion != version || m.ExportedAt != "2026-12-29T15:00:00Z" {
		t.Fatalf("manifest = %+v", m)
	}
	wantRows := map[string]int{"accounts": 3, "categories": 2, "transactions": 4, "entries": 5, "allowance_rules": 2, "import_batches": 0, "balance_assertions": 0, "changes": 0, "obligations": 0, "obligation_payments": 0, "counterparties": 0, "debts": 0, "debt_events": 0}
	for table, rows := range wantRows {
		info, ok := m.Tables[table]
		if !ok || info.Rows != rows || info.File != table+".json" {
			t.Errorf("manifest table %s = %+v, want %d rows in %s.json", table, info, rows, table)
			continue
		}
		var data []map[string]any
		b, err := os.ReadFile(filepath.Join(dir, info.File))
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(b, &data); err != nil || len(data) != rows {
			t.Errorf("%s: %d rows (%v), want %d", info.File, len(data), err, rows)
		}
	}
	if len(m.Tables) != len(wantRows) {
		t.Errorf("manifest lists %d tables, want %d", len(m.Tables), len(wantRows))
	}
	acc, _ := os.ReadFile(filepath.Join(dir, "accounts.json"))
	if !strings.Contains(string(acc), `"-120000.50"`) {
		t.Errorf("amounts must be decimal strings: %s", acc)
	}
}

// R5.2
func TestImportReproducesBalancesAndTotals(t *testing.T) {
	ctx := context.Background()
	src, srcSvc := populated(t)
	dir := t.TempDir()
	if err := export.Export(ctx, src, dir, clock()); err != nil {
		t.Fatal(err)
	}
	dst := openStore(t, "dst.db")
	if err := export.Import(ctx, dst, dir); err != nil {
		t.Fatal(err)
	}
	dstSvc := service.New(dst, service.WithClock(clock))
	want, got := snapshot(t, srcSvc), snapshot(t, dstSvc)
	if !reflect.DeepEqual(want, got) {
		w, _ := json.MarshalIndent(want, "", " ")
		g, _ := json.MarshalIndent(got, "", " ")
		t.Fatalf("import differs.\nwant %s\ngot %s", w, g)
	}
	// And a second export of the copy is identical: nothing was lost or invented.
	dir2 := t.TempDir()
	if err := export.Export(ctx, dst, dir2, clock()); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"accounts", "categories", "transactions", "entries", "allowance_rules", "manifest"} {
		a, _ := os.ReadFile(filepath.Join(dir, f+".json"))
		b, _ := os.ReadFile(filepath.Join(dir2, f+".json"))
		if string(a) != string(b) {
			t.Errorf("%s.json differs after a round trip", f)
		}
	}
}

func TestImportRefusesANonEmptyDatabase(t *testing.T) {
	ctx := context.Background()
	src, _ := populated(t)
	dir := t.TempDir()
	if err := export.Export(ctx, src, dir, clock()); err != nil {
		t.Fatal(err)
	}
	if err := export.Import(ctx, src, dir); err == nil {
		t.Fatal("import into a database that already has data was accepted")
	}
}

func TestImportRejectsBadExports(t *testing.T) {
	ctx := context.Background()
	src, _ := populated(t)
	good := t.TempDir()
	if err := export.Export(ctx, src, good, clock()); err != nil {
		t.Fatal(err)
	}
	edit := func(t *testing.T, file string, f func([]byte) []byte) string {
		t.Helper()
		dir := t.TempDir()
		entries, _ := os.ReadDir(good)
		for _, e := range entries {
			b, _ := os.ReadFile(filepath.Join(good, e.Name()))
			if e.Name() == file {
				b = f(b)
			}
			if err := os.WriteFile(filepath.Join(dir, e.Name()), b, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}
	cases := map[string]string{
		"newer schema": edit(t, "manifest.json", func(b []byte) []byte {
			return []byte(regexp.MustCompile(`"schema_version": \d+`).ReplaceAllString(string(b), `"schema_version": 99`))
		}),
		"row count":    edit(t, "accounts.json", func([]byte) []byte { return []byte("[]") }),
		"bad amount":   edit(t, "entries.json", func(b []byte) []byte { return []byte(strings.Replace(string(b), `"-35000.00"`, `"-35000.001"`, 1)) }),
		"missing file": edit(t, "entries.json", func([]byte) []byte { return nil }),
		"not json":     edit(t, "categories.json", func([]byte) []byte { return []byte("nope") }),
	}
	if err := os.Remove(filepath.Join(cases["missing file"], "entries.json")); err != nil {
		t.Fatal(err)
	}
	for name, dir := range cases {
		t.Run(name, func(t *testing.T) {
			dst := openStore(t, "dst.db")
			if err := export.Import(ctx, dst, dir); err == nil {
				t.Fatal("bad export accepted")
			}
			if accs, _ := dst.Accounts(ctx); len(accs) != 0 {
				t.Fatalf("a rejected import left %d accounts behind", len(accs))
			}
		})
	}
}

func TestImportAcceptsAnOlderSchemaVersion(t *testing.T) {
	ctx := context.Background()
	src, _ := populated(t)
	dir := t.TempDir()
	if err := export.Export(ctx, src, dir, clock()); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "manifest.json"))
	older := regexp.MustCompile(`"schema_version": \d+`).ReplaceAllString(string(b), `"schema_version": 2`)
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(older), 0o600); err != nil {
		t.Fatal(err)
	}
	// The edit invalidates checksums.json, which an older export lacks.
	if err := os.Remove(filepath.Join(dir, "checksums.json")); err != nil {
		t.Fatal(err)
	}
	if err := export.Import(ctx, openStore(t, "old.db"), dir); err != nil {
		t.Fatalf("schema 2 export rejected: %v", err)
	}
}

func rawExec(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.Exec(q, args...); err != nil {
		t.Fatal(err)
	}
}
func migrationSource(t *testing.T) (*store.Store, *sql.DB) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "synthetic.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	for _, name := range []string{"0001_init.sql", "0002_allowance.sql", "0003_oauth.sql"} {
		b, err := os.ReadFile(filepath.Join("../store/migrations", name))
		if err != nil {
			t.Fatal(err)
		}
		rawExec(t, raw, string(b))
	}
	rawExec(t, raw, `UPDATE schema_meta SET version=3;
 INSERT INTO accounts VALUES ('a','Synthetic','cash','USD',12050,'2026-12-01','2026-12-02T00:00:00Z');
 INSERT INTO categories VALUES ('food','Food',1,'2026-12-02T00:00:00Z');
 INSERT INTO transactions VALUES (7,'t','2026-12-22','expense','Lunch','food','k','mcp',NULL,NULL,'2026-12-22T10:00:00Z');
 INSERT INTO entries VALUES (11,'t','a',-250,'USD');
 INSERT INTO allowance_rules VALUES (5,5000,'USD',2,'2026-12-01',NULL);`)
	s, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, raw
}
func enrich(t *testing.T, raw *sql.DB) {
	t.Helper()
	rawExec(t, raw, `INSERT INTO categories(id,name,parent_id,rev) VALUES ('child','Child','food',8);
 INSERT INTO import_batches VALUES ('batch','synthetic','2026-12-22T10:00:00Z',1,'2026-12-23T10:00:00Z',8);
 UPDATE transactions SET status='pending',payee='Shop',notes='Synthetic note',external_id='line-1',external_account_id='a',import_batch_id='batch',updated_at='2026-12-23T10:00:00Z',rev=8,voided_at='2026-12-23T10:00:00Z',void_reason='test';
 UPDATE entries SET category_id='child',reconciled_at='2026-12-22T10:00:00Z',foreign_amount='10.000',foreign_currency='EUR',fx_rate='0.250000',rev=8;
 UPDATE accounts SET rev=8,updated_at='2026-12-23T10:00:00.000Z';
 UPDATE allowance_rules SET rev=8,updated_at='2026-12-23T10:00:00Z',ends_on='2026-12-29';
 INSERT INTO balance_assertions VALUES (23,'a','2026-12-22',11800,'2026-12-23T10:00:00Z',8);
 INSERT INTO changes VALUES (42,8,'2026-12-23T10:00:00Z','transaction','t','update','import','write','{"status":"posted"}','{"status":"pending"}');
 UPDATE schema_meta SET revision=8,baseline=3;`)
}
func readManifest(t *testing.T, dir string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// R12.10
func TestRoundTripFullFields(t *testing.T) {
	src, raw := migrationSource(t)
	enrich(t, raw)
	dir := t.TempDir()
	if err := export.Export(context.Background(), src, dir, clock()); err != nil {
		t.Fatal(err)
	}
	dst := openStore(t, "copy.db")
	if err := export.Import(context.Background(), dst, dir); err != nil {
		t.Fatal(err)
	}
	before, err := src.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	after, err := dst.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("stored fields differ: before=%v after=%v", before, after)
	}
	dir2 := t.TempDir()
	if err := export.Export(context.Background(), dst, dir2, clock()); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"accounts", "categories", "transactions", "entries", "allowance_rules", "import_batches", "balance_assertions", "changes", "manifest"} {
		a, err := os.ReadFile(filepath.Join(dir, name+".json"))
		if err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(filepath.Join(dir2, name+".json"))
		if err != nil {
			t.Fatal(err)
		}
		if string(a) != string(b) {
			t.Errorf("%s differs\n%s\n%s", name, a, b)
		}
	}
	// Guard against symmetric loss by checking every source SQL column in the exported row.
	for _, name := range []string{"accounts", "categories", "transactions", "entries", "allowance_rules", "import_batches", "balance_assertions", "changes"} {
		rows, err := raw.Query("SELECT * FROM " + name + " ORDER BY 1")
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := rows.Columns()
		b, _ := os.ReadFile(filepath.Join(dir, name+".json"))
		var exported []map[string]any
		if err := json.Unmarshal(b, &exported); err != nil {
			t.Fatal(err)
		}
		i := 0
		for rows.Next() {
			vs := make([]any, len(cols))
			ps := make([]any, len(cols))
			for j := range vs {
				ps[j] = &vs[j]
			}
			if err := rows.Scan(ps...); err != nil {
				t.Fatal(err)
			}
			for j, c := range cols {
				if _, ok := exported[i][c]; !ok {
					t.Errorf("%s missing %s=%v", name, c, vs[j])
				}
			}
			i++
		}
		_ = rows.Close()
	}
}
func migratedLegacyFixture(t *testing.T) *store.Store {
	t.Helper()
	path := filepath.Join(t.TempDir(), "legacy-v3.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = raw.Close() }()
	for _, name := range []string{"0001_init.sql", "0002_allowance.sql", "0003_oauth.sql"} {
		b, err := os.ReadFile(filepath.Join("../store/migrations", name))
		if err != nil {
			t.Fatal(err)
		}
		rawExec(t, raw, string(b))
	}
	rawExec(t, raw, "UPDATE schema_meta SET version=3")
	for _, name := range []string{"accounts", "categories", "transactions", "entries", "allowance_rules"} {
		b, err := os.ReadFile(filepath.Join("testdata/format1", name+".json"))
		if err != nil {
			t.Fatal(err)
		}
		var rows []map[string]any
		if err := json.Unmarshal(b, &rows); err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			if name == "accounts" || name == "entries" || name == "allowance_rules" {
				col := "amount"
				if name == "accounts" {
					col = "opening"
				}
				cur, err := money.ParseCurrency(row["currency"].(string))
				if err != nil {
					t.Fatal(err)
				}
				amount, err := money.Parse(row[col].(string), cur)
				if err != nil {
					t.Fatal(err)
				}
				row[col] = amount.Minor()
			}
			if name == "allowance_rules" {
				for d := time.Sunday; d <= time.Saturday; d++ {
					if row["week_start_day"] == d.String() {
						row["week_start_day"] = int(d)
						break
					}
				}
			}
			cols := []string{}
			marks := []string{}
			vals := []any{}
			for col, v := range row {
				cols = append(cols, col)
				marks = append(marks, "?")
				vals = append(vals, v)
			}
			rawExec(t, raw, "INSERT INTO "+name+" ("+strings.Join(cols, ",")+") VALUES ("+strings.Join(marks, ",")+")", vals...)
		}
	}
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// R12.11
func TestImportFormat1MatchesMigration(t *testing.T) {
	dst := openStore(t, "legacy.db")
	if err := export.Import(context.Background(), dst, "testdata/format1"); err != nil {
		t.Fatal(err)
	}
	migrated := migratedLegacyFixture(t)
	want, err := migrated.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got, err := dst.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"accounts", "transactions", "allowance_rules"} {
		for _, row := range want.Tables[name] {
			delete(row, "updated_at")
		}
		for _, row := range got.Tables[name] {
			delete(row, "updated_at")
		}
	}
	if !reflect.DeepEqual(want, got) {
		t.Fatalf("legacy import differs from migration: want=%v got=%v", want, got)
	}
	out := t.TempDir()
	if err := export.Export(context.Background(), dst, out, clock()); err != nil {
		t.Fatal(err)
	}
	m := readManifest(t, out)
	if m["format"] != float64(4) {
		t.Fatalf("format=%v", m["format"])
	}
	b, err := os.ReadFile(filepath.Join(out, "entries.json"))
	if err != nil {
		t.Fatal(err)
	}
	var es []map[string]any
	if err := json.Unmarshal(b, &es); err != nil {
		t.Fatal(err)
	}
	b, err = os.ReadFile("testdata/format1/transactions.json")
	if err != nil {
		t.Fatal(err)
	}
	var ts []map[string]any
	if err := json.Unmarshal(b, &ts); err != nil {
		t.Fatal(err)
	}
	cats := map[string]any{}
	for _, tr := range ts {
		if tr["kind"] != "transfer" {
			cats[tr["id"].(string)] = tr["category_id"]
		}
	}
	for _, e := range es {
		if e["category_id"] != cats[e["transaction_id"].(string)] {
			t.Errorf("entry category not migrated: %v", e)
		}
		if e["rev"] != float64(1) {
			t.Errorf("legacy rev=%v", e["rev"])
		}
	}
}

// R12.12
func TestImportRestoresRevision(t *testing.T) {
	src, raw := migrationSource(t)
	enrich(t, raw)
	dir := t.TempDir()
	if err := export.Export(context.Background(), src, dir, clock()); err != nil {
		t.Fatal(err)
	}
	dst := openStore(t, "revision.db")
	if err := export.Import(context.Background(), dst, dir); err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	if err := export.Export(context.Background(), dst, out, clock()); err != nil {
		t.Fatal(err)
	}
	m := readManifest(t, out)
	if m["revision"] != float64(8) || m["baseline"] != float64(3) {
		t.Fatalf("metadata=%v", m)
	}
	b, err := os.ReadFile(filepath.Join(out, "changes.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cs []map[string]any
	if err := json.Unmarshal(b, &cs); err != nil {
		t.Fatal(err)
	}
	if len(cs) != 1 || cs[0]["id"] != float64(42) {
		t.Fatalf("change ids=%s", b)
	}
}

// R12.12b: only the store primitive; service-wide write wiring belongs to D-T4.
func TestWriteAfterImportMonotonic(t *testing.T) {
	src, raw := migrationSource(t)
	enrich(t, raw)
	dir := t.TempDir()
	if err := export.Export(context.Background(), src, dir, clock()); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "next.db")
	dst, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dst.Close() }()
	if err := export.Import(context.Background(), dst, dir); err != nil {
		t.Fatal(err)
	}
	writer, ok := any(dst).(interface {
		BumpRevision(context.Context, *sql.Tx) (int64, error)
	})
	if !ok {
		t.Fatal("store has no transactional revision primitive")
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	rev, err := writer.BumpRevision(context.Background(), tx)
	if err != nil {
		t.Fatal(err)
	}
	if rev != 9 {
		t.Fatalf("revision=%d want 9", rev)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	tx, err = db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	rev, err = writer.BumpRevision(context.Background(), tx)
	if err != nil {
		t.Fatal(err)
	}
	if rev != 9 {
		t.Fatalf("rollback consumed revision: %d", rev)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

// R12.13
func TestExportExcludesSecrets(t *testing.T) {
	src, raw := migrationSource(t)
	rawExec(t, raw, `INSERT INTO api_tokens (id,hash,scope,created_at) VALUES ('synthetic-token-id','synthetic-api-secret','read','2026-12-22T10:00:00Z');
 INSERT INTO preview_tokens VALUES ('synthetic-preview-secret','import','synthetic-input','write','2026-12-23T10:00:00Z',NULL);
 INSERT INTO idempotency_records VALUES ('synthetic-idempotency-secret','create','synthetic-request',201,'{}','2026-12-22T10:00:00Z');
 INSERT INTO oauth_clients VALUES ('synthetic-oauth-secret','Synthetic','[]','2026-12-22T10:00:00Z');`)
	dir := t.TempDir()
	if err := export.Export(context.Background(), src, dir, clock()); err != nil {
		t.Fatal(err)
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		b, err := os.ReadFile(filepath.Join(dir, f.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "secret") || strings.Contains(f.Name(), "token") || strings.Contains(f.Name(), "oauth") || strings.Contains(f.Name(), "idempotency") {
			t.Errorf("secret exported in %s", f.Name())
		}
	}
}

// R12.8c: a required date that is empty is rejected, not stored.
func TestImportRejectsEmptyRequiredDate(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"accounts", "allowance_rules", "categories", "entries", "manifest", "transactions"} {
		b, err := os.ReadFile(filepath.Join("testdata", "format1", f+".json"))
		if err != nil {
			t.Fatal(err)
		}
		if f == "accounts" {
			var rows []map[string]any
			if err := json.Unmarshal(b, &rows); err != nil {
				t.Fatal(err)
			}
			rows[0]["opening_date"] = ""
			if b, err = json.Marshal(rows); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(dir, f+".json"), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := export.Import(context.Background(), openStore(t, "empty-date.db"), dir); err == nil {
		t.Fatal("empty opening_date accepted")
	}
}

// R12.8b: a required timestamp that is empty is rejected, not stored.
func TestImportRejectsEmptyRequiredTimestamp(t *testing.T) {
	ctx := context.Background()
	db, _ := populated(t)
	dir := filepath.Join(t.TempDir(), "out")
	if err := export.Export(ctx, db, dir, clock()); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "accounts.json")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var rows []map[string]any
	if err := json.Unmarshal(b, &rows); err != nil {
		t.Fatal(err)
	}
	rows[0]["updated_at"] = ""
	if b, err = json.Marshal(rows); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := export.Import(ctx, openStore(t, "empty-ts.db"), dir); err == nil {
		t.Fatal("empty updated_at accepted")
	}
}

// R12.8: the importer applies the ledger's own rules (empty account name).
func TestImportRejectsInvalidDomainRows(t *testing.T) {
	ctx := context.Background()
	for name, mutate := range map[string]func(r map[string]any){
		"empty name": func(r map[string]any) { r["name"] = "" },
		"bad kind":   func(r map[string]any) { r["kind"] = "piggy" },
	} {
		db, _ := populated(t)
		dir := filepath.Join(t.TempDir(), "out")
		if err := export.Export(ctx, db, dir, clock()); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "accounts.json")
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var rows []map[string]any
		if err := json.Unmarshal(b, &rows); err != nil {
			t.Fatal(err)
		}
		mutate(rows[0])
		if b, err = json.Marshal(rows); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := export.Import(ctx, openStore(t, "bad-domain.db"), dir); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}
