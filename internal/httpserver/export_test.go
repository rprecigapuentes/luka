package httpserver_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rprecigapuentes/luka/internal/auth"
	"github.com/rprecigapuentes/luka/internal/export"
	"github.com/rprecigapuentes/luka/internal/httpserver"
	"github.com/rprecigapuentes/luka/internal/pat"
	"github.com/rprecigapuentes/luka/internal/service"
	"github.com/rprecigapuentes/luka/internal/store"
)

// The tests of BK-T3 (R34.1 to R34.11b). Every token is built at run time.

type exClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *exClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *exClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type exRig struct {
	ts     *httptest.Server
	db     *store.Store
	path   string
	dir    string // the export temporary directory
	pat    *pat.Service
	clk    *exClock
	logs   *syncBuf
	other  *atomic.Int32 // calls that reached the stub route /v1/other
	client *http.Client
}

func newExRig(t *testing.T, opts ...httpserver.Option) *exRig {
	t.Helper()
	return newExRigIn(t, t.TempDir(), opts...)
}

func newExRigIn(t *testing.T, dir string, opts ...httpserver.Option) *exRig {
	t.Helper()
	path := filepath.Join(t.TempDir(), "luka.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	r := &exRig{db: db, path: path, dir: dir, clk: &exClock{t: time.Now().UTC().Truncate(time.Second)}, logs: &syncBuf{}, other: &atomic.Int32{}}
	r.pat = pat.New(db, pat.WithClock(r.clk.Now))
	logger := slog.New(slog.NewJSONHandler(r.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	stub := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		r.other.Add(1)
		_, _ = w.Write([]byte("other"))
	})
	base := []httpserver.Option{httpserver.WithClock(r.clk.Now), httpserver.WithExportDir(dir), httpserver.WithLogger(logger), httpserver.WithV1Route("GET /v1/other", stub)}
	srv, err := httpserver.New(httpserver.Config{PublicURL: publicURL, PasswordHash: hash(t), SessionKey: []byte(strings.Repeat("k", 32)), Version: "test"}, db, append(base, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	r.ts = httptest.NewServer(srv.Handler())
	t.Cleanup(r.ts.Close)
	// No transparent gzip: tests set Accept-Encoding themselves.
	r.client = &http.Client{Transport: &http.Transport{DisableCompression: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	t.Cleanup(r.client.CloseIdleConnections)
	return r
}

// seed puts synthetic rows in the database: balance 75000.00.
func (r *exRig) seed(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	svc := service.New(r.db)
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

// exportToken issues an export PAT through the real core.
func (r *exRig) exportToken(t *testing.T) (token, id string) {
	t.Helper()
	tok, row, err := r.pat.Create(context.Background(), pat.ScopeExport, 30, "test")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	return tok, row.ID
}

// scopedToken stores a read or write PAT directly: the CLI issues only export in this phase.
func (r *exRig) scopedToken(t *testing.T, scope string) string {
	t.Helper()
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	tok := pat.Prefix + base64.RawURLEncoding.EncodeToString(b)
	raw, err := sql.Open("sqlite", "file:"+filepath.ToSlash(r.path)+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = raw.Close() }()
	if _, err := raw.Exec(`INSERT INTO api_tokens (id,label,hash,scope,created_at) VALUES (?,?,?,?,?)`,
		"raw-"+scope+"-"+hex.EncodeToString(b[:4]), scope, auth.HashToken(tok), scope, r.clk.Now().Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	return tok
}

// randomToken is a well-formed token nobody issued.
func randomToken(t *testing.T) string {
	t.Helper()
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return pat.Prefix + base64.RawURLEncoding.EncodeToString(b)
}

// do sends one request; an empty token sends no Authorization header.
func (r *exRig) do(t *testing.T, method, path, token string, hdr ...string) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, r.ts.URL+path, strings.NewReader(""))
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := r.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, body
}

func (r *exRig) export(t *testing.T, token string, hdr ...string) (*http.Response, []byte) {
	t.Helper()
	return r.do(t, http.MethodGet, "/v1/export", token, hdr...)
}

// wantProblem checks an application/problem+json body of the data-api shape.
func wantProblem(t *testing.T, name string, resp *http.Response, body []byte, status int, code string) {
	t.Helper()
	mt, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || mt != "application/problem+json" {
		t.Errorf("%s: Content-Type %q, want application/problem+json", name, resp.Header.Get("Content-Type"))
	}
	if resp.StatusCode != status {
		t.Errorf("%s: status %d, want %d (%s)", name, resp.StatusCode, status, body)
	}
	var p map[string]any
	if err := json.Unmarshal(body, &p); err != nil {
		t.Errorf("%s: body is not JSON: %q", name, body)
		return
	}
	if got, ok := p["status"].(float64); !ok || int(got) != status {
		t.Errorf("%s: problem status %v, want %d", name, p["status"], status)
	}
	if p["code"] != code {
		t.Errorf("%s: problem code %v, want %s", name, p["code"], code)
	}
	for _, k := range []string{"type", "title", "detail"} {
		if s, ok := p[k].(string); !ok || s == "" {
			t.Errorf("%s: problem lacks %s: %s", name, k, body)
		}
	}
}

// notOAuthChallenge is the challenge rule of R18.1: /v1 never answers with the OAuth challenge.
func notOAuthChallenge(t *testing.T, name string, resp *http.Response) {
	t.Helper()
	if strings.Contains(resp.Header.Get("WWW-Authenticate"), "resource_metadata") {
		t.Errorf("%s: /v1 answered with the OAuth challenge %q", name, resp.Header.Get("WWW-Authenticate"))
	}
}

func sum(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// R34.1: the body is a tar the importer reads back to the same books.
func TestExportEndpointServesArchive(t *testing.T) {
	r := newExRig(t)
	r.seed(t)
	tok, _ := r.exportToken(t)
	resp, body := r.export(t, tok)
	if resp.StatusCode != 200 {
		t.Fatalf("status %d: %s", resp.StatusCode, body)
	}
	if resp.Header.Get("Content-Type") != "application/x-tar" {
		t.Fatalf("Content-Type %q, want application/x-tar", resp.Header.Get("Content-Type"))
	}
	dir := t.TempDir()
	if err := export.ReadArchive(bytes.NewReader(body), dir); err != nil {
		t.Fatalf("the body is not a Luka archive: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "manifest.json")); err != nil {
		t.Fatal(err)
	}
	copyDB, err := store.Open(filepath.Join(t.TempDir(), "copy.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = copyDB.Close() }()
	if err := export.Import(context.Background(), copyDB, dir); err != nil {
		t.Fatalf("import of the served archive: %v", err)
	}
	b, err := service.New(copyDB).Balances(context.Background())
	if err != nil || len(b.Accounts) != 1 || b.Accounts[0].Balance != "75000.00" {
		t.Fatalf("balances of the imported copy: %+v, %v", b, err)
	}
}

// R34.4
func TestExportArchiveHashHeader(t *testing.T) {
	r := newExRig(t)
	r.seed(t)
	tok, _ := r.exportToken(t)
	resp, body := r.export(t, tok)
	got := resp.Header.Get("X-Luka-Archive-SHA256")
	if resp.StatusCode != 200 || !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(got) {
		t.Fatalf("status %d, X-Luka-Archive-SHA256 %q, want 64 lowercase hex digits", resp.StatusCode, got)
	}
	if got != sum(body) {
		t.Fatalf("header %s is not the sha256 of the %d body bytes (%s)", got, len(body), sum(body))
	}
}

// R34.6
func TestExportNoStore(t *testing.T) {
	r := newExRig(t)
	tok, _ := r.exportToken(t)
	resp, _ := r.export(t, tok)
	if resp.StatusCode != 200 || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("status %d Cache-Control %q, want 200 and no-store", resp.StatusCode, resp.Header.Get("Cache-Control"))
	}
}

// R34.6b: whatever the client accepts, the bytes are the archive's.
func TestExportNoCompression(t *testing.T) {
	r := newExRig(t)
	r.seed(t)
	tok, _ := r.exportToken(t)
	for _, accept := range []string{"gzip", "gzip, deflate, br, zstd", "identity"} {
		resp, body := r.export(t, tok, "Accept-Encoding", accept)
		if resp.StatusCode != 200 || resp.Header.Get("Content-Encoding") != "" {
			t.Fatalf("Accept-Encoding %q: status %d Content-Encoding %q", accept, resp.StatusCode, resp.Header.Get("Content-Encoding"))
		}
		if resp.Header.Get("X-Luka-Archive-SHA256") != sum(body) {
			t.Fatalf("Accept-Encoding %q: the body is not the hashed archive", accept)
		}
		if err := export.ReadArchive(bytes.NewReader(body), t.TempDir()); err != nil {
			t.Fatalf("Accept-Encoding %q: %v", accept, err)
		}
	}
}

// R34.8: an export PAT reaches the two export routes and nothing else.
func TestExportScopeLimited(t *testing.T) {
	r := newExRig(t)
	tok, _ := r.exportToken(t)
	resp, body := r.do(t, http.MethodGet, "/v1/other", tok)
	wantProblem(t, "export PAT on /v1/other", resp, body, 403, "insufficient_scope")
	notOAuthChallenge(t, "export PAT on /v1/other", resp)
	if n := r.other.Load(); n != 0 {
		t.Fatalf("the stub route ran %d times for an export PAT", n)
	}
	// Control: the stub route works for a PAT of another scope, so the 403 above is the scope rule.
	read := r.scopedToken(t, "read")
	resp, body = r.do(t, http.MethodGet, "/v1/other", read)
	if resp.StatusCode != 200 || string(body) != "other" || r.other.Load() != 1 {
		t.Fatalf("read PAT on the stub route: %d %q (calls %d)", resp.StatusCode, body, r.other.Load())
	}
	// Without a token the stub route is a 401, not a 403.
	resp, body = r.do(t, http.MethodGet, "/v1/other", "")
	wantProblem(t, "no token on /v1/other", resp, body, 401, "unauthenticated")
}

// R34.8b
func TestOtherScopesCannotExport(t *testing.T) {
	r := newExRig(t)
	r.seed(t)
	for _, scope := range []string{"read", "write"} {
		resp, body := r.export(t, r.scopedToken(t, scope))
		wantProblem(t, scope+" PAT", resp, body, 403, "insufficient_scope")
		notOAuthChallenge(t, scope+" PAT", resp)
		if resp.Header.Get("X-Luka-Archive-SHA256") != "" || bytes.Contains(body, []byte("manifest.json")) {
			t.Errorf("%s PAT: the response carries an archive", scope)
		}
	}
}

// R34.9, R18.1, R18.3: 401 for every way a token can be unusable.
func TestExportAuthFailures(t *testing.T) {
	r := newExRig(t)
	r.seed(t)
	ctx := context.Background()

	revoked, revokedID := r.exportToken(t)
	if err := r.pat.Revoke(ctx, revokedID); err != nil {
		t.Fatal(err)
	}
	expired, _, err := r.pat.Create(ctx, pat.ScopeExport, 1, "")
	if err != nil {
		t.Fatal(err)
	}
	r.clk.Advance(48 * time.Hour)
	valid, _ := r.exportToken(t)

	good, body := r.export(t, valid)
	if good.StatusCode != 200 {
		t.Fatalf("the valid token is refused: %d %s", good.StatusCode, body)
	}

	cases := map[string]struct{ header, value string }{
		"no header":      {"", ""},
		"empty bearer":   {"Authorization", "Bearer "},
		"basic scheme":   {"Authorization", "Basic " + base64.StdEncoding.EncodeToString([]byte("a:b"))},
		"bare token":     {"Authorization", valid},
		"garbage":        {"Authorization", "Bearer not-a-token"},
		"unknown token":  {"Authorization", "Bearer " + randomToken(t)},
		"no prefix":      {"Authorization", "Bearer " + strings.TrimPrefix(valid, pat.Prefix)},
		"one char short": {"Authorization", "Bearer " + valid[:len(valid)-1]},
		"expired":        {"Authorization", "Bearer " + expired},
		"revoked":        {"Authorization", "Bearer " + revoked},
	}
	for name, c := range cases {
		var hdr []string
		if c.header != "" {
			hdr = []string{c.header, c.value}
		}
		resp, body := r.do(t, http.MethodGet, "/v1/export", "", hdr...)
		wantProblem(t, name, resp, body, 401, "unauthenticated")
		notOAuthChallenge(t, name, resp)
		if resp.Header.Get("X-Luka-Archive-SHA256") != "" {
			t.Errorf("%s: the response carries an archive hash", name)
		}
	}

	// An OAuth access token (valid on /mcp) is not a PAT.
	oauth := fixture{r.ts, r.db}.token(t, "luka:read luka:write")
	resp, body := r.export(t, oauth)
	wantProblem(t, "OAuth token on /v1/export", resp, body, 401, "unauthenticated")
	notOAuthChallenge(t, "OAuth token on /v1/export", resp)
	resp, body = r.do(t, http.MethodGet, "/v1/other", oauth)
	wantProblem(t, "OAuth token on /v1/other", resp, body, 401, "unauthenticated")

	// A PAT, valid for its own routes, is not accepted on /mcp: 401 with the OAuth challenge.
	for name, tok := range map[string]string{"export PAT": valid, "read PAT": r.scopedToken(t, "read"), "write PAT": r.scopedToken(t, "write")} {
		resp, _ := r.do(t, http.MethodPost, "/mcp", tok, "Content-Type", "application/json")
		if resp.StatusCode != 401 || !strings.Contains(resp.Header.Get("WWW-Authenticate"), "resource_metadata") {
			t.Errorf("%s on /mcp: %d %q, want 401 and the OAuth challenge", name, resp.StatusCode, resp.Header.Get("WWW-Authenticate"))
		}
	}
	// And the OAuth token still works on /mcp (the rule cuts one way only).
	if resp, _ := r.do(t, http.MethodPost, "/mcp", oauth, "Content-Type", "application/json"); resp.StatusCode == 401 {
		t.Errorf("the OAuth token is refused on /mcp")
	}
}

// R34.10: no log line carries a token, its random part or its hash, whatever the outcome.
func TestExportNeverLogsToken(t *testing.T) {
	r := newExRig(t)
	r.seed(t)
	ctx := context.Background()
	revoked, revokedID := r.exportToken(t)
	if err := r.pat.Revoke(ctx, revokedID); err != nil {
		t.Fatal(err)
	}
	expired, _, err := r.pat.Create(ctx, pat.ScopeExport, 1, "")
	if err != nil {
		t.Fatal(err)
	}
	r.clk.Advance(48 * time.Hour)
	valid, _ := r.exportToken(t)
	limited, _ := r.exportToken(t)
	read := r.scopedToken(t, "read")
	unknown, inQuery, wrongScheme := randomToken(t), randomToken(t), randomToken(t)

	r.export(t, valid)
	r.export(t, unknown)
	r.export(t, expired)
	r.export(t, revoked)
	r.export(t, read)
	r.do(t, http.MethodGet, "/v1/other", valid)
	r.do(t, http.MethodGet, "/v1/export?access_token="+inQuery, "")
	r.do(t, http.MethodGet, "/v1/export", "", "Authorization", "Token "+wrongScheme)
	r.do(t, http.MethodPost, "/mcp", valid, "Content-Type", "application/json")
	for i := 0; i < 32; i++ { // past the per-token limit
		r.export(t, limited)
	}

	logs := r.logs.String()
	if !strings.Contains(logs, "/v1/export") {
		t.Fatalf("no request was logged at all: %q", logs)
	}
	for name, tok := range map[string]string{"valid": valid, "unknown": unknown, "expired": expired, "revoked": revoked, "read": read, "query": inQuery, "scheme": wrongScheme, "limited": limited} {
		for what, secret := range map[string]string{"token": tok, "random part": strings.TrimPrefix(tok, pat.Prefix), "sha256": sum([]byte(tok)), "stored hash": auth.HashToken(tok)} {
			if strings.Contains(logs, secret) {
				t.Errorf("the log contains the %s of the %s token", what, name)
			}
		}
	}
	if strings.Contains(strings.ToLower(logs), "bearer ") {
		t.Error("the log contains an Authorization header value")
	}
}

// R34.10b: the export record has the token id, the archive size and the duration, nothing else.
func TestExportLogFields(t *testing.T) {
	r := newExRig(t)
	r.seed(t)
	tok, id := r.exportToken(t)
	resp, body := r.export(t, tok)
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	var records []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(r.logs.String()), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("log line is not JSON: %q", line)
		}
		if m["msg"] == "export" {
			records = append(records, m)
		}
	}
	if len(records) != 1 {
		t.Fatalf("%d records with msg \"export\", want 1; log: %s", len(records), r.logs.String())
	}
	rec := records[0]
	if rec["token_id"] != id {
		t.Errorf("token_id = %v, want %s", rec["token_id"], id)
	}
	if got, ok := rec["bytes"].(float64); !ok || int(got) != len(body) {
		t.Errorf("bytes = %v, want %d", rec["bytes"], len(body))
	}
	if d, ok := rec["duration"].(float64); !ok || d < 0 {
		t.Errorf("duration = %v, want a non-negative number", rec["duration"])
	}
	allowed := map[string]bool{"time": true, "level": true, "msg": true, "token_id": true, "bytes": true, "duration": true}
	for k := range rec {
		if !allowed[k] {
			t.Errorf("the export record has an extra field %q", k)
		}
	}
}

func retryAfter(t *testing.T, name string, resp *http.Response) {
	t.Helper()
	n, err := strconv.Atoi(resp.Header.Get("Retry-After"))
	if err != nil || n < 1 || n > 60 {
		t.Errorf("%s: Retry-After %q, want whole seconds between 1 and 60", name, resp.Header.Get("Retry-After"))
	}
}

// R34.11: 30 requests a minute per token, keyed by the token and not the address.
func TestExportRateLimited(t *testing.T) {
	r := newExRig(t)
	tok, _ := r.exportToken(t)
	second, _ := r.exportToken(t)
	for i := 1; i <= 30; i++ {
		if resp, _ := r.export(t, tok); resp.StatusCode != 200 {
			t.Fatalf("request %d: status %d, want 200", i, resp.StatusCode)
		}
	}
	resp, body := r.export(t, tok)
	wantProblem(t, "request 31", resp, body, 429, "rate_limited")
	retryAfter(t, "request 31", resp)
	// Another address does not help the limited token...
	resp, body = r.export(t, tok, "X-Forwarded-For", "203.0.113.9")
	wantProblem(t, "request 32 from another address", resp, body, 429, "rate_limited")
	// ...and does not hurt another token.
	if resp, _ := r.export(t, second); resp.StatusCode != 200 {
		t.Fatalf("a second token is limited too: %d", resp.StatusCode)
	}
	// The minute passes.
	r.clk.Advance(61 * time.Second)
	if resp, body := r.export(t, tok); resp.StatusCode != 200 {
		t.Fatalf("after a minute: %d %s", resp.StatusCode, body)
	}
}

// R34.11b: failed lookups are bounded at 60 a minute; a valid token keeps being served.
func TestExportAuthFloodBounded(t *testing.T) {
	r := newExRig(t)
	valid, _ := r.exportToken(t)
	fail := func(i int) *http.Response {
		if i%2 == 0 {
			resp, _ := r.export(t, "")
			return resp
		}
		resp, _ := r.export(t, randomToken(t))
		return resp
	}
	for i := 1; i <= 60; i++ {
		if resp := fail(i); resp.StatusCode != 401 {
			t.Fatalf("failed request %d: status %d, want 401", i, resp.StatusCode)
		}
	}
	for i := 61; i <= 63; i++ {
		resp, body := r.do(t, http.MethodGet, "/v1/export", map[bool]string{true: "", false: randomToken(t)}[i%2 == 0])
		wantProblem(t, "failed request "+strconv.Itoa(i), resp, body, 429, "rate_limited")
		retryAfter(t, "failed request "+strconv.Itoa(i), resp)
	}
	for i := 0; i < 3; i++ {
		if resp, body := r.export(t, valid); resp.StatusCode != 200 {
			t.Fatalf("a valid token during the flood: %d %s", resp.StatusCode, body)
		}
	}
	r.clk.Advance(61 * time.Second)
	if resp, _ := r.export(t, randomToken(t)); resp.StatusCode != 401 {
		t.Fatalf("a minute later a bad token gets %d, want 401 again", resp.StatusCode)
	}
}

func exportFiles(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

// R34.2b: a private file while it exists, gone after the response, leftovers gone at start-up.
func TestExportTempFileRemoved(t *testing.T) {
	t.Run("after each response", func(t *testing.T) {
		dir := t.TempDir()
		var mu sync.Mutex
		var seen []string
		hook := httpserver.WithExportFileHook(func(path string) {
			info, err := os.Stat(path)
			if err != nil {
				t.Errorf("the temporary archive %s does not exist when streaming starts: %v", path, err)
				return
			}
			if info.Mode().Perm() != 0o600 || !info.Mode().IsRegular() {
				t.Errorf("temporary archive mode %v, want a regular 0600 file", info.Mode())
			}
			if filepath.Dir(path) != dir || !strings.HasPrefix(filepath.Base(path), httpserver.ExportTempPrefix) || !strings.HasSuffix(path, httpserver.ExportTempSuffix) {
				t.Errorf("temporary archive %s is not %s*%s in %s", path, httpserver.ExportTempPrefix, httpserver.ExportTempSuffix, dir)
			}
			mu.Lock()
			seen = append(seen, path)
			mu.Unlock()
		})
		r := newExRigIn(t, dir, hook)
		r.seed(t)
		tok, _ := r.exportToken(t)
		for i := 0; i < 3; i++ {
			if resp, _ := r.export(t, tok); resp.StatusCode != 200 {
				t.Fatalf("status %d", resp.StatusCode)
			}
		}
		// A refused request creates no file.
		r.export(t, randomToken(t))
		mu.Lock()
		n := len(seen)
		mu.Unlock()
		if n != 3 {
			t.Fatalf("the hook ran %d times for 3 exports", n)
		}
		deadline := time.Now().Add(3 * time.Second)
		for len(exportFiles(t, dir)) != 0 && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if left := exportFiles(t, dir); len(left) != 0 {
			t.Fatalf("files left after the responses: %v", left)
		}
	})

	t.Run("left by a crash", func(t *testing.T) {
		dir := t.TempDir()
		stale := filepath.Join(dir, httpserver.ExportTempPrefix+"crashed"+httpserver.ExportTempSuffix)
		keep := filepath.Join(dir, "unrelated.txt")
		for _, p := range []string{stale, keep} {
			if err := os.WriteFile(p, []byte("synthetic"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		newExRigIn(t, dir)
		if _, err := os.Stat(stale); !os.IsNotExist(err) {
			t.Errorf("the archive left by a crash survived start-up: %v", err)
		}
		if _, err := os.Stat(keep); err != nil {
			t.Errorf("start-up removed a file that is not an export archive: %v", err)
		}
	})
}

// R34.2: the snapshot's transaction has ended before streaming starts, so a writer is not
// blocked behind a slow client, and the archive is the state at snapshot time.
func TestExportEndsSnapshotBeforeStreaming(t *testing.T) {
	var r *exRig
	wrote := make(chan error, 1) // buffered: a late writer never leaks
	hook := httpserver.WithExportFileHook(func(string) {
		go func() {
			wrote <- service.New(r.db).CreateCategory(context.Background(), service.CategoryInput{ID: "after", Name: "Written while streaming"})
		}()
		select {
		case err := <-wrote:
			if err != nil {
				t.Errorf("write while streaming: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Errorf("a write is still blocked when streaming starts: the snapshot transaction is open")
		}
	})
	r = newExRig(t, hook)
	r.seed(t)
	tok, _ := r.exportToken(t)
	resp, body := r.export(t, tok)
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	dir := t.TempDir()
	if err := export.ReadArchive(bytes.NewReader(body), dir); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "categories.json"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b, []byte("Written while streaming")) {
		t.Fatal("a write made after the snapshot is in the archive")
	}
}
