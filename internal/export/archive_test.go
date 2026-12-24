package export_test

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rprecigapuentes/luka/internal/export"
	"github.com/rprecigapuentes/luka/internal/service"
	"github.com/rprecigapuentes/luka/internal/store"
)

// checksumEntry is the shape of one value of checksums.json (R34.3).
type checksumEntry struct {
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}

var hex64 = regexp.MustCompile(`^[0-9a-f]{64}$`)

func sumHex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func readChecksums(t *testing.T, dir string) map[string]checksumEntry {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "checksums.json"))
	if err != nil {
		t.Fatal(err)
	}
	var sums map[string]checksumEntry
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&sums); err != nil {
		t.Fatalf("checksums.json: %v", err)
	}
	return sums
}

func writeFile(t *testing.T, dir, name string, b []byte) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func mustRead(t *testing.T, dir, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// wantFileSet is manifest.json, checksums.json and the files the manifest lists.
func wantFileSet(t *testing.T, manifest []byte) []string {
	t.Helper()
	var m export.Manifest
	if err := json.Unmarshal(manifest, &m); err != nil {
		t.Fatal(err)
	}
	want := []string{"manifest.json", "checksums.json"}
	for _, info := range m.Tables {
		want = append(want, info.File)
	}
	sort.Strings(want)
	return want
}

// parseTar reads every entry of a plain tar and checks the shape R34.2 asks
// for: regular files only, plain relative names, mode 0600.
func parseTar(t *testing.T, data []byte) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	tr := tar.NewReader(bytes.NewReader(data))
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("archive is not a plain tar: %v", err)
		}
		if h.Typeflag != tar.TypeReg {
			t.Errorf("entry %q has type %q, want a regular file", h.Name, h.Typeflag)
		}
		if h.Name == "" || strings.ContainsAny(h.Name, "/\\") || h.Name == "." || h.Name == ".." {
			t.Errorf("entry name %q is not a plain relative file name", h.Name)
		}
		if h.Mode&0o777 != 0o600 {
			t.Errorf("entry %q mode %o, want 600", h.Name, h.Mode&0o777)
		}
		if _, dup := out[h.Name]; dup {
			t.Errorf("duplicate entry %q", h.Name)
		}
		b, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		if int64(len(b)) != h.Size {
			t.Errorf("entry %q: read %d bytes, header says %d", h.Name, len(b), h.Size)
		}
		out[h.Name] = b
	}
	return out
}

func archiveOf(t *testing.T, db *store.Store) ([]byte, export.ArchiveInfo) {
	t.Helper()
	var buf bytes.Buffer
	info, err := export.WriteArchive(context.Background(), db, &buf, clock())
	if err != nil {
		t.Fatalf("WriteArchive: %v", err)
	}
	return buf.Bytes(), info
}

// dirOf writes parsed archive files into a new directory, without ReadArchive,
// so tests of import and round trip do not depend on the extraction helper.
func dirOf(t *testing.T, files map[string][]byte) string {
	t.Helper()
	dir := t.TempDir()
	for name, b := range files {
		writeFile(t, dir, name, b)
	}
	return dir
}

func fullSnapshot(t *testing.T, db *store.Store) store.Snapshot {
	t.Helper()
	snap, err := db.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return snap
}

// importRejected imports dir into a new database and requires an error that
// leaves the database exactly as it was.
func importRejected(t *testing.T, dir string) {
	t.Helper()
	dst := openStore(t, "reject.db")
	before := fullSnapshot(t, dst)
	if err := export.Import(context.Background(), dst, dir); err == nil {
		t.Fatal("import succeeded, want it rejected")
	}
	if after := fullSnapshot(t, dst); !reflect.DeepEqual(before, after) {
		t.Fatal("a rejected import changed the database")
	}
}

