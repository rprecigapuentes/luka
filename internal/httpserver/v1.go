package httpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rprecigapuentes/luka/internal/export"
	"github.com/rprecigapuentes/luka/internal/pat"
	"github.com/rprecigapuentes/luka/internal/store"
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
	s.mux.Handle("POST /v1/export/ack", s.v1(true, http.HandlerFunc(s.handleExportAck)))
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
	// Remember the hash before the body goes out, so an acknowledgement that
	// arrives right after the download finds it (R37.2).
	if err := s.db.RecordServedExport(r.Context(), info.SHA256, start.UTC().Format(time.RFC3339Nano)); err != nil {
		s.log.Error("export: record served hash", "error", err.Error())
		problem(w, http.StatusInternalServerError, "internal", "Internal error", "The archive could not be built.")
		return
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

const (
	ackBodyMax = 4 << 10
)

var (
	ackMachineRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	ackSHARe     = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// handleExportAck stores the acknowledgement of a verified copy (R37.2): the
// archive hash must be one this server served, and the receipt time is the
// server's clock.
func (s *Server) handleExportAck(w http.ResponseWriter, r *http.Request) {
	bad := func(detail string) {
		problem(w, http.StatusBadRequest, "invalid_argument", "Invalid argument", detail)
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, ackBodyMax+1))
	if err != nil {
		bad("The request body could not be read.")
		return
	}
	if len(raw) > ackBodyMax {
		bad("The request body is larger than 4 KiB.")
		return
	}
	var in struct {
		Machine    *string `json:"machine"`
		SHA256     *string `json:"archive_sha256"`
		VerifiedAt *string `json:"verified_at"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		bad("The body must be a JSON object with machine, archive_sha256 and verified_at.")
		return
	}
	if _, err := dec.Token(); err != io.EOF {
		bad("The body must hold a single JSON object.")
		return
	}
	switch {
	case in.Machine == nil || !ackMachineRe.MatchString(*in.Machine):
		bad("machine must be 1 to 64 characters of A-Z a-z 0-9 . _ -")
		return
	case in.SHA256 == nil || !ackSHARe.MatchString(*in.SHA256):
		bad("archive_sha256 must be 64 lowercase hexadecimal characters.")
		return
	case in.VerifiedAt == nil:
		bad("verified_at is required.")
		return
	}
	vt, err := time.Parse(time.RFC3339Nano, *in.VerifiedAt)
	if err != nil {
		bad("verified_at must be an RFC 3339 time with a zone.")
		return
	}
	served, err := s.db.ServedExport(r.Context(), *in.SHA256)
	if err != nil {
		s.log.Error("ack: lookup", "error", err.Error())
		problem(w, http.StatusInternalServerError, "internal", "Internal error", "The request could not be processed.")
		return
	}
	if !served {
		bad("This server did not serve an archive with that archive_sha256.")
		return
	}
	_, err = s.db.AddBackupAck(r.Context(), store.BackupAck{
		Machine: *in.Machine, SHA256: *in.SHA256,
		VerifiedAt: vt.UTC().Format(time.RFC3339Nano), CreatedAt: s.now().UTC().Format(time.RFC3339Nano),
	})
	if err != nil {
		s.log.Error("ack: store", "error", err.Error())
		problem(w, http.StatusInternalServerError, "internal", "Internal error", "The request could not be processed.")
		return
	}
	s.log.Info("backup ack", "token_id", patFrom(r.Context()).ID, "machine", *in.Machine)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, `{"status":"ok"}`+"\n")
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
