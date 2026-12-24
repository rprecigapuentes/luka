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
)

// The tests of BK-T6 at the store level: migration 0007 (R37.2, R37.2c,
// R37.2f). Every value is synthetic.

// backupAckPhases are the phase markers migration 0007 must carry, so failure
// can be injected after each of them: backup_acks is created, then
// served_exports.
var backupAckPhases = []string{"create_backup_acks", "create_served_exports"}

// v6 is a version-6 database (every migration but 0007 applied) with the
// three seeded api_tokens rows, opened the way Open does (foreign keys on).
func v6(t *testing.T) *Store {
	t.Helper()
	s := v5(t)
	body, err := migrationFS.ReadFile("migrations/0006_api_tokens_export.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.apply(context.Background(), 6, string(body)); err != nil {
		t.Fatal(err)
	}
	if got := scalar(t, s, "SELECT version FROM schema_meta"); got != int64(6) {
		t.Fatalf("fixture version=%v, want 6", got)
	}
	return s
}

func columnsOf(t *testing.T, s *Store, table string) map[string]colInfo {
	t.Helper()
	rows, err := s.db.Query(`SELECT name, type, "notnull", pk FROM pragma_table_info('` + table + `')`)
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

func wantBackupShape(t *testing.T, s *Store) {
	t.Helper()
	wantAcks := map[string]colInfo{
		"id":             {"INTEGER", false, true}, // INTEGER PRIMARY KEY: not flagged NOT NULL by table_info
		"machine":        {"TEXT", true, false},
		"archive_sha256": {"TEXT", true, false},
		"verified_at":    {"TEXT", true, false},
		"created_at":     {"TEXT", true, false},
	}
	wantServed := map[string]colInfo{
		"sha256":    {"TEXT", true, true}, // STRICT makes a primary key NOT NULL
		"served_at": {"TEXT", true, false},
	}
	for table, want := range map[string]map[string]colInfo{"backup_acks": wantAcks, "served_exports": wantServed} {
		got := columnsOf(t, s, table)
		// id of an INTEGER PRIMARY KEY may report notnull 0 or 1: accept both.
		if table == "backup_acks" {
			c := got["id"]
			c.NotNull = false
			got["id"] = c
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s columns = %v, want %v", table, got, want)
		}
		if st := scalar(t, s, "SELECT strict FROM pragma_table_list WHERE name='"+table+"'"); st != int64(1) {
			t.Fatalf("%s is not STRICT: %v", table, st)
		}
	}
	if sqlText := scalar(t, s, "SELECT sql FROM sqlite_master WHERE name='backup_acks'"); sqlText == nil || !strings.Contains(strings.ToUpper(sqlText.(string)), "AUTOINCREMENT") {
		t.Fatalf("backup_acks.id is not AUTOINCREMENT: %v", sqlText)
	}
}

// R37.2: schema version 7 adds backup_acks and served_exports, STRICT, and
// keeps every existing row.
func TestMigrateBackupAcks(t *testing.T) {
	s := v6(t)
	before := dumpAll(t, s)
	if err := s.migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := scalar(t, s, "SELECT version FROM schema_meta"); got != int64(7) {
		t.Fatalf("version=%v, want 7", got)
	}
	wantBackupShape(t, s)
	after := dumpAll(t, s)
	for name, rows := range before {
		if !reflect.DeepEqual(rows, after[name]) {
			t.Fatalf("table %s changed: before %v after %v", name, rows, after[name])
		}
	}
	if len(after["backup_acks"]) != 0 || len(after["served_exports"]) != 0 {
		t.Fatalf("the new tables start empty: %v %v", after["backup_acks"], after["served_exports"])
	}
	if got := scalar(t, s, "SELECT count(*) FROM api_tokens"); got != int64(3) {
		t.Fatalf("%v api_tokens rows kept, want 3", got)
	}
	if got := scalar(t, s, "PRAGMA foreign_keys"); got != int64(1) {
		t.Fatalf("foreign keys=%v after migration, want 1", got)
	}
	// The tables work: ids count up, a served hash is unique.
	mustSQL(t, s.db, `INSERT INTO backup_acks (machine,archive_sha256,verified_at,created_at) VALUES ('m','h','2026-12-20T10:00:00Z','2026-12-20T10:00:01Z')`)
	mustSQL(t, s.db, `INSERT INTO backup_acks (machine,archive_sha256,verified_at,created_at) VALUES ('m2','h','2026-12-20T10:00:00Z','2026-12-20T10:00:01Z')`)
	if got := scalar(t, s, "SELECT max(id) FROM backup_acks"); got != int64(2) {
		t.Fatalf("max(id)=%v, want 2", got)
	}
	mustSQL(t, s.db, `INSERT INTO served_exports (sha256,served_at) VALUES ('h','2026-12-20T10:00:00Z')`)
	if _, err := s.db.Exec(`INSERT INTO served_exports (sha256,served_at) VALUES ('h','2026-12-20T11:00:00Z')`); err == nil {
		t.Fatal("served_exports accepted a duplicate sha256")
	}
	// Migrating again is a no-op.
	if err := s.migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := scalar(t, s, "SELECT count(*) FROM backup_acks"); got != int64(2) {
		t.Fatalf("a second migrate changed backup_acks: %v rows", got)
	}
}

// Failure after each phase leaves version 6 and the content unchanged, and a
// retry succeeds.
func TestMigrateBackupAcksRollsBack(t *testing.T) {
	for _, phase := range backupAckPhases {
		t.Run(phase, func(t *testing.T) {
			s := v6(t)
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
				t.Fatalf("failure hook was not reached: migration 0007 has no `-- phase: %s` marker", phase)
			}
			if got := scalar(t, s, "SELECT version FROM schema_meta"); got != int64(6) {
				t.Fatalf("version=%v, want 6", got)
			}
			if got := schemaObjects(t, s); !reflect.DeepEqual(got, objects) {
				t.Fatalf("tables or indexes changed: before %v after %v", objects, got)
			}
			if tableExists(t, s, "backup_acks") || tableExists(t, s, "served_exports") {
				t.Error("a new table survived the rollback")
			}
			if !reflect.DeepEqual(before, dumpAll(t, s)) {
				t.Fatal("rollback changed content")
			}
			if got := scalar(t, s, "PRAGMA foreign_keys"); got != int64(1) {
				t.Fatalf("foreign keys=%v, want 1", got)
			}
			s.migrateHook = nil
			if err := s.migrate(context.Background()); err != nil {
				t.Fatal(err)
			}
			if got := scalar(t, s, "SELECT version FROM schema_meta"); got != int64(7) {
				t.Fatalf("version=%v after retry, want 7", got)
			}
			wantBackupShape(t, s)
			if got := scalar(t, s, "SELECT count(*) FROM api_tokens"); got != int64(3) {
				t.Fatalf("%v api_tokens rows after retry, want 3", got)
			}
		})
	}
}

