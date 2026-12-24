package reminder_test

import (
	"strings"
	"testing"

	"github.com/rprecigapuentes/luka/internal/reminder"
)

// R33.1
func TestEnabledWithBothVars(t *testing.T) {
	logger, _ := newLogger()
	cfg, ok := reminder.ConfigFromEnv(env(map[string]string{
		"LUKA_NTFY_URL": "https://ntfy.example.com/luka-topic", "LUKA_NTFY_TOKEN": token}), cot, logger)
	if !ok {
		t.Fatal("reminders are off with both variables set")
	}
	if cfg.URL != "https://ntfy.example.com/luka-topic" || cfg.Token != token || cfg.At != "07:00" || cfg.Location != cot {
		t.Fatalf("cfg = %+v", cfg)
	}
}

// R33.2: with either variable unset (or empty) the config is off and a job
// built from it sends nothing.
func TestDisabledSendsNothing(t *testing.T) {
	for name, vars := range map[string]map[string]string{
		"no url":      {"LUKA_NTFY_TOKEN": token},
		"no token":    {"LUKA_NTFY_URL": "https://ntfy.example.com/t"},
		"neither":     {},
		"empty url":   {"LUKA_NTFY_URL": "", "LUKA_NTFY_TOKEN": token},
		"empty token": {"LUKA_NTFY_URL": "https://ntfy.example.com/t", "LUKA_NTFY_TOKEN": ""},
	} {
		t.Run(name, func(t *testing.T) {
			logger, _ := newLogger()
			if _, ok := reminder.ConfigFromEnv(env(vars), cot, logger); ok {
				t.Fatal("reminders are on")
			}
		})
	}
	// Even a job somebody builds from the zero Config sends nothing.
	r := newRig(t)
	r.cfg = reminder.Config{Location: cot}
	_ = r.tick(r.job())
	r.wantRequests(0)
}

// R33.2b: one log record, at startup, saying reminders are off and why.
func TestDisabledLogsOnce(t *testing.T) {
	for name, tc := range map[string]struct {
		vars map[string]string
		want string
	}{
		"no token": {map[string]string{"LUKA_NTFY_URL": "https://ntfy.example.com/secret-topic"}, "LUKA_NTFY_TOKEN"},
		"no url":   {map[string]string{"LUKA_NTFY_TOKEN": token}, "LUKA_NTFY_URL"},
		"neither":  {map[string]string{}, "LUKA_NTFY_"},
	} {
		t.Run(name, func(t *testing.T) {
			logger, buf := newLogger()
			if _, ok := reminder.ConfigFromEnv(env(tc.vars), cot, logger); ok {
				t.Fatal("reminders are on")
			}
			lines := buf.lines()
			if len(lines) != 1 {
				t.Fatalf("%d log records, want exactly 1:\n%s", len(lines), buf.String())
			}
			l := lines[0]
			if !strings.Contains(strings.ToLower(l), "reminder") || !strings.Contains(l, tc.want) {
				t.Fatalf("log %q does not say reminders are off because of %s", l, tc.want)
			}
			if strings.Contains(l, token) || strings.Contains(l, "secret-topic") {
				t.Fatalf("log leaks the token or the topic: %s", l)
			}
		})
	}
}

