package reminder_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/rprecigapuentes/luka/internal/service"
)

// R33.4
func TestPublishesDailyMessage(t *testing.T) {
	r := newRig(t)
	j := r.job()
	// Before the send time: nothing.
	r.set(at("06:59"))
	if err := r.tick(j); err != nil {
		t.Fatal(err)
	}
	r.wantRequests(0)
	r.set(at("07:00"))
	if err := r.tick(j); err != nil {
		t.Fatal(err)
	}
	r.wantRequests(1)
	body := r.requests()[0].Body
	for _, want := range []string{"rent", "phone", "gym", "salary"} {
		if !strings.Contains(body, want) {
			t.Fatalf("body lacks %q:\n%s", want, body)
		}
	}
	// One message a day: later ticks of the same day do nothing.
	r.set(at("07:01"))
	_ = r.tick(j)
	r.set(at("22:00"))
	_ = r.tick(j)
	r.wantRequests(1)
}

// R33.6
func TestStoresLastRunOn(t *testing.T) {
	r := newRig(t)
	if err := r.tick(r.job()); err != nil {
		t.Fatal(err)
	}
	r.wantRequests(1)
	st := r.state()
	if st.LastRunOn != today || st.AttemptDay != "" || st.Attempts != 0 || !st.NextAttemptAt.IsZero() {
		t.Fatalf("state after a send = %+v, want last_run_on %s and no attempt state", st, today)
	}
	// A success after earlier failures clears the attempt state.
	r2 := newRig(t)
	r2.status.Store(500)
	j := r2.job()
	_ = r2.tick(j)
	if r2.state().Attempts != 1 {
		t.Fatalf("state after a failure = %+v", r2.state())
	}
	r2.status.Store(200)
	r2.advance(reminderRetry)
	if err := r2.tick(j); err != nil {
		t.Fatal(err)
	}
	st = r2.state()
	if st.LastRunOn != today || st.AttemptDay != "" || st.Attempts != 0 || !st.NextAttemptAt.IsZero() {
		t.Fatalf("state after a late success = %+v", st)
	}
}

const reminderRetry = 15 * time.Minute

// R33.5, R33.6: nothing to report sends nothing and still handles the day.
func TestNothingToReportSendsNothing(t *testing.T) {
	r := newRig(t)
	r.src.data = &service.ReminderData{Today: today}
	j := r.job()
	if err := r.tick(j); err != nil {
		t.Fatal(err)
	}
	r.wantRequests(0)
	if st := r.state(); st.LastRunOn != today {
		t.Fatalf("last_run_on = %q, want %s (the day is handled)", st.LastRunOn, today)
	}
	// The day is handled: the source is not read again, not even after a restart.
	calls := r.src.callCount()
	r.advance(time.Hour)
	_ = r.tick(j)
	_ = r.tick(r.job())
	if r.src.callCount() != calls {
		t.Fatal("the source was read again on a handled day")
	}
	r.wantRequests(0)
}

// R33.6b
func TestNoResendAfterRestart(t *testing.T) {
	r := newRig(t)
	if err := r.tick(r.job()); err != nil {
		t.Fatal(err)
	}
	r.wantRequests(1)
	// Restart: the process is gone, the database file remains.
	r.reopenDB()
	r.src = &fakeSource{data: richData()}
	r.itemSrc = r.src
	r.advance(2 * time.Hour)
	if err := r.tick(r.job()); err != nil {
		t.Fatal(err)
	}
	r.wantRequests(1)
	if r.src.callCount() != 0 {
		t.Fatal("a restarted job read the items of an already handled day")
	}
}

// R33.6c
func TestCatchUpSendsOnce(t *testing.T) {
	r := newRig(t)
	r.set(at("15:10")) // the process starts well after 07:00
	j := r.job()
	if err := r.tick(j); err != nil {
		t.Fatal(err)
	}
	r.wantRequests(1)
	r.advance(time.Minute)
	_ = r.tick(j)
	_ = r.tick(r.job())
	r.wantRequests(1)
	// The next day it sends again, once.
	r.set(at("07:00").AddDate(0, 0, 1))
	_ = r.tick(j)
	_ = r.tick(j)
	r.wantRequests(2)
	if st := r.state(); st.LastRunOn != "2026-12-24" {
		t.Fatalf("last_run_on = %q", st.LastRunOn)
	}
}

// R33.7
func TestFailureLogged(t *testing.T) {
	t.Run("non-2xx answer", func(t *testing.T) {
		r := newRig(t)
		r.status.Store(503)
		_ = r.tick(r.job())
		r.wantRequests(1)
		logs := r.logs.String()
		if !strings.Contains(logs, "503") || (!strings.Contains(logs, `"level":"WARN"`) && !strings.Contains(logs, `"level":"ERROR"`)) {
			t.Fatalf("the 503 was not logged as a warning or error:\n%s", logs)
		}
	})
	t.Run("server unreachable", func(t *testing.T) {
		r := newRig(t)
		r.srv.Close()
		_ = r.tick(r.job())
		logs := r.logs.String()
		if !strings.Contains(logs, `"level":"WARN"`) && !strings.Contains(logs, `"level":"ERROR"`) {
			t.Fatalf("the failed publish was not logged:\n%s", logs)
		}
	})
	t.Run("2xx other than 200 is success", func(t *testing.T) {
		r := newRig(t)
		r.status.Store(202)
		_ = r.tick(r.job())
		if st := r.state(); st.LastRunOn != today {
			t.Fatalf("a 202 left the day unhandled: %+v", st)
		}
	})
}

