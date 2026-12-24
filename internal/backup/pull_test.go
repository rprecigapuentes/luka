package backup_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/rprecigapuentes/luka/internal/backup"
)

// A control for the fixtures: ledgers made here are valid, so every rejection
// below is caused by the tampering, not by the fixture.
func TestPullDownloadsToTemp(t *testing.T) { // R35.1
	l := buildLedger(t, 2)
	e := newEnv(t, l)
	seen := make(chan string, 1)
	e.srv.set(func(s *fakeServer) {
		s.handler = func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Luka-Archive-SHA256", l.sha)
			half := len(l.archive) / 2
			_, _ = w.Write(l.archive[:half])
			w.(http.Flusher).Flush()
			// While the body is still arriving, the partial archive must be a
			// file inside a tmp-* directory of D.
			deadline := time.Now().Add(5 * time.Second)
			found := ""
			for time.Now().Before(deadline) && found == "" {
				for _, d := range e.tmpDirs() {
					inner, _ := os.ReadDir(e.path(d))
					for _, f := range inner {
						if info, err := f.Info(); err == nil && info.Mode().IsRegular() && info.Size() > 0 {
							found = filepath.Join(d, f.Name())
						}
					}
				}
				time.Sleep(5 * time.Millisecond)
			}
			seen <- found
			_, _ = w.Write(l.archive[half:])
		}
	})
	res, err := e.pull()
	if err != nil {
		t.Fatal(err)
	}
	if found := <-seen; found == "" {
		t.Fatal("no partial file appeared inside a tmp-* directory of the backup directory during the download")
	}
	if !res.Downloaded || res.Skipped || res.Locked || res.Quarantined {
		t.Fatalf("result flags wrong: %+v", res)
	}
	if res.File != "luka-2026-12-24.tar" || res.Revision != l.revision || res.SHA256 != l.sha {
		t.Fatalf("result = %+v, want file luka-2026-12-24.tar revision %d sha %s", res, l.revision, l.sha)
	}
	if len(res.Warnings) != 0 {
		t.Errorf("warnings on a clean pull: %v", res.Warnings)
	}
	got, err := os.ReadFile(e.dailyPath())
	if err != nil || !bytes.Equal(got, l.archive) {
		t.Fatalf("daily copy differs from the served archive (err %v)", err)
	}
	e.assertClean()
}

func TestPullRefusesPlainHTTP(t *testing.T) { // R35.1b
	l := buildLedger(t, 1)
	e := newEnv(t, l)
	var calls atomic.Int32
	rt := rtFunc(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		return archiveResponse(r, l), nil
	})
	refused := []string{
		"http://example.com/v1/export",
		"http://192.0.2.10:8080/v1/export",
		"http://localhost.evil.example/v1/export",
		"http://127.0.0.1.evil.example/v1/export",
		"http://user@10.0.0.1/v1/export",
		"ftp://localhost/v1/export",
		"file:///etc/hostname",
		"//localhost/v1/export",
		"/v1/export",
		"",
	}
	for _, u := range refused {
		t.Run(u, func(t *testing.T) {
			o := e.opts()
			o.URL, o.Client = u, &http.Client{Transport: rt}
			if _, err := backup.Pull(context.Background(), o); err == nil {
				t.Fatal("Pull accepted the URL")
			}
			if calls.Load() != 0 {
				t.Fatal("a request was made before the refusal")
			}
		})
	}
	allowed := []string{
		"https://backup.example/v1/export",
		"http://localhost:8080/v1/export",
		"http://127.0.0.1:8080/v1/export",
		"http://127.0.0.2:8080/v1/export",
		"http://[::1]:8080/v1/export",
	}
	for i, u := range allowed {
		t.Run(u, func(t *testing.T) {
			e.at(2026, 12, 1+i, 9)
			o := e.opts()
			o.URL, o.Client = u, &http.Client{Transport: rt}
			before := calls.Load()
			if _, err := backup.Pull(context.Background(), o); err != nil {
				t.Fatalf("Pull refused %s: %v", u, err)
			}
			if calls.Load() != before+1 {
				t.Fatalf("expected one request for %s", u)
			}
		})
	}
}

func TestPullTokenFileChecks(t *testing.T) { // R35.1c
	l := buildLedger(t, 1)
	cases := []struct {
		name  string
		setup func(path string)
	}{
		{"missing", func(p string) { _ = os.Remove(p) }},
		{"empty", func(p string) { writeFile(t, p, nil, 0600) }},
		{"only whitespace", func(p string) { writeFile(t, p, []byte(" \n\t\n"), 0600) }},
		{"group readable 0640", func(p string) { _ = os.Chmod(p, 0640) }},
		{"other readable 0604", func(p string) { _ = os.Chmod(p, 0604) }},
		{"world readable 0644", func(p string) { _ = os.Chmod(p, 0644) }},
		{"group writable 0620", func(p string) { _ = os.Chmod(p, 0620) }},
		{"world 0666", func(p string) { _ = os.Chmod(p, 0666) }},
		{"is a directory", func(p string) { _ = os.Remove(p); _ = os.Mkdir(p, 0700) }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, l)
			c.setup(e.tokenFile)
			res, err := e.pull()
			if err == nil {
				t.Fatalf("Pull accepted the token file (%+v)", res)
			}
			if e.srv.count() != 0 {
				t.Fatalf("%d request(s) sent with a bad token file", e.srv.count())
			}
			if res.Downloaded {
				t.Fatal("Downloaded is true")
			}
			if left := names(t, e.path("daily")); len(left) != 0 {
				t.Fatalf("copy created: %v", left)
			}
			if strings.Contains(err.Error(), e.token) {
				t.Fatal("the error repeats the token")
			}
		})
	}
	t.Run("0600 passes and a trailing newline is not part of the token", func(t *testing.T) {
		e := newEnv(t, l)
		if err := os.Chmod(e.tokenFile, 0600); err != nil {
			t.Fatal(err)
		}
		e.mustPull()
		if got := e.srv.requests()[0].Header.Get("Authorization"); got != "Bearer "+e.token {
			t.Fatalf("Authorization = %q", got)
		}
	})
}

