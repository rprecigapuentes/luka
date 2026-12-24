package backup_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rprecigapuentes/luka/internal/backup"
)

func dates(year int, month time.Month, from, to int) []string {
	var out []string
	for d := from; d <= to; d++ {
		out = append(out, fmt.Sprintf("%04d-%02d-%02d", year, int(month), d))
	}
	return out
}

func dailyNames(t *testing.T, e *env) []string {
	t.Helper()
	var out []string
	for _, n := range names(t, e.path("daily")) {
		if strings.HasPrefix(n, "luka-") && strings.HasSuffix(n, ".tar") {
			out = append(out, strings.TrimSuffix(strings.TrimPrefix(n, "luka-"), ".tar"))
		}
	}
	return out
}

func TestRetentionDaily(t *testing.T) { // R36.1
	l := buildLedger(t, 1)
	e := newEnv(t, l)
	for d := 1; d <= 16; d++ {
		e.at(2026, 12, d, 9)
		if res := e.mustPull(); !res.Downloaded {
			t.Fatalf("day %d: %+v", d, res)
		}
		want := d
		if want > 14 {
			want = 14
		}
		if got := dailyNames(t, e); len(got) != want {
			t.Fatalf("after day %d: %d dailies %v, want %d", d, len(got), got, want)
		}
	}
	got := dailyNames(t, e)
	want := dates(2026, 12, 3, 16)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("dailies = %v, want the 14 newest %v", got, want)
	}
	if backup.DailyKept != 14 || backup.MonthlyKept != 6 || backup.QuarantineKept != 3 {
		t.Fatal("retention constants differ from the spec")
	}
}

func TestMonthlyCopyCreated(t *testing.T) { // R36.2
	low, mid, _ := ledgers(t)
	e := newEnv(t, low)
	e.mustPull() // 24 December: the first copy of December
	monthly := e.path("monthly", "luka-2026-12.tar")
	b, err := os.ReadFile(monthly)
	if err != nil || sum(b) != low.sha {
		t.Fatalf("monthly copy: %v", err)
	}
	if info, _ := os.Stat(monthly); info.Mode().Perm() != 0600 {
		t.Errorf("monthly copy mode %v", info.Mode().Perm())
	}
	// Later copies of the same month do not replace it.
	e.at(2026, 12, 25, 9)
	e.srv.serve(mid.archive)
	e.mustPull()
	if b, _ := os.ReadFile(monthly); sum(b) != low.sha {
		t.Fatal("the monthly copy was replaced by a later copy of the same month")
	}
	if b, _ := os.ReadFile(e.path("daily", "luka-2026-12-25.tar")); sum(b) != mid.sha {
		t.Fatal("the daily copy of the 25th is wrong")
	}
	// The first copy of the next month creates the next monthly file.
	e.at(2027, 1, 3, 9)
	e.mustPull()
	if b, err := os.ReadFile(e.path("monthly", "luka-2027-01.tar")); err != nil || sum(b) != mid.sha {
		t.Fatalf("january copy: %v", err)
	}
	if got := names(t, e.path("monthly")); strings.Join(got, ",") != "luka-2026-12.tar,luka-2027-01.tar" {
		t.Fatalf("monthly/ = %v", got)
	}
	e.assertClean()

	t.Run("when linking is impossible the copy goes through a temporary file", func(t *testing.T) {
		e := newEnv(t, low)
		rec := &recorder{e: e}
		o := e.opts()
		o.Hooks = rec.hooks()
		o.Hooks.Link = func(oldp, newp string) error {
			rec.add("link", oldp, newp)
			return &os.LinkError{Op: "link", Old: oldp, New: newp, Err: errors.New("cross-device link")}
		}
		if _, err := backup.Pull(context.Background(), o); err != nil {
			t.Fatal(err)
		}
		if rec.index("link", "", "monthly/luka-2026-12.tar") < 0 {
			t.Fatalf("no link was attempted into monthly/: %s", rec)
		}
		m := e.path("monthly", "luka-2026-12.tar")
		b, err := os.ReadFile(m)
		if err != nil || sum(b) != low.sha {
			t.Fatalf("fallback copy: %v", err)
		}
		d, _ := os.Stat(e.dailyPath())
		mi, _ := os.Stat(m)
		if os.SameFile(d, mi) {
			t.Error("the monthly copy is the same file as the daily one although linking failed")
		}
		if mi.Mode().Perm() != 0600 {
			t.Errorf("fallback copy mode %v", mi.Mode().Perm())
		}
		if rec.index("rename", "", "monthly/luka-2026-12.tar") < 0 {
			t.Errorf("the fallback copy was not renamed into place: %s", rec)
		}
		if got := names(t, e.path("monthly")); len(got) != 1 {
			t.Errorf("monthly/ = %v", got)
		}
		e.assertClean()
	})
}

