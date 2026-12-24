package export_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/rprecigapuentes/luka/internal/export"
	"github.com/rprecigapuentes/luka/internal/store"
)

// billsSource is the synthetic version-3 database of migrationSource (account
// 'a' in USD, category 'food', expense 't') migrated to the newest schema, plus
// bills rows of every shape, a reminder_state row and an idempotency record.
// Amounts are minor units in the database.
func billsSource(t *testing.T) (*store.Store, *sql.DB) {
	t.Helper()
	src, raw := migrationSource(t)
	rawExec(t, raw, `
 INSERT INTO transactions(id,date,kind,description,idempotency_key,source,created_at,voided_at,void_reason) VALUES
  ('inc','2026-12-23','income','Pay','k-inc','cli','2026-12-22T10:00:00Z',NULL,NULL),
  ('inc2','2026-12-24','income','Spare pay','k-inc2','cli','2026-12-22T10:00:00Z',NULL,NULL),
  ('gone','2026-12-20','expense','Typo','k-gone','mcp','2026-12-22T10:00:00Z','2026-12-21T10:00:00Z','typo');
 INSERT INTO entries(transaction_id,account_id,amount,currency) VALUES ('inc','a',5000,'USD'),('inc2','a',700,'USD'),('gone','a',-900,'USD');
 INSERT INTO obligations(id,kind,direction,name,payee,amount,amount_kind,amount_min,amount_max,currency,account_id,category_id,frequency,interval_n,due_day,due_month,due_weekday,weekend_rule,due_on,starts_on,ends_on,auto_debit,late_fee,notes,created_at,source,rev) VALUES
  ('o-rent','recurring','outflow','Synthetic rent','Landlord',12050,'variable',10000,15000,'USD','a','food','monthly',1,5,NULL,NULL,'next',NULL,'2026-01-05','2027-12-31',1,500,'Synthetic note','2026-12-22T10:00:00Z','mcp',3),
  ('o-gym','recurring','outflow','Synthetic gym',NULL,3000,'fixed',NULL,NULL,'USD',NULL,NULL,'weekly',2,NULL,NULL,1,'none',NULL,'2026-12-01',NULL,0,NULL,NULL,'2026-12-22T10:00:00Z','cli',0),
  ('o-ins','recurring','outflow','Synthetic insurance','Insurer',20000,'fixed',NULL,NULL,'EUR','a','food','yearly',1,29,2,NULL,'previous',NULL,'2026-02-28',NULL,0,0,NULL,'2026-12-22T10:00:00Z','mcp',1),
  ('o-tax','one_off','outflow','Synthetic tax',NULL,45000,'fixed',NULL,NULL,'USD','a','food',NULL,NULL,NULL,NULL,NULL,'none','2026-12-31','2026-12-01',NULL,0,NULL,NULL,'2026-12-22T10:00:00Z','mcp',0),
  ('o-sal','recurring','inflow','Synthetic salary','Employer',500000,'fixed',NULL,NULL,'USD','a',NULL,'monthly',1,28,NULL,NULL,'previous',NULL,'2026-01-28',NULL,0,NULL,NULL,'2026-12-22T10:00:00Z','mcp',2);
 INSERT INTO obligation_payments(id,obligation_id,due_date,expected_amount,status,paid_on,transaction_id,created_tx,voided_at,void_reason,voided_source,created_at,source,rev) VALUES
  ('p-paid','o-rent','2026-12-05',12050,'paid','2026-12-04','t',0,NULL,NULL,NULL,'2026-12-22T10:00:00Z','mcp',1),
  ('p-skip','o-rent','2027-01-05',12050,'skipped',NULL,NULL,0,NULL,NULL,NULL,'2026-12-22T10:00:00Z','mcp',0),
  ('p-void','o-rent','2026-11-05',11000,'paid','2026-11-05','gone',1,'2026-12-21T10:00:00Z','typo','mcp','2026-11-05T10:00:00Z','mcp',4),
  ('p-in','o-sal','2026-12-28',500000,'paid','2026-12-23','inc',1,NULL,NULL,NULL,'2026-12-22T10:00:00Z','cli',0);
 INSERT INTO reminder_state(id,last_run_on,attempt_day,attempts,next_attempt_at) VALUES (1,'2026-12-22','2026-12-23',2,'2026-12-23T11:00:00Z');
 INSERT INTO idempotency_records VALUES ('synthetic-idempotency-secret','create','synthetic-request',201,'{}','2026-12-22T10:00:00Z');
 UPDATE schema_meta SET revision=8,baseline=3;`)
	return src, raw
}

