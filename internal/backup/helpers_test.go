package backup_test

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/rprecigapuentes/luka/internal/backup"
	"github.com/rprecigapuentes/luka/internal/export"
	"github.com/rprecigapuentes/luka/internal/service"
	"github.com/rprecigapuentes/luka/internal/store"
)

const day = 24 * time.Hour

// All data here is synthetic and built in code. Tokens are made at run time
// from random bytes: no credential-looking literal exists in this package.

func fixedClock() time.Time { return time.Date(2026, 12, 20, 15, 0, 0, 0, time.UTC) }

func sum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func randHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// ledger is a synthetic archive and what it should verify as.
type ledger struct {
	archive  []byte
	sha      string
	revision int64
	version  int    // schema version
	srcDB    string // the database the archive was exported from
}

// buildLedger makes a ledger whose revision grows with writes. The base data
// has every row kind the service can write cheaply (accounts, categories, an
// allowance, income, a void, a transfer); each extra write is one expense.
func buildLedger(t *testing.T, writes int) ledger {
	t.Helper()
	ctx := context.Background()
	srcDB := filepath.Join(t.TempDir(), "src.db")
	db, err := store.Open(srcDB)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	svc := service.New(db, service.WithClock(fixedClock))
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, a := range []service.AccountInput{
		{ID: "main", Name: "Main", Kind: "savings", Currency: "COP", Opening: "500000", OpeningDate: "2026-12-01"},
		{ID: "card", Name: "Card", Kind: "credit_card", Currency: "COP", Opening: "-120000.50", OpeningDate: "2026-12-01"},
	} {
		_, err := svc.CreateAccount(ctx, a)
		must(err)
	}
	must(svc.CreateCategory(ctx, service.CategoryInput{ID: "food", Name: "Food", InAllowance: true}))
	must(svc.CreateCategory(ctx, service.CategoryInput{ID: "rent", Name: "Rent"}))
	_, err = svc.SetAllowance(ctx, service.AllowanceInput{Amount: "250000", Currency: "COP", WeekStartDay: "tuesday", StartsOn: "2026-12-15"})
	must(err)
	_, err = svc.RecordIncome(ctx, service.IncomeInput{Amount: "1000000", Account: "main", Description: "salary", Date: "2026-12-05", IdempotencyKey: "i1", Source: "cli"})
	must(err)
	wrong, err := svc.RecordExpense(ctx, service.ExpenseInput{Amount: "999999", Account: "main", Category: "rent", Description: "typo", Date: "2026-12-06", IdempotencyKey: "typo", Source: "mcp"})
	must(err)
	_, err = svc.Void(ctx, service.VoidInput{ID: wrong.Transaction.ID, Reason: "wrong amount", Source: "mcp"})
	must(err)
	_, err = svc.Transfer(ctx, service.TransferInput{Amount: "50000", From: "main", To: "card", Date: "2026-12-07", IdempotencyKey: "x1", Source: "mcp"})
	must(err)
	for i := 0; i < writes; i++ {
		_, err := svc.RecordExpense(ctx, service.ExpenseInput{Amount: fmt.Sprintf("%d", 1000+i), Account: "main", Category: "food", Description: "lunch", Date: "2026-12-08", IdempotencyKey: fmt.Sprintf("e%d", i), Source: "cli"})
		must(err)
	}
	var buf bytes.Buffer
	if _, err := export.WriteArchive(ctx, db, &buf, fixedClock()); err != nil {
		t.Fatal(err)
	}
	v, err := db.SchemaVersion(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// The service does not bump the global revision yet, so the revision of a
	// fixture is set in its manifest, where the import restores it from: it
	// grows with the number of writes, like the server's will.
	rev := int64(100 + writes)
	archive := withManifest(t, buf.Bytes(), func(m map[string]any) { m["revision"] = rev })
	return ledger{archive: archive, sha: sum(archive), revision: rev, version: v, srcDB: srcDB}
}

// ledgers builds three ledgers with strictly growing revisions: low < mid < high.
func ledgers(t *testing.T) (low, mid, high ledger) {
	t.Helper()
	low, mid, high = buildLedger(t, 1), buildLedger(t, 3), buildLedger(t, 5)
	if low.revision >= mid.revision || mid.revision >= high.revision {
		t.Fatalf("test ledgers do not have growing revisions: %d %d %d", low.revision, mid.revision, high.revision)
	}
	return
}

// ---- tar helpers -----------------------------------------------------------

type entry struct {
	name string
	body []byte
	typ  byte // 0 means a regular file
	link string
}

func parseEntries(t *testing.T, archive []byte) []entry {
	t.Helper()
	tr := tar.NewReader(bytes.NewReader(archive))
	var out []entry
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, entry{name: h.Name, body: b, typ: tar.TypeReg})
	}
}