// R34.3
func TestChecksumsInSeparateFile(t *testing.T) {
	dir, _, _ := exportBills(t)
	sums := readChecksums(t, dir)
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range files {
		names = append(names, f.Name())
		if f.Name() == "checksums.json" {
			continue
		}
		b := mustRead(t, dir, f.Name())
		e, ok := sums[f.Name()]
		if !ok {
			t.Errorf("checksums.json has no entry for %s", f.Name())
			continue
		}
		if !hex64.MatchString(e.SHA256) || e.SHA256 != sumHex(b) {
			t.Errorf("%s: sha256 %q, want %s", f.Name(), e.SHA256, sumHex(b))
		}
		if e.Bytes != int64(len(b)) {
			t.Errorf("%s: bytes %d, want %d", f.Name(), e.Bytes, len(b))
		}
	}
	if _, self := sums["checksums.json"]; self {
		t.Error("checksums.json lists itself")
	}
	if len(sums) != len(files)-1 {
		t.Errorf("checksums.json lists %d files, directory has %d others", len(sums), len(files)-1)
	}
	if want := wantFileSet(t, mustRead(t, dir, "manifest.json")); !reflect.DeepEqual(sortedCopy(names), want) {
		t.Errorf("files = %v, want %v", names, want)
	}
	// The manifest is byte-for-byte the one earlier exports wrote: the
	// Manifest type marshalled with its two-space indent and a final newline,
	// and no checksum field of any kind.
	raw := mustRead(t, dir, "manifest.json")
	var m export.Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	want, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(raw, append(want, '\n')) {
		t.Errorf("manifest.json differs from the Manifest type's own encoding:\n%s", raw)
	}
	if strings.Contains(strings.ToLower(string(raw)), "sha256") || strings.Contains(strings.ToLower(string(raw)), "checksum") {
		t.Error("manifest.json carries checksum data")
	}
}

func sortedCopy(in []string) []string {
	out := append([]string(nil), in...)
	sort.Strings(out)
	return out
}

// R34.3d
func TestOldImporterIgnoresChecksums(t *testing.T) {
	ctx := context.Background()
	dir, src, _ := exportBills(t)
	// An importer built before this change decodes manifest.json strictly
	// into the Manifest type and reads only the files it lists.
	dec := json.NewDecoder(bytes.NewReader(mustRead(t, dir, "manifest.json")))
	dec.DisallowUnknownFields()
	var m export.Manifest
	if err := dec.Decode(&m); err != nil {
		t.Fatalf("manifest.json does not decode strictly: %v", err)
	}
	for table, info := range m.Tables {
		if info.File != table+".json" {
			t.Errorf("table %s file %q", table, info.File)
		}
		if _, err := os.Stat(filepath.Join(dir, info.File)); err != nil {
			t.Error(err)
		}
	}
	// With checksums.json removed (what the old importer never looks at) the
	// directory imports with the same content as the source.
	old := copyDir(t, dir)
	if err := os.Remove(filepath.Join(old, "checksums.json")); err != nil {
		t.Fatal(err)
	}
	dst := openStore(t, "old.db")
	if err := export.Import(ctx, dst, old); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(fullSnapshot(t, src), fullSnapshot(t, dst)) {
		t.Error("import ignoring checksums.json changed the content")
	}
}