func exportBills(t *testing.T) (string, *store.Store, *sql.DB) {
	t.Helper()
	src, raw := billsSource(t)
	dir := t.TempDir()
	if err := export.Export(context.Background(), src, dir, clock()); err != nil {
		t.Fatal(err)
	}
	return dir, src, raw
}

func readRows(t *testing.T, dir, name string) []map[string]any {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var rows []map[string]any
	if err := json.Unmarshal(b, &rows); err != nil {
		t.Fatal(err)
	}
	return rows
}

func byID(rows []map[string]any) map[string]map[string]any {
	out := map[string]map[string]any{}
	for _, r := range rows {
		out[r["id"].(string)] = r
	}
	return out
}

func copyDir(t *testing.T, src string) string {
	t.Helper()
	dst := t.TempDir()
	entries, err := os.ReadDir(src)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(src, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dst, e.Name()), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dst
}

// editTable rewrites one table file and keeps the manifest's row count honest.
func editTable(t *testing.T, dir, name string, f func([]map[string]any) []map[string]any) {
	t.Helper()
	rows := f(readRows(t, dir, name))
	b, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name+".json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	mb, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(mb, &m); err != nil {
		t.Fatal(err)
	}
	m["tables"].(map[string]any)[name].(map[string]any)["rows"] = len(rows)
	if mb, err = json.Marshal(m); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), mb, 0o600); err != nil {
		t.Fatal(err)
	}
}

func snapshotRows(t *testing.T, db *store.Store, table string) []map[string]any {
	t.Helper()
	snap, err := db.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	rows, ok := snap.Tables[table]
	if !ok {
		t.Fatalf("snapshot has no table %s", table)
	}
	return rows
}

