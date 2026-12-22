package auth_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	mcpauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/rprecigapuentes/luka/internal/auth"
	"github.com/rprecigapuentes/luka/internal/store"
)

const (
	issuer      = "https://luka.example.test"
	resource    = issuer + "/mcp"
	password    = "owner-password"
	cimdURL     = "https://client.example.test/oauth/client.json"
	callback    = "https://claude.ai/api/mcp/auth_callback"
	verifierStr = "0123456789012345678901234567890123456789012345" // 46 chars
)

type env struct {
	t     *testing.T
	srv   *auth.Server
	h     http.Handler
	db    *store.Store
	now   time.Time
	docs  map[string]string
	fetch int
}

func (e *env) clock() time.Time { return e.now }

func newEnv(t *testing.T) *env {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "luka.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	hash, err := auth.HashPasswordWith(password, auth.Params{MemoryKiB: 64, Iterations: 1, Parallelism: 1})
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, db: db, now: time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC), docs: map[string]string{
		cimdURL: `{"client_id":"` + cimdURL + `","client_name":"Claude","redirect_uris":["` + callback + `"],"token_endpoint_auth_method":"none"}`,
	}}
	e.srv, err = auth.New(auth.Config{
		Issuer: issuer, PasswordHash: hash, SessionKey: []byte(strings.Repeat("k", 32)), Store: db, Now: e.clock,
		FetchMetadata: func(_ context.Context, u string) ([]byte, error) {
			e.fetch++
			if d, ok := e.docs[u]; ok {
				return []byte(d), nil
			}
			return nil, errors.New("not found")
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	e.srv.Mount(mux)
	e.h = mux
	return e
}

func challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func (e *env) do(method, target string, form url.Values, ct string) *httptest.ResponseRecorder {
	var req *http.Request
	if form != nil {
		req = httptest.NewRequest(method, target, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		req = httptest.NewRequest(method, target, nil)
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

func authParams(over map[string]string) url.Values {
	v := url.Values{
		"response_type": {"code"}, "client_id": {cimdURL}, "redirect_uri": {callback},
		"code_challenge": {challenge(verifierStr)}, "code_challenge_method": {"S256"},
		"state": {"st4te"}, "scope": {"luka:read luka:write offline_access"}, "resource": {resource},
	}
	for k, val := range over {
		if val == "" {
			v.Del(k)
		} else {
			v.Set(k, val)
		}
	}
	return v
}

var formRE = regexp.MustCompile(`name="form" value="([^"]+)"`)

func (e *env) authorizePage(over map[string]string) *httptest.ResponseRecorder {
	return e.do(http.MethodGet, "/authorize?"+authParams(over).Encode(), nil, "")
}

func (e *env) formToken(rec *httptest.ResponseRecorder) string {
	e.t.Helper()
	m := formRE.FindStringSubmatch(rec.Body.String())
	if m == nil {
		e.t.Fatalf("no form token in page (status %d): %s", rec.Code, rec.Body.String())
	}
	return m[1]
}

func (e *env) decide(form, pw, decision string) *httptest.ResponseRecorder {
	return e.do(http.MethodPost, "/authorize", url.Values{"form": {form}, "password": {pw}, "decision": {decision}}, "")
}

func location(t *testing.T, rec *httptest.ResponseRecorder) *url.URL {
	t.Helper()
	if rec.Code != http.StatusFound {
		t.Fatalf("status %d, want 302: %s", rec.Code, rec.Body.String())
	}
	u, err := url.Parse(rec.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// authorizeCode runs the whole browser step and returns the code.
func (e *env) authorizeCode(over map[string]string) string {
	e.t.Helper()
	rec := e.authorizePage(over)
	if rec.Code != http.StatusOK {
		e.t.Fatalf("authorize page: %d %s", rec.Code, rec.Body.String())
	}
	loc := location(e.t, e.decide(e.formToken(rec), password, "allow"))
	code := loc.Query().Get("code")
	if code == "" {
		e.t.Fatalf("no code in %s", loc)
	}
	return code
}

type tokenResp struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int    `json:"expires_in"`
	RefreshToken string `json:"refresh_token"`
	Scope        string `json:"scope"`
	Error        string `json:"error"`
}

func (e *env) token(form url.Values) (tokenResp, int) {
	rec := e.do(http.MethodPost, "/token", form, "")
	var tr tokenResp
	if err := json.Unmarshal(rec.Body.Bytes(), &tr); err != nil {
		e.t.Fatalf("token response %q: %v", rec.Body.String(), err)
	}
	return tr, rec.Code
}

func (e *env) exchange(code string) (tokenResp, int) {
	return e.token(url.Values{"grant_type": {"authorization_code"}, "code": {code}, "client_id": {cimdURL},
		"redirect_uri": {callback}, "code_verifier": {verifierStr}})
}

func (e *env) refresh(rt string) (tokenResp, int) {
	return e.token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {rt}, "client_id": {cimdURL}})
}

func (e *env) verify(tok string) (*mcpauth.TokenInfo, error) {
	req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	return e.srv.Verify(context.Background(), tok, req)
}

func (e *env) login() tokenResp {
	e.t.Helper()
	tr, code := e.exchange(e.authorizeCode(nil))
	if code != http.StatusOK {
		e.t.Fatalf("exchange: %d %+v", code, tr)
	}
	return tr
}

// R7.2
func TestAuthorizationServerMetadata(t *testing.T) {
	e := newEnv(t)
	rec := e.do(http.MethodGet, "/.well-known/oauth-authorization-server", nil, "")
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil || rec.Code != 200 {
		t.Fatalf("%d %v", rec.Code, err)
	}
	has := func(key, want string) bool {
		list, _ := m[key].([]any)
		for _, v := range list {
			if v == want {
				return true
			}
		}
		return false
	}
	if m["issuer"] != issuer || m["authorization_endpoint"] != issuer+"/authorize" || m["token_endpoint"] != issuer+"/token" ||
		m["registration_endpoint"] != issuer+"/register" {
		t.Fatalf("endpoints: %v", m)
	}
	if !has("code_challenge_methods_supported", "S256") || len(m["code_challenge_methods_supported"].([]any)) != 1 ||
		m["client_id_metadata_document_supported"] != true || m["authorization_response_iss_parameter_supported"] != true ||
		!has("token_endpoint_auth_methods_supported", "none") || !has("scopes_supported", "offline_access") ||
		!has("grant_types_supported", "refresh_token") || !has("response_types_supported", "code") {
		t.Fatalf("metadata = %v", m)
	}
}

// R8.1
func TestClientIDMetadataDocuments(t *testing.T) {
	e := newEnv(t)
	if rec := e.authorizePage(nil); rec.Code != 200 {
		t.Fatalf("valid CIMD client: %d %s", rec.Code, rec.Body.String())
	}
	bad := map[string]string{
		"client_id differs":   `{"client_id":"https://other.example.test/x","client_name":"x","redirect_uris":["` + callback + `"]}`,
		"not json":            `<html>`,
		"no redirect_uris":    `{"client_id":"` + cimdURL + `","client_name":"x"}`,
		"disallowed redirect": `{"client_id":"` + cimdURL + `","client_name":"x","redirect_uris":["https://evil.example/cb"]}`,
	}
	for name, doc := range bad {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.docs[cimdURL] = doc
			if rec := e.authorizePage(nil); rec.Code != http.StatusBadRequest || rec.Header().Get("Location") != "" {
				t.Fatalf("status %d, location %q", rec.Code, rec.Header().Get("Location"))
			}
		})
	}
	for _, id := range []string{"http://client.example.test/c.json", "https://client.example.test", "https://user:pw@client.example.test/c.json", "https://client.example.test/c.json#frag"} {
		if rec := e.authorizePage(map[string]string{"client_id": id}); rec.Code != http.StatusBadRequest {
			t.Errorf("client_id %q: status %d", id, rec.Code)
		}
	}
}

func TestSafeFetcherRefusesPrivateAddresses(t *testing.T) {
	internal := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{}`)) }))
	defer internal.Close()
	for _, u := range []string{internal.URL + "/c.json", "https://localhost/c.json", "https://169.254.169.254/c.json", "https://10.0.0.1/c.json", "https://[::1]/c.json", "http://example.com/c.json"} {
		if _, err := auth.SafeFetch(context.Background(), u); err == nil {
			t.Errorf("SafeFetch(%q) succeeded", u)
		}
	}
}

// R8.2
func TestDynamicClientRegistration(t *testing.T) {
	e := newEnv(t)
	reg := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/register", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		e.h.ServeHTTP(rec, req)
		return rec
	}
	rec := reg(`{"client_name":"Some client","redirect_uris":["` + callback + `","http://127.0.0.1:5555/cb"],"token_endpoint_auth_method":"none"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("register: %d %s", rec.Code, rec.Body.String())
	}
	var c struct {
		ClientID string `json:"client_id"`
		Method   string `json:"token_endpoint_auth_method"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &c)
	if c.ClientID == "" || c.Method != "none" {
		t.Fatalf("response %s", rec.Body.String())
	}
	// the registered client can authorize
	if r := e.authorizePage(map[string]string{"client_id": c.ClientID}); r.Code != 200 {
		t.Fatalf("registered client rejected: %d %s", r.Code, r.Body.String())
	}
	for name, body := range map[string]string{
		"foreign redirect":  `{"client_name":"x","redirect_uris":["https://evil.example/cb"]}`,
		"http non-loopback": `{"client_name":"x","redirect_uris":["http://claude.ai/api/mcp/auth_callback"]}`,
		"no redirect":       `{"client_name":"x"}`,
		"secret client":     `{"client_name":"x","redirect_uris":["` + callback + `"],"token_endpoint_auth_method":"client_secret_basic"}`,
		"not json":          `nope`,
	} {
		if rec := reg(body); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400 (%s)", name, rec.Code, rec.Body.String())
		}
	}
}

// R8.3, R8.4
func TestBadAuthorizationRequestsNeverRedirect(t *testing.T) {
	e := newEnv(t)
	cases := map[string]map[string]string{
		"redirect_uri not registered": {"redirect_uri": "https://claude.ai/other"},
		"response_type token":         {"response_type": "token"},
		"no challenge":                {"code_challenge": ""},
		"plain method":                {"code_challenge_method": "plain"},
		"no method":                   {"code_challenge_method": ""},
		"wrong resource":              {"resource": "https://other.example.test/mcp"},
		"unknown scope":               {"scope": "admin"},
	}
	for name, over := range cases {
		t.Run(name, func(t *testing.T) {
			rec := e.authorizePage(over)
			if rec.Code != http.StatusBadRequest || rec.Header().Get("Location") != "" {
				t.Fatalf("status %d location %q", rec.Code, rec.Header().Get("Location"))
			}
		})
	}
	if rec := e.authorizePage(map[string]string{"resource": ""}); rec.Code != 200 {
		t.Fatalf("absent resource must be accepted: %d", rec.Code)
	}
	if rec := e.authorizePage(map[string]string{"redirect_uri": callback + "?x=1"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("redirect_uri must match exactly: %d", rec.Code)
	}
}

func TestLoopbackRedirectIgnoresPort(t *testing.T) {
	e := newEnv(t)
	e.docs[cimdURL] = `{"client_id":"` + cimdURL + `","client_name":"CLI","redirect_uris":["http://localhost/callback"]}`
	if rec := e.authorizePage(map[string]string{"redirect_uri": "http://localhost:3118/callback"}); rec.Code != 200 {
		t.Fatalf("loopback with port: %d %s", rec.Code, rec.Body.String())
	}
	if rec := e.authorizePage(map[string]string{"redirect_uri": "http://localhost:3118/other"}); rec.Code != 400 {
		t.Fatalf("loopback with other path: %d", rec.Code)
	}
}

// R8.5
func TestConsentPageShowsWhoAsksAndWhere(t *testing.T) {
	e := newEnv(t)
	rec := e.authorizePage(nil)
	body := rec.Body.String()
	for _, want := range []string{"client.example.test", "claude.ai", "luka:read", "luka:write", `type="password"`, `name="decision"`} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if strings.Contains(body, "Claude</") && !strings.Contains(body, "client.example.test") {
		t.Error("page must show the client's host, not its self-asserted name")
	}
	if rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("X-Frame-Options") != "DENY" ||
		!strings.Contains(rec.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Errorf("missing security headers: %v", rec.Header())
	}
}

// R8.6, R8.7
func TestAllowAndDenyRedirect(t *testing.T) {
	e := newEnv(t)
	loc := location(t, e.decide(e.formToken(e.authorizePage(nil)), password, "allow"))
	q := loc.Query()
	if loc.Scheme+"://"+loc.Host+loc.Path != callback || q.Get("code") == "" || q.Get("state") != "st4te" || q.Get("iss") != issuer {
		t.Fatalf("allow redirect = %s", loc)
	}
	// denying needs no password
	loc = location(t, e.decide(e.formToken(e.authorizePage(nil)), "", "deny"))
	q = loc.Query()
	if q.Get("error") != "access_denied" || q.Get("state") != "st4te" || q.Get("iss") != issuer || q.Get("code") != "" {
		t.Fatalf("deny redirect = %s", loc)
	}
}

// R8.8, R8.9
func TestWrongPasswordAndLockout(t *testing.T) {
	e := newEnv(t)
	form := e.formToken(e.authorizePage(nil))
	rec := e.decide(form, "nope", "allow")
	if rec.Code != http.StatusUnauthorized || rec.Header().Get("Location") != "" || !strings.Contains(rec.Body.String(), "Incorrect password") {
		t.Fatalf("wrong password: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "nope") {
		t.Fatal("the submitted password was echoed")
	}
	for i := 0; i < 9; i++ {
		e.decide(e.formToken(rec), "nope", "allow")
	}
	// 10 failures so far: even the right password is refused.
	if rec := e.decide(form, password, "allow"); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("after 10 failures: %d", rec.Code)
	}
	e.now = e.now.Add(14 * time.Minute)
	if rec := e.decide(e.formToken(e.authorizePage(nil)), password, "allow"); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("still inside the window: %d", rec.Code)
	}
	e.now = e.now.Add(2 * time.Minute)
	if rec := e.decide(e.formToken(e.authorizePage(nil)), password, "allow"); rec.Code != http.StatusFound {
		t.Fatalf("after the window: %d %s", rec.Code, rec.Body.String())
	}
}

// R8.11
func TestFormTokenIsSignedAndExpires(t *testing.T) {
	e := newEnv(t)
	form := e.formToken(e.authorizePage(nil))
	tampered := form[:len(form)-2] + "xx"
	if rec := e.decide(tampered, password, "allow"); rec.Code != http.StatusBadRequest {
		t.Fatalf("tampered: %d", rec.Code)
	}
	parts := strings.SplitN(form, ".", 2)
	forged := base64.RawURLEncoding.EncodeToString([]byte(`{"client_id":"`+cimdURL+`","redirect_uri":"https://evil.example/cb","exp":9999999999}`)) + "." + parts[1]
	if rec := e.decide(forged, password, "allow"); rec.Code != http.StatusBadRequest {
		t.Fatalf("forged payload: %d", rec.Code)
	}
	e.now = e.now.Add(11 * time.Minute)
	if rec := e.decide(form, password, "allow"); rec.Code != http.StatusBadRequest {
		t.Fatalf("expired: %d", rec.Code)
	}
}

// R9.1, R9.6, R9.7
func TestCodeExchangeIssuesShortLivedTokens(t *testing.T) {
	e := newEnv(t)
	tr, code := e.exchange(e.authorizeCode(nil))
	if code != 200 || tr.TokenType != "Bearer" || tr.ExpiresIn != 900 || tr.AccessToken == "" || tr.RefreshToken == "" {
		t.Fatalf("exchange: %d %+v", code, tr)
	}
	if tr.Scope != "luka:read luka:write" {
		t.Fatalf("scope = %q", tr.Scope)
	}
	info, err := e.verify(tr.AccessToken)
	if err != nil || len(info.Scopes) != 2 || !info.Expiration.Equal(e.now.Add(15*time.Minute)) {
		t.Fatalf("verify: %+v %v", info, err)
	}
	// the database holds hashes, never the tokens
	for _, plain := range []string{tr.AccessToken, tr.RefreshToken} {
		if _, err := e.db.Token(context.Background(), plain); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("plaintext token found in the database: %v", err)
		}
	}
	if _, err := e.verify("garbage"); !errors.Is(err, mcpauth.ErrInvalidToken) {
		t.Fatalf("garbage token: %v", err)
	}
	if _, err := e.verify(tr.RefreshToken); !errors.Is(err, mcpauth.ErrInvalidToken) {
		t.Fatalf("a refresh token must not work as an access token: %v", err)
	}
	e.now = e.now.Add(16 * time.Minute)
	if _, err := e.verify(tr.AccessToken); !errors.Is(err, mcpauth.ErrInvalidToken) {
		t.Fatalf("expired access token accepted: %v", err)
	}
}

func TestReadOnlyScopeRequest(t *testing.T) {
	e := newEnv(t)
	tr, _ := e.exchange(e.authorizeCode(map[string]string{"scope": "luka:read"}))
	info, err := e.verify(tr.AccessToken)
	if err != nil || len(info.Scopes) != 1 || info.Scopes[0] != "luka:read" || tr.Scope != "luka:read" {
		t.Fatalf("scopes = %+v %v (%q)", info, err, tr.Scope)
	}
}

func TestAudienceBinding(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	if err := e.db.AddGrant(ctx, store.Grant{Family: "f", ClientID: "c", Scope: "luka:read", Resource: "https://other.example.test/mcp", CreatedAt: e.now}); err != nil {
		t.Fatal(err)
	}
	if err := e.db.AddToken(ctx, auth.HashToken("foreign-token"), "access", "f", e.now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.verify("foreign-token"); !errors.Is(err, mcpauth.ErrInvalidToken) {
		t.Fatalf("token for another resource accepted: %v", err)
	}
}

// R9.2
func TestCodeRejections(t *testing.T) {
	e := newEnv(t)
	good := func(code string) url.Values {
		return url.Values{"grant_type": {"authorization_code"}, "code": {code}, "client_id": {cimdURL}, "redirect_uri": {callback}, "code_verifier": {verifierStr}}
	}
	with := func(code, k, v string) url.Values { f := good(code); f.Set(k, v); return f }
	for name, mod := range map[string]func(string) url.Values{
		"wrong verifier":     func(c string) url.Values { return with(c, "code_verifier", strings.Repeat("x", 50)) },
		"short verifier":     func(c string) url.Values { return with(c, "code_verifier", "short") },
		"wrong client":       func(c string) url.Values { return with(c, "client_id", "https://other.example.test/c.json") },
		"wrong redirect_uri": func(c string) url.Values { return with(c, "redirect_uri", "https://claude.ai/other") },
		"unknown code":       func(string) url.Values { return good("nope") },
		"no verifier":        func(c string) url.Values { f := good(c); f.Del("code_verifier"); return f },
	} {
		t.Run(name, func(t *testing.T) {
			tr, status := e.token(mod(e.authorizeCode(nil)))
			if status != http.StatusBadRequest || tr.Error != "invalid_grant" || tr.AccessToken != "" {
				t.Fatalf("%d %+v", status, tr)
			}
		})
	}
	t.Run("expired", func(t *testing.T) {
		code := e.authorizeCode(nil)
		e.now = e.now.Add(11 * time.Minute)
		if tr, status := e.exchange(code); status != 400 || tr.Error != "invalid_grant" {
			t.Fatalf("%d %+v", status, tr)
		}
	})
	t.Run("reuse revokes what the first use issued", func(t *testing.T) {
		code := e.authorizeCode(nil)
		first, status := e.exchange(code)
		if status != 200 {
			t.Fatal(status)
		}
		if tr, status := e.exchange(code); status != 400 || tr.Error != "invalid_grant" {
			t.Fatalf("reuse: %d %+v", status, tr)
		}
		if _, err := e.verify(first.AccessToken); !errors.Is(err, mcpauth.ErrInvalidToken) {
			t.Fatalf("access token survived a code replay: %v", err)
		}
		if _, status := e.refresh(first.RefreshToken); status != 400 {
			t.Fatalf("refresh token survived a code replay: %d", status)
		}
	})
	t.Run("unsupported grant", func(t *testing.T) {
		if tr, status := e.token(url.Values{"grant_type": {"client_credentials"}}); status != 400 || tr.Error != "unsupported_grant_type" {
			t.Fatalf("%d %+v", status, tr)
		}
	})
}

// R9.3, R9.4
func TestRefreshRotationAndReuseDetection(t *testing.T) {
	e := newEnv(t)
	first := e.login()
	second, status := e.refresh(first.RefreshToken)
	if status != 200 || second.RefreshToken == first.RefreshToken || second.AccessToken == first.AccessToken || second.ExpiresIn != 900 {
		t.Fatalf("rotation: %d %+v", status, second)
	}
	if _, err := e.verify(second.AccessToken); err != nil {
		t.Fatalf("new access token: %v", err)
	}
	// presenting the rotated token again revokes the whole family
	if tr, status := e.refresh(first.RefreshToken); status != 400 || tr.Error != "invalid_grant" {
		t.Fatalf("reuse: %d %+v", status, tr)
	}
	if _, err := e.verify(second.AccessToken); !errors.Is(err, mcpauth.ErrInvalidToken) {
		t.Fatalf("family survived a reuse: %v", err)
	}
	if _, status := e.refresh(second.RefreshToken); status != 400 {
		t.Fatalf("refresh token of a revoked family: %d", status)
	}
}

func TestRefreshTokenLifetimeAndBinding(t *testing.T) {
	e := newEnv(t)
	tr := e.login()
	if _, status := e.token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {tr.RefreshToken}, "client_id": {"https://other.example.test/c.json"}}); status != 400 {
		t.Fatalf("refresh with another client: %d", status)
	}
	e.now = e.now.Add(31 * 24 * time.Hour)
	if _, status := e.refresh(tr.RefreshToken); status != 400 {
		t.Fatalf("expired refresh token: %d", status)
	}
}

// R9.5
func TestRevokeAll(t *testing.T) {
	e := newEnv(t)
	a, b := e.login(), e.login()
	n, err := e.srv.RevokeAll(context.Background())
	if err != nil || n != 2 {
		t.Fatalf("RevokeAll = %d, %v", n, err)
	}
	for _, tr := range []tokenResp{a, b} {
		if _, err := e.verify(tr.AccessToken); !errors.Is(err, mcpauth.ErrInvalidToken) {
			t.Fatalf("access token survived revocation: %v", err)
		}
		if _, status := e.refresh(tr.RefreshToken); status != 400 {
			t.Fatalf("refresh token survived revocation: %d", status)
		}
	}
	if fresh := e.login(); fresh.AccessToken == "" {
		t.Fatal("authorizing again after a revocation must work")
	}
}

func TestConfigValidation(t *testing.T) {
	db, _ := store.Open(filepath.Join(t.TempDir(), "x.db"))
	defer func() { _ = db.Close() }()
	hash, _ := auth.HashPasswordWith("p", auth.Params{MemoryKiB: 64, Iterations: 1, Parallelism: 1})
	key := []byte(strings.Repeat("k", 32))
	for name, cfg := range map[string]auth.Config{
		"no issuer":      {PasswordHash: hash, SessionKey: key, Store: db},
		"http issuer":    {Issuer: "http://luka.example.test", PasswordHash: hash, SessionKey: key, Store: db},
		"issuer path":    {Issuer: issuer + "/x", PasswordHash: hash, SessionKey: key, Store: db},
		"trailing slash": {Issuer: issuer + "/", PasswordHash: hash, SessionKey: key, Store: db},
		"bad hash":       {Issuer: issuer, PasswordHash: "nope", SessionKey: key, Store: db},
		"short key":      {Issuer: issuer, PasswordHash: hash, SessionKey: []byte("short"), Store: db},
	} {
		if _, err := auth.New(cfg); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}
