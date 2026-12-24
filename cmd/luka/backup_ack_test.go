package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rprecigapuentes/luka/internal/auth"
	"github.com/rprecigapuentes/luka/internal/httpserver"
	"github.com/rprecigapuentes/luka/internal/pat"
	"github.com/rprecigapuentes/luka/internal/store"
)

// BK-T6 end to end: `luka backup pull` against the real httpserver handlers,
// over a synthetic ledger. Nothing leaves the loopback interface.

type ackedRig struct {
	srv       *httptest.Server
	dbPath    string
	tokenFile string
	token     string
	dir       string
	failAck   atomic.Bool  // answer POST /v1/export/ack with 503 while set
	exports   atomic.Int32 // GET /v1/export requests that reached the server
	acksSeen  atomic.Int32 // POST /v1/export/ack requests that reached the server
}

func newAckedRig(t *testing.T) *ackedRig {
	t.Helper()
	r := &ackedRig{dbPath: filepath.Join(t.TempDir(), "luka.db")}
	seedDB(t, r.dbPath)
	db, err := store.Open(r.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	h, err := auth.HashPasswordWith("pw", auth.Params{MemoryKiB: 64, Iterations: 1, Parallelism: 1})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := httpserver.New(httpserver.Config{PublicURL: "https://luka.example.test", PasswordHash: h, SessionKey: []byte(strings.Repeat("k", 32)), Version: "test"}, db,
		httpserver.WithExportDir(t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	inner := srv.Handler()
	r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/export":
			r.exports.Add(1)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/export/ack":
			r.acksSeen.Add(1)
			if r.failAck.Load() {
				http.Error(w, "unavailable", http.StatusServiceUnavailable)
				return
			}
		}
		inner.ServeHTTP(w, req)
	}))
	t.Cleanup(r.srv.Close)
	tok, _, err := pat.New(db).Create(context.Background(), pat.ScopeExport, 30, "test")
	if err != nil {
		t.Fatal(err)
	}
	r.token = tok
	r.tokenFile = filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(r.tokenFile, []byte(tok+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	r.dir = filepath.Join(t.TempDir(), "backups")
	return r
}

func (r *ackedRig) pull(machine string) (int, string) {
	return cli("backup", "pull", "--url", r.srv.URL+"/v1/export", "--token-file", r.tokenFile, "--dir", r.dir, "--machine", machine)
}

type ackedRow struct{ Machine, SHA, Verified, Created string }

func (r *ackedRig) rows(t *testing.T) []ackedRow {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(r.dbPath)+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	q, err := db.Query(`SELECT machine, archive_sha256, verified_at, created_at FROM backup_acks ORDER BY id`)
	if err != nil {
		t.Fatalf("reading backup_acks: %v", err)
	}
	defer func() { _ = q.Close() }()
	var out []ackedRow
	for q.Next() {
		var a ackedRow
		if err := q.Scan(&a.Machine, &a.SHA, &a.Verified, &a.Created); err != nil {
			t.Fatal(err)
		}
		out = append(out, a)
	}
	return out
}

func (r *ackedRig) lastAck(t *testing.T) (ok bool, found bool, sha string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(r.dir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		LastAck *struct {
			OK      bool   `json:"ok"`
			Message string `json:"message"`
			SHA256  string `json:"sha256"`
		} `json:"last_ack"`
	}
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	if s.LastAck == nil {
		return false, false, ""
	}
	return s.LastAck.OK, true, s.LastAck.SHA256
}

func servedHash(t *testing.T, r *ackedRig) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(r.dir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		LastGood struct {
			SHA256 string `json:"sha256"`
		} `json:"last_good"`
	}
	if err := json.Unmarshal(b, &s); err != nil || s.LastGood.SHA256 == "" {
		t.Fatalf("state.json has no last_good: %v %s", err, b)
	}
	return s.LastGood.SHA256
}

// R37.1, R37.2: the command's pull is acknowledged and the server stores it.
func TestBackupPullCLIAcknowledges(t *testing.T) {
	r := newAckedRig(t)
	before := time.Now().Add(-time.Second)
	code, out := r.pull("test-pc")
	if code != 0 {
		t.Fatalf("pull: %d %s", code, out)
	}
	if strings.Contains(out, r.token) {
		t.Fatalf("the output contains the token: %q", out)
	}
	rows := r.rows(t)
	if len(rows) != 1 || rows[0].Machine != "test-pc" {
		t.Fatalf("backup_acks = %+v, want one row for test-pc", rows)
	}
	if want := servedHash(t, r); rows[0].SHA != want {
		t.Fatalf("acknowledged %s, the copy is %s", rows[0].SHA, want)
	}
	created, err := time.Parse(time.RFC3339Nano, rows[0].Created)
	if err != nil || created.Before(before) || created.After(time.Now().Add(time.Second)) {
		t.Errorf("created_at %q is not the server's receipt time", rows[0].Created)
	}
	if _, err := time.Parse(time.RFC3339Nano, rows[0].Verified); err != nil {
		t.Errorf("verified_at %q: %v", rows[0].Verified, err)
	}
	if ok, found, sha := r.lastAck(t); !found || !ok || sha != rows[0].SHA {
		t.Errorf("last_ack ok=%v found=%v sha=%s", ok, found, sha)
	}
	// Running again the same day sends nothing, and stores no second row.
	exports, acks := r.exports.Load(), r.acksSeen.Load()
	if code, out := r.pull("test-pc"); code != 0 || r.exports.Load() != exports || r.acksSeen.Load() != acks {
		t.Fatalf("second pull: %d %q (exports %d->%d, acks %d->%d)", code, out, exports, r.exports.Load(), acks, r.acksSeen.Load())
	}
	if n := len(r.rows(t)); n != 1 {
		t.Fatalf("%d rows after the second pull, want 1", n)
	}
}

// R37.1b and R37.1c: a failed acknowledgement leaves the copy and exit 0, and
// the next run of the same day retries it without downloading.
func TestBackupPullCLIAckRetry(t *testing.T) {
	r := newAckedRig(t)
	r.failAck.Store(true)
	code, out := r.pull("test-pc")
	if code != 0 {
		t.Fatalf("a failed acknowledgement exited %d: %s", code, out)
	}
	if _, err := os.Stat(filepath.Join(r.dir, "daily", "luka-"+today()+".tar")); err != nil {
		t.Fatalf("the copy was not kept: %v", err)
	}
	if ok, found, _ := r.lastAck(t); !found || ok {
		t.Fatalf("last_ack found=%v ok=%v, want a recorded failure", found, ok)
	}
	if n := len(r.rows(t)); n != 0 {
		t.Fatalf("%d rows stored although the ack failed", n)
	}

	r.failAck.Store(false)
	exports := r.exports.Load()
	if code, out := r.pull("test-pc"); code != 0 {
		t.Fatalf("retry: %d %s", code, out)
	}
	if got := r.exports.Load(); got != exports {
		t.Fatalf("the retry downloaded again (%d -> %d exports)", exports, got)
	}
	rows := r.rows(t)
	if len(rows) != 1 || rows[0].SHA != servedHash(t, r) {
		t.Fatalf("backup_acks after the retry = %+v", rows)
	}
	if ok, found, _ := r.lastAck(t); !found || !ok {
		t.Fatalf("last_ack found=%v ok=%v after the retry", found, ok)
	}
}
