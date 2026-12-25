package backup_test

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rprecigapuentes/luka/internal/backup"
	"github.com/rprecigapuentes/luka/internal/export"
	"github.com/rprecigapuentes/luka/internal/store"
)

// rejects serves archive as if the server produced it (the hash header matches
// the bytes, so the archive-level check passes) and requires a rejection that
// keeps every copy.
func rejects(t *testing.T, base ledger, archive []byte) {
	t.Helper()
	e := newEnv(t, base)
	e.seedDaily(base.archive, "2026-12-20", "2026-12-21")
	e.seedMonthly(base.archive, "2026-11")
	before := e.copies()
	e.srv.serve(archive)
	res, err := e.pull()
	e.assertRejected(before, res, err)
}

// Fixtures must be valid before they are tampered with: this passes with the stub.
func TestFixturesAreSound(t *testing.T) {
	l := buildLedger(t, 2)
	dir := t.TempDir()
	if err := export.ReadArchive(bytes.NewReader(l.archive), dir); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(t.TempDir(), "x.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if err := export.Import(context.Background(), db, dir); err != nil {
		t.Fatal(err)
	}
	es := parseEntries(t, l.archive)
	if es[0].name != "manifest.json" || find(es, "checksums.json") < 0 {
		t.Fatalf("entries: %v", es)
	}
	// resum of an untouched archive is a no-op in content.
	if !bytes.Equal(buildTar(t, resum(t, es)), buildTar(t, es)) {
		var a, b map[string]any
		_ = json.Unmarshal(es[find(es, "checksums.json")].body, &a)
		_ = json.Unmarshal(resum(t, es)[find(es, "checksums.json")].body, &b)
		if len(a) != len(b) {
			t.Fatalf("resum disagrees with WriteArchive: %v vs %v", a, b)
		}
	}
	// The import-failing archive used below really fails to import, and the
	// crafted manifests really differ.
	bad := parseEntries(t, l.archive)
	i := find(bad, "entries.json")
	bad[i].body = bytes.Replace(bad[i].body, []byte(`"account_id": "main"`), []byte(`"account_id": "nope"`), 1)
	if bytes.Equal(bad[i].body, es[i].body) {
		t.Fatal("test fixture: entries.json has no main account row")
	}
	dir2 := t.TempDir()
	if err := export.ReadArchive(bytes.NewReader(buildTar(t, resum(t, bad))), dir2); err != nil {
		t.Fatal(err)
	}
	db2, err := store.Open(filepath.Join(t.TempDir(), "y.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db2.Close() }()
	if err := export.Import(context.Background(), db2, dir2); err == nil {
		t.Fatal("test fixture: the archive with an unknown account imports")
	}
}

func TestPullRejectsChecksumMismatch(t *testing.T) { // R35.3
	l := buildLedger(t, 2)
	tamper := map[string]func(es []entry) []entry{
		"a table with extra bytes": func(es []entry) []entry {
			i := find(es, "accounts.json")
			es[i].body = append(es[i].body, ' ')
			return es
		},
		"a table with the same length but other bytes": func(es []entry) []entry {
			i := find(es, "accounts.json")
			es[i].body = bytes.ToUpper(es[i].body)
			return es
		},
		"manifest.json altered": func(es []entry) []entry {
			es[0].body = append(es[0].body, '\n', ' ')
			return es
		},
		"a wrong sha256 in checksums.json": func(es []entry) []entry {
			i := find(es, "checksums.json")
			es[i].body = editJSON(t, es[i].body, func(m map[string]any) {
				m["entries.json"].(map[string]any)["sha256"] = strings.Repeat("0", 64)
			})
			return es
		},
		"a wrong size in checksums.json": func(es []entry) []entry {
			i := find(es, "checksums.json")
			es[i].body = editJSON(t, es[i].body, func(m map[string]any) {
				m["accounts.json"].(map[string]any)["bytes"] = 1
			})
			return es
		},
	}
	for name, fn := range tamper {
		t.Run(name, func(t *testing.T) {
			rejects(t, l, buildTar(t, fn(parseEntries(t, l.archive))))
		})
	}
}

func TestPullRejectsMissingChecksums(t *testing.T) { // R35.3, BK-T2 audit note: the client requires checksums.json itself
	l := buildLedger(t, 2)
	t.Run("no checksums.json", func(t *testing.T) {
		es := parseEntries(t, l.archive)
		i := find(es, "checksums.json")
		es = append(es[:i:i], es[i+1:]...)
		rejects(t, l, buildTar(t, es))
	})
	t.Run("checksums.json lists nothing", func(t *testing.T) {
		es := parseEntries(t, l.archive)
		es[find(es, "checksums.json")].body = []byte("{}")
		rejects(t, l, buildTar(t, es))
	})
	t.Run("checksums.json omits one table", func(t *testing.T) {
		es := parseEntries(t, l.archive)
		i := find(es, "checksums.json")
		es[i].body = editJSON(t, es[i].body, func(m map[string]any) { delete(m, "entries.json") })
		rejects(t, l, buildTar(t, es))
	})
	t.Run("checksums.json omits the manifest", func(t *testing.T) {
		es := parseEntries(t, l.archive)
		i := find(es, "checksums.json")
		es[i].body = editJSON(t, es[i].body, func(m map[string]any) { delete(m, "manifest.json") })
		rejects(t, l, buildTar(t, es))
	})
	t.Run("truncated exactly at an entry boundary", func(t *testing.T) {
		es := parseEntries(t, l.archive)
		rejects(t, l, buildTar(t, es[:len(es)-1])) // a well-formed tar one table short
	})
	t.Run("truncated before the tables", func(t *testing.T) {
		es := parseEntries(t, l.archive)
		rejects(t, l, buildTar(t, es[:2]))
	})
	t.Run("truncated in the middle of an entry, with a matching hash", func(t *testing.T) {
		rejects(t, l, l.archive[:len(l.archive)/2])
	})
	t.Run("empty body", func(t *testing.T) {
		rejects(t, l, nil)
	})
	t.Run("not a tar", func(t *testing.T) {
		rejects(t, l, bytes.Repeat([]byte("not a tar archive. "), 400))
	})
}

func TestPullRejectsNonRegular(t *testing.T) { // R35.3b
	l := buildLedger(t, 2)
	extra := map[string]entry{
		"symlink to an absolute path": {name: "evil", typ: tar.TypeSymlink, link: "/etc/hostname"},
		"symlink to a parent":         {name: "evil", typ: tar.TypeSymlink, link: "../outside"},
		"hard link":                   {name: "evil", typ: tar.TypeLink, link: "manifest.json"},
		"directory":                   {name: "evildir/", typ: tar.TypeDir},
		"fifo":                        {name: "evil", typ: tar.TypeFifo},
		"character device":            {name: "evil", typ: tar.TypeChar},
	}
	for name, ent := range extra {
		t.Run("extra "+name, func(t *testing.T) {
			es := append(parseEntries(t, l.archive), ent)
			rejects(t, l, buildTar(t, resum(t, es)))
		})
	}
	t.Run("a table replaced by a symlink", func(t *testing.T) {
		es := parseEntries(t, l.archive)
		i := find(es, "accounts.json")
		es[i] = entry{name: "accounts.json", typ: tar.TypeSymlink, link: "/etc/hostname"}
		rejects(t, l, buildTar(t, resum(t, es)))
	})
	t.Run("a table replaced by a directory", func(t *testing.T) {
		es := parseEntries(t, l.archive)
		i := find(es, "accounts.json")
		es[i] = entry{name: "accounts.json/", typ: tar.TypeDir}
		rejects(t, l, buildTar(t, resum(t, es)))
	})
}

func TestPullRejectsPathTraversal(t *testing.T) { // R35.3c
	l := buildLedger(t, 2)
	names := []string{"../escape.json", "../../escape.json", "/abs-escape.json", "sub/../../escape.json", "sub/nested.json", "./escape.json", "..", "."}
	for _, n := range names {
		for _, sums := range []bool{true, false} {
			t.Run(n, func(t *testing.T) {
				e := newEnv(t, l)
				es := append(parseEntries(t, l.archive), entry{name: n, body: []byte("[]")})
				if sums {
					es = resum(t, es)
				}
				e.seedDaily(l.archive, "2026-12-20")
				before := e.copies()
				e.srv.serve(buildTar(t, es))
				res, err := e.pull()
				e.assertRejected(before, res, err)
				for _, root := range []string{filepath.Dir(e.dir), filepath.Dir(filepath.Dir(e.dir)), e.dir, "/"} {
					if _, err := os.Stat(filepath.Join(root, "escape.json")); err == nil {
						t.Errorf("escape.json was written under %s", root)
					}
				}
				if _, err := os.Stat("/abs-escape.json"); err == nil {
					t.Error("/abs-escape.json exists")
				}
			})
		}
	}
	t.Run("a table file named by the manifest leaves the directory", func(t *testing.T) {
		rejects(t, l, withManifest(t, l.archive, func(m map[string]any) {
			m["tables"].(map[string]any)["accounts"].(map[string]any)["file"] = "../accounts.json"
		}))
	})
	t.Run("a table file named by the manifest is absolute", func(t *testing.T) {
		rejects(t, l, withManifest(t, l.archive, func(m map[string]any) {
			m["tables"].(map[string]any)["accounts"].(map[string]any)["file"] = "/tmp/accounts.json"
		}))
	})
}

func TestPullEntryAllowList(t *testing.T) { // R35.3d
	l := buildLedger(t, 2)
	t.Run("an extra file even when checksums.json lists it", func(t *testing.T) {
		es := append(parseEntries(t, l.archive), entry{name: "extra.json", body: []byte("[]")})
		rejects(t, l, buildTar(t, resum(t, es)))
	})
	t.Run("an extra file that is not a table", func(t *testing.T) {
		es := append(parseEntries(t, l.archive), entry{name: "notes.txt", body: []byte("hello")})
		rejects(t, l, buildTar(t, resum(t, es)))
	})
	t.Run("a hidden file", func(t *testing.T) {
		es := append(parseEntries(t, l.archive), entry{name: ".hidden", body: []byte("x")})
		rejects(t, l, buildTar(t, resum(t, es)))
	})
	t.Run("a repeated table", func(t *testing.T) {
		es := parseEntries(t, l.archive)
		es = append(es, es[find(es, "accounts.json")])
		rejects(t, l, buildTar(t, resum(t, es)))
	})
	t.Run("a repeated manifest", func(t *testing.T) {
		es := parseEntries(t, l.archive)
		es = append(es, es[0])
		rejects(t, l, buildTar(t, resum(t, es)))
	})
	t.Run("manifest.json not first", func(t *testing.T) {
		es := parseEntries(t, l.archive)
		es[0], es[2] = es[2], es[0]
		rejects(t, l, buildTar(t, resum(t, es)))
	})
	t.Run("a table the manifest does not list", func(t *testing.T) {
		rejects(t, l, withManifest(t, l.archive, func(m map[string]any) {
			delete(m["tables"].(map[string]any), "changes")
		}))
	})
	t.Run("the manifest names checksums.json as a table", func(t *testing.T) {
		rejects(t, l, withManifest(t, l.archive, func(m map[string]any) {
			m["tables"].(map[string]any)["accounts"].(map[string]any)["file"] = "checksums.json"
		}))
	})
	t.Run("the expected archive passes", func(t *testing.T) {
		e := newEnv(t, l)
		if res := e.mustPull(); !res.Downloaded {
			t.Fatalf("%+v", res)
		}
	})
}

func TestVerifyRoundTrip(t *testing.T) { // R35.4
	l := buildLedger(t, 4)
	manifest := struct {
		Tables map[string]struct {
			File string `json:"file"`
			Rows int    `json:"rows"`
		} `json:"tables"`
	}{}
	served := map[string][]byte{}
	for _, e := range parseEntries(t, l.archive) {
		served[e.name] = e.body
		if e.name == "manifest.json" {
			if err := json.Unmarshal(e.body, &manifest); err != nil {
				t.Fatal(err)
			}
		}
	}
	if len(manifest.Tables) < 10 {
		t.Fatalf("fixture has only %d tables", len(manifest.Tables))
	}
	t.Run("the archive is imported into a throwaway database and exported again", func(t *testing.T) {
		e := newEnv(t, l)
		calls := 0
		var exportDir string
		o := e.opts()
		o.Hooks.ReExport = func(ctx context.Context, db *store.Store, dir string, now time.Time) error {
			calls++
			exportDir = dir
			if rel, err := filepath.Rel(e.dir, dir); err != nil || !strings.HasPrefix(rel, "tmp-") {
				t.Errorf("the re-export directory %s is not under D/tmp-*", dir)
			}
			snap, err := db.Snapshot(ctx)
			if err != nil {
				t.Errorf("the throwaway database is not usable: %v", err)
			} else if snap.Revision != l.revision || len(snap.Tables["accounts"]) != 2 {
				t.Errorf("the throwaway database does not hold the archive: revision %d", snap.Revision)
			}
			if err := export.Export(ctx, db, dir, now); err != nil {
				return err
			}
			// Every table file the import produced is byte-identical to the served one.
			for table, ti := range manifest.Tables {
				got, err := os.ReadFile(filepath.Join(dir, ti.File))
				if err != nil || !bytes.Equal(got, served[ti.File]) {
					t.Errorf("table %s differs after the round trip (err %v)", table, err)
				}
			}
			return nil
		}
		res, err := backup.Pull(context.Background(), o)
		if err != nil || !res.Downloaded {
			t.Fatalf("%+v %v", res, err)
		}
		if calls != 1 {
			t.Fatalf("the round trip ran %d times", calls)
		}
		if _, err := os.Stat(exportDir); err == nil {
			t.Fatal("the re-export directory survived the pull")
		}
		e.assertClean()
	})
	tamper := map[string]func(rows []map[string]any) []map[string]any{
		"an extra row": func(rows []map[string]any) []map[string]any {
			return append(rows, map[string]any{"id": 987654321, "bogus": true})
		},
		"a missing row": func(rows []map[string]any) []map[string]any {
			if len(rows) == 0 {
				return nil // nothing to drop: handled by the caller
			}
			return rows[1:]
		},
		"a changed value": func(rows []map[string]any) []map[string]any {
			if len(rows) == 0 {
				return nil
			}
			for k := range rows[0] {
				rows[0][k] = "tampered-value"
				break
			}
			return rows
		},
	}
	for table, ti := range manifest.Tables {
		for kind, fn := range tamper {
			if ti.Rows == 0 && kind != "an extra row" {
				continue
			}
			t.Run(table+": "+kind, func(t *testing.T) {
				e := newEnv(t, l)
				e.seedDaily(l.archive, "2026-12-20")
				before := e.copies()
				o := e.opts()
				o.Hooks.ReExport = func(ctx context.Context, db *store.Store, dir string, now time.Time) error {
					if err := export.Export(ctx, db, dir, now); err != nil {
						return err
					}
					path := filepath.Join(dir, ti.File)
					b, err := os.ReadFile(path)
					if err != nil {
						return err
					}
					var rows []map[string]any
					if err := json.Unmarshal(b, &rows); err != nil {
						return err
					}
					b, err = json.MarshalIndent(fn(rows), "", "  ")
					if err != nil {
						return err
					}
					return os.WriteFile(path, b, 0600)
				}
				res, err := backup.Pull(context.Background(), o)
				e.assertRejected(before, res, err)
			})
		}
	}
	t.Run("the re-export fails", func(t *testing.T) {
		e := newEnv(t, l)
		e.seedDaily(l.archive, "2026-12-20")
		before := e.copies()
		o := e.opts()
		o.Hooks.ReExport = func(context.Context, *store.Store, string, time.Time) error {
			return errors.New("synthetic export failure")
		}
		res, err := backup.Pull(context.Background(), o)
		e.assertRejected(before, res, err)
	})
}

func TestVerifyFailureKeepsGoodCopy(t *testing.T) { // R35.4b
	l := buildLedger(t, 3)
	t.Run("the import fails", func(t *testing.T) {
		// Every checksum is right, the archive hash matches, yet the ledger is
		// invalid: an entry points at an account that does not exist.
		es := parseEntries(t, l.archive)
		i := find(es, "entries.json")
		es[i].body = bytes.Replace(es[i].body, []byte(`"account_id": "main"`), []byte(`"account_id": "nope"`), 1)
		e := newEnv(t, l)
		e.seedDaily(l.archive, "2026-12-20", "2026-12-21")
		e.seedMonthly(l.archive, "2026-12")
		before := e.copies()
		e.srv.serve(buildTar(t, resum(t, es)))
		reexports := 0
		o := e.opts()
		o.Hooks.ReExport = func(ctx context.Context, db *store.Store, dir string, now time.Time) error {
			reexports++
			return export.Export(ctx, db, dir, now)
		}
		res, err := backup.Pull(context.Background(), o)
		e.assertRejected(before, res, err)
		if reexports != 0 {
			t.Error("the archive was exported again although its import failed")
		}
	})
	t.Run("a row count that disagrees with the manifest", func(t *testing.T) {
		e := newEnv(t, l)
		e.seedDaily(l.archive, "2026-12-20")
		before := e.copies()
		e.srv.serve(withManifest(t, l.archive, func(m map[string]any) {
			m["tables"].(map[string]any)["accounts"].(map[string]any)["rows"] = 7
		}))
		res, err := e.pull()
		e.assertRejected(before, res, err)
	})
	t.Run("the round trip differs", func(t *testing.T) {
		e := newEnv(t, l)
		e.seedDaily(l.archive, "2026-12-20", "2026-12-21")
		e.seedMonthly(l.archive, "2026-12")
		before := e.copies()
		o := e.opts()
		o.Hooks.ReExport = func(ctx context.Context, db *store.Store, dir string, now time.Time) error {
			if err := export.Export(ctx, db, dir, now); err != nil {
				return err
			}
			return os.WriteFile(filepath.Join(dir, "transactions.json"), []byte("[]\n"), 0600)
		}
		res, err := backup.Pull(context.Background(), o)
		e.assertRejected(before, res, err)
	})
}

func TestPullCleansTemporaries(t *testing.T) { // R35.4c
	l := buildLedger(t, 2)
	other := buildLedger(t, 3)
	cases := map[string]func(e *env, o *backup.Options){
		"success":       func(e *env, o *backup.Options) {},
		"hash mismatch": func(e *env, o *backup.Options) { e.srv.set(func(s *fakeServer) { s.hash = other.sha }) },
		"server error":  func(e *env, o *backup.Options) { e.srv.set(func(s *fakeServer) { s.status = 503 }) },
		"size cap":      func(e *env, o *backup.Options) { o.MaxBytes = int64(len(l.archive)) / 2 },
		"checksum mismatch": func(e *env, o *backup.Options) {
			es := parseEntries(t, l.archive)
			es[find(es, "accounts.json")].body = append(es[find(es, "accounts.json")].body, ' ')
			e.srv.serve(buildTar(t, es))
		},
		"round trip failure": func(e *env, o *backup.Options) {
			o.Hooks.ReExport = func(context.Context, *store.Store, string, time.Time) error { return errors.New("synthetic") }
		},
		"failure before the rename": func(e *env, o *backup.Options) {
			o.Hooks.BeforeRename = func(string) error { return errors.New("synthetic") }
		},
		"newer format": func(e *env, o *backup.Options) {
			e.srv.serve(withManifest(t, l.archive, func(m map[string]any) { m["format"] = 5 }))
		},
		"cancelled context": func(e *env, o *backup.Options) {},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, l)
			o := e.opts()
			setup(e, &o)
			ctx := context.Background()
			if name == "cancelled context" {
				c, cancel := context.WithCancel(ctx)
				cancel()
				ctx = c
			}
			_, err := backup.Pull(ctx, o)
			if (name == "success") != (err == nil) {
				t.Fatalf("error = %v", err)
			}
			e.assertClean()
			if len(e.tmpDirs()) != 0 {
				t.Fatalf("tmp-* left: %v", e.tmpDirs())
			}
		})
	}
}