func buildTar(t *testing.T, es []entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, e := range es {
		typ := e.typ
		if typ == 0 {
			typ = tar.TypeReg
		}
		h := &tar.Header{Typeflag: typ, Name: e.name, Mode: 0600, ModTime: fixedClock(), Format: tar.FormatPAX, Linkname: e.link}
		if typ == tar.TypeReg {
			h.Size = int64(len(e.body))
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if typ == tar.TypeReg {
			if _, err := tw.Write(e.body); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func find(es []entry, name string) int {
	for i, e := range es {
		if e.name == name {
			return i
		}
	}
	return -1
}

// resum rewrites checksums.json so it lists every regular entry but itself
// with its true sha256 and size, as export.WriteArchive writes it.
func resum(t *testing.T, es []entry) []entry {
	t.Helper()
	type sumEntry struct {
		SHA256 string `json:"sha256"`
		Bytes  int64  `json:"bytes"`
	}
	sums := map[string]sumEntry{}
	for _, e := range es {
		if e.name != "checksums.json" && (e.typ == 0 || e.typ == tar.TypeReg) {
			sums[e.name] = sumEntry{SHA256: sum(e.body), Bytes: int64(len(e.body))}
		}
	}
	b, err := json.MarshalIndent(sums, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	out := append([]entry(nil), es...)
	if i := find(out, "checksums.json"); i >= 0 {
		out[i].body = b
	}
	return out
}

func editJSON(t *testing.T, body []byte, fn func(m map[string]any)) []byte {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		t.Fatal(err)
	}
	fn(m)
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// withManifest returns the archive with manifest.json edited and checksums.json recomputed.
func withManifest(t *testing.T, archive []byte, fn func(m map[string]any)) []byte {
	t.Helper()
	es := parseEntries(t, archive)
	i := find(es, "manifest.json")
	es[i].body = editJSON(t, es[i].body, fn)
	return buildTar(t, resum(t, es))
}

// ---- fake server -----------------------------------------------------------

type recorded struct {
	Method, Path, RawQuery string
	Header                 http.Header
}

type fakeServer struct {
	*httptest.Server
	mu      sync.Mutex
	body    []byte
	hash    string // value of X-Luka-Archive-SHA256
	noHash  bool
	status  int // when not 0 and not 200: an error response whose body echoes the Authorization header
	reqs    []recorded
	handler http.HandlerFunc // replaces the default behaviour (the request is still recorded)
	done    chan struct{}    // closed at cleanup so blocked handlers return
}

func newServer(t *testing.T, l ledger) *fakeServer {
	t.Helper()
	s := &fakeServer{body: l.archive, hash: l.sha, done: make(chan struct{})}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serveHTTP))
	t.Cleanup(s.Close)
	t.Cleanup(func() { close(s.done) }) // runs before Close: LIFO
	return s
}

func (s *fakeServer) serveHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.reqs = append(s.reqs, recorded{r.Method, r.URL.Path, r.URL.RawQuery, r.Header.Clone()})
	body, hash, noHash, status, handler := s.body, s.hash, s.noHash, s.status, s.handler
	s.mu.Unlock()
	if handler != nil {
		handler(w, r)
		return
	}
	if status != 0 && status != http.StatusOK {
		// The body echoes the credential on purpose: the client must not repeat it.
		http.Error(w, "denied: "+r.Header.Get("Authorization"), status)
		return
	}
	if !noHash {
		w.Header().Set("X-Luka-Archive-SHA256", hash)
	}
	w.Header().Set("Content-Type", "application/x-tar")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(body)
}

// serve replaces the served archive and its hash header.
func (s *fakeServer) serve(archive []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.body, s.hash, s.noHash = archive, sum(archive), false
}

func (s *fakeServer) set(fn func(s *fakeServer)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(s)
}

func (s *fakeServer) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.reqs)
}