// A foreign key row found before commit aborts the migration, and foreign
// keys read on afterwards on the same store.
func TestMigrateBackupAcksForeignKeyCheck(t *testing.T) {
	s := v6(t)
	mustSQL(t, s.db, "PRAGMA foreign_keys=OFF")
	mustSQL(t, s.db, "UPDATE entries SET account_id='missing' WHERE id=11")
	mustSQL(t, s.db, "PRAGMA foreign_keys=ON")
	before := dumpAll(t, s)
	if err := s.migrate(context.Background()); err == nil {
		t.Fatal("foreign key violation committed")
	}
	if got := scalar(t, s, "SELECT version FROM schema_meta"); got != int64(6) {
		t.Fatalf("version=%v, want 6", got)
	}
	if tableExists(t, s, "backup_acks") || tableExists(t, s, "served_exports") {
		t.Error("the tables exist although the check failed")
	}
	if !reflect.DeepEqual(before, dumpAll(t, s)) {
		t.Fatal("failed check changed the database")
	}
	if got := scalar(t, s, "PRAGMA foreign_keys"); got != int64(1) {
		t.Fatalf("foreign keys=%v after the abort, want 1", got)
	}
	mustSQL(t, s.db, "PRAGMA foreign_keys=OFF")
	mustSQL(t, s.db, "UPDATE entries SET account_id='a' WHERE id=11")
	mustSQL(t, s.db, "PRAGMA foreign_keys=ON")
	if err := s.migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := scalar(t, s, "SELECT version FROM schema_meta"); got != int64(7) {
		t.Fatalf("version=%v after repair, want 7", got)
	}
	wantBackupShape(t, s)
	if got := scalar(t, s, "PRAGMA foreign_keys"); got != int64(1) {
		t.Fatalf("foreign keys=%v after migration, want 1", got)
	}
}

func openMigrated(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "luka.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

var ackBase = time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)