// R32.1
func TestExportFormat3Bills(t *testing.T) {
	dir, _, raw := exportBills(t)
	m := readManifest(t, dir)
	if m["format"] != float64(3) || m["schema_version"] != float64(5) {
		t.Fatalf("format=%v schema_version=%v, want 3 and 5", m["format"], m["schema_version"])
	}
	tables := m["tables"].(map[string]any)
	for name, rows := range map[string]int{"obligations": 5, "obligation_payments": 4} {
		info, ok := tables[name].(map[string]any)
		if !ok || info["rows"] != float64(rows) || info["file"] != name+".json" {
			t.Errorf("manifest %s = %v, want %d rows in %s.json", name, tables[name], rows, name)
		}
		if got := len(readRows(t, dir, name)); got != rows {
			t.Errorf("%s.json has %d rows, want %d", name, got, rows)
		}
	}
	if len(tables) != 10 {
		t.Errorf("manifest lists %d tables, want 10", len(tables))
	}
	obs := byID(readRows(t, dir, "obligations"))
	rent := obs["o-rent"]
	for col, want := range map[string]any{"amount": "120.50", "amount_min": "100.00", "amount_max": "150.00", "late_fee": "5.00", "kind": "recurring", "direction": "outflow", "frequency": "monthly", "weekend_rule": "next", "starts_on": "2026-01-05", "ends_on": "2027-12-31", "auto_debit": float64(1), "due_day": float64(5), "interval_n": float64(1), "rev": float64(3), "source": "mcp", "currency": "USD", "account_id": "a", "category_id": "food", "payee": "Landlord", "notes": "Synthetic note"} {
		if rent[col] != want {
			t.Errorf("o-rent %s = %v (%T), want %v", col, rent[col], rent[col], want)
		}
	}
	if gym := obs["o-gym"]; gym["account_id"] != nil || gym["late_fee"] != nil || gym["due_weekday"] != float64(1) || gym["amount"] != "30.00" {
		t.Errorf("o-gym = %v", gym)
	}
	if obs["o-sal"]["direction"] != "inflow" || obs["o-sal"]["amount"] != "5000.00" || obs["o-tax"]["due_on"] != "2026-12-31" {
		t.Errorf("inflow or one-off row wrong: %v %v", obs["o-sal"], obs["o-tax"])
	}
	pays := byID(readRows(t, dir, "obligation_payments"))
	if p := pays["p-paid"]; p["expected_amount"] != "120.50" || p["transaction_id"] != "t" || p["status"] != "paid" || p["paid_on"] != "2026-12-04" || p["due_date"] != "2026-12-05" || p["created_tx"] != float64(0) {
		t.Errorf("p-paid = %v", p)
	}
	if p := pays["p-void"]; p["voided_at"] != "2026-12-21T10:00:00Z" || p["void_reason"] != "typo" || p["voided_source"] != "mcp" || p["created_tx"] != float64(1) || p["expected_amount"] != "110.00" {
		t.Errorf("p-void = %v", p)
	}
	if p := pays["p-skip"]; p["transaction_id"] != nil || p["status"] != "skipped" {
		t.Errorf("p-skip = %v", p)
	}
	// Every stored column is exported (guards against a silently dropped field).
	for _, name := range []string{"obligations", "obligation_payments"} {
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
	}
}

// R32.2
func TestImportLegacyEmptyBills(t *testing.T) {
	ctx := context.Background()
	check := func(t *testing.T, dir string) {
		t.Helper()
		dst := openStore(t, "legacy.db")
		if err := export.Import(ctx, dst, dir); err != nil {
			t.Fatal(err)
		}
		for _, table := range []string{"obligations", "obligation_payments"} {
			if rows := snapshotRows(t, dst, table); len(rows) != 0 {
				t.Errorf("%s has %d rows after a legacy import, want 0", table, len(rows))
			}
		}
		// The imported database is a normal format-3 source afterwards.
		out := t.TempDir()
		if err := export.Export(ctx, dst, out, clock()); err != nil {
			t.Fatal(err)
		}
		if readManifest(t, out)["format"] != float64(3) {
			t.Error("re-export is not format 3")
		}
	}
	t.Run("format 1", func(t *testing.T) { check(t, "testdata/format1") })
	t.Run("format 2", func(t *testing.T) {
		dir, _, _ := exportBills(t)
		m := readManifest(t, dir)
		delete(m["tables"].(map[string]any), "obligations")
		delete(m["tables"].(map[string]any), "obligation_payments")
		m["format"] = 2
		m["schema_version"] = 4
		b, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "manifest.json"), b, 0o600); err != nil {
			t.Fatal(err)
		}
		for _, f := range []string{"obligations.json", "obligation_payments.json", "checksums.json"} {
			if err := os.Remove(filepath.Join(dir, f)); err != nil {
				t.Fatal(err)
			}
		}
		check(t, dir)
	})
}

