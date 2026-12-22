package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	mcpauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/rprecigapuentes/luka/internal/store"
)

// Scopes. luka:write includes the read tools.
const (
	ScopeRead  = "luka:read"
	ScopeWrite = "luka:write"
	scopeOff   = "offline_access"
)

// Lifetimes and limits.
const (
	accessTTL      = 15 * time.Minute
	refreshTTL     = 30 * 24 * time.Hour
	codeTTL        = 10 * time.Minute
	formTTL        = 10 * time.Minute
	maxBody        = 64 << 10
	loginWindow    = 15 * time.Minute
	loginMaxFailed = 10
)

// Config configures the authorization server.
type Config struct {
	Issuer        string // public origin, https, no path; also the base of the MCP resource
	PasswordHash  string // argon2id PHC string
	SessionKey    []byte // 32 bytes; signs the consent form
	Store         *store.Store
	Now           func() time.Time                                      // default time.Now
	FetchMetadata func(ctx context.Context, url string) ([]byte, error) // default SafeFetch
}

// Server is Luka's OAuth 2.1 authorization server for its single owner.
type Server struct {
	cfg      Config
	resource string
	fetch    func(context.Context, string) ([]byte, error)
	now      func() time.Time

	mu     sync.Mutex
	codes  map[string]*codeEntry
	failed []time.Time
}

type codeEntry struct {
	clientID, redirectURI, challenge, scope string
	expires                                 time.Time
	family                                  string // set on first use
}

// New validates the configuration and builds the server.
func New(cfg Config) (*Server, error) {
	u, err := url.Parse(cfg.Issuer)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("auth: issuer must be an https origin without path or trailing slash")
	}
	if err := ValidateHash(cfg.PasswordHash); err != nil {
		return nil, err
	}
	if len(cfg.SessionKey) != 32 {
		return nil, errors.New("auth: session key must be exactly 32 bytes")
	}
	if cfg.Store == nil {
		return nil, errors.New("auth: store is required")
	}
	s := &Server{cfg: cfg, resource: cfg.Issuer + "/mcp", fetch: cfg.FetchMetadata, now: cfg.Now, codes: map[string]*codeEntry{}}
	if s.now == nil {
		s.now = time.Now
	}
	if s.fetch == nil {
		s.fetch = SafeFetch
	}
	return s, nil
}

// Resource is the canonical URI of the protected MCP endpoint.
func (s *Server) Resource() string { return s.resource }

// Mount registers the OAuth endpoints on mux.
func (s *Server) Mount(mux *http.ServeMux) {
	mux.HandleFunc("/.well-known/oauth-authorization-server", s.metadata)
	mux.HandleFunc("/authorize", s.authorize)
	mux.HandleFunc("/token", s.token)
	mux.HandleFunc("/register", s.register)
}

// HashToken is how tokens and codes are stored.
func HashToken(t string) string {
	sum := sha256.Sum256([]byte(t))
	return hex.EncodeToString(sum[:])
}

func randomToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func (s *Server) metadata(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                         s.cfg.Issuer,
		"authorization_endpoint":                         s.cfg.Issuer + "/authorize",
		"token_endpoint":                                 s.cfg.Issuer + "/token",
		"registration_endpoint":                          s.cfg.Issuer + "/register",
		"response_types_supported":                       []string{"code"},
		"grant_types_supported":                          []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":               []string{"S256"},
		"token_endpoint_auth_methods_supported":          []string{"none"},
		"scopes_supported":                               []string{ScopeRead, ScopeWrite, scopeOff},
		"client_id_metadata_document_supported":          true,
		"authorization_response_iss_parameter_supported": true,
	}, "Access-Control-Allow-Origin", "*")
}

