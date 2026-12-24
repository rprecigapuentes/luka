package reminder_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rprecigapuentes/luka/internal/bills"
	"github.com/rprecigapuentes/luka/internal/reminder"
	"github.com/rprecigapuentes/luka/internal/service"
	"github.com/rprecigapuentes/luka/internal/store"
)

// Every test here runs against an httptest server on 127.0.0.1 through a
// transport that refuses any other host (R33.12), with synthetic data and a
// clock the test controls. Nothing sleeps: a test moves the clock and calls Tick.

const (
	topicPath = "/very-secret-topic"
	today     = "2026-12-23"
)

// token is a synthetic bearer value, assembled at run time so that no
// credential-looking literal sits in the source.
var token = fmt.Sprintf("tk_%s_%d", "SECRET", 123456789)

// cot is Bogota: UTC-5 all year, so the tests need no tzdata.
var cot = time.FixedZone("COT", -5*3600)

// at is the given local (Bogota) time on 2026-12-23.
func at(hhmm string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04", today+" "+hhmm, cot)
	if err != nil {
		panic(err)
	}
	return t
}

// syncBuf is a log sink safe for concurrent use.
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

// lines are the non-empty log records (one JSON object per line).
func (s *syncBuf) lines() []string {
	var out []string
	for _, l := range strings.Split(s.String(), "\n") {
		if strings.TrimSpace(l) != "" {
			out = append(out, l)
		}
	}
	return out
}

func newLogger() (*slog.Logger, *syncBuf) {
	buf := &syncBuf{}
	return slog.New(slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})), buf
}

// env builds a getenv over a map.
func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// request is what the fake server saw.
type request struct {
	Method, Path, RawQuery string
	Header                 http.Header
	Body                   string
}

// guard is the only transport the tests use: it refuses non-loopback hosts
// and records the context deadline each request carried.
type guard struct {
	base http.RoundTripper

	mu         sync.Mutex
	violations []string
	deadlines  []time.Duration // time left on the request context at send; 0 = none
}

func newGuard() *guard {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	return &guard{base: tr}
}

func (g *guard) RoundTrip(req *http.Request) (*http.Response, error) {
	if !isLoopback(req.URL.Hostname()) {
		g.mu.Lock()
		g.violations = append(g.violations, req.URL.Host)
		g.mu.Unlock()
		return nil, errors.New("blocked: the tests only reach loopback hosts")
	}
	var left time.Duration
	if d, ok := req.Context().Deadline(); ok {
		left = time.Until(d)
	}
	g.mu.Lock()
	g.deadlines = append(g.deadlines, left)
	g.mu.Unlock()
	return g.base.RoundTrip(req)
}

// fakeSource is the ItemSource of most tests.
type fakeSource struct {
	mu     sync.Mutex
	data   *service.ReminderData
	err    error
	panics int // panic on this many calls, then behave
	calls  int
}

func (f *fakeSource) ReminderItems(context.Context) (*service.ReminderData, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.panics > 0 {
		f.panics--
		panic("synthetic source panic")
	}
	if f.err != nil {
		return nil, f.err
	}
	return f.data, nil
}

func (f *fakeSource) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// rig is one test's world: server, state store, clock, source, logs.
type rig struct {
	t      *testing.T
	srv    *httptest.Server
	guard  *guard
	client *http.Client
	logger *slog.Logger
	logs   *syncBuf
	db     *store.Store
	dbPath string
	src    *fakeSource
	// itemSrc is what the job reads; it is src unless a test swaps in the real service.
	itemSrc reminder.ItemSource
	cfg     reminder.Config

	status  atomic.Int32  // answer of the server; 200 by default
	echo    atomic.Bool   // the server echoes the Authorization header in its answer
	release chan struct{} // closed to release hanging handlers
	hang    atomic.Bool

	mu   sync.Mutex
	reqs []request
	now  time.Time
	seq  int
}

// newRig builds the world at 07:30 local, send time 07:00, with the rich data.
func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{t: t, now: at("07:30"), release: make(chan struct{})}
	r.status.Store(200)
	r.logger, r.logs = newLogger()
	r.guard = newGuard()
	r.client = &http.Client{Transport: r.guard}
	r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		r.mu.Lock()
		r.reqs = append(r.reqs, request{req.Method, req.URL.Path, req.URL.RawQuery, req.Header.Clone(), string(body)})
		r.mu.Unlock()
		if r.hang.Load() {
			<-r.release
		}
		st := int(r.status.Load())
		w.WriteHeader(st)
		if r.echo.Load() {
			_, _ = io.WriteString(w, "denied for "+req.Header.Get("Authorization"))
		}
	}))
	t.Cleanup(r.srv.Close)
	t.Cleanup(func() { // runs before srv.Close: lets a hanging handler return
		select {
		case <-r.release:
		default:
			close(r.release)
		}
	})
	t.Cleanup(func() {
		r.guard.mu.Lock()
		defer r.guard.mu.Unlock()
		if len(r.guard.violations) > 0 {
			t.Errorf("a test dialed a non-loopback host: %v", r.guard.violations)
		}
	})
	r.dbPath = filepath.Join(t.TempDir(), "luka.db")
	r.openDB()
	r.src = &fakeSource{data: richData()}
	r.itemSrc = r.src
	r.cfg = reminder.Config{URL: r.srv.URL + topicPath, Token: token, At: "07:00", Location: cot}
	return r
}