func (s *fakeServer) requests() []recorded {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]recorded(nil), s.reqs...)
}

// loopbackOnly is a transport that refuses any host that is not loopback, so
// no test can reach a real server (R39.5).
type loopbackOnly struct{ base http.RoundTripper }

func (l loopbackOnly) RoundTrip(r *http.Request) (*http.Response, error) {
	host := r.URL.Hostname()
	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return nil, fmt.Errorf("test transport: non-loopback host %q blocked", host)
	}
	return l.base.RoundTrip(r)
}

func loopbackClient() *http.Client {
	return &http.Client{Transport: loopbackOnly{&http.Transport{}}}
}

// rtFunc is an in-memory transport: nothing touches the network.
type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func archiveResponse(r *http.Request, l ledger) *http.Response {
	h := http.Header{}
	h.Set("X-Luka-Archive-SHA256", l.sha)
	return &http.Response{StatusCode: 200, Status: "200 OK", Header: h, Body: io.NopCloser(bytes.NewReader(l.archive)), ContentLength: int64(len(l.archive)), Request: r}
}

// ---- environment -----------------------------------------------------------

type env struct {
	t         *testing.T
	dir       string // D, not created
	tokenFile string
	token     string
	tmp       string // TMPDIR for the test: must stay empty
	srv       *fakeServer
	now       time.Time
	logs      *bytes.Buffer
}

