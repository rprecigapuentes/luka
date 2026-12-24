package store

import (
	"context"
	"database/sql"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// apiTokenPhases are the phase markers (`-- phase: <name>`) migration 0006 must
// carry, so failure can be injected after each of them (R34.7c): the new table
// is created, the rows are copied, the old table is dropped and the new one
// renamed.
var apiTokenPhases = []string{"create", "copy", "swap"}

// seededTokens are the version-5 rows every test in this file starts from.
// The hashes are synthetic placeholders, not credentials.
const seededTokens = `INSERT INTO api_tokens (hash,scope,created_at,expires_at,revoked_at) VALUES
 ('synthetic-hash-read','read','2026-12-20T10:00:00Z','2027-12-20T10:00:00Z',NULL),
 ('synthetic-hash-write','write','2026-12-21T10:00:00Z',NULL,NULL),
 ('synthetic-hash-revoked','read','2026-12-22T10:00:00.123456789Z','2027-01-22T10:00:00Z','2026-12-23T10:00:00Z')`

// v5 is a version-5 database (bills applied, nothing newer) with three
// api_tokens rows, opened the way Open does (foreign keys on).
func v5(t *testing.T) *Store {
	t.Helper()
	s := v4(t)
	body, err := migrationFS.ReadFile("migrations/0005_bills.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.apply(context.Background(), 5, string(body)); err != nil {
		t.Fatal(err)
	}
	mustSQL(t, s.db, seededTokens)
	if got := scalar(t, s, "SELECT version FROM schema_meta"); got != int64(5) {
		t.Fatalf("fixture version=%v, want 5", got)
	}
	return s
}

// schemaObjects lists every table and index name, to compare before and after.
func schemaObjects(t *testing.T, s *Store) []string {
	t.Helper()
	rows, err := s.db.Query(`SELECT type || ':' || name FROM sqlite_master ORDER BY 1`)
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
	return out
}

type colInfo struct {
	Type    string
	NotNull bool
	PK      bool
}

func apiTokenColumns(t *testing.T, s *Store) map[string]colInfo {
	t.Helper()
	rows, err := s.db.Query(`SELECT name, type, "notnull", pk FROM pragma_table_info('api_tokens')`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]colInfo{}
	for rows.Next() {
		var name, typ string
		var nn, pk int
		if err := rows.Scan(&name, &typ, &nn, &pk); err != nil {
			t.Fatal(err)
		}
		out[name] = colInfo{typ, nn == 1, pk > 0}
	}
	return out
}

type tokenRow struct {
	ID, Hash, Scope, Created string
	Label, Expires, Revoked  sql.NullString
}

func tokenRows(t *testing.T, s *Store) []tokenRow {
	t.Helper()
	rows, err := s.db.Query(`SELECT id, label, hash, scope, created_at, expires_at, revoked_at FROM api_tokens ORDER BY hash`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []tokenRow
	for rows.Next() {
		var r tokenRow
		if err := rows.Scan(&r.ID, &r.Label, &r.Hash, &r.Scope, &r.Created, &r.Expires, &r.Revoked); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

func wantShape(t *testing.T, s *Store) {
	t.Helper()
	want := map[string]colInfo{
		"id":         {"TEXT", true, true}, // STRICT tables make a primary key NOT NULL
		"label":      {"TEXT", false, false},
		"hash":       {"TEXT", true, false},
		"scope":      {"TEXT", true, false},
		"created_at": {"TEXT", true, false},
		"expires_at": {"TEXT", false, false},
		"revoked_at": {"TEXT", false, false},
	}
	if got := apiTokenColumns(t, s); !reflect.DeepEqual(got, want) {
		t.Fatalf("api_tokens columns = %v, want %v", got, want)
	}
	if got := scalar(t, s, "SELECT strict FROM pragma_table_list WHERE name='api_tokens'"); got != int64(1) {
		t.Fatalf("api_tokens is not STRICT: %v", got)
	}
}

// R34.7b: the rebuild keeps every row, generates ids, and admits the export scope.
func TestMigrateApiTokenScopeExport(t *testing.T) {
	s := v5(t)
	if err := s.migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := scalar(t, s, "SELECT version FROM schema_meta"); got != int64(6) {
		t.Fatalf("version=%v, want 6", got)
	}
	wantShape(t, s)

	rows := tokenRows(t, s)
	if len(rows) != 3 {
		t.Fatalf("%d rows kept, want 3: %+v", len(rows), rows)
	}
	want := []tokenRow{
		{Hash: "synthetic-hash-read", Scope: "read", Created: "2026-12-20T10:00:00Z", Expires: sql.NullString{String: "2027-12-20T10:00:00Z", Valid: true}},
		{Hash: "synthetic-hash-revoked", Scope: "read", Created: "2026-12-22T10:00:00.123456789Z", Expires: sql.NullString{String: "2027-01-22T10:00:00Z", Valid: true}, Revoked: sql.NullString{String: "2026-12-23T10:00:00Z", Valid: true}},
		{Hash: "synthetic-hash-write", Scope: "write", Created: "2026-12-21T10:00:00Z"},
	}
	ids := map[string]bool{}
	for i, r := range rows {
		if r.ID == "" || len(r.ID) > 32 || strings.Contains(r.ID, r.Hash) || ids[r.ID] {
			t.Errorf("row %d has a bad generated id %q (want non-empty, at most 32 chars, distinct, not the hash)", i, r.ID)
		}
		ids[r.ID] = true
		if r.Label.Valid {
			t.Errorf("row %d: label %q, want NULL for an old row", i, r.Label.String)
		}
		got := r
		got.ID, got.Label = "", sql.NullString{}
		if !reflect.DeepEqual(got, want[i]) {
			t.Errorf("row %d changed: got %+v, want %+v", i, got, want[i])
		}
	}

	// The new scope and the new key constraints.
	insert := func(id, hash, scope string) error {
		_, err := s.db.Exec(`INSERT INTO api_tokens (id,label,hash,scope,created_at) VALUES (?,?,?,?, '2026-12-24T10:00:00Z')`, id, "laptop", hash, scope)
		return err
	}
	if err := insert("new-export", "synthetic-hash-export", "export"); err != nil {
		t.Fatalf("export scope refused: %v", err)
	}
	for name, err := range map[string]error{
		"unknown scope":  insert("x1", "synthetic-hash-x1", "admin"),
		"duplicate hash": insert("x2", "synthetic-hash-export", "export"),
		"duplicate id":   insert("new-export", "synthetic-hash-x3", "export"),
	} {
		if err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if _, err := s.db.Exec(`INSERT INTO api_tokens (id,hash,scope,created_at) VALUES (NULL,'synthetic-hash-null','export','2026-12-24T10:00:00Z')`); err == nil {
		t.Error("NULL id accepted")
	}

	if got := scalar(t, s, "PRAGMA foreign_keys"); got != int64(1) {
		t.Fatalf("foreign keys=%v after migration, want 1", got)
	}
	// A second migrate is a no-op: the ids do not change.
	before := tokenRows(t, s)
	if err := s.migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, tokenRows(t, s)) {
		t.Fatal("a second migrate changed the rows")
	}
}

// R34.7b: a database created from nothing ends in the same shape.
func TestOpenFreshHasExportTokenShape(t *testing.T) {
	s, err := Open(t.TempDir() + "/fresh.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	wantShape(t, s)
	if _, err := s.db.Exec(`INSERT INTO api_tokens (id,hash,scope,created_at) VALUES ('a','synthetic-hash-a','export','2026-12-24T10:00:00Z')`); err != nil {
		t.Fatalf("export scope refused on a fresh database: %v", err)
	}
}

// R34.7c: a failure injected after each phase leaves version 5 and the rows unchanged.
func TestMigrateApiTokensRollsBack(t *testing.T) {
	for _, phase := range apiTokenPhases {
		t.Run(phase, func(t *testing.T) {
			s := v5(t)
			before := dumpAll(t, s)
			objects := schemaObjects(t, s)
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
				t.Fatalf("failure hook was not reached: migration 0006 has no `-- phase: %s` marker", phase)
			}
			if got := scalar(t, s, "SELECT version FROM schema_meta"); got != int64(5) {
				t.Fatalf("version=%v, want 5", got)
			}
			if got := schemaObjects(t, s); !reflect.DeepEqual(got, objects) {
				t.Fatalf("tables or indexes changed: before %v after %v", objects, got)
			}
			if _, ok := apiTokenColumns(t, s)["id"]; ok {
				t.Error("api_tokens already has the new shape")
			}
			if !reflect.DeepEqual(before, dumpAll(t, s)) {
				t.Fatal("rollback changed content")
			}
			if got := scalar(t, s, "PRAGMA foreign_keys"); got != int64(1) {
				t.Fatalf("foreign keys=%v, want 1", got)
			}
			// A retry must succeed and keep the rows.
			s.migrateHook = nil
			if err := s.migrate(context.Background()); err != nil {
				t.Fatal(err)
			}
			if got := scalar(t, s, "SELECT version FROM schema_meta"); got != int64(6) {
				t.Fatalf("version=%v after retry, want 6", got)
			}
			wantShape(t, s)
			var hashes []string
			for _, r := range tokenRows(t, s) {
				hashes = append(hashes, r.Hash)
			}
			if !sort.StringsAreSorted(hashes) || len(hashes) != 3 {
				t.Fatalf("rows after retry: %v", hashes)
			}
		})
	}
}

// R34.7d: a foreign key row found before commit aborts the migration, and
// foreign keys read on afterwards on the same store.
func TestMigrateApiTokensForeignKeyCheck(t *testing.T) {
	s := v5(t)
	mustSQL(t, s.db, "PRAGMA foreign_keys=OFF")
	mustSQL(t, s.db, "UPDATE entries SET account_id='missing' WHERE id=11")
	mustSQL(t, s.db, "PRAGMA foreign_keys=ON")
	before := dumpAll(t, s)
	if err := s.migrate(context.Background()); err == nil {
		t.Fatal("foreign key violation committed")
	}
	if got := scalar(t, s, "SELECT version FROM schema_meta"); got != int64(5) {
		t.Fatalf("version=%v, want 5", got)
	}
	if _, ok := apiTokenColumns(t, s)["id"]; ok {
		t.Error("api_tokens was rebuilt although the check failed")
	}
	if !reflect.DeepEqual(before, dumpAll(t, s)) {
		t.Fatal("failed check changed the database")
	}
	if got := scalar(t, s, "PRAGMA foreign_keys"); got != int64(1) {
		t.Fatalf("foreign keys=%v after the abort, want 1", got)
	}
	// With the row repaired the same store migrates, and keys are still on.
	mustSQL(t, s.db, "PRAGMA foreign_keys=OFF")
	mustSQL(t, s.db, "UPDATE entries SET account_id='a' WHERE id=11")
	mustSQL(t, s.db, "PRAGMA foreign_keys=ON")
	if err := s.migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := scalar(t, s, "SELECT version FROM schema_meta"); got != int64(6) {
		t.Fatalf("version=%v after repair, want 6", got)
	}
	wantShape(t, s)
	if got := scalar(t, s, "PRAGMA foreign_keys"); got != int64(1) {
		t.Fatalf("foreign keys=%v after migration, want 1", got)
	}
}