// R33.2c: not https (loopback excepted) or unparsable: off, one log, no panic.
func TestNonHTTPSURLRefused(t *testing.T) {
	for _, u := range []string{
		"http://ntfy.example.com/secret-topic",
		"http://192.168.1.5/secret-topic",
		"ftp://ntfy.example.com/secret-topic",
		"ntfy.example.com/secret-topic",
		"://secret-topic",
		"https:///secret-topic",
		"https://bad host/secret-topic",
	} {
		t.Run(u, func(t *testing.T) {
			logger, buf := newLogger()
			if _, ok := reminder.ConfigFromEnv(env(map[string]string{"LUKA_NTFY_URL": u, "LUKA_NTFY_TOKEN": token}), cot, logger); ok {
				t.Fatalf("reminders are on for %q", u)
			}
			lines := buf.lines()
			if len(lines) != 1 {
				t.Fatalf("%d log records, want exactly 1:\n%s", len(lines), buf.String())
			}
			if strings.Contains(lines[0], token) || strings.Contains(lines[0], "secret-topic") {
				t.Fatalf("log leaks the token or the topic path: %s", lines[0])
			}
			if !strings.Contains(lines[0], "LUKA_NTFY_URL") {
				t.Fatalf("log does not name LUKA_NTFY_URL: %s", lines[0])
			}
		})
	}
	// Loopback hosts may use plain http.
	for _, u := range []string{"http://127.0.0.1:8080/t", "http://localhost:8080/t", "http://[::1]:8080/t", "https://ntfy.example.com/t"} {
		logger, _ := newLogger()
		if _, ok := reminder.ConfigFromEnv(env(map[string]string{"LUKA_NTFY_URL": u, "LUKA_NTFY_TOKEN": token}), cot, logger); !ok {
			t.Fatalf("reminders are off for %q", u)
		}
	}
}

// R33.3: LUKA_REMINDER_TIME, default 07:00, in the service location.
func TestSendTimeConfig(t *testing.T) {
	base := map[string]string{"LUKA_NTFY_URL": "https://ntfy.example.com/t", "LUKA_NTFY_TOKEN": token}
	for _, tc := range []struct{ set, want string }{{"", "07:00"}, {"06:30", "06:30"}, {"00:00", "00:00"}, {"23:59", "23:59"}} {
		vars := map[string]string{"LUKA_REMINDER_TIME": tc.set}
		for k, v := range base {
			vars[k] = v
		}
		logger, _ := newLogger()
		cfg, ok := reminder.ConfigFromEnv(env(vars), cot, logger)
		if !ok || cfg.At != tc.want || cfg.Location != cot {
			t.Fatalf("LUKA_REMINDER_TIME=%q: ok %v, cfg %+v, want At %s in the given location", tc.set, ok, cfg, tc.want)
		}
	}

	// The job honors it: nothing at 06:29 local, one message at 06:30.
	r := newRig(t)
	r.cfg.At = "06:30"
	j := r.job()
	r.set(at("06:29"))
	if err := r.tick(j); err != nil {
		t.Fatalf("Tick before the send time: %v", err)
	}
	r.wantRequests(0)
	if r.src.callCount() != 0 {
		t.Fatal("the source was read before the send time")
	}
	r.set(at("06:30"))
	if err := r.tick(j); err != nil {
		t.Fatalf("Tick at the send time: %v", err)
	}
	r.wantRequests(1)
}

// R33.3b
func TestMalformedTimeKeepsServing(t *testing.T) {
	for _, bad := range []string{"7am", "25:00", "07:60", "0700", "7:5", "07:00:00", "noon", "-1:00"} {
		t.Run(bad, func(t *testing.T) {
			logger, buf := newLogger()
			vars := map[string]string{"LUKA_NTFY_URL": "https://ntfy.example.com/t", "LUKA_NTFY_TOKEN": token, "LUKA_REMINDER_TIME": bad}
			if _, ok := reminder.ConfigFromEnv(env(vars), cot, logger); ok {
				t.Fatalf("reminders are on with LUKA_REMINDER_TIME=%q", bad)
			}
			lines := buf.lines()
			if len(lines) != 1 || !strings.Contains(lines[0], "LUKA_REMINDER_TIME") || !strings.Contains(lines[0], `"level":"ERROR"`) {
				t.Fatalf("want one ERROR record naming LUKA_REMINDER_TIME, got:\n%s", buf.String())
			}
			if strings.Contains(lines[0], token) {
				t.Fatalf("log leaks the token: %s", lines[0])
			}
		})
	}
}