// R34.3b
func TestImportVerifiesChecksums(t *testing.T) {
	ctx := context.Background()
	good, src, _ := exportBills(t)

	t.Run("untouched directory imports", func(t *testing.T) {
		dst := openStore(t, "ok.db")
		if err := export.Import(ctx, dst, good); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(fullSnapshot(t, src), fullSnapshot(t, dst)) {
			t.Error("content differs")
		}
	})

	replaceIn := func(name, from, to string) func(t *testing.T, dir string) {
		return func(t *testing.T, dir string) {
			b := mustRead(t, dir, name)
			if !bytes.Contains(b, []byte(from)) {
				t.Fatalf("%s lacks %q", name, from)
			}
			writeFile(t, dir, name, bytes.Replace(b, []byte(from), []byte(to), 1))
		}
	}
	editSums := func(f func(sums map[string]checksumEntry)) func(t *testing.T, dir string) {
		return func(t *testing.T, dir string) {
			sums := readChecksums(t, dir)
			f(sums)
			b, err := json.Marshal(sums)
			if err != nil {
				t.Fatal(err)
			}
			writeFile(t, dir, "checksums.json", b)
		}
	}
	cases := map[string]func(t *testing.T, dir string){
		// Same length and still valid JSON: only the hash can catch it.
		"table changed, same size": replaceIn("obligations.json", "Synthetic note", "Synthetic noto"),
		"table grew, still valid JSON": func(t *testing.T, dir string) {
			writeFile(t, dir, "transactions.json", append(mustRead(t, dir, "transactions.json"), '\n'))
		},
		"manifest changed": func(t *testing.T, dir string) {
			writeFile(t, dir, "manifest.json", append(mustRead(t, dir, "manifest.json"), '\n'))
		},
		"hash differs": editSums(func(s map[string]checksumEntry) {
			e := s["accounts.json"]
			e.SHA256 = strings.Repeat("0", 64)
			s["accounts.json"] = e
		}),
		"size differs": editSums(func(s map[string]checksumEntry) {
			e := s["accounts.json"]
			e.Bytes++
			s["accounts.json"] = e
		}),
		"listed file missing from directory": func(t *testing.T, dir string) {
			if err := os.Remove(filepath.Join(dir, "categories.json")); err != nil {
				t.Fatal(err)
			}
		},
		"listed file that never existed": editSums(func(s map[string]checksumEntry) {
			s["ghost.json"] = checksumEntry{SHA256: strings.Repeat("a", 64), Bytes: 2}
		}),
		"table file not covered by checksums.json": editSums(func(s map[string]checksumEntry) {
			delete(s, "entries.json")
		}),
		"manifest not covered by checksums.json": editSums(func(s map[string]checksumEntry) {
			delete(s, "manifest.json")
		}),
		"checksums.json is not JSON": func(t *testing.T, dir string) { writeFile(t, dir, "checksums.json", []byte("{not json")) },
		"checksums.json is empty":    func(t *testing.T, dir string) { writeFile(t, dir, "checksums.json", nil) },
		"checksums.json is an array": func(t *testing.T, dir string) { writeFile(t, dir, "checksums.json", []byte("[]")) },
		"checksums.json is null":     func(t *testing.T, dir string) { writeFile(t, dir, "checksums.json", []byte("null")) },
		"checksums.json has trailing JSON": func(t *testing.T, dir string) {
			writeFile(t, dir, "checksums.json", append(mustRead(t, dir, "checksums.json"), []byte(" {}")...))
		},
		"entry without sha256": func(t *testing.T, dir string) {
			writeFile(t, dir, "checksums.json", []byte(`{"accounts.json":{"bytes":1}}`))
		},
		"entry with a non-hex hash": editSums(func(s map[string]checksumEntry) {
			e := s["accounts.json"]
			e.SHA256 = "not-a-hash"
			s["accounts.json"] = e
		}),
		"entry with a string size": func(t *testing.T, dir string) {
			writeFile(t, dir, "checksums.json", []byte(`{"accounts.json":{"sha256":"`+strings.Repeat("0", 64)+`","bytes":"7"}}`))
		},
	}
	names := make([]string, 0, len(cases))
	for name := range cases {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			dir := copyDir(t, good)
			cases[name](t, dir)
			importRejected(t, dir)
		})
	}

	// Choice: files outside manifest.json and the manifest's tables are never
	// read, so an extra unlisted file is ignored, not rejected.
	t.Run("extra unlisted file is ignored", func(t *testing.T) {
		dir := copyDir(t, good)
		writeFile(t, dir, "notes.txt", []byte("synthetic note"))
		dst := openStore(t, "extra.db")
		if err := export.Import(ctx, dst, dir); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(fullSnapshot(t, src), fullSnapshot(t, dst)) {
			t.Error("content differs")
		}
	})
}

// R34.3c
func TestImportWithoutChecksums(t *testing.T) {
	ctx := context.Background()
	dir, src, _ := exportBills(t)
	if err := os.Remove(filepath.Join(dir, "checksums.json")); err != nil {
		t.Fatal(err)
	}
	// Without checksums.json nothing is verified: a table edited in place
	// (valid JSON, same row count) imports, as it did before this change.
	dst := openStore(t, "plain.db")
	if err := export.Import(ctx, dst, dir); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(fullSnapshot(t, src), fullSnapshot(t, dst)) {
		t.Error("content differs")
	}
	edited := copyDir(t, dir)
	b := mustRead(t, edited, "obligations.json")
	writeFile(t, edited, "obligations.json", bytes.Replace(b, []byte("Synthetic note"), []byte("Synthetic noto"), 1))
	dst2 := openStore(t, "edited.db")
	if err := export.Import(ctx, dst2, edited); err != nil {
		t.Fatalf("import without checksums.json must not verify: %v", err)
	}
}