func TestRetentionMonthly(t *testing.T) { // R36.2b
	l := buildLedger(t, 1)
	e := newEnv(t, l)
	e.seedMonthly(l.archive, "2026-06", "2026-07", "2026-08", "2026-09", "2026-10", "2026-11")
	e.mustPull() // creates 2026-12: seven files, the oldest goes
	got := names(t, e.path("monthly"))
	want := []string{"luka-2026-07.tar", "luka-2026-08.tar", "luka-2026-09.tar", "luka-2026-10.tar", "luka-2026-11.tar", "luka-2026-12.tar"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("monthly/ = %v, want %v", got, want)
	}
	// A second copy in the same month changes nothing.
	e.at(2026, 12, 25, 9)
	e.mustPull()
	if got2 := names(t, e.path("monthly")); strings.Join(got2, ",") != strings.Join(want, ",") {
		t.Fatalf("monthly/ = %v", got2)
	}
}

func TestRetentionAfterNewCopy(t *testing.T) { // R36.3
	l := buildLedger(t, 1)
	t.Run("old copies go only after the new one is in place", func(t *testing.T) {
		e := newEnv(t, l)
		e.seedDaily(l.archive, dates(2026, 12, 6, 19)...)
		e.seedMonthly(l.archive, "2026-06", "2026-07", "2026-08", "2026-09", "2026-10", "2026-11")
		rec := &recorder{e: e}
		o := e.opts()
		o.Hooks = rec.hooks()
		remover := o.Hooks.Remove
		removed := 0
		o.Hooks.Remove = func(p string) error {
			removed++
			if b, err := os.ReadFile(e.dailyPath()); err != nil || sum(b) != l.sha {
				t.Errorf("deleting %s before the new daily copy was complete (err %v)", p, err)
			}
			if b, err := os.ReadFile(e.path("monthly", "luka-2026-12.tar")); err != nil || sum(b) != l.sha {
				t.Errorf("deleting %s before the new monthly copy was complete (err %v)", p, err)
			}
			return remover(p)
		}
		if _, err := backup.Pull(context.Background(), o); err != nil {
			t.Fatal(err)
		}
		if removed != 2 {
			t.Fatalf("removed %d files, want 2 (%s)", removed, rec)
		}
	})
	t.Run("a failed pull deletes nothing", func(t *testing.T) {
		for _, fail := range []string{"hash", "status", "verify", "before rename"} {
			e := newEnv(t, l)
			e.seedDaily(l.archive, dates(2026, 12, 6, 19)...)
			e.seedMonthly(l.archive, "2026-06", "2026-07", "2026-08", "2026-09", "2026-10", "2026-11")
			before := e.copies()
			o := e.opts()
			o.Hooks.Remove = func(p string) error { t.Errorf("%s: %s deleted", fail, p); return nil }
			switch fail {
			case "hash":
				e.srv.set(func(s *fakeServer) { s.hash = strings.Repeat("3", 64) })
			case "status":
				e.srv.set(func(s *fakeServer) { s.status = 500 })
			case "before rename":
				o.Hooks.BeforeRename = func(string) error { return errors.New("synthetic") }
			}
			if fail == "verify" {
				// Corrupt the table data after the checksums so the import fails.
				es := parseEntries(t, l.archive)
				es[find(es, "accounts.json")].body = []byte("not json")
				e.srv.serve(buildTar(t, resum(t, es)))
			}
			if _, err := backup.Pull(context.Background(), o); err == nil {
				t.Fatalf("%s: Pull succeeded", fail)
			}
			sameCopies(t, before, e.copies())
		}
	})
}