func writeJSON(w http.ResponseWriter, status int, v any, extra ...string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	for i := 0; i+1 < len(extra); i += 2 {
		w.Header().Set(extra[i], extra[i+1])
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// ---- consent form token -------------------------------------------------

type formPayload struct {
	ClientID    string `json:"cid"`
	RedirectURI string `json:"ru"`
	Scope       string `json:"sc"`
	State       string `json:"st"`
	Challenge   string `json:"cc"`
	Expires     int64  `json:"exp"`
}

func (s *Server) sign(p formPayload) string {
	body, _ := json.Marshal(p)
	b := base64.RawURLEncoding.EncodeToString(body)
	mac := hmac.New(sha256.New, s.cfg.SessionKey)
	mac.Write([]byte(b))
	return b + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (s *Server) unsign(tok string) (formPayload, bool) {
	var p formPayload
	b, sig, ok := strings.Cut(tok, ".")
	if !ok {
		return p, false
	}
	want := hmac.New(sha256.New, s.cfg.SessionKey)
	want.Write([]byte(b))
	got, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil || !hmac.Equal(got, want.Sum(nil)) {
		return p, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(b)
	if err != nil || json.Unmarshal(raw, &p) != nil || s.now().Unix() > p.Expires {
		return formPayload{}, false
	}
	return p, true
}

// ---- login limiter ------------------------------------------------------

func (s *Server) locked() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneFailures()
	return len(s.failed) >= loginMaxFailed
}

func (s *Server) recordFailure() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneFailures()
	s.failed = append(s.failed, s.now())
}

func (s *Server) pruneFailures() {
	cut := s.now().Add(-loginWindow)
	keep := s.failed[:0]
	for _, t := range s.failed {
		if t.After(cut) {
			keep = append(keep, t)
		}
	}
	s.failed = keep
}

// ---- /authorize ----------------------------------------------------------

func parseScope(raw string) (granted string, ok bool) {
	want := map[string]bool{}
	for _, f := range strings.Fields(raw) {
		switch f {
		case ScopeRead, ScopeWrite, scopeOff:
			want[f] = true
		default:
			return "", false
		}
	}
	var out []string
	if want[ScopeRead] {
		out = append(out, ScopeRead)
	}
	if want[ScopeWrite] {
		out = append(out, ScopeWrite)
	}
	if len(out) == 0 {
		out = []string{ScopeRead, ScopeWrite}
	}
	return strings.Join(out, " "), true
}

func (s *Server) authorize(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.authorizeGet(w, r)
	case http.MethodPost:
		s.authorizePost(w, r)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) authorizeGet(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	c, err := s.resolveClient(r.Context(), q.Get("client_id"))
	if err != nil {
		errorPage(w, http.StatusBadRequest, "The client could not be verified.")
		return
	}
	redirect := q.Get("redirect_uri")
	switch {
	case !c.allows(redirect):
		errorPage(w, http.StatusBadRequest, "The redirect address is not registered for this client.")
		return
	case q.Get("response_type") != "code":
		errorPage(w, http.StatusBadRequest, "Only response_type=code is supported.")
		return
	case q.Get("code_challenge") == "" || q.Get("code_challenge_method") != "S256":
		errorPage(w, http.StatusBadRequest, "PKCE with S256 is required.")
		return
	case q.Get("resource") != "" && q.Get("resource") != s.resource:
		errorPage(w, http.StatusBadRequest, "invalid_target: this server only issues tokens for "+s.resource+".")
		return
	}
	scope, ok := parseScope(q.Get("scope"))
	if !ok {
		errorPage(w, http.StatusBadRequest, "invalid_scope: unknown scope requested.")
		return
	}
	ru, _ := url.Parse(redirect)
	s.renderConsent(w, http.StatusOK, consentView{
		ClientHost: c.Host, ClientName: c.Name, RedirectHost: ru.Host, Scopes: strings.Fields(scope),
		Form: s.sign(formPayload{ClientID: c.ID, RedirectURI: redirect, Scope: scope, State: q.Get("state"),
			Challenge: q.Get("code_challenge"), Expires: s.now().Add(formTTL).Unix()}),
	})
}

func (s *Server) authorizePost(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	if err := r.ParseForm(); err != nil {
		errorPage(w, http.StatusBadRequest, "Malformed request.")
		return
	}
	p, ok := s.unsign(r.PostForm.Get("form"))
	if !ok {
		errorPage(w, http.StatusBadRequest, "This page expired or was altered. Start the connection again.")
		return
	}
	redirect := func(params url.Values) {
		u, err := url.Parse(p.RedirectURI)
		if err != nil {
			errorPage(w, http.StatusBadRequest, "Malformed redirect address.")
			return
		}
		params.Set("iss", s.cfg.Issuer)
		if p.State != "" {
			params.Set("state", p.State)
		}
		u.RawQuery = params.Encode()
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		http.Redirect(w, r, u.String(), http.StatusFound)
	}
	if r.PostForm.Get("decision") != "allow" {
		redirect(url.Values{"error": {"access_denied"}})
		return
	}
	if s.locked() {
		w.Header().Set("Retry-After", "900")
		errorPage(w, http.StatusTooManyRequests, "Too many failed attempts. Try again in 15 minutes.")
		return
	}
	match, err := VerifyPassword(s.cfg.PasswordHash, r.PostForm.Get("password"))
	if err != nil || !match {
		s.recordFailure()
		ru, _ := url.Parse(p.RedirectURI)
		host := p.ClientID
		if u, err := url.Parse(p.ClientID); err == nil && u.Host != "" {
			host = u.Host
		}
		p.Expires = s.now().Add(formTTL).Unix()
		s.renderConsent(w, http.StatusUnauthorized, consentView{ClientHost: host, RedirectHost: ru.Host,
			Scopes: strings.Fields(p.Scope), Form: s.sign(p), Error: "Incorrect password."})
		return
	}
	code := randomToken()
	s.mu.Lock()
	now := s.now()
	for h, e := range s.codes {
		if now.After(e.expires) {
			delete(s.codes, h)
		}
	}
	s.codes[HashToken(code)] = &codeEntry{clientID: p.ClientID, redirectURI: p.RedirectURI, challenge: p.Challenge,
		scope: p.Scope, expires: now.Add(codeTTL)}
	s.mu.Unlock()
	redirect(url.Values{"code": {code}})
}

// ---- /token --------------------------------------------------------------

func oauthError(w http.ResponseWriter, status int, code, desc string) {
	writeJSON(w, status, map[string]string{"error": code, "error_description": desc})
}

func (s *Server) token(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	if err := r.ParseForm(); err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_request", "malformed form")
		return
	}
	switch r.PostForm.Get("grant_type") {
	case "authorization_code":
		s.grantCode(w, r)
	case "refresh_token":
		s.grantRefresh(w, r)
	default:
		oauthError(w, http.StatusBadRequest, "unsupported_grant_type", "use authorization_code or refresh_token")
	}
}

func pkceOK(verifier, challenge string) bool {
	if len(verifier) < 43 || len(verifier) > 128 {
		return false
	}
	sum := sha256.Sum256([]byte(verifier))
	return subtle.ConstantTimeCompare([]byte(base64.RawURLEncoding.EncodeToString(sum[:])), []byte(challenge)) == 1
}

func (s *Server) grantCode(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	f := r.PostForm
	bad := func() {
		oauthError(w, http.StatusBadRequest, "invalid_grant", "the authorization code is invalid, expired or already used")
	}
	h := HashToken(f.Get("code"))
	s.mu.Lock()
	e, ok := s.codes[h]
	if !ok {
		s.mu.Unlock()
		bad()
		return
	}
	if e.family != "" { // replay: revoke what the first use issued
		family := e.family
		s.mu.Unlock()
		_ = s.cfg.Store.RevokeFamily(ctx, family, s.now())
		bad()
		return
	}
	if s.now().After(e.expires) {
		delete(s.codes, h)
		s.mu.Unlock()
		bad()
		return
	}
	if f.Get("client_id") != e.clientID || f.Get("redirect_uri") != e.redirectURI || !pkceOK(f.Get("code_verifier"), e.challenge) ||
		(f.Get("resource") != "" && f.Get("resource") != s.resource) {
		s.mu.Unlock()
		bad()
		return
	}
	e.family = randomToken()[:22]
	family, clientID, scope := e.family, e.clientID, e.scope
	s.mu.Unlock()

	now := s.now()
	if err := s.cfg.Store.AddGrant(ctx, store.Grant{Family: family, ClientID: clientID, Scope: scope, Resource: s.resource, CreatedAt: now}); err != nil {
		oauthError(w, http.StatusInternalServerError, "server_error", "could not store the grant")
		return
	}
	s.issue(w, ctx, family, scope)
}

func (s *Server) grantRefresh(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	f := r.PostForm
	bad := func() {
		oauthError(w, http.StatusBadRequest, "invalid_grant", "the refresh token is invalid, expired or revoked")
	}
	h := HashToken(f.Get("refresh_token"))
	t, err := s.cfg.Store.Token(ctx, h)
	now := s.now()
	if err != nil || t.Kind != "refresh" || !t.Grant.Active() || now.After(t.ExpiresAt) ||
		(f.Get("client_id") != "" && f.Get("client_id") != t.Grant.ClientID) {
		bad()
		return
	}
	fresh, err := s.cfg.Store.UseRefreshToken(ctx, h, now)
	if err != nil {
		oauthError(w, http.StatusInternalServerError, "server_error", "could not rotate the token")
		return
	}
	if !fresh || !t.UsedAt.IsZero() { // a rotated token came back: assume it leaked
		_ = s.cfg.Store.RevokeFamily(ctx, t.Grant.Family, now)
		bad()
		return
	}
	s.issue(w, ctx, t.Grant.Family, t.Grant.Scope)
}

func (s *Server) issue(w http.ResponseWriter, ctx context.Context, family, scope string) {
	now := s.now()
	access, refresh := randomToken(), randomToken()
	if err := s.cfg.Store.AddToken(ctx, HashToken(access), "access", family, now.Add(accessTTL)); err != nil {
		oauthError(w, http.StatusInternalServerError, "server_error", "could not store the token")
		return
	}
	if err := s.cfg.Store.AddToken(ctx, HashToken(refresh), "refresh", family, now.Add(refreshTTL)); err != nil {
		oauthError(w, http.StatusInternalServerError, "server_error", "could not store the token")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token": access, "token_type": "Bearer", "expires_in": int(accessTTL.Seconds()),
		"refresh_token": refresh, "scope": scope,
	}, "Pragma", "no-cache")
}