func TestPullTokenOnlyInHeader(t *testing.T) { // R35.1d
	l := buildLedger(t, 1)
	e := newEnv(t, l)
	e.mustPull()
	reqs := e.srv.requests()
	if len(reqs) != 1 {
		t.Fatalf("%d requests, want 1", len(reqs))
	}
	r := reqs[0]
	if r.Method != http.MethodGet || r.Path != "/v1/export" || r.RawQuery != "" {
		t.Fatalf("request = %s %s?%s, want GET /v1/export with no query", r.Method, r.Path, r.RawQuery)
	}
	if r.Header.Get("Authorization") != "Bearer "+e.token {
		t.Fatalf("Authorization = %q", r.Header.Get("Authorization"))
	}
	for k, vs := range r.Header {
		if k == "Authorization" {
			continue
		}
		for _, v := range vs {
			if strings.Contains(v, e.token) {
				t.Errorf("token in header %s", k)
			}
		}
	}
	if strings.Contains(r.Path+r.RawQuery, e.token) {
		t.Error("token in the URL")
	}
}

func TestPullTokenNotLogged(t *testing.T) { // R35.1f
	l := buildLedger(t, 1)
	e := newEnv(t, l)
	// A success, a 401 whose body echoes the credential, and a hash failure.
	e.mustPull()
	e.at(2026, 12, 25, 9)
	e.srv.set(func(s *fakeServer) { s.status = 401 })
	_, err1 := e.pull()
	e.at(2026, 12, 26, 9)
	e.srv.set(func(s *fakeServer) { s.status = 0; s.hash = strings.Repeat("0", 64) })
	_, err2 := e.pull()
	for _, err := range []error{err1, err2} {
		if err == nil {
			t.Fatal("expected failures")
		}
		if strings.Contains(err.Error(), e.token) {
			t.Fatalf("error contains the token: %v", err)
		}
	}
	if err1 != nil && !strings.Contains(err1.Error(), "401") {
		t.Fatalf("401 not named: %v", err1)
	}
	if strings.Contains(e.logs.String(), e.token) {
		t.Fatalf("log contains the token:\n%s", e.logs.String())
	}
	if e.logs.Len() == 0 {
		t.Log("note: the pull logged nothing at all")
	}
	b, _ := os.ReadFile(e.path("state.json"))
	if bytes.Contains(b, []byte(e.token)) {
		t.Fatal("state.json contains the token")
	}
}

func TestPullTimeout(t *testing.T) { // R35.1e
	if backup.DefaultTimeout != 5*time.Minute {
		t.Fatalf("DefaultTimeout = %v, want 5m", backup.DefaultTimeout)
	}
	l := buildLedger(t, 1)
	for _, mode := range []string{"no response", "stalls mid-body"} {
		t.Run(mode, func(t *testing.T) {
			e := newEnv(t, l)
			e.seedDaily(l.archive, "2026-12-20")
			before := e.copies()
			e.srv.set(func(s *fakeServer) {
				s.handler = func(w http.ResponseWriter, r *http.Request) {
					if mode == "stalls mid-body" {
						w.Header().Set("X-Luka-Archive-SHA256", l.sha)
						_, _ = w.Write(l.archive[:len(l.archive)/2])
						w.(http.Flusher).Flush()
					}
					select {
					case <-r.Context().Done():
					case <-s.done:
					}
				}
			})
			o := e.opts()
			o.Timeout = 300 * time.Millisecond // the Client carries no timeout of its own
			start := time.Now()
			res, err := backup.Pull(context.Background(), o)
			if time.Since(start) > 10*time.Second {
				t.Fatalf("Pull took %v with a 300ms timeout", time.Since(start))
			}
			e.assertRejected(before, res, err)
		})
	}
}

