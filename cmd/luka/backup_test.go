package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rprecigapuentes/luka/internal/export"
	"github.com/rprecigapuentes/luka/internal/store"
)

// backupArchive makes an archive from a synthetic ledger (seedDB's) whose
// revision is raised by extra.
func backupArchive(t *testing.T, extra int) (archive []byte, sha string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "src.db")
	seedDB(t, path)
	// The service does not bump the global revision yet: raise it directly, as
	// the server's writes will, so archives of different revisions exist.
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`UPDATE schema_meta SET revision = revision + ?`, extra); err != nil {
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var buf bytes.Buffer
	if _, err := export.WriteArchive(context.Background(), db, &buf, time.Date(2026, 12, 20, 15, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	h := sha256.Sum256(buf.Bytes())
	return buf.Bytes(), hex.EncodeToString(h[:])
}

type backupRig struct {
	srv       *httptest.Server
	hits      atomic.Int32
	token     string
	tokenFile string
	dir       string
	body      atomic.Pointer[[]byte]
	hash      atomic.Pointer[string]
	status    atomic.Int32
}

func newBackupRig(t *testing.T, archive []byte, sha string) *backupRig {
	t.Helper()
	r := &backupRig{}
	tok := make([]byte, 16)
	if _, err := rand.Read(tok); err != nil {
		t.Fatal(err)
	}
	r.token = "tk" + hex.EncodeToString(tok) // built at run time, never a literal
	r.tokenFile = filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(r.tokenFile, []byte(r.token+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	r.dir = filepath.Join(t.TempDir(), "backups")
	r.set(archive, sha)
	r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.hits.Add(1)
		if req.Header.Get("Authorization") != "Bearer "+r.token {
			http.Error(w, "unauthorized: "+req.Header.Get("Authorization"), http.StatusUnauthorized)
			return
		}
		if st := int(r.status.Load()); st != 0 {
			http.Error(w, "denied: "+req.Header.Get("Authorization"), st)
			return
		}
		w.Header().Set("X-Luka-Archive-SHA256", *r.hash.Load())
		_, _ = w.Write(*r.body.Load())
	}))
	t.Cleanup(r.srv.Close)
	return r
}

func (r *backupRig) set(archive []byte, sha string) { r.body.Store(&archive); r.hash.Store(&sha) }

func (r *backupRig) url() string { return r.srv.URL + "/v1/export" }

func (r *backupRig) pull(extra ...string) (int, string) {
	args := []string{"backup", "pull", "--url", r.url(), "--token-file", r.tokenFile, "--dir", r.dir, "--machine", "test-pc"}
	return cli(append(args, extra...)...)
}

func today() string { return time.Now().Format("2006-01-02") }

// R35.1, R35.5, R35.6, R35.4: the whole path from the command to a copy that restores.
func TestBackupPullCLI(t *testing.T) {
	archive, sha := backupArchive(t, 0)
	r := newBackupRig(t, archive, sha)
	code, out := r.pull()
	if code != 0 {
		t.Fatalf("pull: %d %s", code, out)
	}
	copyPath := filepath.Join(r.dir, "daily", "luka-"+today()+".tar")
	got, err := os.ReadFile(copyPath)
	if err != nil || !bytes.Equal(got, archive) {
		t.Fatalf("copy %s: %v", copyPath, err)
	}
	if !strings.Contains(out, "luka-"+today()+".tar") {
		t.Errorf("the output does not name the copy: %q", out)
	}
	if strings.Contains(out, r.token) {
		t.Fatalf("the output contains the token: %q", out)
	}
	if info, _ := os.Stat(copyPath); info.Mode().Perm() != 0600 {
		t.Errorf("copy mode %v", info.Mode().Perm())
	}
	if _, err := os.Stat(filepath.Join(r.dir, "state.json")); err != nil {
		t.Errorf("state.json: %v", err)
	}
	// The copy restores to the source's figures.
	x := t.TempDir()
	f, err := os.Open(copyPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if err := export.ReadArchive(f, x); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "restored.db")
	if code, out := cli("import", "--db", dst, x); code != 0 {
		t.Fatalf("import: %d %s", code, out)
	}
	if got := balanceOf(t, dst); got != "75000.00" {
		t.Fatalf("restored balance = %s, want 75000.00", got)
	}
	// Running again the same day makes no request and exits zero (R35.6).
	hits := r.hits.Load()
	code, out = r.pull()
	if code != 0 || r.hits.Load() != hits || !strings.Contains(strings.ToLower(out), "already") {
		t.Fatalf("second pull: %d %q (hits %d -> %d)", code, out, hits, r.hits.Load())
	}
}

func TestBackupPullCLIFailures(t *testing.T) {
	archive, sha := backupArchive(t, 0)
	t.Run("hash mismatch exits 1 and keeps nothing", func(t *testing.T) {
		r := newBackupRig(t, archive, strings.Repeat("0", 64))
		code, out := r.pull()
		if code != 1 || !strings.Contains(strings.ToLower(out), "sha256") {
			t.Fatalf("exit %d, want 1 and a message naming the sha256: %s", code, out)
		}
		if _, err := os.Stat(filepath.Join(r.dir, "daily", "luka-"+today()+".tar")); err == nil {
			t.Fatal("a copy was kept")
		}
		if strings.Contains(out, r.token) {
			t.Fatal("token in the output")
		}
	})
	t.Run("a server error names the status and never the token", func(t *testing.T) {
		r := newBackupRig(t, archive, sha)
		r.status.Store(503)
		code, out := r.pull()
		if code != 1 || !strings.Contains(out, "503") || strings.Contains(out, r.token) {
			t.Fatalf("exit %d: %q", code, out)
		}
	})
	t.Run("a wrong token is a 401 and is not repeated", func(t *testing.T) {
		r := newBackupRig(t, archive, sha)
		if err := os.WriteFile(r.tokenFile, []byte("wr"+r.token+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		code, out := r.pull()
		if code != 1 || !strings.Contains(out, "401") || strings.Contains(out, "wr"+r.token) {
			t.Fatalf("exit %d: %q", code, out)
		}
	})
	t.Run("plain http to a remote host is refused before any request", func(t *testing.T) {
		r := newBackupRig(t, archive, sha)
		code, out := cli("backup", "pull", "--url", "http://backup.example.invalid/v1/export", "--token-file", r.tokenFile, "--dir", r.dir)
		if code == 0 || r.hits.Load() != 0 || strings.Contains(out, r.token) || !strings.Contains(strings.ToLower(out), "https") {
			t.Fatalf("exit %d, want a refusal that mentions https: %q", code, out)
		}
	})
	t.Run("a token file readable by others is refused", func(t *testing.T) {
		r := newBackupRig(t, archive, sha)
		if err := os.Chmod(r.tokenFile, 0644); err != nil {
			t.Fatal(err)
		}
		code, out := r.pull()
		if code == 0 || r.hits.Load() != 0 || strings.Contains(out, r.token) || !strings.Contains(strings.ToLower(out), "token") {
			t.Fatalf("exit %d, want a refusal that mentions the token file: %q", code, out)
		}
	})
	t.Run("an invalid machine name is refused", func(t *testing.T) {
		r := newBackupRig(t, archive, sha)
		code, out := r.pull("--machine", "bad name")
		if code == 0 || r.hits.Load() != 0 || !strings.Contains(strings.ToLower(out), "machine") {
			t.Fatalf("exit %d, hits %d: %q", code, r.hits.Load(), out)
		}
	})
	t.Run("a locked directory exits zero with a message", func(t *testing.T) {
		r := newBackupRig(t, archive, sha)
		if err := os.MkdirAll(r.dir, 0700); err != nil {
			t.Fatal(err)
		}
		f, err := os.OpenFile(filepath.Join(r.dir, ".lock"), os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = f.Close() }()
		if err := flockExclusive(f); err != nil {
			t.Fatal(err)
		}
		code, out := r.pull()
		if code != 0 || r.hits.Load() != 0 || !strings.Contains(strings.ToLower(out), "already running") {
			t.Fatalf("exit %d: %q (hits %d)", code, out, r.hits.Load())
		}
	})
}

// R35.11 and R35.12 through the command line.
func TestBackupPullCLIRegression(t *testing.T) {
	low, lowSum := backupArchive(t, 0)
	high, highSum := backupArchive(t, 3)
	r := newBackupRig(t, low, lowSum)
	yesterday := time.Now().AddDate(0, 0, -2).Format("2006-01-02")
	if err := os.MkdirAll(filepath.Join(r.dir, "daily"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.dir, "daily", "luka-"+yesterday+".tar"), high, 0600); err != nil {
		t.Fatal(err)
	}
	_ = highSum
	code, out := r.pull()
	if code == 0 {
		t.Fatalf("a regressed archive exited zero: %s", out)
	}
	if !strings.Contains(strings.ToLower(out), "quarantine") {
		t.Errorf("the output does not mention the quarantine: %q", out)
	}
	if _, err := os.Stat(filepath.Join(r.dir, "daily", "luka-"+today()+".tar")); err == nil {
		t.Fatal("the regressed archive was rotated in")
	}
	entries, _ := os.ReadDir(filepath.Join(r.dir, "quarantine"))
	if len(entries) != 1 {
		t.Fatalf("quarantine/ has %d files", len(entries))
	}
	if code, out := r.pull("--accept-regression"); code != 0 {
		t.Fatalf("--accept-regression: %d %s", code, out)
	}
	got, err := os.ReadFile(filepath.Join(r.dir, "daily", "luka-"+today()+".tar"))
	if err != nil || !bytes.Equal(got, low) {
		t.Fatalf("the accepted copy: %v", err)
	}
}

func TestBackupStatusCLI(t *testing.T) {
	archive, _ := backupArchive(t, 0)
	seed := func(t *testing.T, ages ...int) string {
		dir := filepath.Join(t.TempDir(), "backups")
		if err := os.MkdirAll(filepath.Join(dir, "daily"), 0700); err != nil {
			t.Fatal(err)
		}
		for _, a := range ages {
			name := "luka-" + time.Now().AddDate(0, 0, -a).Format("2006-01-02") + ".tar"
			if err := os.WriteFile(filepath.Join(dir, "daily", name), archive, 0600); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}
	t.Run("prints the newest copy and exits 0", func(t *testing.T) {
		dir := seed(t, 9, 2, 5)
		code, out := cli("backup", "status", "--dir", dir)
		want := time.Now().AddDate(0, 0, -2).Format("2006-01-02")
		if code != 0 || !strings.Contains(out, "luka-"+want+".tar") || !strings.Contains(out, want) || !strings.Contains(strings.ToLower(out), "age") {
			t.Fatalf("exit %d: %q", code, out)
		}
	})
	t.Run("within --max-age", func(t *testing.T) {
		dir := seed(t, 3)
		if code, out := cli("backup", "status", "--dir", dir, "--max-age", "7d"); code != 0 {
			t.Fatalf("exit %d: %s", code, out)
		}
		if code, out := cli("backup", "status", "--dir", dir, "--max-age", "72h"); code != 1 {
			t.Fatalf("a copy over 72h old passed --max-age 72h: exit %d: %s", code, out)
		}
	})
	t.Run("older than --max-age exits 1 and still names the copy", func(t *testing.T) {
		dir := seed(t, 30)
		code, out := cli("backup", "status", "--dir", dir, "--max-age", "7d")
		if code != 1 || !strings.Contains(out, "luka-"+time.Now().AddDate(0, 0, -30).Format("2006-01-02")+".tar") {
			t.Fatalf("exit %d: %q", code, out)
		}
		if code, _ := cli("backup", "status", "--dir", dir); code != 0 {
			t.Fatalf("without --max-age an old copy is not an error, exit %d", code)
		}
	})
	t.Run("no copy exits 1 and says so", func(t *testing.T) {
		for _, dir := range []string{seed(t), filepath.Join(t.TempDir(), "missing")} {
			code, out := cli("backup", "status", "--dir", dir)
			if code != 1 || !strings.Contains(strings.ToLower(out), "no copy") {
				t.Fatalf("exit %d: %q", code, out)
			}
			if code, _ := cli("backup", "status", "--dir", dir, "--max-age", "7d"); code != 1 {
				t.Fatalf("no copy with --max-age: exit %d", code)
			}
		}
	})
	t.Run("status after a pull", func(t *testing.T) {
		a, s := backupArchive(t, 0)
		r := newBackupRig(t, a, s)
		if code, out := r.pull(); code != 0 {
			t.Fatalf("pull: %d %s", code, out)
		}
		code, out := cli("backup", "status", "--dir", r.dir, "--max-age", "1d")
		if code != 0 || !strings.Contains(out, "luka-"+today()+".tar") {
			t.Fatalf("exit %d: %q", code, out)
		}
	})
}

// Usage errors exit 2 and print a usage line; they never touch the network or disk.
func TestBackupUsageErrors(t *testing.T) {
	cases := map[string][]string{
		"no subcommand":      {"backup"},
		"unknown subcommand": {"backup", "restore"},
		"pull without flags": {"backup", "pull"},
		"pull without url":   {"backup", "pull", "--token-file", "f", "--dir", "d"},
		"pull without token": {"backup", "pull", "--url", "http://127.0.0.1:1/v1/export", "--dir", "d"},
		"pull without dir":   {"backup", "pull", "--url", "http://127.0.0.1:1/v1/export", "--token-file", "f"},
		"pull unknown flag":  {"backup", "pull", "--url", "http://127.0.0.1:1/v1/export", "--token-file", "f", "--dir", "d", "--bogus"},
		"pull stray arg":     {"backup", "pull", "--url", "http://127.0.0.1:1/v1/export", "--token-file", "f", "--dir", "d", "extra"},
		"status without dir": {"backup", "status"},
		"status bad max-age": {"backup", "status", "--dir", "d", "--max-age", "soon"},
		"status unknown":     {"backup", "status", "--dir", "d", "--bogus"},
		"status stray arg":   {"backup", "status", "--dir", "d", "extra"},
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			code, out := cli(args...)
			if code != 2 {
				t.Fatalf("exit %d, want 2: %q", code, out)
			}
			if !strings.Contains(strings.ToLower(out), "usage") && !strings.Contains(out, "flag") {
				t.Fatalf("no usage text: %q", out)
			}
		})
	}
}

// The command appears in the help and in the usage list.
func TestBackupListedInHelp(t *testing.T) {
	code, out := cli("help")
	if code != 0 || !strings.Contains(out, "backup") {
		t.Fatalf("help: %d %q", code, out)
	}
}