// Verify checks an access token for the MCP endpoint. It matches
// auth.TokenVerifier of the MCP SDK.
func (s *Server) Verify(ctx context.Context, token string, _ *http.Request) (*mcpauth.TokenInfo, error) {
	t, err := s.cfg.Store.Token(ctx, HashToken(token))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, fmt.Errorf("%w: unknown token", mcpauth.ErrInvalidToken)
		}
		return nil, err
	}
	if t.Kind != "access" || !t.Grant.Active() || s.now().After(t.ExpiresAt) || t.Grant.Resource != s.resource {
		return nil, fmt.Errorf("%w: token not valid for this resource", mcpauth.ErrInvalidToken)
	}
	return &mcpauth.TokenInfo{Scopes: strings.Fields(t.Grant.Scope), Expiration: t.ExpiresAt, UserID: "owner"}, nil
}

// RevokeAll revokes every active authorization and returns how many.
func (s *Server) RevokeAll(ctx context.Context) (int, error) {
	return s.cfg.Store.RevokeAllGrants(ctx, s.now())
}

// ---- /register (Dynamic Client Registration, public clients only) ---------

func (s *Server) register(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		ClientName   string   `json:"client_name"`
		RedirectURIs []string `json:"redirect_uris"`
		AuthMethod   string   `json:"token_endpoint_auth_method"`
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil || json.Unmarshal(body, &req) != nil {
		oauthError(w, http.StatusBadRequest, "invalid_client_metadata", "body must be a JSON object")
		return
	}
	if req.AuthMethod != "" && req.AuthMethod != "none" {
		oauthError(w, http.StatusBadRequest, "invalid_client_metadata", "only public clients (token_endpoint_auth_method none) are supported")
		return
	}
	if len(req.RedirectURIs) == 0 || len(req.RedirectURIs) > 5 {
		oauthError(w, http.StatusBadRequest, "invalid_redirect_uri", "give between 1 and 5 redirect_uris")
		return
	}
	for _, u := range req.RedirectURIs {
		if !redirectAllowed(u) {
			oauthError(w, http.StatusBadRequest, "invalid_redirect_uri", "redirect URI not allowed: "+u)
			return
		}
	}
	if n, err := s.cfg.Store.CountOAuthClients(r.Context()); err != nil || n >= maxRegisteredClients {
		oauthError(w, http.StatusBadRequest, "invalid_client_metadata", "too many registered clients")
		return
	}
	name := strings.TrimSpace(req.ClientName)
	if len(name) > 100 {
		name = name[:100]
	}
	id := "luka-" + hex.EncodeToString([]byte(randomToken()[:16]))
	sort.Strings(req.RedirectURIs)
	if err := s.cfg.Store.AddOAuthClient(r.Context(), store.OAuthClient{ID: id, Name: name, RedirectURIs: req.RedirectURIs}, s.now()); err != nil {
		oauthError(w, http.StatusInternalServerError, "server_error", "could not register")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"client_id": id, "client_name": name, "redirect_uris": req.RedirectURIs, "token_endpoint_auth_method": "none",
		"grant_types": []string{"authorization_code", "refresh_token"}, "response_types": []string{"code"},
		"client_id_issued_at": s.now().Unix(),
	})
}
