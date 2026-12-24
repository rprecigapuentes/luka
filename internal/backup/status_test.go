package backup_test

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/rprecigapuentes/luka/internal/backup"
)

func statusOpts(dir string, now time.Time) backup.Options {
	return backup.Options{Dir: dir, Now: func() time.Time { return now }}
}

func TestStatusPrintsLastGood(t *testing.T) { // R36.5
	l := buildLedger(t, 1)
	e := newEnv(t, l)
	e.seedDaily(l.archive, "2026-12-18", "2026-12-20", "2026-12-19")
	e.seedMonthly(l.archive, "2026-11")
	writeFile(t, e.path("daily", "luka-2026-12-23.tar.bak"), []byte("x"), 0600)
	writeFile(t, e.path("daily", "notes.txt"), []byte("x"), 0600)
	writeFile(t, e.path("quarantine", "luka-2026-12-23.tar"), []byte("x"), 0600)
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	info, err := backup.Status(statusOpts(e.dir, now), 0)
	if err != nil {
		t.Fatal(err)
	}
	if !info.HasCopy || info.File != "luka-2026-12-20.tar" || info.Date.Format("2006-01-02") != "2026-12-20" {
		t.Fatalf("info = %+v", info)
	}
	if info.Age < 4*day || info.Age >= 5*day {
		t.Fatalf("age = %v, want 4 days and a few hours since 2026-12-20", info.Age)
	}
	// The result follows the clock's own zone for the date.
	west := time.FixedZone("UTC-5", -5*3600)
	late := time.Date(2026, 12, 24, 22, 0, 0, 0, west)
	info, err = backup.Status(statusOpts(e.dir, late), 0)
	if err != nil || info.Age < 4*day || info.Age >= 5*day {
		t.Fatalf("local clock: %+v %v", info, err)
	}
	// It reads files only: nothing is created or changed.
	if _, err := os.Stat(e.path("state.json")); err == nil {
		t.Error("Status created state.json")
	}
}

func TestStatusMaxAge(t *testing.T) { // R36.5b
	l := buildLedger(t, 1)
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	t.Run("older than the maximum", func(t *testing.T) {
		e := newEnv(t, l)
		e.seedDaily(l.archive, "2026-12-10")
		info, err := backup.Status(statusOpts(e.dir, now), 7*day)
		if !errors.Is(err, backup.ErrTooOld) {
			t.Fatalf("error = %v, want ErrTooOld", err)
		}
		if info.File != "luka-2026-12-10.tar" || !info.HasCopy || info.Age < 14*day {
			t.Fatalf("info must still describe the copy: %+v", info)
		}
	})
	t.Run("newer than the maximum", func(t *testing.T) {
		e := newEnv(t, l)
		e.seedDaily(l.archive, "2026-12-20")
		if _, err := backup.Status(statusOpts(e.dir, now), 7*day); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("no limit", func(t *testing.T) {
		e := newEnv(t, l)
		e.seedDaily(l.archive, "2025-01-01")
		if _, err := backup.Status(statusOpts(e.dir, now), 0); err != nil {
			t.Fatalf("no --max-age must not fail on an old copy: %v", err)
		}
	})
	t.Run("a new copy beside an old one", func(t *testing.T) {
		e := newEnv(t, l)
		e.seedDaily(l.archive, "2026-01-01", "2026-12-23")
		if _, err := backup.Status(statusOpts(e.dir, now), 7*day); err != nil {
			t.Fatalf("the newest copy counts, not the oldest: %v", err)
		}
	})
}

func TestStatusNoCopy(t *testing.T) { // R36.5c
	l := buildLedger(t, 1)
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	for name, setup := range map[string]func(e *env){
		"the directory does not exist": func(e *env) {},
		"an empty directory":           func(e *env) { _ = os.MkdirAll(e.dir, 0700) },
		"only foreign files": func(e *env) {
			writeFile(t, e.path("daily", "luka-2026-12-20.tar.bak"), []byte("x"), 0600)
			writeFile(t, e.path("daily", "notes.txt"), []byte("x"), 0600)
			writeFile(t, e.path("luka-2026-12-20.tar"), []byte("x"), 0600)
		},
		"only a quarantined file": func(e *env) {
			writeFile(t, e.path("quarantine", "luka-2026-12-20.tar"), l.archive, 0600)
		},
		"only a monthly file": func(e *env) { e.seedMonthly(l.archive, "2026-12") },
	} {
		for _, maxAge := range []time.Duration{0, 7 * day} {
			t.Run(name, func(t *testing.T) {
				e := newEnv(t, l)
				setup(e)
				info, err := backup.Status(statusOpts(e.dir, now), maxAge)
				if !errors.Is(err, backup.ErrNoCopy) || info.HasCopy || info.File != "" {
					t.Fatalf("info %+v, error %v; want ErrNoCopy", info, err)
				}
				if name == "the directory does not exist" {
					if _, err := os.Stat(e.dir); err == nil {
						t.Fatal("Status created the directory")
					}
				}
			})
		}
	}
}

func TestStatusIgnoresBadState(t *testing.T) { // Status reads file names; state.json only adds the last failure
	l := buildLedger(t, 1)
	e := newEnv(t, l)
	e.seedDaily(l.archive, "2026-12-20")
	writeFile(t, e.path("state.json"), []byte("{broken"), 0600)
	info, err := backup.Status(statusOpts(e.dir, time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)), 7*day)
	if err != nil || info.File != "luka-2026-12-20.tar" || info.LastFailure != nil {
		t.Fatalf("%+v %v", info, err)
	}
	if strings.Contains(strings.ToLower(errString(err)), "state") {
		t.Fatal("a corrupt state.json made Status fail")
	}
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