func TestPullSizeCap(t *testing.T) { // R35.1g
	if backup.DefaultMaxBytes != 256<<20 {
		t.Fatalf("DefaultMaxBytes = %d, want 256 MiB", backup.DefaultMaxBytes)
	}
	l := buildLedger(t, 2)
	n := int64(len(l.archive))
	t.Run("one byte over the cap", func(t *testing.T) {
		e := newEnv(t, l)
		e.seedDaily(l.archive, "2026-12-20")
		before := e.copies()
		o := e.opts()
		o.MaxBytes = n - 1
		res, err := backup.Pull(context.Background(), o)
		e.assertRejected(before, res, err)
	})
	t.Run("exactly the cap", func(t *testing.T) {
		e := newEnv(t, l)
		o := e.opts()
		o.MaxBytes = n
		if _, err := backup.Pull(context.Background(), o); err != nil {
			t.Fatalf("an archive of exactly the cap was refused: %v", err)
		}
	})
	t.Run("endless stream stops at the cap", func(t *testing.T) {
		e := newEnv(t, l)
		before := e.copies()
		var sent atomic.Int64
		e.srv.set(func(s *fakeServer) {
			s.handler = func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("X-Luka-Archive-SHA256", l.sha)
				chunk := make([]byte, 64<<10)
				for {
					select {
					case <-r.Context().Done():
						return
					case <-s.done:
						return
					default:
					}
					k, err := w.Write(chunk)
					sent.Add(int64(k))
					if err != nil {
						return
					}
					if sent.Load() > 256<<20 {
						return
					}
				}
			}
		})
		o := e.opts()
		o.MaxBytes = 1 << 20
		start := time.Now()
		res, err := backup.Pull(context.Background(), o)
		e.assertRejected(before, res, err)
		if time.Since(start) > 20*time.Second {
			t.Fatalf("took %v", time.Since(start))
		}
	})
	t.Run("a declared length over the cap", func(t *testing.T) {
		e := newEnv(t, l)
		before := e.copies()
		e.srv.set(func(s *fakeServer) {
			s.handler = func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("X-Luka-Archive-SHA256", l.sha)
				w.Header().Set("Content-Length", strconv.FormatInt(1<<40, 10))
				_, _ = w.Write(l.archive)
			}
		})
		o := e.opts()
		o.MaxBytes = n * 2
		res, err := backup.Pull(context.Background(), o)
		e.assertRejected(before, res, err)
	})
}

func TestPullRejectsHashMismatch(t *testing.T) { // R35.2
	l := buildLedger(t, 1)
	other := buildLedger(t, 4)
	cases := map[string]func(s *fakeServer){
		"wrong digest":          func(s *fakeServer) { s.hash = strings.Repeat("0", 64) },
		"digest of another one": func(s *fakeServer) { s.hash = other.sha },
		"malformed digest":      func(s *fakeServer) { s.hash = "not-a-hash" },
		"empty digest":          func(s *fakeServer) { s.hash = "" },
		"body altered after hashing": func(s *fakeServer) {
			b := append([]byte(nil), l.archive...)
			b[len(b)/2] ^= 0xff
			s.body = b
		},
		"body cut after hashing": func(s *fakeServer) { s.body = l.archive[:len(l.archive)-1024] },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, l)
			e.seedDaily(l.archive, "2026-12-20", "2026-12-21")
			e.seedMonthly(l.archive, "2026-11")
			before := e.copies()
			e.srv.set(mutate)
			res, err := e.pull()
			e.assertRejected(before, res, err)
		})
	}
}

func TestPullRejectsMissingHash(t *testing.T) { // R35.2b
	l := buildLedger(t, 1)
	e := newEnv(t, l)
	e.seedDaily(l.archive, "2026-12-20")
	before := e.copies()
	e.srv.set(func(s *fakeServer) { s.noHash = true })
	res, err := e.pull()
	e.assertRejected(before, res, err)
}

func TestPullServerErrors(t *testing.T) { // R35.7
	l := buildLedger(t, 1)
	for _, code := range []int{401, 403, 429, 500, 502, 503} {
		t.Run(strconv.Itoa(code), func(t *testing.T) {
			e := newEnv(t, l)
			e.srv.set(func(s *fakeServer) { s.status = code })
			res, err := e.pull()
			if err == nil {
				t.Fatalf("Pull succeeded on %d", code)
			}
			if !strings.Contains(err.Error(), strconv.Itoa(code)) {
				t.Fatalf("error does not name the status %d: %v", code, err)
			}
			if res.Downloaded || strings.Contains(err.Error(), e.token) {
				t.Fatalf("result %+v, error %v", res, err)
			}
			s, ok := e.state()
			if !ok || s.LastFailure == nil || !strings.Contains(s.LastFailure.Message, strconv.Itoa(code)) {
				t.Fatalf("state.json does not record the status: %+v", s)
			}
			e.assertClean()
		})
	}
}

func TestPullErrorKeepsCopies(t *testing.T) { // R35.7b
	l := buildLedger(t, 1)
	for _, code := range []int{401, 403, 429, 503, -1} { // -1: the server is gone
		t.Run(strconv.Itoa(code), func(t *testing.T) {
			e := newEnv(t, l)
			e.seedDaily(l.archive, "2026-12-20", "2026-12-21")
			e.seedMonthly(l.archive, "2026-11", "2026-12")
			before := e.copies()
			if code > 0 {
				e.srv.set(func(s *fakeServer) { s.status = code })
			} else {
				e.srv.Server.Close()
			}
			res, err := e.pull()
			e.assertRejected(before, res, err)
		})
	}
}