// R33.7e
func TestFailureLeavesDayUnhandled(t *testing.T) {
	for _, st := range []int{500, 401, 429, 302} {
		r := newRig(t)
		r.status.Store(int32(st))
		_ = r.tick(r.job())
		r.wantRequests(1)
		if got := r.state(); got.LastRunOn == today {
			t.Fatalf("status %d marked the day handled", st)
		}
	}
	// An unreachable server too.
	r := newRig(t)
	r.srv.Close()
	_ = r.tick(r.job())
	if got := r.state(); got.LastRunOn == today {
		t.Fatal("an unreachable server marked the day handled")
	}
}

// R33.7f
func TestFailureStoresAttemptState(t *testing.T) {
	r := newRig(t)
	r.status.Store(500)
	j := r.job()
	first := r.nowFn()
	_ = r.tick(j)
	st := r.state()
	if st.AttemptDay != today || st.Attempts != 1 || !st.NextAttemptAt.Equal(first.Add(15*time.Minute)) || st.LastRunOn == today {
		t.Fatalf("after one failure: %+v, want attempt_day %s, attempts 1, next_attempt_at %s", st, today, first.Add(15*time.Minute))
	}
	r.advance(17 * time.Minute)
	second := r.nowFn()
	_ = r.tick(j)
	st = r.state()
	if st.Attempts != 2 || !st.NextAttemptAt.Equal(second.Add(15*time.Minute)) {
		t.Fatalf("after two failures: %+v, want attempts 2, next_attempt_at %s", st, second.Add(15*time.Minute))
	}
}

// R33.7g
func TestNoRetryBeforeNextAttempt(t *testing.T) {
	r := newRig(t)
	r.status.Store(500)
	j := r.job()
	_ = r.tick(j)
	r.wantRequests(1)
	for _, d := range []time.Duration{time.Minute, 7 * time.Minute, 14*time.Minute + 59*time.Second} {
		r.set(at("07:30").Add(d))
		_ = r.tick(j)
		r.wantRequests(1)
	}
	r.set(at("07:30").Add(15 * time.Minute))
	_ = r.tick(j)
	r.wantRequests(2)
}

// R33.7h
func TestAttemptCapPerDay(t *testing.T) {
	r := newRig(t)
	r.status.Store(500)
	j := r.job()
	for i := 0; i < 20; i++ {
		_ = r.tick(j)
		r.advance(15 * time.Minute)
	}
	r.wantRequests(4)
	st := r.state()
	if st.Attempts != 4 || st.LastRunOn == today {
		t.Fatalf("state after the cap = %+v", st)
	}
	// Even a server that has recovered gets no fifth attempt that day.
	r.status.Store(200)
	r.set(at("23:50"))
	_ = r.tick(j)
	r.wantRequests(4)
}

// R33.7c: a restart neither publishes within 15 minutes of a failure nor
// resets the daily limit.
func TestRetryBoundSurvivesRestart(t *testing.T) {
	r := newRig(t)
	r.status.Store(500)
	_ = r.tick(r.job())
	r.wantRequests(1)
	// Restarted one minute later: still inside the 15 minutes.
	r.advance(time.Minute)
	_ = r.tick(r.job())
	r.wantRequests(1)
	// Every tick is a restart (new job over the same state, DB reopened): the
	// cap of four still holds across them.
	for i := 0; i < 12; i++ {
		r.advance(15 * time.Minute)
		r.reopenDB()
		_ = r.tick(r.job())
	}
	r.wantRequests(4)
}

// R33.7d
func TestAttemptsResetNextDay(t *testing.T) {
	r := newRig(t)
	r.status.Store(500)
	j := r.job()
	for i := 0; i < 8; i++ {
		_ = r.tick(j)
		r.advance(15 * time.Minute)
	}
	r.wantRequests(4)
	// The next morning the count starts again: a failure there is attempt 1.
	r.set(at("07:05").AddDate(0, 0, 1))
	_ = r.tick(j)
	r.wantRequests(5)
	st := r.state()
	if st.AttemptDay != "2026-12-24" || st.Attempts != 1 {
		t.Fatalf("state on the new day = %+v, want attempt_day 2026-12-24, attempts 1", st)
	}
	// ... and four more attempts are allowed that day.
	for i := 0; i < 10; i++ {
		r.advance(15 * time.Minute)
		_ = r.tick(j)
	}
	r.wantRequests(8)
}

