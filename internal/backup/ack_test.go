package backup_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rprecigapuentes/luka/internal/backup"
)

// The tests of BK-T6 on the client (R37.1, R37.1b, R37.1c): the network
// acknowledgement, enabled by Options.AckURL (the export URL plus "/ack").

const ackPath = "/v1/export/ack"

type ackReq struct {
	Method, Path, RawQuery string
	Header                 http.Header
	Body                   []byte
	CopyInPlace            bool // today's copy existed when the request arrived
}

// ackRig makes the fake server answer GET /v1/export with the archive and
// POST /v1/export/ack as configured.
type ackRig struct {
	e *env
	l ledger

	mu     sync.Mutex
	status int  // status of the ack answer; 0 means 200 {"status":"ok"}
	drop   bool // abort the connection instead of answering
	acks   []ackReq
}

func newAckRig(t *testing.T, l ledger) *ackRig {
	t.Helper()
	r := &ackRig{e: newEnv(t, l), l: l}
	r.e.srv.set(func(s *fakeServer) {
		s.handler = func(w http.ResponseWriter, req *http.Request) {
			if req.Method == http.MethodPost && req.URL.Path == ackPath {
				body, _ := io.ReadAll(req.Body)
				_, statErr := os.Stat(r.e.dailyPath())
				r.mu.Lock()
				r.acks = append(r.acks, ackReq{req.Method, req.URL.Path, req.URL.RawQuery, req.Header.Clone(), body, statErr == nil})
				status, drop := r.status, r.drop
				r.mu.Unlock()
				if drop {
					panic(http.ErrAbortHandler)
				}
				if status != 0 && status != 200 {
					// The body echoes the credential on purpose: the client must not repeat it.
					http.Error(w, "denied: "+req.Header.Get("Authorization"), status)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"status":"ok"}`))
				return
			}
			w.Header().Set("X-Luka-Archive-SHA256", l.sha)
			w.Header().Set("Content-Type", "application/x-tar")
			_, _ = w.Write(l.archive)
		}
	})
	return r
}

func (r *ackRig) opts() backup.Options {
	o := r.e.opts()
	o.AckURL = o.URL + "/ack"
	return o
}

func (r *ackRig) pull() (backup.Result, error) {
	r.e.t.Helper()
	return backup.Pull(context.Background(), r.opts())
}

func (r *ackRig) mustPull() backup.Result {
	r.e.t.Helper()
	res, err := r.pull()
	if err != nil {
		r.e.t.Fatalf("Pull: %v", err)
	}
	return res
}

func (r *ackRig) set(status int, drop bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.status, r.drop = status, drop
}

func (r *ackRig) received() []ackReq {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]ackReq(nil), r.acks...)
}

type lastAck struct {
	Time    string `json:"time"`
	OK      bool   `json:"ok"`
	Message string `json:"message"`
	SHA256  string `json:"sha256"`
}

// lastAck reads state.json's last_ack; nil when absent.
func (r *ackRig) lastAck() *lastAck {
	r.e.t.Helper()
	b, err := os.ReadFile(r.e.path("state.json"))
	if err != nil {
		r.e.t.Fatalf("state.json: %v", err)
	}
	var s struct {
		LastAck *lastAck `json:"last_ack"`
	}
	if err := json.Unmarshal(b, &s); err != nil {
		r.e.t.Fatalf("state.json is not valid JSON: %v\n%s", err, b)
	}
	return s.LastAck
}

func ackBodyOf(t *testing.T, a ackReq) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(a.Body, &m); err != nil {
		t.Fatalf("ack body is not JSON: %v: %q", err, a.Body)
	}
	return m
}

func wantAckBody(t *testing.T, a ackReq, machine, sha string, verified time.Time) {
	t.Helper()
	m := ackBodyOf(t, a)
	if len(m) != 3 || m["machine"] != machine || m["archive_sha256"] != sha {
		t.Fatalf("ack body = %s, want machine %s, archive_sha256 %s and verified_at", a.Body, machine, sha)
	}
	s, _ := m["verified_at"].(string)
	got, err := time.Parse(time.RFC3339, s)
	if err != nil || !got.Equal(verified) {
		t.Fatalf("verified_at = %q, want %s", s, verified.Format(time.RFC3339))
	}
}

// R37.1: a verified pull tells the server, after the copy is in place.
func TestPullSendsAck(t *testing.T) {
	l := buildLedger(t, 1)
	r := newAckRig(t, l)
	o := r.opts()
	o.Machine = "laptop.home"
	if _, err := backup.Pull(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	reqs := r.received()
	if len(reqs) != 1 {
		t.Fatalf("%d ack requests, want 1", len(reqs))
	}
	a := reqs[0]
	if a.Method != http.MethodPost || a.Path != ackPath || a.RawQuery != "" {
		t.Fatalf("request = %s %s?%s, want POST %s", a.Method, a.Path, a.RawQuery, ackPath)
	}
	if got := a.Header.Get("Authorization"); got != "Bearer "+r.e.token {
		t.Fatalf("Authorization = %q", got)
	}
	if ct := a.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	wantAckBody(t, a, "laptop.home", l.sha, r.e.now)
	if !a.CopyInPlace {
		t.Error("the ack was sent before the copy was in place")
	}
	la := r.lastAck()
	if la == nil || !la.OK || la.SHA256 != l.sha {
		t.Fatalf("last_ack = %+v, want ok for %s", la, l.sha)
	}
	if got, err := time.Parse(time.RFC3339, la.Time); err != nil || !got.Equal(r.e.now) {
		t.Errorf("last_ack.time = %q, want %s", la.Time, r.e.now.Format(time.RFC3339))
	}
	// The export request and the ack are the only two.
	if n := r.e.srv.count(); n != 2 {
		t.Fatalf("%d requests in all, want 2 (export and ack)", n)
	}
}

// Without AckURL and without a hook the client sends nothing but the export request.
func TestNoAckWithoutURL(t *testing.T) {
	l := buildLedger(t, 1)
	r := newAckRig(t, l)
	if _, err := backup.Pull(context.Background(), r.e.opts()); err != nil {
		t.Fatal(err)
	}
	if n := r.e.srv.count(); n != 1 || len(r.received()) != 0 {
		t.Fatalf("%d requests, %d acks; want 1 and 0", n, len(r.received()))
	}
}

// The Ack hook, when set, replaces the network call.
func TestAckHookReplacesNetwork(t *testing.T) {
	l := buildLedger(t, 1)
	r := newAckRig(t, l)
	o := r.opts()
	var got []backup.AckInfo
	o.Ack = func(_ context.Context, a backup.AckInfo) error { got = append(got, a); return nil }
	if _, err := backup.Pull(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || len(r.received()) != 0 {
		t.Fatalf("hook calls %d, network acks %d; want 1 and 0", len(got), len(r.received()))
	}
}

// R37.1b: a failed acknowledgement keeps the copy, exits zero and is recorded.
func TestAckFailureKeepsCopy(t *testing.T) {
	l := buildLedger(t, 1)
	cases := map[string]func(*ackRig){
		"server error":     func(r *ackRig) { r.set(500, false) },
		"unauthorized":     func(r *ackRig) { r.set(401, false) },
		"unknown hash 400": func(r *ackRig) { r.set(400, false) },
		"connection lost":  func(r *ackRig) { r.set(0, true) },
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			r := newAckRig(t, l)
			setup(r)
			res, err := r.pull()
			if err != nil {
				t.Fatalf("a failed acknowledgement failed the pull: %v", err)
			}
			if !res.Downloaded {
				t.Fatalf("result %+v, want Downloaded", res)
			}
			if b, err := os.ReadFile(r.e.dailyPath()); err != nil || string(b) != string(l.archive) {
				t.Fatalf("the copy is not in place: %v", err)
			}
			s, ok := r.e.state()
			if !ok || s.LastGood == nil || s.LastGood.SHA256 != l.sha {
				t.Fatalf("last_good not recorded: %+v", s)
			}
			la := r.lastAck()
			if la == nil || la.OK || la.Message == "" || la.SHA256 != l.sha {
				t.Fatalf("last_ack = %+v, want ok=false with a message for %s", la, l.sha)
			}
			if got, err := time.Parse(time.RFC3339, la.Time); err != nil || !got.Equal(r.e.now) {
				t.Errorf("last_ack.time = %q, want %s", la.Time, r.e.now.Format(time.RFC3339))
			}
			if strings.Contains(la.Message, r.e.token) {
				t.Error("last_ack.message repeats the token")
			}
			for _, w := range res.Warnings {
				if strings.Contains(w, r.e.token) {
					t.Error("a warning repeats the token")
				}
			}
			b, _ := os.ReadFile(r.e.path("state.json"))
			if strings.Contains(string(b), r.e.token) || strings.Contains(r.e.logs.String(), r.e.token) {
				t.Error("the token is in state.json or the log")
			}
			r.e.assertClean()
		})
	}
}

// R37.1c: today's copy with a failed ack is acknowledged again without a download.
func TestAckRetriedOnSkip(t *testing.T) {
	l := buildLedger(t, 1)
	r := newAckRig(t, l)
	r.set(503, false)
	first := r.e.now
	r.mustPull() // 09:00: the ack fails
	if got := len(r.received()); got != 1 {
		t.Fatalf("%d acks after the first pull, want 1", got)
	}

	// A retry that fails again: still zero exit, still no download, state updated.
	r.e.at(2026, 12, 24, 12)
	res, err := r.pull()
	if err != nil || !res.Skipped || res.Downloaded {
		t.Fatalf("second pull: %+v, %v; want Skipped", res, err)
	}
	if got := len(r.received()); got != 2 {
		t.Fatalf("%d acks after the retry, want 2", got)
	}
	la := r.lastAck()
	if la == nil || la.OK {
		t.Fatalf("last_ack = %+v, want still failed", la)
	}
	if got, _ := time.Parse(time.RFC3339, la.Time); !got.Equal(r.e.now) {
		t.Errorf("last_ack.time = %q, want the retry time %s", la.Time, r.e.now.Format(time.RFC3339))
	}

	// The server recovers: the next run acknowledges and records success.
	r.set(0, false)
	r.e.at(2026, 12, 24, 15)
	res, err = r.pull()
	if err != nil || !res.Skipped || res.Downloaded {
		t.Fatalf("third pull: %+v, %v; want Skipped", res, err)
	}
	reqs := r.received()
	if len(reqs) != 3 {
		t.Fatalf("%d acks, want 3", len(reqs))
	}
	// The retry reports the archive in today's copy and the time it was verified.
	wantAckBody(t, reqs[2], "test-machine", l.sha, first)
	if got := reqs[2].Header.Get("Authorization"); got != "Bearer "+r.e.token {
		t.Errorf("retry Authorization = %q", got)
	}
	la = r.lastAck()
	if la == nil || !la.OK || la.SHA256 != l.sha {
		t.Fatalf("last_ack = %+v, want ok for %s", la, l.sha)
	}
	if got, _ := time.Parse(time.RFC3339, la.Time); !got.Equal(r.e.now) {
		t.Errorf("last_ack.time = %q, want %s", la.Time, r.e.now.Format(time.RFC3339))
	}

	// Acknowledged: a further run sends nothing at all.
	before := r.e.srv.count()
	res, err = r.pull()
	if err != nil || !res.Skipped || r.e.srv.count() != before {
		t.Fatalf("fourth pull: %+v, %v, %d new requests; want none", res, err, r.e.srv.count()-before)
	}
	// And no export was requested after the first.
	exportsNow := 0
	for _, q := range r.e.srv.requests() {
		if q.Method == http.MethodGet {
			exportsNow++
		}
	}
	if exportsNow != 1 {
		t.Fatalf("%d export requests, want 1", exportsNow)
	}
}

// A successful ack on the first pull leaves the skip path silent.
func TestAckNotRetriedWhenAcknowledged(t *testing.T) {
	l := buildLedger(t, 1)
	r := newAckRig(t, l)
	r.mustPull()
	before := r.e.srv.count()
	res, err := r.pull()
	if err != nil || !res.Skipped || r.e.srv.count() != before {
		t.Fatalf("second pull: %+v, %v, %d new requests; want none", res, err, r.e.srv.count()-before)
	}
}

// R37.1: a pull that does not end with a verified copy in place sends no acknowledgement.
func TestAckNotSentOnFailedPull(t *testing.T) {
	l := buildLedger(t, 1)
	t.Run("hash mismatch", func(t *testing.T) {
		r := newAckRig(t, l)
		r.e.srv.set(func(s *fakeServer) {
			inner := s.handler
			s.handler = func(w http.ResponseWriter, req *http.Request) {
				if req.Method == http.MethodGet {
					w.Header().Set("X-Luka-Archive-SHA256", strings.Repeat("0", 64))
					_, _ = w.Write(l.archive)
					return
				}
				inner(w, req)
			}
		})
		if _, err := r.pull(); err == nil {
			t.Fatal("a hash mismatch succeeded")
		}
		if got := len(r.received()); got != 0 {
			t.Fatalf("%d acks sent after a failed pull", got)
		}
		if s, _ := r.e.state(); s.LastFailure == nil {
			t.Error("the failure is not recorded")
		}
		if la := r.lastAck(); la != nil {
			t.Errorf("last_ack = %+v after a failed pull, want none", la)
		}
	})
	t.Run("server error on the export", func(t *testing.T) {
		r := newAckRig(t, l)
		r.e.srv.set(func(s *fakeServer) {
			s.handler = func(w http.ResponseWriter, req *http.Request) { http.Error(w, "boom", http.StatusServiceUnavailable) }
		})
		if _, err := r.pull(); err == nil {
			t.Fatal("a 503 succeeded")
		}
		if got := len(r.received()); got != 0 {
			t.Fatalf("%d acks sent", got)
		}
	})
	t.Run("regressed archive goes to quarantine", func(t *testing.T) {
		low, _, high := ledgers(t)
		r := newAckRig(t, low)
		r.e.seedDaily(high.archive, "2026-12-20")
		res, err := r.pull()
		if err == nil || !res.Quarantined {
			t.Fatalf("result %+v, err %v; want a quarantined archive", res, err)
		}
		if got := len(r.received()); got != 0 {
			t.Fatalf("%d acks sent for a quarantined archive", got)
		}
	})
	t.Run("a failed pull leaves an earlier failed ack alone", func(t *testing.T) {
		r := newAckRig(t, l)
		r.set(500, false)
		r.mustPull() // ack fails
		r.e.at(2026, 12, 25, 9)
		r.set(0, false)
		r.e.srv.set(func(s *fakeServer) {
			inner := s.handler
			s.handler = func(w http.ResponseWriter, req *http.Request) {
				if req.Method == http.MethodGet {
					http.Error(w, "boom", http.StatusServiceUnavailable)
					return
				}
				inner(w, req)
			}
		})
		if _, err := r.pull(); err == nil {
			t.Fatal("a 503 succeeded")
		}
		if got := len(r.received()); got != 1 {
			t.Fatalf("%d acks, want only the first", got)
		}
	})
}

// R35.1d for the ack: the token is only in the Authorization header.
func TestAckTokenOnlyInHeader(t *testing.T) {
	l := buildLedger(t, 1)
	r := newAckRig(t, l)
	r.mustPull()
	reqs := r.received()
	if len(reqs) != 1 {
		t.Fatalf("%d acks, want 1", len(reqs))
	}
	a := reqs[0]
	if a.Header.Get("Authorization") != "Bearer "+r.e.token {
		t.Fatalf("Authorization = %q", a.Header.Get("Authorization"))
	}
	if strings.Contains(a.Path+a.RawQuery, r.e.token) {
		t.Error("token in the URL")
	}
	if strings.Contains(string(a.Body), r.e.token) {
		t.Error("token in the body")
	}
	for k, vs := range a.Header {
		if k == "Authorization" {
			continue
		}
		for _, v := range vs {
			if strings.Contains(v, r.e.token) {
				t.Errorf("token in header %s", k)
			}
		}
	}
	if strings.Contains(r.e.logs.String(), r.e.token) {
		t.Error("the log contains the token")
	}
	// A failed ack that echoes the credential does not leak it either (see TestAckFailureKeepsCopy).
}
