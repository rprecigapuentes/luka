// Package httpserver is `luka serve`: the MCP endpoint over Streamable HTTP
// plus Luka's own OAuth authorization server, in one process. Tokens decide
// which tools a request sees; the tool registry is the same one stdio uses.
package httpserver

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	mcpauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"github.com/rprecigapuentes/luka/internal/auth"
	"github.com/rprecigapuentes/luka/internal/mcpserver"
	"github.com/rprecigapuentes/luka/internal/pat"
	"github.com/rprecigapuentes/luka/internal/service"
	"github.com/rprecigapuentes/luka/internal/store"
	"github.com/rprecigapuentes/luka/internal/tools"
)

// Config is the server's configuration, normally read from the environment.
type Config struct {
	DBPath       string
	PublicURL    string // https origin, no path, no trailing slash
	PasswordHash string // argon2id PHC string
	SessionKey   []byte // 32 bytes
	Addr         string // default 0.0.0.0:8080
	Version      string
}

// ConfigFromEnv reads LUKA_PUBLIC_URL, LUKA_OWNER_PASSWORD_HASH,
// LUKA_SESSION_KEY (base64), LUKA_DB and LUKA_ADDR. Every error names the
// variable at fault.
func ConfigFromEnv(getenv func(string) string) (Config, error) {
	cfg := Config{DBPath: getenv("LUKA_DB"), PublicURL: getenv("LUKA_PUBLIC_URL"),
		PasswordHash: getenv("LUKA_OWNER_PASSWORD_HASH"), Addr: getenv("LUKA_ADDR")}
	if cfg.Addr == "" {
		cfg.Addr = "0.0.0.0:8080"
	}
	u, err := url.Parse(cfg.PublicURL)
	if cfg.PublicURL == "" || err != nil || u.Scheme != "https" || u.Host == "" || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return cfg, errors.New("LUKA_PUBLIC_URL: want an https origin such as https://luka.example.com, no path or trailing slash")
	}
	if err := auth.ValidateHash(cfg.PasswordHash); err != nil {
		return cfg, fmt.Errorf("LUKA_OWNER_PASSWORD_HASH: %v (generate one with `luka hash-password`)", err)
	}
	raw := getenv("LUKA_SESSION_KEY")
	key, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		key, err = base64.RawStdEncoding.DecodeString(raw)
	}
	if err != nil || len(key) != 32 {
		return cfg, errors.New("LUKA_SESSION_KEY: want the base64 of exactly 32 random bytes (for example `openssl rand -base64 32`)")
	}
	cfg.SessionKey = key
	return cfg, nil
}

// Server serves MCP and OAuth.
type Server struct {
	cfg  Config
	auth *auth.Server
	svc  *service.Service
	log  *slog.Logger
	mux  *http.ServeMux

	db         *store.Store
	pat        *pat.Service
	now        func() time.Time
	limits     *limiter
	exportDir  string
	exportHook func(path string)
}

// Option customizes New (used by tests).
type Option func(*options)

type options struct {
	authCfg    func(*auth.Config)
	log        *slog.Logger
	clock      func() time.Time
	exportDir  string
	exportHook func(path string)
	v1Routes   []v1Route
}

type v1Route struct {
	pattern string
	handler http.Handler
}

// Names of the temporary archive files the export route writes into its
// directory (R34.2b): ExportTempPrefix + random + ExportTempSuffix. At start-up
// New removes every file of the export directory that matches both.
const (
	ExportTempPrefix = "luka-export-"
	ExportTempSuffix = ".tar"
)

// WithClock sets the time source for PAT expiry, the rate limits, request
// durations and the archive's timestamps. The default is time.Now.
func WithClock(now func() time.Time) Option { return func(o *options) { o.clock = now } }

// WithExportDir sets the directory of the temporary archive files. The default
// is os.TempDir().
func WithExportDir(dir string) Option { return func(o *options) { o.exportDir = dir } }

// WithExportFileHook calls f with the path of the finished temporary archive
// (complete, mode 0600, the snapshot transaction already ended) just before
// the server starts streaming it. Tests use it to look at the file while it
// exists.
func WithExportFileHook(f func(path string)) Option { return func(o *options) { o.exportHook = f } }