// R34.5. The existing TestExportExcludesSecrets covers the directory export;
// this covers the archive.
func TestArchiveExcludesSecrets(t *testing.T) {
	src, raw := billsSource(t)
	rawExec(t, raw, `INSERT INTO api_tokens (id,hash,scope,created_at) VALUES ('synthetic-token-id','synthetic-api-secret','read','2026-12-22T10:00:00Z');
 INSERT INTO preview_tokens VALUES ('synthetic-preview-secret','import','synthetic-input','write','2026-12-23T10:00:00Z',NULL);
 INSERT INTO oauth_clients VALUES ('synthetic-oauth-secret','Synthetic','[]','2026-12-22T10:00:00Z');`)
	data, _ := archiveOf(t, src)
	files := parseTar(t, data)
	var got []string
	for name, b := range files {
		got = append(got, name)
		low := strings.ToLower(string(b))
		for _, bad := range []string{"secret", "synthetic-request", "attempt_day", "next_attempt_at", "last_run_on", "backup_acks", "served_exports", "api_tokens", "preview_tokens", "oauth", "idempotency_records", "reminder_state", "archive_sha256"} {
			if strings.Contains(low, bad) {
				t.Errorf("%s contains %q", name, bad)
			}
		}
		for _, bad := range []string{"token", "oauth", "idempotency", "reminder", "backup", "served"} {
			if strings.Contains(name, bad) {
				t.Errorf("file name %s contains %q", name, bad)
			}
		}
	}
	manifest, ok := files["manifest.json"]
	if !ok {
		t.Fatal("archive has no manifest.json")
	}
	if want := wantFileSet(t, manifest); !reflect.DeepEqual(sortedCopy(got), want) {
		t.Errorf("archive files = %v, want %v", sortedCopy(got), want)
	}
}

// gateWriter blocks its first Write until release is closed, then keeps the bytes.
type gateWriter struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
	mu      sync.Mutex
	buf     bytes.Buffer
}

func newGateWriter() *gateWriter {
	return &gateWriter{started: make(chan struct{}), release: make(chan struct{})}
}

func (g *gateWriter) Write(p []byte) (int, error) {
	g.once.Do(func() { close(g.started) })
	<-g.release
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.buf.Write(p)
}

func (g *gateWriter) bytes() []byte {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]byte(nil), g.buf.Bytes()...)
}