func (r *rig) openDB() {
	r.t.Helper()
	db, err := store.Open(r.dbPath)
	if err != nil {
		r.t.Fatal(err)
	}
	r.db = db
	r.t.Cleanup(func() { _ = db.Close() })
}

// reopenDB simulates a process restart for the state: close and open the file again.
func (r *rig) reopenDB() {
	r.t.Helper()
	if err := r.db.Close(); err != nil {
		r.t.Fatal(err)
	}
	r.openDB()
}

func (r *rig) nowFn() time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.now
}

func (r *rig) set(t time.Time) {
	r.mu.Lock()
	r.now = t
	r.mu.Unlock()
}

func (r *rig) advance(d time.Duration) {
	r.mu.Lock()
	r.now = r.now.Add(d)
	r.mu.Unlock()
}

// job builds a job over the rig. Calling it again is a restart: a new Job
// over the same state store.
func (r *rig) job() *reminder.Job {
	return reminder.New(r.cfg, r.itemSrc, r.db, r.client, r.nowFn, r.logger)
}

// tick runs one tick on a fresh job and returns its error.
func (r *rig) tick(j *reminder.Job) error {
	r.t.Helper()
	return j.Tick(context.Background())
}

func (r *rig) requests() []request {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]request(nil), r.reqs...)
}

func (r *rig) wantRequests(n int) {
	r.t.Helper()
	if got := len(r.requests()); got != n {
		r.t.Fatalf("the fake server got %d requests, want %d; logs:\n%s", got, n, r.logs.String())
	}
}

func (r *rig) state() store.ReminderState {
	r.t.Helper()
	st, err := r.db.ReminderState(context.Background())
	if err != nil {
		r.t.Fatalf("ReminderState: %v", err)
	}
	return st
}

// realService makes the job read through the real service over the rig's
// database, with the rig's clock, and returns it.
func (r *rig) realService() *service.Service {
	r.t.Helper()
	svc := service.New(r.db, service.WithClock(r.nowFn))
	r.itemSrc = svc
	return svc
}

// bill records a one-off obligation through the real service.
func (r *rig) bill(svc *service.Service, name, due, amount string, inflow bool) {
	r.t.Helper()
	r.seq++
	dir := "outflow"
	if inflow {
		dir = "inflow"
	}
	_, err := svc.RecordObligation(context.Background(), service.ObligationInput{Kind: "one_off", Direction: dir,
		Name: name, Amount: amount, Currency: "COP", DueOn: due, IdempotencyKey: fmt.Sprintf("rem-%d", r.seq), Source: "mcp"})
	if err != nil {
		r.t.Fatalf("RecordObligation %s: %v", name, err)
	}
}

// dueSource is a bills.DueSource over fixed items.
type dueSource struct {
	name  string
	items []bills.Item
}

func (d dueSource) SourceName() string { return d.name }
func (d dueSource) Due(_ context.Context, from, to string) ([]bills.Item, error) {
	var out []bills.Item
	for _, it := range d.items {
		if it.Due >= from && it.Due <= to {
			out = append(out, it)
		}
	}
	return out, nil
}

// item builds an item of the view.
func item(name, amount, due, direction string, daysOverdue int) service.DueItemView {
	return service.DueItemView{ItemID: "o:" + due, Name: name, Amount: amount, Currency: "COP", Due: due,
		Direction: direction, Source: service.ObligationsSource, DaysOverdue: daysOverdue}
}

// richData has an item in every section; today is 2026-12-23.
func richData() *service.ReminderData {
	salary := item("salary", "4500000.00", today, "inflow", 0)
	salary.Question = "Did your salary come in?"
	return &service.ReminderData{Today: today,
		DueToday: []service.DueItemView{item("rent", "1200000.00", today, "outflow", 0)},
		Overdue:  []service.DueItemView{item("phone", "50000.00", "2026-12-20", "outflow", 3)},
		Upcoming: []service.DueItemView{item("gym", "80000.00", "2026-12-25", "outflow", 0)},
		Inflows:  []service.DueItemView{salary},
	}
}

// todayOnly has one item due today and nothing overdue.
func todayOnly() *service.ReminderData {
	return &service.ReminderData{Today: today, DueToday: []service.DueItemView{item("rent", "1200000.00", today, "outflow", 0)}}
}

// sectionLines returns, per heading, the non-empty lines under it.
func sectionLines(body string) map[string][]string {
	known := map[string]bool{reminder.HeadingDueToday: true, reminder.HeadingOverdue: true,
		reminder.HeadingUpcoming: true, reminder.HeadingInflows: true}
	out := map[string][]string{}
	cur := ""
	for _, l := range strings.Split(body, "\n") {
		l = strings.TrimSpace(l)
		switch {
		case known[l]:
			cur = l
			out[cur] = []string{}
		case l != "" && cur != "":
			out[cur] = append(out[cur], l)
		}
	}
	return out
}

func lineWith(lines []string, sub string) string {
	for _, l := range lines {
		if strings.Contains(l, sub) {
			return l
		}
	}
	return ""
}