func TestRetentionCountsFilesNotDays(t *testing.T) { // R36.4
	l := buildLedger(t, 1)
	t.Run("a long absence keeps the old copies", func(t *testing.T) {
		e := newEnv(t, l)
		e.seedDaily(l.archive, "2026-09-01", "2026-09-02", "2026-09-03")
		e.seedMonthly(l.archive, "2026-07", "2026-08", "2026-09")
		e.mustPull() // 24 December, months after the last copy
		got := dailyNames(t, e)
		if strings.Join(got, ",") != "2026-09-01,2026-09-02,2026-09-03,2026-12-24" {
			t.Fatalf("dailies = %v, copies older than 14 days were deleted", got)
		}
		if got := names(t, e.path("monthly")); len(got) != 4 {
			t.Fatalf("monthly/ = %v", got)
		}
	})
	t.Run("14 sparse copies spread over a year all stay, the 15th pushes out the oldest", func(t *testing.T) {
		e := newEnv(t, l)
		var seeded []string
		for m := 1; m <= 12; m++ {
			seeded = append(seeded, fmt.Sprintf("2026-%02d-15", m))
		}
		seeded = append(seeded, "2026-12-01", "2026-12-02")
		e.seedDaily(l.archive, seeded...)
		e.mustPull()
		got := dailyNames(t, e)
		if len(got) != 14 || got[0] != "2026-02-15" || got[len(got)-1] != "2026-12-24" {
			t.Fatalf("dailies = %v", got)
		}
	})
}

