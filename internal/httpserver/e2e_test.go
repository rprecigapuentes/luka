package httpserver_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rprecigapuentes/luka/internal/auth"
	"github.com/rprecigapuentes/luka/internal/httpserver"
	"github.com/rprecigapuentes/luka/internal/store"
)

const (
	e2eCallback = "https://claude.ai/api/mcp/auth_callback"
	e2eCIMD     = "https://claude.example.test/client.json"
	e2eVerifier = "e2e-verifier-0123456789012345678901234567890123456789"
)

// remote is a real `luka serve` on a loopback listener. The public URL it
// advertises is https://luka.example.test, so the test maps advertised
// addresses to the listener the way the hosting proxy would.
type remote struct {
	t    *testing.T
	base string
	srv  *httpserver.Server
	web  *http.Client
}

func startRemote(t *testing.T) *remote {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "luka.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	srv, err := httpserver.New(httpserver.Config{PublicURL: publicURL, PasswordHash: hash(t), SessionKey: []byte(strings.Repeat("k", 32)), Version: "e2e"}, db,
		httpserver.WithAuthConfig(func(c *auth.Config) {
			c.FetchMetadata = func(_ context.Context, u string) ([]byte, error) {
				if u != e2eCIMD {
					return nil, io.ErrUnexpectedEOF
				}
				return []byte(`{"client_id":"` + e2eCIMD + `","client_name":"Claude","redirect_uris":["` + e2eCallback + `"],"token_endpoint_auth_method":"none"}`), nil
			}
		}))
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx, ln) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Serve: %v", err)
		}
	})
	return &remote{t: t, base: "http://" + ln.Addr().String(), srv: srv,
		web: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, Timeout: 10 * time.Second}}
}

// local maps an advertised https://luka.example.test/... address to the listener.
func (r *remote) local(u string) string {
	if !strings.HasPrefix(u, publicURL) {
		r.t.Fatalf("advertised address %q is not under the public URL", u)
	}
	return r.base + strings.TrimPrefix(u, publicURL)
}

