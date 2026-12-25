package httpserver_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rprecigapuentes/luka/internal/auth"
	"github.com/rprecigapuentes/luka/internal/httpserver"
	"github.com/rprecigapuentes/luka/internal/store"
)

const publicURL = "https://luka.example.test"

var key32 = base64.StdEncoding.EncodeToString([]byte(strings.Repeat("k", 32)))

func hash(t *testing.T) string {
	t.Helper()
	h, err := auth.HashPasswordWith("pw", auth.Params{MemoryKiB: 64, Iterations: 1, Parallelism: 1})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

type fixture struct {
	ts *httptest.Server
	db *store.Store
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "luka.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	srv, err := httpserver.New(httpserver.Config{PublicURL: publicURL, PasswordHash: hash(t), SessionKey: []byte(strings.Repeat("k", 32)), Version: "test"}, db)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return fixture{ts, db}
}

// token stores a valid access token with the given scope, as /token would.
func (f fixture) token(t *testing.T, scope string) string {
	t.Helper()
	ctx := context.Background()
	family, tok := "fam-"+strings.ReplaceAll(scope, " ", "+"), "tok-"+strings.ReplaceAll(scope, " ", "+")
	if err := f.db.AddGrant(ctx, store.Grant{Family: family, ClientID: "c", Scope: scope, Resource: publicURL + "/mcp", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := f.db.AddToken(ctx, auth.HashToken(tok), "access", family, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	return tok
}

type bearer struct{ tok string }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.tok)
	return http.DefaultTransport.RoundTrip(r)
}

func (f fixture) client(t *testing.T, tok string) *mcp.ClientSession {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "0"}, nil).Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: f.ts.URL + "/mcp", HTTPClient: &http.Client{Transport: bearer{tok}}, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

// R6.1
func TestHealthzNeedsNoAuth(t *testing.T) {
	f := newFixture(t)
	resp, err := http.Get(f.ts.URL + "/healthz")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("healthz: %v %v", resp, err)
	}
	_ = resp.Body.Close()
}