func at(i int) string { return ackBase.Add(time.Duration(i) * time.Minute).Format(time.RFC3339Nano) }

func sha(i int) string { return fmt.Sprintf("%064x", i) }

// R37.2f: only the 100 newest served_exports rows are kept.
func TestServedExportsRetention(t *testing.T) {
	if ServedExportsKept != 100 {
		t.Fatalf("ServedExportsKept = %d, want 100", ServedExportsKept)
	}
	ctx := context.Background()
	s := openMigrated(t)
	for i := 0; i < 105; i++ {
		if err := s.RecordServedExport(ctx, sha(i), at(i)); err != nil {
			t.Fatalf("RecordServedExport %d: %v", i, err)
		}
	}
	if got := scalar(t, s, "SELECT count(*) FROM served_exports"); got != int64(100) {
		t.Fatalf("%v rows, want 100", got)
	}
	for i := 0; i < 105; i++ {
		ok, err := s.ServedExport(ctx, sha(i))
		if err != nil {
			t.Fatal(err)
		}
		if want := i >= 5; ok != want {
			t.Errorf("ServedExport(%d) = %v, want %v (the 5 oldest are dropped)", i, ok, want)
		}
	}
	// Recording a hash again is not an error, adds no row and refreshes it:
	// the refreshed hash is newer than the rest and survives the next insert.
	if err := s.RecordServedExport(ctx, sha(5), at(200)); err != nil {
		t.Fatalf("re-recording: %v", err)
	}
	if got := scalar(t, s, "SELECT count(*) FROM served_exports"); got != int64(100) {
		t.Fatalf("%v rows after a repeat, want 100", got)
	}
	if err := s.RecordServedExport(ctx, sha(300), at(201)); err != nil {
		t.Fatal(err)
	}
	for i, want := range map[int]bool{5: true, 6: false, 7: true, 300: true} {
		if ok, _ := s.ServedExport(ctx, sha(i)); ok != want {
			t.Errorf("after the refresh ServedExport(%d) = %v, want %v", i, ok, want)
		}
	}
	if ok, err := s.ServedExport(ctx, sha(9999)); err != nil || ok {
		t.Fatalf("an unknown hash: %v, %v", ok, err)
	}
}

// R37.2c: only the 100 newest acknowledgements are kept; R37.2d: a machine
// acknowledging the same hash twice stores one row.
func TestAckRetention(t *testing.T) {
	if BackupAcksKept != 100 {
		t.Fatalf("BackupAcksKept = %d, want 100", BackupAcksKept)
	}
	ctx := context.Background()
	s := openMigrated(t)
	for i := 0; i < 105; i++ {
		stored, err := s.AddBackupAck(ctx, BackupAck{Machine: fmt.Sprintf("m%d", i), SHA256: sha(1), VerifiedAt: at(i), CreatedAt: at(i + 1)})
		if err != nil || !stored {
			t.Fatalf("AddBackupAck %d: stored=%v err=%v", i, stored, err)
		}
	}
	got, err := s.BackupAcks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 100 {
		t.Fatalf("%d rows, want 100", len(got))
	}
	for i, a := range got {
		if want := fmt.Sprintf("m%d", i+5); a.Machine != want {
			t.Fatalf("row %d is machine %s, want %s (oldest first, the 5 oldest dropped)", i, a.Machine, want)
		}
		if a.SHA256 != sha(1) || a.VerifiedAt != at(i+5) || a.CreatedAt != at(i+6) || a.ID == 0 {
			t.Fatalf("row %d = %+v", i, a)
		}
	}
	// The same machine and hash again: nothing is stored.
	stored, err := s.AddBackupAck(ctx, BackupAck{Machine: "m50", SHA256: sha(1), VerifiedAt: at(500), CreatedAt: at(501)})
	if err != nil || stored {
		t.Fatalf("a repeat: stored=%v err=%v, want false and nil", stored, err)
	}
	// The same machine with another hash, and another machine with the same hash, are new rows.
	for _, a := range []BackupAck{{Machine: "m50", SHA256: sha(2)}, {Machine: "other", SHA256: sha(1)}} {
		a.VerifiedAt, a.CreatedAt = at(600), at(601)
		if stored, err := s.AddBackupAck(ctx, a); err != nil || !stored {
			t.Fatalf("%+v: stored=%v err=%v", a, stored, err)
		}
	}
	if got := scalar(t, s, "SELECT count(*) FROM backup_acks"); got != int64(100) {
		t.Fatalf("%v rows, want 100", got)
	}
}