func TestPullSkipsWhenTodayExists(t *testing.T) { // R35.6
	l := buildLedger(t, 1)
	e := newEnv(t, l)
	e.mustPull()
	if e.srv.count() != 1 {
		t.Fatalf("first pull made %d requests", e.srv.count())
	}
	// A second run the same day, at another hour, and even with a server that
	// would fail: no request at all, success.
	e.srv.set(func(s *fakeServer) { s.status = 500 })
	e.at(2026, 12, 24, 23)
	before := e.copies()
	res, err := e.pull()
	if err != nil {
		t.Fatalf("second pull: %v", err)
	}
	if !res.Skipped || res.Downloaded || res.File != "luka-2026-12-24.tar" {
		t.Fatalf("result = %+v", res)
	}
	if e.srv.count() != 1 {
		t.Fatalf("the skip made a request (%d total)", e.srv.count())
	}
	sameCopies(t, before, e.copies())
	// The next day it downloads again.
	e.srv.set(func(s *fakeServer) { s.status = 0 })
	e.at(2026, 12, 25, 0)
	if res := e.mustPull(); !res.Downloaded {
		t.Fatalf("next day: %+v", res)
	}
}

func TestPullUsesLocalDate(t *testing.T) { // R35.6b
	l := buildLedger(t, 1)
	e := newEnv(t, l)
	west := time.FixedZone("UTC-5", -5*3600)
	east := time.FixedZone("UTC+13", 13*3600)
	// 22:30 on 24 December at UTC-5 is already 25 December in UTC.
	e.now = time.Date(2026, 12, 24, 22, 30, 0, 0, west)
	if got := e.mustPull().File; got != "luka-2026-12-24.tar" {
		t.Fatalf("file = %s, want the local date 2026-12-24", got)
	}
	// 01:00 on 26 December at UTC+13 is still 25 December in UTC.
	e.now = time.Date(2026, 12, 26, 1, 0, 0, 0, east)
	if got := e.mustPull().File; got != "luka-2026-12-26.tar" {
		t.Fatalf("file = %s, want the local date 2026-12-26", got)
	}
	// The skip rule uses the same date: 23:59 and 00:01 are different days.
	e.now = time.Date(2026, 12, 26, 23, 59, 0, 0, east)
	if res := e.mustPull(); !res.Skipped {
		t.Fatalf("same local day was not skipped: %+v", res)
	}
	e.now = time.Date(2026, 12, 27, 0, 1, 0, 0, east)
	if res := e.mustPull(); !res.Downloaded || res.File != "luka-2026-12-27.tar" {
		t.Fatalf("next local day: %+v", res)
	}
}