// WithV1Route registers handler under a ServeMux pattern such as
// "GET /v1/other" behind the same PAT middleware as the export routes: the
// request is authenticated first (401 problem), an `export` PAT is refused
// with 403 insufficient_scope because export tokens reach only the export
// routes, and a PAT of another scope reaches the handler. Tests use it as the
// stub route of R34.8; the data-api phase registers its real routes the same way.
func WithV1Route(pattern string, h http.Handler) Option {
	return func(o *options) { o.v1Routes = append(o.v1Routes, v1Route{pattern, h}) }
}

// WithAuthConfig lets a test adjust the authorization server (clock, fetcher).
func WithAuthConfig(f func(*auth.Config)) Option { return func(o *options) { o.authCfg = f } }

// WithLogger sets the logger; requests log method, path and status only.
func WithLogger(l *slog.Logger) Option { return func(o *options) { o.log = l } }

// New builds the server over an open database.
func New(cfg Config, db *store.Store, opts ...Option) (*Server, error) {
	var o options
	for _, f := range opts {
		f(&o)
	}
	authCfg := auth.Config{Issuer: cfg.PublicURL, PasswordHash: cfg.PasswordHash, SessionKey: cfg.SessionKey, Store: db}
	if o.authCfg != nil {
		o.authCfg(&authCfg)
	}
	a, err := auth.New(authCfg)
	if err != nil {
		return nil, err
	}
	s := &Server{cfg: cfg, auth: a, svc: service.New(db), log: o.log, mux: http.NewServeMux(),
		db: db, now: o.clock, limits: newLimiter(), exportDir: o.exportDir, exportHook: o.exportHook}
	if s.now == nil {
		s.now = time.Now
	}
	if s.exportDir == "" {
		s.exportDir = os.TempDir()
	}
	s.pat = pat.New(db, pat.WithClock(s.now))
	removeStaleExports(s.exportDir)
	if s.log == nil {
		s.log = slog.New(slog.DiscardHandler)
	}
	s.routes()
	s.v1Routes(o.v1Routes)
	return s, nil
}

func hasScope(info *mcpauth.TokenInfo, scope string) bool {
	return info != nil && slices.Contains(info.Scopes, scope)
}

func (s *Server) routes() {
	s.auth.Mount(s.mux)
	s.mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("ok\n"))
	})
	metadataURL := s.cfg.PublicURL + "/.well-known/oauth-protected-resource"
	s.mux.Handle("/.well-known/oauth-protected-resource", mcpauth.ProtectedResourceMetadataHandler(&oauthex.ProtectedResourceMetadata{
		Resource:               s.auth.Resource(),
		AuthorizationServers:   []string{s.cfg.PublicURL},
		ScopesSupported:        []string{auth.ScopeRead, auth.ScopeWrite},
		BearerMethodsSupported: []string{"header"},
		ResourceName:           "Luka",
	}))

	// One MCP server per request: the token's scope decides whether write tools exist.
	mcpHandler := mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		allowWrite := hasScope(mcpauth.TokenInfoFromContext(r.Context()), auth.ScopeWrite)
		return mcpserver.New(tools.New(s.svc, allowWrite), s.cfg.Version)
	}, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	bearer := mcpauth.RequireBearerToken(s.auth.Verify, &mcpauth.RequireBearerTokenOptions{
		ResourceMetadataURL: metadataURL, // no Scopes: the SDK would require all of them; the token's scope picks the tools
	})
	s.mux.Handle("/mcp", s.originCheck(bearer(mcpHandler)))
}

// originCheck refuses browser requests from other origins (DNS rebinding and
// cross-site calls). Server-to-server clients such as Claude send no Origin.
func (s *Server) originCheck(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if o := r.Header.Get("Origin"); o != "" && o != s.cfg.PublicURL {
			http.Error(w, "forbidden origin", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) { w.status = code; w.ResponseWriter.WriteHeader(code) }

func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// Handler is the whole HTTP surface. The log line has the method, path and
// status, never the query, headers or body: they carry codes and tokens.
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		s.mux.ServeHTTP(sw, r)
		s.log.Info("request", "method", r.Method, "path", r.URL.Path, "status", sw.status)
	})
}

// Auth exposes the authorization server (for `luka revoke`).
func (s *Server) Auth() *auth.Server { return s.auth }

// Serve runs on ln until ctx is cancelled, then shuts down gracefully.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	srv := &http.Server{Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		err := srv.Shutdown(shutCtx)
		if err == nil || strings.Contains(err.Error(), "closed") {
			return nil
		}
		return err
	}
}
