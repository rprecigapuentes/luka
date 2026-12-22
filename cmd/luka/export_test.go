package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rprecigapuentes/luka/internal/service"
	"github.com/rprecigapuentes/luka/internal/store"
)

func seedDB(t *testing.T, path string) {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	svc := service.New(db)
	if _, err := svc.CreateAccount(ctx, service.AccountInput{ID: "main", Name: "Main", Kind: "savings", Currency: "COP", Opening: "100000", OpeningDate: "2026-12-01"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.CreateCategory(ctx, service.CategoryInput{ID: "food", Name: "Food", InAllowance: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RecordExpense(ctx, service.ExpenseInput{Amount: "25000", Account: "main", Category: "food", Date: "2026-12-02", IdempotencyKey: "k", Source: "cli"}); err != nil {
		t.Fatal(err)
	}
}

func balanceOf(t *testing.T, path string) string {
	t.Helper()
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	b, err := service.New(db).Balances(context.Background())
	if err != nil || len(b.Accounts) != 1 {
		t.Fatalf("Balances: %+v, %v", b, err)
	}
	return b.Accounts[0].Balance
}

func cli(args ...string) (int, string) {
	var out, errOut bytes.Buffer
	code := run(args, strings.NewReader(""), &out, &errOut)
	return code, out.String() + errOut.String()
}

// R5.1 and R5.2 through the commands.
func TestExportThenImportRebuildsTheDatabase(t *testing.T) {
	dir := t.TempDir()
	src, dump, dst := filepath.Join(dir, "src.db"), filepath.Join(dir, "dump"), filepath.Join(dir, "new", "copy.db")
	seedDB(t, src)
	if code, out := cli("export", "--db", src, dump); code != 0 {
		t.Fatalf("export: %d %s", code, out)
	}
	if _, err := os.Stat(filepath.Join(dump, "manifest.json")); err != nil {
		t.Fatal(err)
	}
	if code, out := cli("import", "--db", dst, dump); code != 0 {
		t.Fatalf("import: %d %s", code, out)
	}
	if got := balanceOf(t, dst); got != "75000.00" {
		t.Fatalf("imported balance = %s, want 75000.00", got)
	}
	// A database that already has data is never overwritten.
	if code, _ := cli("import", "--db", dst, dump); code == 0 {
		t.Fatal("import into a database with data succeeded")
	}
	if got := balanceOf(t, dst); got != "75000.00" {
		t.Fatalf("balance changed to %s", got)
	}
}

func TestFailedImportLeavesNoDatabaseBehind(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad")
	if err := os.MkdirAll(bad, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bad, "manifest.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "luka.db")
	if code, _ := cli("import", "--db", dst, bad); code == 0 {
		t.Fatal("bad export accepted")
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "luka.db") {
			t.Fatalf("left %s behind", e.Name())
		}
	}
}

func TestExportAndImportNeedADirectory(t *testing.T) {
	for _, cmd := range []string{"export", "import"} {
		if code, out := cli(cmd, "--db", filepath.Join(t.TempDir(), "x.db")); code != 2 || !strings.Contains(out, "usage") {
			t.Errorf("%s without a directory: code %d, %q", cmd, code, out)
		}
	}
}
