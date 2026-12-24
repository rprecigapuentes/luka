package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rprecigapuentes/luka/internal/export"
	"github.com/rprecigapuentes/luka/internal/pat"
)

// Limits of the /v1 routes (R34.11, R34.11b).
const (
	tokenLimit  = 30 // requests per token per window
	failLimit   = 60 // failed token lookups per window, all clients together
	limitWindow = time.Minute
)

// limiter is an in-memory sliding window: a request is allowed when fewer than
// the limit were recorded in the last window. The failed-lookup counter is the
// one every /v1 route shares.
type limiter struct {
	mu     sync.Mutex
	perTok map[string][]time.Time
	fails  []time.Time
}

func newLimiter() *limiter { return &limiter{perTok: map[string][]time.Time{}} }

// prune drops the times that left the window and returns the rest.
func prune(ts []time.Time, now time.Time) []time.Time {
	i := 0
	for i < len(ts) && !ts[i].After(now.Add(-limitWindow)) {
		i++
	}
	return ts[i:]
}

// retryAfter is the whole seconds until the oldest recorded time leaves the window.
func retryAfter(ts []time.Time, now time.Time) int {
	secs := 1
	if len(ts) > 0 {
		d := ts[0].Add(limitWindow).Sub(now)
		secs = int((d + time.Second - 1) / time.Second)
	}
	return min(max(secs, 1), 60)
}

// allowToken records a request of token id, or returns the seconds to wait.
func (l *limiter) allowToken(id string, now time.Time) (ok bool, wait int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	ts := prune(l.perTok[id], now)
	if len(ts) >= tokenLimit {
		l.perTok[id] = ts
		return false, retryAfter(ts, now)
	}
	l.perTok[id] = append(ts[:len(ts):len(ts)], now)
	return true, 0
}

// allowFail records a failed lookup, or returns the seconds to wait.
func (l *limiter) allowFail(now time.Time) (ok bool, wait int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.fails = prune(l.fails, now)
	if len(l.fails) >= failLimit {
		return false, retryAfter(l.fails, now)
	}
	l.fails = append(l.fails, now)
	return true, 0
}

type ctxKey struct{}

// patFrom is the authenticated token of a /v1 request.
func patFrom(ctx context.Context) pat.Token {
	t, _ := ctx.Value(ctxKey{}).(pat.Token)
	return t
}

// problem writes an application/problem+json error of the data-api shape.
func problem(w http.ResponseWriter, status int, code, title, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"type": "urn:luka:problem:" + code, "title": title, "status": status, "code": code, "detail": detail,
	})
}

func tooMany(w http.ResponseWriter, wait int) {
	w.Header().Set("Retry-After", strconv.Itoa(wait))
	problem(w, http.StatusTooManyRequests, "rate_limited", "Too many requests", "Too many requests; retry after "+strconv.Itoa(wait)+" seconds.")
}

func bearerToken(r *http.Request) string {
	scheme, tok, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return tok
}

// v1 wraps h in the PAT middleware. exportOK says whether an export PAT may
// reach h. The response never carries the OAuth challenge of /mcp.
func (s *Server) v1(exportOK bool, h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		now := s.now()
		tok, err := pat.Token{}, pat.ErrInvalidToken
		if raw := bearerToken(r); raw != "" {
			tok, err = s.pat.Authenticate(r.Context(), raw)
		}
		switch {
		case err == nil:
		case errors.Is(err, pat.ErrInvalidToken), errors.Is(err, pat.ErrExpired), errors.Is(err, pat.ErrRevoked):
			if ok, wait := s.limits.allowFail(now); !ok {
				tooMany(w, wait)
				return
			}
			w.Header().Set("WWW-Authenticate", "Bearer")
			problem(w, http.StatusUnauthorized, "unauthenticated", "Authentication required", "A valid personal access token is required.")
			return
		default:
			s.log.Error("token lookup failed", "error", err.Error())
			problem(w, http.StatusInternalServerError, "internal", "Internal error", "The request could not be processed.")
			return
		}
		if tok.Scope == pat.ScopeExport && !exportOK {
			problem(w, http.StatusForbidden, "insufficient_scope", "Insufficient scope", "An export token reaches only the export routes.")
			return
		}
		if exportOK && tok.Scope != pat.ScopeExport {
			problem(w, http.StatusForbidden, "insufficient_scope", "Insufficient scope", "This route needs a token with the export scope.")
			return
		}
		if ok, wait := s.limits.allowToken(tok.ID, now); !ok {
			tooMany(w, wait)
			return
		}
		h.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, tok)))
	})
}

func (s *Server) v1Routes(extra []v1Route) {
	s.mux.Handle("GET /v1/export", s.v1(true, http.HandlerFunc(s.handleExport)))
	for _, rt := range extra {
		s.mux.Handle(rt.pattern, s.v1(false, rt.handler))
	}
	// Any other /v1 path: authenticated callers learn it does not exist, and
	// an export token is refused as on every route that is not its own.
	s.mux.Handle("/v1/", s.v1(false, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		problem(w, http.StatusNotFound, "not_found", "Not found", "No such route.")
	})))
}

// handleExport builds the archive into a private temporary file first, so the
// snapshot transaction has ended before the first byte is sent and a slow
// client never holds up a writer (R34.2), then streams the file.
func (s *Server) handleExport(w http.ResponseWriter, r *http.Request) {
	start := s.now()
	f, err := os.CreateTemp(s.exportDir, ExportTempPrefix+"*"+ExportTempSuffix) // mode 0600
	if err != nil {
		s.log.Error("export: temporary file", "error", err.Error())
		problem(w, http.StatusInternalServerError, "internal", "Internal error", "The archive could not be built.")
		return
	}
	defer func() {
		_ = f.Close()
		_ = os.Remove(f.Name())
	}()
	info, err := export.WriteArchive(r.Context(), s.db, f, start)
	if err == nil {
		_, err = f.Seek(0, io.SeekStart)
	}
	if err != nil {
		s.log.Error("export: build", "error", err.Error())
		problem(w, http.StatusInternalServerError, "internal", "Internal error", "The archive could not be built.")
		return
	}
	if s.exportHook != nil {
		s.exportHook(f.Name())
	}
	// Logged before the body goes out so the record exists when the client has
	// read the last byte; duration is the time to build the archive.
	s.log.Info("export", "token_id", patFrom(r.Context()).ID, "bytes", info.Bytes, "duration", s.now().Sub(start))
	h := w.Header()
	h.Set("Content-Type", "application/x-tar")
	h.Set("Content-Length", strconv.FormatInt(info.Bytes, 10))
	h.Set("Cache-Control", "no-store")
	h.Set("X-Luka-Archive-SHA256", info.SHA256)
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, f)
}

// removeStaleExports deletes the archives a crash left in dir.
func removeStaleExports(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		n := e.Name()
		if e.Type().IsRegular() && strings.HasPrefix(n, ExportTempPrefix) && strings.HasSuffix(n, ExportTempSuffix) {
			_ = os.Remove(filepath.Join(dir, n))
		}
	}
}