func TestRotationIgnoresForeignFiles(t *testing.T) { // R36.7
	l := buildLedger(t, 1)
	e := newEnv(t, l)
	e.seedDaily(l.archive, dates(2026, 12, 6, 19)...)
	e.seedMonthly(l.archive, "2026-06", "2026-07", "2026-08", "2026-09", "2026-10", "2026-11")
	foreign := map[string]string{
		"notes.txt":                           "mine",
		"luka-2026-11-01.tar":                 "top level, not in daily/",
		"daily/luka-2026-11-01.tar.bak":       "older than every copy",
		"daily/luka-2026-12-01.tar.part":      "partial",
		"daily/LUKA-2026-11-02.TAR":           "upper case",
		"daily/luka-26-11-03.tar":             "short year",
		"daily/luka-2026-11-0x.tar":           "not a date",
		"daily/luka-2026-12-24.tar.old":       "same day, other suffix",
		"daily/readme":                        "text",
		"daily/.hidden":                       "hidden",
		"monthly/luka-2026-01.tar.bak":        "older than every monthly",
		"monthly/luka-2026-12-24.tar":         "a daily name in monthly/",
		"monthly/notes.txt":                   "mine",
		"quarantine/keep-me.txt":              "mine",
		"daily/luka-2026-12-24.tar.bak-extra": "x",
	}
	for name, content := range foreign {
		writeFile(t, e.path(filepath.FromSlash(name)), []byte(content), 0640)
	}
	e.mustPull()
	for name, content := range foreign {
		b, err := os.ReadFile(e.path(filepath.FromSlash(name)))
		if err != nil || string(b) != content {
			t.Errorf("foreign file %s was touched: %v", name, err)
		}
		if info, _ := os.Stat(e.path(filepath.FromSlash(name))); info != nil && info.Mode().Perm() != 0640 {
			t.Errorf("foreign file %s mode changed to %v", name, info.Mode().Perm())
		}
	}
	got := dailyNames(t, e)
	if len(got) != 14 || got[0] != "2026-12-07" || got[13] != "2026-12-24" {
		// dailyNames also lists foreign names that happen to end in .tar; filter by the exact pattern.
		var exact []string
		for _, d := range got {
			if len(d) == len("2026-12-07") && d[4] == '-' && d[7] == '-' && !strings.ContainsAny(d, "xX") {
				exact = append(exact, d)
			}
		}
		if len(exact) != 14 || exact[0] != "2026-12-07" || exact[13] != "2026-12-24" {
			t.Fatalf("dailies = %v", exact)
		}
	}
	monthly := names(t, e.path("monthly"))
	for _, want := range []string{"luka-2026-07.tar", "luka-2026-12.tar"} {
		if !contains(monthly, want) {
			t.Errorf("monthly/ lacks %s: %v", want, monthly)
		}
	}
	if contains(monthly, "luka-2026-06.tar") {
		t.Errorf("the oldest monthly copy was not rotated out: %v", monthly)
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func TestStateFileGood(t *testing.T) { // R36.6
	l := buildLedger(t, 2)
	e := newEnv(t, l)
	if _, ok := e.state(); ok {
		t.Fatal("state.json exists before the first pull")
	}
	e.mustPull()
	s, ok := e.state()
	if !ok || s.LastGood == nil {
		t.Fatalf("state.json = %+v ok=%v", s, ok)
	}
	if got, err := time.Parse(time.RFC3339, s.LastGood.Time); err != nil || !got.Equal(e.now) {
		t.Fatalf("last_good.time = %q, want %s", s.LastGood.Time, e.now.Format(time.RFC3339))
	}
	if s.LastGood.File != "luka-2026-12-24.tar" || s.LastGood.Revision != l.revision || s.LastGood.SHA256 != l.sha {
		t.Fatalf("last_good = %+v", s.LastGood)
	}
	if s.LastFailure != nil {
		t.Fatalf("a failure recorded after a clean first pull: %+v", s.LastFailure)
	}
	info, err := os.Stat(e.path("state.json"))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("state.json: %v %v", info, err)
	}
	// A later good pull moves last_good.
	e.at(2026, 12, 26, 18)
	e.mustPull()
	s, _ = e.state()
	if s.LastGood.File != "luka-2026-12-26.tar" {
		t.Fatalf("last_good = %+v", s.LastGood)
	}
	if got, _ := time.Parse(time.RFC3339, s.LastGood.Time); !got.Equal(e.now) {
		t.Fatalf("last_good.time = %s", s.LastGood.Time)
	}
	// Skipping does not rewrite the good copy's record into something else.
	e.at(2026, 12, 26, 23)
	e.mustPull()
	s, _ = e.state()
	if s.LastGood.File != "luka-2026-12-26.tar" {
		t.Fatalf("after a skip: %+v", s.LastGood)
	}
	e.assertClean()
}

func TestStateFileFailure(t *testing.T) { // R36.6b
	l := buildLedger(t, 2)
	e := newEnv(t, l)
	e.mustPull() // 24 December
	good, _ := e.state()
	e.at(2026, 12, 25, 10)
	e.srv.set(func(s *fakeServer) { s.status = 503 })
	if _, err := e.pull(); err == nil {
		t.Fatal("expected a failure")
	}
	s, _ := e.state()
	if s.LastFailure == nil || !strings.Contains(s.LastFailure.Message, "503") {
		t.Fatalf("last_failure = %+v", s.LastFailure)
	}
	if got, err := time.Parse(time.RFC3339, s.LastFailure.Time); err != nil || !got.Equal(e.now) {
		t.Fatalf("last_failure.time = %q", s.LastFailure.Time)
	}
	if s.LastGood == nil || *s.LastGood != *good.LastGood {
		t.Fatalf("a failure changed last_good: %+v -> %+v", good.LastGood, s.LastGood)
	}
	// The latest failure replaces the previous one.
	e.at(2026, 12, 25, 11)
	e.srv.set(func(s *fakeServer) { s.status = 429 })
	_, _ = e.pull()
	s, _ = e.state()
	if !strings.Contains(s.LastFailure.Message, "429") {
		t.Fatalf("last_failure = %+v", s.LastFailure)
	}
	// Status reports it.
	info, _ := backup.Status(backup.Options{Dir: e.dir, Now: func() time.Time { return e.now }}, 0)
	if info.LastFailure == nil || !strings.Contains(info.LastFailure.Message, "429") || !info.LastFailure.Time.Equal(e.now) {
		t.Fatalf("Status.LastFailure = %+v", info.LastFailure)
	}
	// A corrupt state.json does not stop the next pull, and is replaced by a valid one.
	if err := os.WriteFile(e.path("state.json"), []byte("{not json"), 0600); err != nil {
		t.Fatal(err)
	}
	e.at(2026, 12, 26, 9)
	e.srv.set(func(s *fakeServer) { s.status = 0 })
	if res := e.mustPull(); !res.Downloaded {
		t.Fatalf("%+v", res)
	}
	if s, ok := e.state(); !ok || s.LastGood == nil || s.LastGood.File != "luka-2026-12-26.tar" {
		t.Fatalf("state.json after recovery: %+v", s)
	}
}