// A source that fails counts as a failed attempt, so a broken source is not
// read every minute for the whole day.
func TestSourceErrorCountsAsAttempt(t *testing.T) {
	r := newRig(t)
	r.src.err = errors.New("db is down")
	j := r.job()
	_ = r.tick(j)
	r.wantRequests(0)
	st := r.state()
	if st.Attempts != 1 || st.AttemptDay != today || st.LastRunOn == today || !st.NextAttemptAt.Equal(r.nowFn().Add(15*time.Minute)) {
		t.Fatalf("state after a source failure = %+v", st)
	}
	r.advance(time.Minute)
	_ = r.tick(j)
	if r.src.callCount() != 1 {
		t.Fatalf("the source was read %d times within 15 minutes of its failure", r.src.callCount())
	}
	// Recovers: the message goes out.
	r.src.err = nil
	r.advance(15 * time.Minute)
	if err := r.tick(j); err != nil {
		t.Fatal(err)
	}
	r.wantRequests(1)
}

// R33.7b
func TestFailureNeverStopsServe(t *testing.T) {
	t.Run("a panic in the source is recovered by Tick", func(t *testing.T) {
		r := newRig(t)
		r.src.panics = 1
		j := r.job()
		func() {
			defer func() {
				if p := recover(); p != nil {
					t.Fatalf("Tick let a panic escape: %v", p)
				}
			}()
			if err := r.tick(j); err == nil {
				t.Fatal("Tick returned nil after a panic in the source")
			}
		}()
		// The job still works afterwards.
		r.advance(15 * time.Minute)
		if err := r.tick(j); err != nil {
			t.Fatalf("Tick after the panic: %v", err)
		}
		r.wantRequests(1)
	})

	t.Run("Run survives panics and errors and stops with its context", func(t *testing.T) {
		r := newRig(t)
		r.cfg.Interval = 5 * time.Millisecond
		r.src.panics = 2
		j := r.job()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan struct{})
		go func() {
			defer close(done)
			j.Run(ctx)
		}()
		// The first two ticks panic. The loop keeps going; the clock moves past
		// the retry delay so the next tick may publish.
		deadline := time.Now().Add(5 * time.Second)
		for len(r.requests()) == 0 && time.Now().Before(deadline) {
			r.advance(reminderRetry)
			time.Sleep(5 * time.Millisecond)
		}
		if len(r.requests()) == 0 {
			t.Fatal("Run never published after two panics")
		}
		select {
		case <-done:
			t.Fatal("Run returned before its context was cancelled")
		default:
		}
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("Run did not return after cancellation")
		}
	})

	t.Run("a hanging server is cut by the client timeout", func(t *testing.T) {
		r := newRig(t)
		r.hang.Store(true)
		r.client.Timeout = 100 * time.Millisecond
		j := r.job()
		start := time.Now()
		_ = r.tick(j)
		if took := time.Since(start); took > 3*time.Second {
			t.Fatalf("Tick took %v with a hanging server", took)
		}
		if st := r.state(); st.Attempts != 1 || st.LastRunOn == today {
			t.Fatalf("state after a timeout = %+v", st)
		}
	})

	t.Run("a closed server", func(t *testing.T) {
		r := newRig(t)
		r.srv.Close()
		if err := r.tick(r.job()); err != nil {
			t.Fatalf("a publish failure is logged, not returned: %v", err)
		}
	})
}

// R33.11: the job reads the ledger and writes nothing but reminder_state.
func TestReminderWritesNoTransactions(t *testing.T) {
	r := newRig(t)
	svc := r.realService()
	r.bill(svc, "rent", today, "1200000", false)
	r.bill(svc, "salary", "2026-12-20", "4500000", true)
	r.bill(svc, "gym", "2026-12-25", "80000", false)
	before := dumpExcept(t, r.dbPath, "reminder_state")
	if err := r.tick(r.job()); err != nil {
		t.Fatal(err)
	}
	r.wantRequests(1)
	if after := dumpExcept(t, r.dbPath, "reminder_state"); after != before {
		t.Fatalf("the reminder changed the ledger or the obligations:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	if n := countRows(t, r.dbPath, "transactions"); n != 0 {
		t.Fatalf("%d transactions after a reminder", n)
	}
}

// R33.12: every request goes to the loopback fake server; the guard that the
// tests use refuses anything else, and every recorded request is loopback.
func TestFakeServerOnly(t *testing.T) {
	g := newGuard()
	req, _ := newRequest("https://ntfy.sh/anything")
	if _, err := g.RoundTrip(req); err == nil {
		t.Fatal("the test transport let a non-loopback host through")
	}
	if len(g.violations) != 1 {
		t.Fatalf("violations = %v", g.violations)
	}
	r := newRig(t)
	if !strings.HasPrefix(r.srv.URL, "http://127.0.0.1:") {
		t.Fatalf("fake server at %s", r.srv.URL)
	}
	_ = r.tick(r.job())
	r.wantRequests(1)
	if len(r.guard.violations) != 0 {
		t.Fatalf("the job dialed %v", r.guard.violations)
	}
}