func (r *remote) do(req *http.Request) (*http.Response, []byte) {
	r.t.Helper()
	resp, err := r.web.Do(req)
	if err != nil {
		r.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp, b
}

func (r *remote) getJSON(u string, v any) {
	r.t.Helper()
	req, _ := http.NewRequest(http.MethodGet, r.local(u), nil)
	resp, b := r.do(req)
	if resp.StatusCode != 200 {
		r.t.Fatalf("GET %s: %d %s", u, resp.StatusCode, b)
	}
	if err := json.Unmarshal(b, v); err != nil {
		r.t.Fatalf("GET %s: %v", u, err)
	}
}

type tokens struct {
	Access  string `json:"access_token"`
	Refresh string `json:"refresh_token"`
	Scope   string `json:"scope"`
	Error   string `json:"error"`
}

func (r *remote) tokenCall(endpoint string, form url.Values) (tokens, int) {
	r.t.Helper()
	req, _ := http.NewRequest(http.MethodPost, r.local(endpoint), strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, b := r.do(req)
	var tk tokens
	if err := json.Unmarshal(b, &tk); err != nil {
		r.t.Fatalf("token response %q: %v", b, err)
	}
	return tk, resp.StatusCode
}

// mcpStatus POSTs to /mcp with a token and returns the HTTP status.
func (r *remote) mcpStatus(token string) int {
	req, _ := http.NewRequest(http.MethodPost, r.base+"/mcp", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, _ := r.do(req)
	return resp.StatusCode
}

// connectFlow performs discovery and authorization for one client and returns its tokens.
func (r *remote) connectFlow(clientID string) (tokens, map[string]any) {
	t := r.t
	// 1. An unauthenticated call is told where the metadata lives.
	req, _ := http.NewRequest(http.MethodPost, r.base+"/mcp", strings.NewReader(`{}`))
	resp, _ := r.do(req)
	m := regexp.MustCompile(`resource_metadata="([^"]+)"`).FindStringSubmatch(resp.Header.Get("WWW-Authenticate"))
	if resp.StatusCode != 401 || m == nil {
		t.Fatalf("expected a 401 challenge, got %d %q", resp.StatusCode, resp.Header.Get("WWW-Authenticate"))
	}
	// 2. Discovery: protected resource, then authorization server.
	var prm struct {
		Resource string   `json:"resource"`
		Servers  []string `json:"authorization_servers"`
	}
	r.getJSON(m[1], &prm)
	var as map[string]any
	r.getJSON(prm.Servers[0]+"/.well-known/oauth-authorization-server", &as)
	if as["issuer"] != prm.Servers[0] {
		t.Fatalf("issuer %v != %v", as["issuer"], prm.Servers[0])
	}
	// 3. Client identity: the Client ID Metadata Document URL, or dynamic registration.
	if clientID == "" {
		body := `{"client_name":"e2e","redirect_uris":["` + e2eCallback + `"],"token_endpoint_auth_method":"none"}`
		rq, _ := http.NewRequest(http.MethodPost, r.local(as["registration_endpoint"].(string)), strings.NewReader(body))
		rq.Header.Set("Content-Type", "application/json")
		resp, b := r.do(rq)
		var reg struct {
			ClientID string `json:"client_id"`
		}
		if resp.StatusCode != 201 || json.Unmarshal(b, &reg) != nil || reg.ClientID == "" {
			t.Fatalf("register: %d %s", resp.StatusCode, b)
		}
		clientID = reg.ClientID
	}
	// 4. Authorization request with PKCE; the owner sees the page and types the password.
	sum := sha256.Sum256([]byte(e2eVerifier))
	q := url.Values{"response_type": {"code"}, "client_id": {clientID}, "redirect_uri": {e2eCallback}, "state": {"xyz"},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"},
		"scope": {"luka:read luka:write offline_access"}, "resource": {prm.Resource}}
	rq, _ := http.NewRequest(http.MethodGet, r.local(as["authorization_endpoint"].(string))+"?"+q.Encode(), nil)
	resp, page := r.do(rq)
	form := regexp.MustCompile(`name="form" value="([^"]+)"`).FindSubmatch(page)
	if resp.StatusCode != 200 || form == nil {
		t.Fatalf("authorize page: %d %s", resp.StatusCode, page)
	}
	post := url.Values{"form": {string(form[1])}, "password": {"pw"}, "decision": {"allow"}}
	rq, _ = http.NewRequest(http.MethodPost, r.local(as["authorization_endpoint"].(string)), strings.NewReader(post.Encode()))
	rq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, _ = r.do(rq)
	loc, err := url.Parse(resp.Header.Get("Location"))
	if resp.StatusCode != http.StatusFound || err != nil {
		t.Fatalf("authorize POST: %d", resp.StatusCode)
	}
	if loc.Scheme+"://"+loc.Host+loc.Path != e2eCallback || loc.Query().Get("state") != "xyz" || loc.Query().Get("iss") != publicURL {
		t.Fatalf("redirect = %s", loc)
	}
	// 5. Code for tokens.
	tk, status := r.tokenCall(as["token_endpoint"].(string), url.Values{"grant_type": {"authorization_code"}, "code": {loc.Query().Get("code")},
		"client_id": {clientID}, "redirect_uri": {e2eCallback}, "code_verifier": {e2eVerifier}, "resource": {prm.Resource}})
	if status != 200 || tk.Access == "" || tk.Refresh == "" {
		t.Fatalf("token: %d %+v", status, tk)
	}
	return tk, as
}

// R11.1: the whole flow, for both ways a client can identify itself.
func TestEndToEndOAuthAndMCP(t *testing.T) {
	for name, clientID := range map[string]string{"Client ID Metadata Document": e2eCIMD, "dynamic registration": ""} {
		t.Run(name, func(t *testing.T) {
			r := startRemote(t)
			if r.mcpStatus("") != 401 {
				t.Fatal("/mcp is open without a token")
			}
			tk, as := r.connectFlow(clientID)

			// An MCP session with the issued token: set up, record, read back.
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			cs, err := mcp.NewClient(&mcp.Implementation{Name: "e2e", Version: "0"}, nil).Connect(ctx, &mcp.StreamableClientTransport{
				Endpoint: r.base + "/mcp", HTTPClient: &http.Client{Transport: bearer{tk.Access}}, DisableStandaloneSSE: true}, nil)
			if err != nil {
				t.Fatalf("connect: %v", err)
			}
			defer func() { _ = cs.Close() }()
			call := func(name string, args map[string]any) map[string]any {
				res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
				if err != nil || res.IsError {
					t.Fatalf("%s: %v %+v", name, err, res)
				}
				b, _ := json.Marshal(res.StructuredContent)
				var m map[string]any
				_ = json.Unmarshal(b, &m)
				return m
			}
			call("create_account", map[string]any{"id": "main", "name": "Main", "kind": "savings", "currency": "COP", "opening": "100000"})
			call("create_category", map[string]any{"id": "food", "name": "Food", "in_allowance": true})
			call("record_expense", map[string]any{"amount": "35000", "account": "main", "category": "food", "idempotency_key": "e2e-1"})
			bal := call("balances", nil)
			if bal["totals"].(map[string]any)["COP"].(map[string]any)["net_worth"] != "65000.00" {
				t.Fatalf("balances = %v", bal)
			}

			// Refresh rotates; the old refresh token is dead, and presenting it kills the family.
			next, status := r.tokenCall(as["token_endpoint"].(string), url.Values{"grant_type": {"refresh_token"}, "refresh_token": {tk.Refresh}})
			if status != 200 || next.Refresh == tk.Refresh || next.Access == tk.Access {
				t.Fatalf("refresh: %d %+v", status, next)
			}
			if r.mcpStatus(next.Access) == 401 {
				t.Fatal("the refreshed access token was rejected")
			}
			if _, status := r.tokenCall(as["token_endpoint"].(string), url.Values{"grant_type": {"refresh_token"}, "refresh_token": {tk.Refresh}}); status != 400 {
				t.Fatalf("a rotated refresh token worked again: %d", status)
			}
			if got := r.mcpStatus(next.Access); got != 401 {
				t.Fatalf("family survived refresh-token reuse: /mcp answered %d", got)
			}

			// A fresh login, then the owner revokes everything.
			again, _ := r.connectFlow(clientID)
			if r.mcpStatus(again.Access) == 401 {
				t.Fatal("new authorization rejected")
			}
			if n, err := r.srv.Auth().RevokeAll(context.Background()); err != nil || n < 1 {
				t.Fatalf("RevokeAll = %d, %v", n, err)
			}
			if got := r.mcpStatus(again.Access); got != 401 {
				t.Fatalf("revoked token still accepted: %d", got)
			}
			if _, status := r.tokenCall(as["token_endpoint"].(string), url.Values{"grant_type": {"refresh_token"}, "refresh_token": {again.Refresh}}); status != 400 {
				t.Fatalf("revoked refresh token accepted: %d", status)
			}
		})
	}
}

func TestEndToEndWrongPasswordNeverIssuesACode(t *testing.T) {
	r := startRemote(t)
	sum := sha256.Sum256([]byte(e2eVerifier))
	q := url.Values{"response_type": {"code"}, "client_id": {e2eCIMD}, "redirect_uri": {e2eCallback}, "code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"}}
	rq, _ := http.NewRequest(http.MethodGet, r.base+"/authorize?"+q.Encode(), nil)
	_, page := r.do(rq)
	form := regexp.MustCompile(`name="form" value="([^"]+)"`).FindSubmatch(page)
	body := url.Values{"form": {string(form[1])}, "password": {"wrong"}, "decision": {"allow"}}
	rq, _ = http.NewRequest(http.MethodPost, r.base+"/authorize", bytes.NewReader([]byte(body.Encode())))
	rq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, b := r.do(rq)
	if resp.StatusCode != 401 || resp.Header.Get("Location") != "" || strings.Contains(string(b), "code=") {
		t.Fatalf("%d %s", resp.StatusCode, b)
	}
}