// R6.2
func TestMCPWithoutTokenAnswers401PointingAtMetadata(t *testing.T) {
	f := newFixture(t)
	for name, header := range map[string]string{"no header": "", "garbage": "Bearer nope", "wrong scheme": "Basic abc"} {
		req, _ := http.NewRequest(http.MethodPost, f.ts.URL+"/mcp", strings.NewReader(`{}`))
		if header != "" {
			req.Header.Set("Authorization", header)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		want := `resource_metadata="` + publicURL + `/.well-known/oauth-protected-resource"`
		got := resp.Header.Get("WWW-Authenticate")
		if resp.StatusCode != 401 || !strings.HasPrefix(got, "Bearer ") || !strings.Contains(got, want) {
			t.Errorf("%s: %d %q", name, resp.StatusCode, resp.Header.Get("WWW-Authenticate"))
		}
	}
}

// R7.1
func TestProtectedResourceMetadata(t *testing.T) {
	f := newFixture(t)
	resp, err := http.Get(f.ts.URL + "/.well-known/oauth-protected-resource")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var m struct {
		Resource string   `json:"resource"`
		Servers  []string `json:"authorization_servers"`
		Scopes   []string `json:"scopes_supported"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&m); err != nil {
		t.Fatal(err)
	}
	if m.Resource != publicURL+"/mcp" || len(m.Servers) != 1 || m.Servers[0] != publicURL || len(m.Scopes) != 2 {
		t.Fatalf("metadata = %+v", m)
	}
	for _, s := range m.Scopes {
		if s == "offline_access" {
			t.Fatal("offline_access must not be in the resource metadata")
		}
	}
	// the authorization server document is served by the same process
	resp2, err := http.Get(f.ts.URL + "/.well-known/oauth-authorization-server")
	if err != nil || resp2.StatusCode != 200 {
		t.Fatalf("authorization server metadata: %v %v", resp2, err)
	}
	_ = resp2.Body.Close()
}

// R6.3, R6.4
func TestMCPToolsFollowTheTokenScope(t *testing.T) {
	f := newFixture(t)
	count := func(tok string) int {
		res, err := f.client(t, tok).ListTools(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		return len(res.Tools)
	}
	if n := count(f.token(t, "luka:read luka:write")); n != 20 {
		t.Fatalf("read+write token sees %d tools, want 20", n)
	}
	if n := count(f.token(t, "luka:read")); n != 8 {
		t.Fatalf("read token sees %d tools, want 8", n)
	}
	cs := f.client(t, "tok-luka:read")
	if _, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "create_account",
		Arguments: map[string]any{"id": "x", "name": "X", "kind": "cash", "currency": "COP", "opening": "0"}}); err == nil {
		t.Fatal("read-only token could call a write tool")
	}
}

func TestWritesThroughHTTPRecordSourceMCP(t *testing.T) {
	f := newFixture(t)
	cs := f.client(t, f.token(t, "luka:read luka:write"))
	ctx := context.Background()
	call := func(name string, args map[string]any) *mcp.CallToolResult {
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil || res.IsError {
			t.Fatalf("%s: %v %+v", name, err, res)
		}
		return res
	}
	call("create_account", map[string]any{"id": "main", "name": "Main", "kind": "savings", "currency": "COP", "opening": "100000"})
	call("create_category", map[string]any{"id": "food", "name": "Food"})
	call("record_expense", map[string]any{"amount": "25000", "account": "main", "category": "food", "idempotency_key": "k1"})
	recs, err := f.db.Transactions(ctx)
	if err != nil || len(recs) != 1 || recs[0].Source != "mcp" {
		t.Fatalf("records = %+v, %v", recs, err)
	}
}

func TestCrossOriginBrowserRequestsAreRefused(t *testing.T) {
	f := newFixture(t)
	tok := f.token(t, "luka:read")
	req, _ := http.NewRequest(http.MethodPost, f.ts.URL+"/mcp", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Origin", "https://evil.example")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status %d, want 403", resp.StatusCode)
	}
}

// R6.5
func TestConfigFromEnvNamesTheBrokenVariable(t *testing.T) {
	good := map[string]string{
		"LUKA_DB": "/data/luka.db", "LUKA_PUBLIC_URL": publicURL, "LUKA_OWNER_PASSWORD_HASH": hash(t), "LUKA_SESSION_KEY": key32,
	}
	get := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	cfg, err := httpserver.ConfigFromEnv(get(good))
	if err != nil || cfg.PublicURL != publicURL || cfg.Addr != "0.0.0.0:8080" || cfg.DBPath != "/data/luka.db" || len(cfg.SessionKey) != 32 {
		t.Fatalf("good config: %+v, %v", cfg, err)
	}
	bad := map[string]map[string]string{
		"LUKA_PUBLIC_URL":          {"LUKA_PUBLIC_URL": ""},
		"LUKA_OWNER_PASSWORD_HASH": {"LUKA_OWNER_PASSWORD_HASH": "plaintext"},
		"LUKA_SESSION_KEY":         {"LUKA_SESSION_KEY": base64.StdEncoding.EncodeToString([]byte("short"))},
	}
	for name, over := range bad {
		m := map[string]string{}
		for k, v := range good {
			m[k] = v
		}
		for k, v := range over {
			m[k] = v
		}
		if _, err := httpserver.ConfigFromEnv(get(m)); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: error = %v", name, err)
		}
	}
	m := map[string]string{"LUKA_PUBLIC_URL": "http://luka.example.test", "LUKA_OWNER_PASSWORD_HASH": good["LUKA_OWNER_PASSWORD_HASH"], "LUKA_SESSION_KEY": key32}
	if _, err := httpserver.ConfigFromEnv(get(m)); err == nil || !strings.Contains(err.Error(), "LUKA_PUBLIC_URL") {
		t.Errorf("http public url: %v", err)
	}
	m["LUKA_PUBLIC_URL"] = publicURL + "/"
	if _, err := httpserver.ConfigFromEnv(get(m)); err == nil {
		t.Error("trailing slash accepted")
	}
}

// R6.6: the request log has method, path and status, never queries or headers.
func TestLogsNeverContainSecrets(t *testing.T) {
	var buf bytes.Buffer
	db, err := store.Open(filepath.Join(t.TempDir(), "luka.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	srv, err := httpserver.New(httpserver.Config{PublicURL: publicURL, PasswordHash: hash(t), SessionKey: []byte(strings.Repeat("k", 32))}, db,
		httpserver.WithLogger(slog.New(slog.NewTextHandler(&buf, nil))))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/authorize?code=SECRETCODE&state=SECRETSTATE", nil)
	req.Header.Set("Authorization", "Bearer SECRETTOKEN")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	log := buf.String()
	if !strings.Contains(log, "/authorize") || strings.Contains(log, "SECRET") {
		t.Fatalf("log = %s", log)
	}
}