func TestPullRenamesAtomically(t *testing.T) { // R35.5
	l := buildLedger(t, 2)
	e := newEnv(t, l)
	rec := &recorder{e: e}
	o := e.opts()
	o.Hooks = rec.hooks()
	renamer := o.Hooks.Rename
	o.Hooks.Rename = func(oldp, newp string) error {
		if filepath.Base(newp) == "luka-2026-12-24.tar" {
			// At the moment of the rename the verified archive is complete
			// inside D, on the same filesystem, and the final name is free.
			b, err := os.ReadFile(oldp)
			if err != nil || sum(b) != l.sha {
				t.Errorf("source of the rename is not the verified archive (err %v)", err)
			}
			if rel, err := filepath.Rel(e.dir, oldp); err != nil || !strings.HasPrefix(rel, "tmp-") {
				t.Errorf("rename source %s is not under D/tmp-*", oldp)
			}
			if _, err := os.Stat(newp); err == nil {
				t.Errorf("the final name existed before the rename")
			}
		}
		return renamer(oldp, newp)
	}
	if _, err := backup.Pull(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	ren := rec.index("rename", "", "daily/luka-2026-12-24.tar")
	if ren < 0 {
		t.Fatalf("no rename into daily/: %s", rec)
	}
	src := rec.ev[ren].a
	if sf := rec.index("syncfile", src, ""); sf < 0 || sf > ren {
		t.Fatalf("the archive was not synced before the rename: %s", rec)
	}
	info, err := os.Stat(e.dailyPath())
	if err != nil || info.Size() != int64(len(l.archive)) {
		t.Fatalf("final copy: %v", err)
	}
}

func TestDirSyncBeforeDelete(t *testing.T) { // R35.5c, and R36.3 for the directory sync
	l := buildLedger(t, 2)
	e := newEnv(t, l)
	var dailies []string
	for d := 6; d <= 19; d++ { // 14 copies, 6 to 19 December
		dailies = append(dailies, fmt.Sprintf("2026-12-%02d", d))
	}
	e.seedDaily(l.archive, dailies...)
	e.seedMonthly(l.archive, "2026-06", "2026-07", "2026-08", "2026-09", "2026-10", "2026-11")
	rec := &recorder{e: e}
	o := e.opts()
	o.Hooks = rec.hooks()
	if _, err := backup.Pull(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	removes := rec.removes()
	if len(removes) != 2 {
		t.Fatalf("removes = %v, want one daily and one monthly\n%s", removes, rec)
	}
	first := func(prefix string) int {
		for i, ev := range rec.ev {
			if ev.op == "remove" && strings.HasPrefix(ev.a, prefix) {
				return i
			}
		}
		return -1
	}
	rd, rm := first("daily/"), first("monthly/")
	if rd < 0 || rm < 0 {
		t.Fatalf("expected one removal in daily/ and one in monthly/: %s", rec)
	}
	dailyRename := rec.index("rename", "", "daily/luka-2026-12-24.tar")
	dailySync := rec.index("syncdir", "daily", "")
	if dailyRename < 0 || dailySync < dailyRename || dailySync > rd {
		t.Fatalf("daily/ must be synced after its rename and before its deletions: %s", rec)
	}
	monthlyPlace := rec.index("link", "", "monthly/luka-2026-12.tar")
	if monthlyPlace < 0 {
		monthlyPlace = rec.index("rename", "", "monthly/luka-2026-12.tar")
	}
	monthlySync := rec.index("syncdir", "monthly", "")
	if monthlyPlace < 0 || monthlySync < monthlyPlace || monthlySync > rm {
		t.Fatalf("monthly/ must be synced after the new copy is placed and before its deletions: %s", rec)
	}
}

func TestKilledPullLeavesNoPartial(t *testing.T) { // R35.5b
	l := buildLedger(t, 2)
	noFinalNames := func(t *testing.T, e *env) {
		t.Helper()
		for _, sub := range []string{"daily", "monthly"} {
			for _, n := range names(t, e.path(sub)) {
				t.Errorf("%s/%s exists after a killed pull", sub, n)
			}
		}
	}
	for _, stage := range []string{"during the download", "after verification, before the rename"} {
		t.Run(stage, func(t *testing.T) {
			e := newEnv(t, l)
			ready := filepath.Join(t.TempDir(), "ready")
			if stage == "during the download" {
				ready = ""
				e.srv.set(func(s *fakeServer) {
					s.handler = func(w http.ResponseWriter, r *http.Request) {
						w.Header().Set("X-Luka-Archive-SHA256", l.sha)
						_, _ = w.Write(l.archive[:len(l.archive)/2])
						w.(http.Flusher).Flush()
						select {
						case <-r.Context().Done():
						case <-s.done:
						}
					}
				})
			}
			cmd := startHelper(t, e, ready)
			waitFor(t, "the helper reached the stage", cmd.exited, func() bool {
				if ready != "" {
					_, err := os.Stat(ready)
					return err == nil
				}
				for _, d := range e.tmpDirs() {
					inner, _ := os.ReadDir(e.path(d))
					for _, f := range inner {
						if info, err := f.Info(); err == nil && info.Size() > 0 {
							return true
						}
					}
				}
				return false
			})
			if err := cmd.cmd.Process.Signal(syscall.SIGKILL); err != nil {
				t.Fatal(err)
			}
			<-cmd.exited
			noFinalNames(t, e)
			if len(e.tmpDirs()) == 0 {
				t.Fatal("a killed pull left no tmp-* behind: the test does not exercise the cleanup")
			}
			// The next run releases nothing by hand (the kernel dropped the
			// flock), removes the leftovers and completes.
			e.srv.set(func(s *fakeServer) { s.handler = nil })
			res, err := e.pull()
			if err != nil || res.Locked || !res.Downloaded {
				t.Fatalf("next pull: %+v %v", res, err)
			}
			if left := e.tmpDirs(); len(left) != 0 {
				t.Fatalf("stale temporaries survived the next run: %v", left)
			}
			e.assertClean()
			if _, err := os.Stat(e.dailyPath()); err != nil {
				t.Fatal(err)
			}
		})
	}
	t.Run("a failure between download and rename", func(t *testing.T) {
		e := newEnv(t, l)
		e.seedDaily(l.archive, "2026-12-20")
		before := e.copies()
		o := e.opts()
		o.Hooks.BeforeRename = func(string) error { return errors.New("synthetic failure before the rename") }
		res, err := backup.Pull(context.Background(), o)
		e.assertRejected(before, res, err)
	})
	t.Run("stale temporaries of an earlier crash", func(t *testing.T) {
		for _, skip := range []bool{false, true} {
			t.Run(fmt.Sprintf("today's copy exists=%v", skip), func(t *testing.T) {
				e := newEnv(t, l)
				if skip {
					e.seedDaily(l.archive, e.today())
				}
				writeFile(t, e.path("tmp-aaaa", "archive.tar"), []byte("partial"), 0600)
				writeFile(t, e.path("tmp-bbbb", "sub", "x"), []byte("x"), 0600)
				writeFile(t, e.path("tmp-cccc"), []byte("a file, not a directory"), 0600)
				writeFile(t, e.path("keep.txt"), []byte("mine"), 0600)
				writeFile(t, e.path("tmpfoo"), []byte("mine"), 0600) // not "tmp-"
				if _, err := e.pull(); err != nil {
					t.Fatal(err)
				}
				if left := e.tmpDirs(); len(left) != 0 {
					t.Fatalf("stale temporaries left: %v", left)
				}
				for _, n := range []string{"keep.txt", "tmpfoo"} {
					if _, err := os.Stat(e.path(n)); err != nil {
						t.Errorf("%s was removed: %v", n, err)
					}
				}
			})
		}
	})
}

func TestPullLocked(t *testing.T) { // R35.8
	l := buildLedger(t, 1)
	t.Run("lock held elsewhere", func(t *testing.T) {
		e := newEnv(t, l)
		release := lockFile(t, e.dir)
		writeFile(t, e.path("tmp-other", "archive.tar"), []byte("someone else's download"), 0600)
		res, err := e.pull()
		if err != nil {
			t.Fatalf("a locked pull must exit zero, got %v", err)
		}
		if !res.Locked || res.Downloaded || res.Skipped {
			t.Fatalf("result = %+v", res)
		}
		if !strings.Contains(strings.ToLower(res.Message), "already running") {
			t.Fatalf("message = %q, want it to say another pull is already running", res.Message)
		}
		if e.srv.count() != 0 {
			t.Fatal("a request was made without the lock")
		}
		if _, err := os.Stat(e.path("tmp-other", "archive.tar")); err != nil {
			t.Fatal("the lock holder's temporaries were removed:", err)
		}
		release()
		if res := e.mustPull(); !res.Downloaded {
			t.Fatalf("after the lock was released: %+v", res)
		}
	})
	t.Run("two pulls in one process", func(t *testing.T) {
		e := newEnv(t, l)
		reached, release := make(chan struct{}), make(chan struct{})
		o := e.opts()
		o.Hooks.BeforeRename = func(string) error {
			close(reached)
			<-release
			return nil
		}
		type outcome struct {
			res backup.Result
			err error
		}
		first := make(chan outcome, 1)
		go func() {
			res, err := backup.Pull(context.Background(), o)
			first <- outcome{res, err}
		}()
		select {
		case <-reached:
		case out := <-first:
			t.Fatalf("the first pull ended before the rename: %+v %v", out.res, out.err)
		case <-time.After(15 * time.Second):
			t.Fatal("the first pull never reached the rename")
		}
		res, err := e.pull()
		if err != nil || !res.Locked {
			t.Fatalf("second pull: %+v %v", res, err)
		}
		if e.srv.count() != 1 {
			t.Fatalf("%d requests; the second pull must not request", e.srv.count())
		}
		if len(e.tmpDirs()) != 1 {
			t.Fatalf("the first pull's temporaries were disturbed: %v", e.tmpDirs())
		}
		close(release)
		out := <-first
		if out.err != nil || !out.res.Downloaded {
			t.Fatalf("first pull: %+v %v", out.res, out.err)
		}
	})
}

func TestPullPermissions(t *testing.T) { // R35.9
	old := syscall.Umask(0)
	t.Cleanup(func() { syscall.Umask(old) })
	l := buildLedger(t, 1)
	low, _, high := ledgers(t)
	e := newEnv(t, l)
	e.srv.serve(high.archive)
	e.mustPull()
	// A quarantined file too.
	e.at(2026, 12, 25, 9)
	e.srv.serve(low.archive)
	if _, err := e.pull(); !errors.Is(err, backup.ErrRegression) {
		t.Fatalf("expected a regression to create quarantine/: %v", err)
	}
	check := func(path string, want os.FileMode) {
		t.Helper()
		info, err := os.Stat(path)
		if err != nil {
			t.Errorf("%s: %v", path, err)
			return
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("%s mode %o, want %o", path, got, want)
		}
	}
	root := filepath.Dir(e.dir)
	check(root, 0700) // created by the client
	check(e.dir, 0700)
	check(e.path("daily"), 0700)
	check(e.path("monthly"), 0700)
	check(e.path("quarantine"), 0700)
	check(e.path("daily", "luka-2026-12-24.tar"), 0600)
	check(e.path("monthly", "luka-2026-12.tar"), 0600)
	check(e.path("state.json"), 0600)
	check(e.path(".lock"), 0600)
	for _, n := range names(t, e.path("quarantine")) {
		check(e.path("quarantine", n), 0600)
	}
}

func TestPullCallsAckHook(t *testing.T) { // the seam for BK-T6 (R37.1); the network call is not tested here
	l := buildLedger(t, 1)
	e := newEnv(t, l)
	var got []backup.AckInfo
	o := e.opts()
	o.Machine = "laptop.home"
	o.Ack = func(ctx context.Context, a backup.AckInfo) error {
		if _, err := os.Stat(e.dailyPath()); err != nil {
			t.Errorf("Ack ran before the copy was in place: %v", err)
		}
		got = append(got, a)
		return nil
	}
	if _, err := backup.Pull(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Machine != "laptop.home" || got[0].SHA256 != l.sha || !got[0].VerifiedAt.Equal(e.now) {
		t.Fatalf("AckInfo = %+v", got)
	}
	// A nil hook is fine and a failing one does not fail the pull (R37.1b).
	e.at(2026, 12, 25, 9)
	o = e.opts()
	o.Ack = func(context.Context, backup.AckInfo) error { return errors.New("ack failed") }
	if _, err := backup.Pull(context.Background(), o); err != nil {
		t.Fatalf("a failing Ack failed the pull: %v", err)
	}
	e.at(2026, 12, 26, 9)
	if _, err := e.pull(); err != nil {
		t.Fatal(err)
	}
	// A rejected pull never acknowledges.
	e.at(2026, 12, 27, 9)
	e.srv.set(func(s *fakeServer) { s.hash = strings.Repeat("1", 64) })
	got = nil
	o = e.opts()
	o.Ack = func(ctx context.Context, a backup.AckInfo) error { got = append(got, a); return nil }
	if _, err := backup.Pull(context.Background(), o); err == nil || len(got) != 0 {
		t.Fatalf("rejected pull: err %v, acks %v", err, got)
	}
}

func TestMachineNameRules(t *testing.T) { // R37.0
	host := func(s string) func() (string, error) { return func() (string, error) { return s, nil } }
	long := strings.Repeat("a", 64)
	ok := []struct{ name, host, want string }{
		{"laptop", "ignored", "laptop"},
		{"Gaming-PC_2.local", "ignored", "Gaming-PC_2.local"},
		{long, "ignored", long},
		{"", "my-host", "my-host"},
		{"", "My Laptop", "My-Laptop"},
		{"", "a/b:c", "a-b-c"},
		{"", strings.Repeat("h", 100), strings.Repeat("h", 64)},
	}
	for _, c := range ok {
		got, err := backup.ResolveMachine(c.name, host(c.host))
		if err != nil || got != c.want {
			t.Errorf("ResolveMachine(%q, host %q) = %q, %v; want %q", c.name, c.host, got, err, c.want)
		}
	}
	bad := []string{long + "a", "has space", "slash/name", "semi;colon", "new\nline", "ünicode", "tab\t", "a,b", "quote\"", "ok\x00"}
	for _, name := range bad {
		if got, err := backup.ResolveMachine(name, host("fallback")); err == nil {
			t.Errorf("ResolveMachine(%q) = %q, want an error", name, got)
		}
	}
	if got, err := backup.ResolveMachine("", func() (string, error) { return "", errors.New("no host name") }); err == nil {
		t.Errorf("a host name error was accepted: %q", got)
	}
	if got, err := backup.ResolveMachine("", host("")); err == nil {
		t.Errorf("an empty host name was accepted: %q", got)
	}
	// Through Pull: an invalid --machine is refused before any request.
	l := buildLedger(t, 1)
	e := newEnv(t, l)
	o := e.opts()
	o.Machine = "bad name"
	if _, err := backup.Pull(context.Background(), o); err == nil {
		t.Fatal("Pull accepted an invalid machine name")
	}
	if e.srv.count() != 0 {
		t.Fatal("a request was made with an invalid machine name")
	}
}

func TestPullRefusesNewerFormat(t *testing.T) { // R35.10
	l := buildLedger(t, 1)
	cases := map[string]func(m map[string]any){
		"format above the client's": func(m map[string]any) { m["format"] = 4 },
		"format far above":          func(m map[string]any) { m["format"] = 99 },
		"schema above the client's": func(m map[string]any) { m["schema_version"] = l.version + 1 },
		"schema far above":          func(m map[string]any) { m["schema_version"] = l.version + 100 },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, l)
			e.seedDaily(l.archive, "2026-12-20")
			e.seedMonthly(l.archive, "2026-12")
			before := e.copies()
			e.srv.serve(withManifest(t, l.archive, mutate))
			res, err := e.pull()
			e.assertRejected(before, res, err)
			if !errors.Is(err, backup.ErrClientTooOld) || !strings.Contains(strings.ToLower(err.Error()), "too old") {
				t.Fatalf("error = %v, want one that says the client is too old", err)
			}
			s, _ := e.state()
			if !strings.Contains(strings.ToLower(s.LastFailure.Message), "too old") {
				t.Fatalf("state.json message = %q", s.LastFailure.Message)
			}
			if res.Quarantined {
				t.Error("a too-new archive must be refused, not quarantined")
			}
		})
	}
}

