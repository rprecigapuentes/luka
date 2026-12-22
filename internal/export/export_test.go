package export_test

import (
	"context"
	"encoding/json"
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
	wantRows := map[string]int{"accounts": 3, "categories": 2, "transactions": 4, "entries": 5, "allowance_rules": 2}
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
	if err := export.Import(ctx, openStore(t, "old.db"), dir); err != nil {
		t.Fatalf("schema 2 export rejected: %v", err)
	}
}