// R32.3
func TestExportImportBillsRoundTrip(t *testing.T) {
	ctx := context.Background()
	dir, src, _ := exportBills(t)
	dst := openStore(t, "bills-copy.db")
	if err := export.Import(ctx, dst, dir); err != nil {
		t.Fatal(err)
	}
	for table, n := range map[string]int{"obligations": 5, "obligation_payments": 4} {
		if rows := snapshotRows(t, dst, table); len(rows) != n {
			t.Fatalf("%s has %d rows after import, want %d", table, len(rows), n)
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
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("stored fields differ: before=%v after=%v", before, after)
	}
	out := t.TempDir()
	if err := export.Export(ctx, dst, out, clock()); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"obligations", "obligation_payments", "transactions", "manifest"} {
		a, err := os.ReadFile(filepath.Join(dir, name+".json"))
		if err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(filepath.Join(out, name+".json"))
		if err != nil {
			t.Fatal(err)
		}
		if string(a) != string(b) {
			t.Errorf("%s.json differs after a round trip\n%s\n%s", name, a, b)
		}
	}
}

// R32.4
func TestImportRejectsInvalidBills(t *testing.T) {
	ctx := context.Background()
	good, _, _ := exportBills(t)
	// Control: the untouched export imports.
	if err := export.Import(ctx, openStore(t, "control.db"), good); err != nil {
		t.Fatalf("valid export rejected: %v", err)
	}
	set := func(table, id string, kv map[string]any) func(*testing.T, string) {
		return func(t *testing.T, dir string) {
			editTable(t, dir, table, func(rows []map[string]any) []map[string]any {
				for _, r := range rows {
					if r["id"] == id {
						for k, v := range kv {
							r[k] = v
						}
					}
				}
				return rows
			})
		}
	}
	cases := map[string]func(*testing.T, string){
		"kind outside the set":       set("obligations", "o-gym", map[string]any{"kind": "daily"}),
		"direction outside the set":  set("obligations", "o-gym", map[string]any{"direction": "sideways"}),
		"frequency outside the set":  set("obligations", "o-gym", map[string]any{"frequency": "daily"}),
		"weekend rule":               set("obligations", "o-gym", map[string]any{"weekend_rule": "later"}),
		"amount kind":                set("obligations", "o-gym", map[string]any{"amount_kind": "range"}),
		"inflow with late fee":       set("obligations", "o-sal", map[string]any{"late_fee": "1.00"}),
		"inflow with auto debit":     set("obligations", "o-sal", map[string]any{"auto_debit": 1}),
		"fixed with amount_min":      set("obligations", "o-gym", map[string]any{"amount_min": "1.00"}),
		"amount_min above amount":    set("obligations", "o-rent", map[string]any{"amount_min": "999.00"}),
		"amount above amount_max":    set("obligations", "o-rent", map[string]any{"amount_max": "100.00"}),
		"zero amount":                set("obligations", "o-gym", map[string]any{"amount": "0.00"}),
		"amount with 3 decimals":     set("obligations", "o-gym", map[string]any{"amount": "30.001"}),
		"monthly without due day":    set("obligations", "o-rent", map[string]any{"due_day": nil}),
		"malformed start date":       set("obligations", "o-rent", map[string]any{"starts_on": "tomorrow"}),
		"unknown account":            set("obligations", "o-rent", map[string]any{"account_id": "ghost"}),
		"unknown category":           set("obligations", "o-rent", map[string]any{"category_id": "ghost"}),
		"payment unknown obligation": set("obligation_payments", "p-paid", map[string]any{"obligation_id": "ghost"}),
		"payment unknown tx":         set("obligation_payments", "p-paid", map[string]any{"transaction_id": "ghost"}),
		"payment bad status":         set("obligation_payments", "p-paid", map[string]any{"status": "pending"}),
		"skipped with transaction":   set("obligation_payments", "p-skip", map[string]any{"transaction_id": "inc2"}),
		"paid without transaction":   set("obligation_payments", "p-paid", map[string]any{"transaction_id": nil}),
		"void reason missing":        set("obligation_payments", "p-void", map[string]any{"void_reason": nil}),
		"zero expected amount":       set("obligation_payments", "p-paid", map[string]any{"expected_amount": "0.00"}),
		"duplicate occurrence": func(t *testing.T, dir string) {
			editTable(t, dir, "obligation_payments", func(rows []map[string]any) []map[string]any {
				for _, r := range rows {
					if r["id"] == "p-skip" {
						c := map[string]any{}
						for k, v := range r {
							c[k] = v
						}
						c["id"] = "p-skip-2"
						return append(rows, c)
					}
				}
				return rows
			})
		},
		"transaction linked twice": func(t *testing.T, dir string) {
			editTable(t, dir, "obligation_payments", func(rows []map[string]any) []map[string]any {
				for _, r := range rows {
					if r["id"] == "p-paid" {
						c := map[string]any{}
						for k, v := range r {
							c[k] = v
						}
						c["id"], c["due_date"] = "p-paid-2", "2027-02-05"
						return append(rows, c)
					}
				}
				return rows
			})
		},
		// Ledger rules of the service (R29.1b, R29.1c): a live payment links a
		// non-voided expense (income for an inflow) in the obligation's currency.
		"income linked to an outflow":           set("obligation_payments", "p-paid", map[string]any{"transaction_id": "inc2"}),
		"voided transaction under live payment": set("obligation_payments", "p-paid", map[string]any{"transaction_id": "gone"}),
		"expense linked to an inflow":           set("obligation_payments", "p-in", map[string]any{"transaction_id": "t"}),
		"transaction in another currency":       set("obligations", "o-rent", map[string]any{"currency": "EUR"}),
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			dir := copyDir(t, good)
			mutate(t, dir)
			dst := openStore(t, "bad-bills.db")
			if err := export.Import(ctx, dst, dir); err == nil {
				t.Fatal("invalid export accepted")
			}
			for _, table := range []string{"accounts", "transactions", "obligations", "obligation_payments"} {
				if rows := snapshotRows(t, dst, table); len(rows) != 0 {
					t.Fatalf("a rejected import left %d rows in %s", len(rows), table)
				}
			}
		})
	}
}

func listFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, f := range files {
		b, err := os.ReadFile(filepath.Join(dir, f.Name()))
		if err != nil {
			t.Fatal(err)
		}
		out[f.Name()] = string(b)
	}
	return out
}

// R32.5
func TestExportOmitsIdempotency(t *testing.T) {
	dir, _, _ := exportBills(t)
	if readManifest(t, dir)["format"] != float64(3) {
		t.Fatal("not a format 3 export")
	}
	if _, ok := readManifest(t, dir)["tables"].(map[string]any)["idempotency_records"]; ok {
		t.Error("manifest lists idempotency_records")
	}
	for name, body := range listFiles(t, dir) {
		if strings.Contains(name, "idempotency") || strings.Contains(body, "synthetic-idempotency-secret") || strings.Contains(body, "synthetic-request") {
			t.Errorf("idempotency data exported in %s", name)
		}
	}
}

// R32.6
func TestExportOmitsReminderState(t *testing.T) {
	ctx := context.Background()
	dir, _, _ := exportBills(t)
	if readManifest(t, dir)["format"] != float64(3) {
		t.Fatal("not a format 3 export")
	}
	if _, ok := readManifest(t, dir)["tables"].(map[string]any)["reminder_state"]; ok {
		t.Error("manifest lists reminder_state")
	}
	for name, body := range listFiles(t, dir) {
		if strings.Contains(name, "reminder") || strings.Contains(body, "attempt_day") || strings.Contains(body, "next_attempt_at") || strings.Contains(body, "last_run_on") {
			t.Errorf("reminder state exported in %s", name)
		}
	}
	// An import leaves the job state empty, so the job starts fresh.
	dst := openStore(t, "no-reminder.db")
	if err := export.Import(ctx, dst, dir); err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	if err := export.Export(ctx, dst, out, clock()); err != nil {
		t.Fatal(err)
	}
	for name, body := range listFiles(t, out) {
		if strings.Contains(body, "attempt_day") || strings.Contains(name, "reminder") {
			t.Errorf("reminder state in re-export %s", name)
		}
	}
}