func newEnv(t *testing.T, l ledger) *env {
	t.Helper()
	e := &env{t: t, token: "tk" + randHex(16), logs: &bytes.Buffer{}, now: time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)}
	e.dir = filepath.Join(t.TempDir(), "bk", "luka")
	e.tokenFile = filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(e.tokenFile, []byte(e.token+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	e.tmp = t.TempDir()
	t.Setenv("TMPDIR", e.tmp)
	e.srv = newServer(t, l)
	return e
}

func (e *env) at(y int, m time.Month, d, h int) { e.now = time.Date(y, m, d, h, 0, 0, 0, time.UTC) }

func (e *env) opts() backup.Options {
	return backup.Options{
		URL:       e.srv.URL + "/v1/export",
		TokenFile: e.tokenFile,
		Dir:       e.dir,
		Machine:   "test-machine",
		Now:       func() time.Time { return e.now },
		Client:    loopbackClient(),
		Logger:    slog.New(slog.NewTextHandler(e.logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	}
}

func (e *env) pull() (backup.Result, error) {
	e.t.Helper()
	return backup.Pull(context.Background(), e.opts())
}

func (e *env) mustPull() backup.Result {
	e.t.Helper()
	res, err := e.pull()
	if err != nil {
		e.t.Fatalf("Pull: %v", err)
	}
	return res
}

func (e *env) path(parts ...string) string {
	return filepath.Join(append([]string{e.dir}, parts...)...)
}

func writeFile(t *testing.T, path string, b []byte, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, mode); err != nil {
		t.Fatal(err)
	}
}

func (e *env) seedDaily(archive []byte, dates ...string) {
	e.t.Helper()
	for _, d := range dates {
		writeFile(e.t, e.path("daily", "luka-"+d+".tar"), archive, 0600)
	}
}

func (e *env) seedMonthly(archive []byte, months ...string) {
	e.t.Helper()
	for _, m := range months {
		writeFile(e.t, e.path("monthly", "luka-"+m+".tar"), archive, 0600)
	}
}

// names lists the regular files of a directory (empty when it does not exist).
func names(t *testing.T, dir string) []string {
	t.Helper()
	es, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range es {
		out = append(out, e.Name())
	}
	sort.Strings(out)
	return out
}

// copies is a fingerprint of daily/, monthly/ and quarantine/: path, mode and content hash.
func (e *env) copies() map[string]string {
	e.t.Helper()
	out := map[string]string{}
	for _, sub := range []string{"daily", "monthly", "quarantine"} {
		for _, n := range names(e.t, e.path(sub)) {
			p := e.path(sub, n)
			info, err := os.Lstat(p)
			if err != nil {
				e.t.Fatal(err)
			}
			b, err := os.ReadFile(p)
			if err != nil {
				e.t.Fatal(err)
			}
			out[sub+"/"+n] = fmt.Sprintf("%v %s", info.Mode(), sum(b))
		}
	}
	return out
}

func sameCopies(t *testing.T, before, after map[string]string) {
	t.Helper()
	if fmt.Sprint(before) != fmt.Sprint(after) {
		t.Fatalf("copies changed\nbefore: %v\nafter:  %v", before, after)
	}
}

// assertClean requires no temporary left in D or in TMPDIR (R35.4c).
func (e *env) assertClean() {
	e.t.Helper()
	allowed := map[string]bool{"daily": true, "monthly": true, "quarantine": true, "state.json": true, ".lock": true}
	for _, n := range names(e.t, e.dir) {
		if !allowed[n] {
			e.t.Errorf("unexpected entry %q left in the backup directory", n)
		}
	}
	if left := names(e.t, e.tmp); len(left) != 0 {
		e.t.Errorf("files left in TMPDIR: %v", left)
	}
}

type problem struct {
	Time    string `json:"time"`
	Message string `json:"message"`
}

type stateFile struct {
	LastGood *struct {
		Time     string `json:"time"`
		File     string `json:"file"`
		Revision int64  `json:"revision"`
		SHA256   string `json:"sha256"`
	} `json:"last_good"`
	LastFailure *problem `json:"last_failure"`
}

func (e *env) state() (stateFile, bool) {
	e.t.Helper()
	b, err := os.ReadFile(e.path("state.json"))
	if os.IsNotExist(err) {
		return stateFile{}, false
	}
	if err != nil {
		e.t.Fatal(err)
	}
	var s stateFile
	if err := json.Unmarshal(b, &s); err != nil {
		e.t.Fatalf("state.json is not valid JSON: %v\n%s", err, b)
	}
	return s, true
}

// assertRejected requires a failed pull that changed no copy, left nothing
// behind and recorded the failure in state.json (R35.2-R35.4b, R36.6b).
func (e *env) assertRejected(before map[string]string, res backup.Result, err error) {
	e.t.Helper()
	if err == nil {
		e.t.Fatalf("Pull succeeded, want an error (result %+v)", res)
	}
	if res.Downloaded {
		e.t.Errorf("Result.Downloaded is true after an error")
	}
	sameCopies(e.t, before, e.copies())
	e.assertClean()
	s, ok := e.state()
	if !ok || s.LastFailure == nil || s.LastFailure.Message == "" {
		e.t.Fatalf("failure not recorded in state.json: %+v ok=%v", s, ok)
	}
	if got, perr := time.Parse(time.RFC3339, s.LastFailure.Time); perr != nil || !got.Equal(e.now) {
		e.t.Errorf("last_failure.time = %q, want %s", s.LastFailure.Time, e.now.Format(time.RFC3339))
	}
	if strings.Contains(s.LastFailure.Message, e.token) || strings.Contains(err.Error(), e.token) {
		e.t.Errorf("the token appears in an error or in state.json")
	}
}

func (e *env) today() string { return e.now.Format("2006-01-02") }

func (e *env) dailyPath() string { return e.path("daily", "luka-"+e.today()+".tar") }

// ---- hook recorder ---------------------------------------------------------

type event struct{ op, a, b string }

type recorder struct {
	e  *env
	mu sync.Mutex
	ev []event
}

// rel shows a path relative to D, with any tmp-* directory shown as "tmp".
func (r *recorder) rel(p string) string {
	rel, err := filepath.Rel(r.e.dir, p)
	if err != nil || strings.HasPrefix(rel, "..") {
		return p
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	if strings.HasPrefix(parts[0], "tmp-") {
		parts[0] = "tmp"
	}
	return strings.Join(parts, "/")
}

func (r *recorder) add(op, a, b string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ev = append(r.ev, event{op, r.rel(a), r.rel(b)})
}

// hooks performs every real operation itself, after recording it.
func (r *recorder) hooks() backup.Hooks {
	return backup.Hooks{
		SyncFile: func(p string) error { r.add("syncfile", p, ""); return nil },
		Rename:   func(o, n string) error { r.add("rename", o, n); return os.Rename(o, n) },
		Link:     func(o, n string) error { r.add("link", o, n); return os.Link(o, n) },
		SyncDir:  func(d string) error { r.add("syncdir", d, ""); return nil },
		Remove:   func(p string) error { r.add("remove", p, ""); return os.Remove(p) },
	}
}

func (r *recorder) index(op, a, b string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i, e := range r.ev {
		if e.op == op && (a == "" || e.a == a) && (b == "" || e.b == b) {
			return i
		}
	}
	return -1
}

func (r *recorder) removes() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, e := range r.ev {
		if e.op == "remove" {
			out = append(out, e.a)
		}
	}
	return out
}

func (r *recorder) String() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return fmt.Sprint(r.ev)
}

// ---- subprocess helper for the killed-process test --------------------------

// TestMain turns the test binary into a puller when BACKUP_TEST_HELPER is set,
// so a test can SIGKILL a real pull in the middle of its work (R35.5b).
func TestMain(m *testing.M) {
	if os.Getenv("BACKUP_TEST_HELPER") == "pull" {
		helperPull()
		return
	}
	os.Exit(m.Run())
}

func helperPull() {
	o := backup.Options{
		URL:       os.Getenv("BACKUP_TEST_URL"),
		TokenFile: os.Getenv("BACKUP_TEST_TOKEN_FILE"),
		Dir:       os.Getenv("BACKUP_TEST_DIR"),
		Machine:   "helper",
		Now:       func() time.Time { return time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC) },
		Client:    loopbackClient(),
	}
	if ready := os.Getenv("BACKUP_TEST_READY"); ready != "" {
		o.Hooks.BeforeRename = func(string) error {
			_ = os.WriteFile(ready, []byte("ready"), 0600)
			time.Sleep(time.Minute)
			return nil
		}
	}
	_, err := backup.Pull(context.Background(), o)
	fmt.Fprintln(os.Stderr, "helper pull ended:", err)
	os.Exit(3)
}