// R34.2: the transaction has ended when streaming starts, so a client that
// stops reading cannot hold up writers.
func TestExportIsOneSnapshot(t *testing.T) {
	ctx := context.Background()
	t.Run("slow writer does not block store writers", func(t *testing.T) {
		db, svc := populated(t)
		gw := newGateWriter()
		type result struct {
			info export.ArchiveInfo
			err  error
		}
		done := make(chan result, 1)
		go func() {
			info, err := export.WriteArchive(ctx, db, gw, clock())
			done <- result{info, err}
		}()
		select {
		case <-gw.started:
		case r := <-done:
			t.Fatalf("WriteArchive returned before writing: %+v", r)
		case <-time.After(10 * time.Second):
			t.Fatal("WriteArchive never wrote")
		}
		// WriteArchive is now blocked inside w.Write. A write through the
		// service must finish (and not wait for the reader).
		wctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if _, err := svc.RecordIncome(wctx, service.IncomeInput{Amount: "1000", Account: "main", Description: "written during streaming", Date: "2026-12-27", IdempotencyKey: "during-1", Source: "cli"}); err != nil {
			t.Fatalf("write while the archive was streaming: %v", err)
		}
		if _, err := svc.Transfer(wctx, service.TransferInput{Amount: "10", From: "main", To: "card", Date: "2026-12-27", IdempotencyKey: "during-2", Source: "cli"}); err != nil {
			t.Fatalf("second write while the archive was streaming: %v", err)
		}
		close(gw.release)
		select {
		case r := <-done:
			if r.err != nil {
				t.Fatal(r.err)
			}
			data := gw.bytes()
			if r.info.Bytes != int64(len(data)) || r.info.SHA256 != sumHex(data) {
				t.Errorf("info %+v does not match the %d bytes written", r.info, len(data))
			}
			// The snapshot predates the writes made during streaming.
			files := parseTar(t, data)
			if strings.Contains(string(files["transactions.json"]), "written during streaming") {
				t.Error("a write made after the snapshot is in the archive")
			}
			var m export.Manifest
			if err := json.Unmarshal(files["manifest.json"], &m); err != nil {
				t.Fatal(err)
			}
			if m.Tables["transactions"].Rows != 4 {
				t.Errorf("transactions rows = %d, want the 4 of the snapshot", m.Tables["transactions"].Rows)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("WriteArchive did not finish after release")
		}
	})

	t.Run("a racing multi-entry write is wholly in or wholly out", func(t *testing.T) {
		db := openStore(t, "race.db")
		svc := service.New(db, service.WithClock(clock))
		for _, a := range []service.AccountInput{
			{ID: "a", Name: "A", Kind: "savings", Currency: "COP", Opening: "1000000", OpeningDate: "2026-12-01"},
			{ID: "b", Name: "B", Kind: "savings", Currency: "COP", Opening: "0", OpeningDate: "2026-12-01"},
		} {
			if _, err := svc.CreateAccount(ctx, a); err != nil {
				t.Fatal(err)
			}
		}
		const writes = 60
		stop := make(chan struct{})
		var wg sync.WaitGroup
		var werr error
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer close(stop)
			for i := 0; i < writes; i++ {
				// A transfer is one transaction row and two entry rows.
				if _, err := svc.Transfer(ctx, service.TransferInput{Amount: "100", From: "a", To: "b", Date: "2026-12-27", IdempotencyKey: fmt.Sprintf("race-%d", i), Source: "cli"}); err != nil {
					werr = err
					return
				}
			}
		}()
		seen := map[int]bool{}
		check := func() {
			var buf bytes.Buffer
			if _, err := export.WriteArchive(ctx, db, &buf, clock()); err != nil {
				t.Errorf("WriteArchive: %v", err)
				return
			}
			files := parseTar(t, buf.Bytes())
			var txs, entries []map[string]any
			if err := json.Unmarshal(files["transactions.json"], &txs); err != nil {
				t.Error(err)
				return
			}
			if err := json.Unmarshal(files["entries.json"], &entries); err != nil {
				t.Error(err)
				return
			}
			perTx := map[string]int{}
			for _, e := range entries {
				perTx[e["transaction_id"].(string)]++
			}
			for _, tx := range txs {
				if n := perTx[tx["id"].(string)]; n != 2 {
					t.Errorf("transaction %v has %d entries in the archive, want 2", tx["id"], n)
				}
			}
			if len(entries) != 2*len(txs) {
				t.Errorf("%d entries for %d transactions", len(entries), len(txs))
			}
			seen[len(txs)] = true
		}
		for running := true; running; {
			select {
			case <-stop:
				running = false
			default:
				check()
			}
		}
		wg.Wait()
		if werr != nil {
			t.Fatal(werr)
		}
		check()
		if !seen[writes] {
			t.Errorf("final archive does not hold all %d transfers", writes)
		}
	})
}