func TestRegressedArchiveQuarantined(t *testing.T) { // R35.11
	low, mid, high := ledgers(t)
	t.Run("quarantined, copies untouched, warning recorded", func(t *testing.T) {
		e := newEnv(t, high)
		e.mustPull() // 24 December, revision high
		e.at(2026, 12, 25, 9)
		e.srv.serve(low.archive)
		before := e.copies()
		res, err := e.pull()
		if !errors.Is(err, backup.ErrRegression) {
			t.Fatalf("error = %v, want ErrRegression", err)
		}
		if !res.Quarantined || res.Downloaded || res.Revision != low.revision {
			t.Fatalf("result = %+v", res)
		}
		if _, err := os.Stat(e.dailyPath()); err == nil {
			t.Fatal("the regressed archive was rotated in")
		}
		after := e.copies()
		qn := names(t, e.path("quarantine"))
		if len(qn) != 1 || !strings.HasPrefix(qn[0], "luka-2026-12-25") || !strings.HasSuffix(qn[0], ".tar") {
			t.Fatalf("quarantine/ = %v, want one luka-2026-12-25*.tar", qn)
		}
		if b, _ := os.ReadFile(e.path("quarantine", qn[0])); sum(b) != low.sha {
			t.Fatal("the quarantined file is not the downloaded archive")
		}
		for k, v := range before {
			if after[k] != v {
				t.Errorf("%s changed", k)
			}
		}
		if len(after) != len(before)+1 {
			t.Errorf("copies = %v", after)
		}
		s, ok := e.state()
		if !ok || s.LastFailure == nil || !strings.Contains(strings.ToLower(s.LastFailure.Message), "revision") {
			t.Fatalf("warning missing from state.json: %+v", s)
		}
		if s.LastGood == nil || s.LastGood.File != "luka-2026-12-24.tar" {
			t.Fatalf("last_good changed: %+v", s.LastGood)
		}
		e.assertClean()
	})
	t.Run("the 3 newest quarantined files are kept", func(t *testing.T) {
		e := newEnv(t, high)
		e.mustPull()
		e.srv.serve(low.archive)
		for d := 25; d <= 29; d++ { // five regressions on five days
			e.at(2026, 12, d, 9)
			if _, err := e.pull(); !errors.Is(err, backup.ErrRegression) {
				t.Fatalf("day %d: %v", d, err)
			}
		}
		qn := names(t, e.path("quarantine"))
		if len(qn) != 3 {
			t.Fatalf("quarantine/ = %v, want 3 files", qn)
		}
		for i, d := range []string{"27", "28", "29"} {
			if !strings.HasPrefix(qn[i], "luka-2026-12-"+d) {
				t.Fatalf("quarantine/ = %v, want the days 27, 28 and 29", qn)
			}
		}
	})
	t.Run("the same day twice does not pile up", func(t *testing.T) {
		e := newEnv(t, high)
		e.mustPull()
		e.srv.serve(low.archive)
		e.at(2026, 12, 25, 9)
		_, _ = e.pull()
		e.at(2026, 12, 25, 10) // the hourly retry
		_, err := e.pull()
		if !errors.Is(err, backup.ErrRegression) {
			t.Fatal(err)
		}
		if qn := names(t, e.path("quarantine")); len(qn) != 1 {
			t.Fatalf("quarantine/ = %v after a retry the same day", qn)
		}
	})
	t.Run("the guard reads the kept copies, not state.json", func(t *testing.T) {
		e := newEnv(t, high)
		e.mustPull()
		if err := os.Remove(e.path("state.json")); err != nil {
			t.Fatal(err)
		}
		e.at(2026, 12, 25, 9)
		e.srv.serve(mid.archive)
		if _, err := e.pull(); !errors.Is(err, backup.ErrRegression) {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("an equal or higher revision is not a regression", func(t *testing.T) {
		e := newEnv(t, mid)
		e.mustPull()
		e.at(2026, 12, 25, 9)
		if res := e.mustPull(); !res.Downloaded || res.Quarantined { // equal
			t.Fatalf("equal revision: %+v", res)
		}
		e.at(2026, 12, 26, 9)
		e.srv.serve(high.archive)
		if res := e.mustPull(); !res.Downloaded {
			t.Fatalf("higher revision: %+v", res)
		}
	})
	t.Run("the newest kept copy is the reference", func(t *testing.T) {
		// Old copies of a high revision must not matter once a newer, lower
		// copy exists; here the newest is mid, and low is below it.
		e := newEnv(t, mid)
		e.seedDaily(high.archive, "2026-12-01")
		e.seedDaily(mid.archive, "2026-12-10")
		e.srv.serve(low.archive)
		if _, err := e.pull(); !errors.Is(err, backup.ErrRegression) {
			t.Fatalf("below the newest copy: %v", err)
		}
		e2 := newEnv(t, mid)
		e2.seedDaily(low.archive, "2026-12-01")
		e2.seedDaily(high.archive, "2026-12-10") // newest by date is high: mid regresses
		e2.srv.serve(mid.archive)
		if _, err := e2.pull(); !errors.Is(err, backup.ErrRegression) {
			t.Fatalf("below the newest copy by date: %v", err)
		}
	})
}

func TestAcceptRegressionFlag(t *testing.T) { // R35.12
	low, mid, high := ledgers(t)
	e := newEnv(t, high)
	e.mustPull() // 24 December
	e.at(2026, 12, 25, 9)
	e.srv.serve(mid.archive)
	o := e.opts()
	o.AcceptRegression = true
	res, err := backup.Pull(context.Background(), o)
	if err != nil || !res.Downloaded || res.Quarantined || res.Revision != mid.revision {
		t.Fatalf("with the flag: %+v %v", res, err)
	}
	if b, _ := os.ReadFile(e.path("daily", "luka-2026-12-25.tar")); sum(b) != mid.sha {
		t.Fatal("the regressed archive was not rotated in")
	}
	if len(names(t, e.path("quarantine"))) != 0 {
		t.Fatal("something was quarantined despite the flag")
	}
	// The flag is not remembered: the next pull compares with the new newest copy.
	e.at(2026, 12, 26, 9)
	if res := e.mustPull(); !res.Downloaded { // mid again: equal, fine
		t.Fatalf("equal to the new reference: %+v", res)
	}
	e.at(2026, 12, 27, 9)
	e.srv.serve(low.archive)
	if _, err := e.pull(); !errors.Is(err, backup.ErrRegression) {
		t.Fatalf("without the flag a lower archive must be quarantined: %v", err)
	}
	// The flag changes nothing for the other checks.
	e.at(2026, 12, 28, 9)
	e.srv.set(func(s *fakeServer) { s.hash = strings.Repeat("2", 64) })
	o = e.opts()
	o.AcceptRegression = true
	if _, err := backup.Pull(context.Background(), o); err == nil {
		t.Fatal("the flag disabled the hash check")
	}
}