// helper is a running puller subprocess; exited closes when it is gone.
type helper struct {
	cmd    *exec.Cmd
	exited chan struct{}
}

func startHelper(t *testing.T, e *env, ready string) *helper {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(),
		"BACKUP_TEST_HELPER=pull",
		"BACKUP_TEST_URL="+e.srv.URL+"/v1/export",
		"BACKUP_TEST_TOKEN_FILE="+e.tokenFile,
		"BACKUP_TEST_DIR="+e.dir,
		"BACKUP_TEST_READY="+ready,
	)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	h := &helper{cmd: cmd, exited: make(chan struct{})}
	go func() { _ = cmd.Wait(); close(h.exited) }()
	t.Cleanup(func() { _ = cmd.Process.Kill(); <-h.exited })
	return h
}

func waitFor(t *testing.T, what string, exited <-chan struct{}, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		select {
		case <-exited:
			t.Fatalf("the helper process ended before %s", what)
		default:
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// tmpDirs lists the tmp-* entries of D.
func (e *env) tmpDirs() []string {
	var out []string
	for _, n := range names(e.t, e.dir) {
		if strings.HasPrefix(n, "tmp-") {
			out = append(out, n)
		}
	}
	return out
}

// lockFile takes the advisory lock a running pull would hold.
func lockFile(t *testing.T, dir string) func() {
	t.Helper()
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(filepath.Join(dir, ".lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	release := func() { once.Do(func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); _ = f.Close() }) }
	t.Cleanup(release)
	return release
}