// R34.4 precondition: the returned digest is the digest of the exact bytes.
func TestWriteArchiveHashMatches(t *testing.T) {
	db, _ := populated(t)
	var buf bytes.Buffer
	info, err := export.WriteArchive(context.Background(), db, &buf, clock())
	if err != nil {
		t.Fatal(err)
	}
	if !hex64.MatchString(info.SHA256) {
		t.Errorf("SHA256 %q is not lowercase hex of 64 digits", info.SHA256)
	}
	if info.SHA256 != sumHex(buf.Bytes()) {
		t.Errorf("SHA256 = %s, want %s", info.SHA256, sumHex(buf.Bytes()))
	}
	if info.Bytes != int64(buf.Len()) || info.Bytes == 0 {
		t.Errorf("Bytes = %d, want %d", info.Bytes, buf.Len())
	}

	// A plain tar: uncompressed, regular files, relative names, mode 0600, and
	// the same files, with the same bytes, as a directory export of the same
	// state at the same time.
	files := parseTar(t, buf.Bytes())
	dir := t.TempDir()
	if err := export.Export(context.Background(), db, dir, clock()); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != len(entries) {
		t.Errorf("archive has %d files, directory export %d", len(files), len(entries))
	}
	for _, e := range entries {
		if !bytes.Equal(files[e.Name()], mustRead(t, dir, e.Name())) {
			t.Errorf("%s differs from the directory export", e.Name())
		}
	}
	sums := map[string]checksumEntry{}
	if err := json.Unmarshal(files["checksums.json"], &sums); err != nil {
		t.Fatal(err)
	}
	for name, e := range sums {
		if e.SHA256 != sumHex(files[name]) || e.Bytes != int64(len(files[name])) {
			t.Errorf("checksums.json entry for %s does not match the archive", name)
		}
	}

	// A failing writer fails the call; so does a cancelled context.
	if _, err := export.WriteArchive(context.Background(), db, failingWriter{}, clock()); err == nil {
		t.Error("write error was swallowed")
	}
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := export.WriteArchive(cctx, db, io.Discard, clock()); err == nil {
		t.Error("cancelled context was ignored")
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("synthetic write failure") }

// R34.1 content: an archive extracted to a directory imports with the same
// content as the source.
func TestArchiveRoundTrip(t *testing.T) {
	ctx := context.Background()
	t.Run("ledger", func(t *testing.T) {
		src, _ := populated(t)
		roundTrip(t, ctx, src)
	})
	t.Run("bills tables", func(t *testing.T) {
		src, _ := billsSource(t)
		roundTrip(t, ctx, src)
	})
}

func roundTrip(t *testing.T, ctx context.Context, src *store.Store) {
	t.Helper()
	data, _ := archiveOf(t, src)
	dir := dirOf(t, parseTar(t, data))
	dst := openStore(t, "rt.db")
	if err := export.Import(ctx, dst, dir); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(fullSnapshot(t, src), fullSnapshot(t, dst)) {
		t.Error("imported content differs from the source")
	}
	// Exporting the copy gives the same tables again.
	again := t.TempDir()
	if err := export.Export(ctx, dst, again, clock()); err != nil {
		t.Fatal(err)
	}
	for name, b := range parseTar(t, data) {
		if name == "manifest.json" || name == "checksums.json" {
			continue
		}
		if !bytes.Equal(b, mustRead(t, again, name)) {
			t.Errorf("%s changed after a round trip", name)
		}
	}
}

type tarEntry struct {
	name string
	typ  byte
	body string
	link string
}

func makeTar(t *testing.T, entries ...tarEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, e := range entries {
		typ := e.typ
		if typ == 0 {
			typ = tar.TypeReg
		}
		h := &tar.Header{Name: e.name, Typeflag: typ, Mode: 0o600, Linkname: e.link}
		if typ == tar.TypeReg {
			h.Size = int64(len(e.body))
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if typ == tar.TypeReg {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// Manifest naming one table file; extraction does not validate content.
const smallManifest = `{"format":3,"schema_version":1,"exported_at":"2026-12-29T15:00:00Z","tables":{"accounts":{"file":"accounts.json","rows":0}}}`

// ReadArchive is the extraction helper of R35.3b-d; it lives here so the
// client (BK-T4) and tests share it. manifest.json comes first in the tars
// built here, as WriteArchive writes it.
func TestReadArchive(t *testing.T) {
	t.Run("extracts a real archive", func(t *testing.T) {
		src, _ := billsSource(t)
		data, _ := archiveOf(t, src)
		dir := t.TempDir()
		if err := export.ReadArchive(bytes.NewReader(data), dir); err != nil {
			t.Fatal(err)
		}
		want := parseTar(t, data)
		files, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(files) != len(want) {
			t.Errorf("extracted %d files, archive has %d", len(files), len(want))
		}
		for name, b := range want {
			if !bytes.Equal(b, mustRead(t, dir, name)) {
				t.Errorf("%s differs", name)
			}
		}
		dst := openStore(t, "extracted.db")
		if err := export.Import(context.Background(), dst, dir); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(fullSnapshot(t, src), fullSnapshot(t, dst)) {
			t.Error("extracted archive imports with different content")
		}
	})

	t.Run("accepts a minimal valid archive", func(t *testing.T) {
		dir := t.TempDir()
		tarball := makeTar(t, tarEntry{name: "manifest.json", body: smallManifest}, tarEntry{name: "checksums.json", body: "{}"}, tarEntry{name: "accounts.json", body: "[]"})
		if err := export.ReadArchive(bytes.NewReader(tarball), dir); err != nil {
			t.Fatal(err)
		}
		if string(mustRead(t, dir, "accounts.json")) != "[]" {
			t.Error("accounts.json not extracted")
		}
	})

	bad := map[string][]tarEntry{
		"parent directory name":           {{name: "manifest.json", body: smallManifest}, {name: "../accounts.json", body: "[]"}},
		"nested parent directory name":    {{name: "manifest.json", body: smallManifest}, {name: "x/../../accounts.json", body: "[]"}},
		"absolute name":                   {{name: "manifest.json", body: smallManifest}, {name: "/tmp/accounts.json", body: "[]"}},
		"sub directory name":              {{name: "manifest.json", body: smallManifest}, {name: "sub/accounts.json", body: "[]"}},
		"dot slash name":                  {{name: "./manifest.json", body: smallManifest}},
		"directory entry":                 {{name: "manifest.json", body: smallManifest}, {name: "sub/", typ: tar.TypeDir}},
		"symlink":                         {{name: "manifest.json", body: smallManifest}, {name: "accounts.json", typ: tar.TypeSymlink, link: "/etc/passwd"}},
		"hard link":                       {{name: "manifest.json", body: smallManifest}, {name: "accounts.json", typ: tar.TypeLink, link: "manifest.json"}},
		"fifo":                            {{name: "manifest.json", body: smallManifest}, {name: "accounts.json", typ: tar.TypeFifo}},
		"file outside the allow-list":     {{name: "manifest.json", body: smallManifest}, {name: "notes.txt", body: "x"}},
		"table the manifest omits":        {{name: "manifest.json", body: smallManifest}, {name: "obligations.json", body: "[]"}},
		"secret table name":               {{name: "manifest.json", body: smallManifest}, {name: "api_tokens.json", body: "[]"}},
		"duplicate entry":                 {{name: "manifest.json", body: smallManifest}, {name: "accounts.json", body: "[]"}, {name: "accounts.json", body: "[1]"}},
		"manifest naming an outside file": {{name: "manifest.json", body: `{"schema_version":1,"exported_at":"x","tables":{"accounts":{"file":"../accounts.json","rows":0}}}`}, {name: "../accounts.json", body: "[]"}},
		"no manifest":                     {{name: "accounts.json", body: "[]"}},
		"manifest that is not JSON":       {{name: "manifest.json", body: "{"}, {name: "accounts.json", body: "[]"}},
	}
	names := make([]string, 0, len(bad))
	for name := range bad {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		t.Run("rejects "+name, func(t *testing.T) {
			parent := t.TempDir()
			dir := filepath.Join(parent, "out")
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := export.ReadArchive(bytes.NewReader(makeTar(t, bad[name]...)), dir); err == nil {
				t.Fatal("ReadArchive accepted it")
			}
			// Nothing may land outside dir, whatever was written inside.
			var found []string
			_ = filepath.Walk(parent, func(p string, info os.FileInfo, err error) error {
				if err == nil && p != parent && p != dir && !strings.HasPrefix(p, dir+string(os.PathSeparator)) {
					found = append(found, p)
				}
				return nil
			})
			if len(found) > 0 {
				t.Errorf("files outside the target directory: %v", found)
			}
			if _, err := os.Lstat(filepath.Join(os.TempDir(), "accounts.json")); err == nil && strings.Contains(name, "absolute") {
				t.Error("absolute name wrote into the system temp directory")
			}
		})
	}

	t.Run("rejects a truncated tar", func(t *testing.T) {
		tarball := makeTar(t, tarEntry{name: "manifest.json", body: smallManifest}, tarEntry{name: "accounts.json", body: strings.Repeat("x", 4096)})
		if err := export.ReadArchive(bytes.NewReader(tarball[:len(tarball)-2048]), t.TempDir()); err == nil {
			t.Error("a truncated archive was accepted")
		}
	})
	t.Run("rejects input that is not a tar", func(t *testing.T) {
		if err := export.ReadArchive(strings.NewReader(strings.Repeat("not a tar archive ", 100)), t.TempDir()); err == nil {
			t.Error("garbage was accepted")
		}
	})
}
