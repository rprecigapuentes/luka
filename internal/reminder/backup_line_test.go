package reminder_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/rprecigapuentes/luka/internal/reminder"
	"github.com/rprecigapuentes/luka/internal/service"
	"github.com/rprecigapuentes/luka/internal/store"
)

// R37.3-R37.3e: the stale backup line of the morning message. Synthetic data.

const staleText = "No verified backup copy in 7 days"

// backupTok stores a token of scope created age before the rig's clock.
func (r *rig) backupTok(scope string, age time.Duration) {
	r.t.Helper()
	r.seq++
	err := r.db.AddAPIToken(context.Background(), store.APIToken{ID: fmt.Sprintf("bt%d", r.seq),
		Hash: fmt.Sprintf("%064d", r.seq), Scope: scope, CreatedAt: r.nowFn().Add(-age).UTC().Format(time.RFC3339Nano)})
	if err != nil {
		r.t.Fatal(err)
	}
}

// backupAck stores an acknowledgement received age before the rig's clock.
func (r *rig) backupAck(age time.Duration) {
	r.t.Helper()
	r.seq++
	_, err := r.db.AddBackupAck(context.Background(), store.BackupAck{Machine: "m", SHA256: fmt.Sprintf("%064d", r.seq),
		VerifiedAt: r.nowFn().Add(-age).UTC().Format(time.RFC3339Nano), CreatedAt: r.nowFn().Add(-age).UTC().Format(time.RFC3339Nano)})
	if err != nil {
		r.t.Fatal(err)
	}
}

const dayLen = 24 * time.Hour

func TestStaleBackupLine(t *testing.T) {
	if reminder.StaleBackupLine != staleText {
		t.Fatalf("StaleBackupLine = %q", reminder.StaleBackupLine)
	}
	// Alone: the body is exactly the line, priority 3.
	_, body, prio, omitted := reminder.RenderMessage(&service.ReminderData{Today: today, StaleBackup: true})
	if body != staleText || prio != 3 || omitted != 0 {
		t.Fatalf("alone: body %q priority %d omitted %d", body, prio, omitted)
	}
	// After the items, separated by a blank line, as its own last line.
	_, plain, _, _ := reminder.RenderMessage(richData())
	d := richData()
	d.StaleBackup = true
	_, body, prio, omitted = reminder.RenderMessage(d)
	if body != plain+"\n\n"+staleText || omitted != 0 || prio != 4 {
		t.Fatalf("with items: priority %d omitted %d body:\n%s", prio, omitted, body)
	}
	if strings.Count(body, staleText) != 1 {
		t.Fatalf("the line must appear once:\n%s", body)
	}
	// The line alone never raises the priority.
	d = todayOnly()
	d.StaleBackup = true
	if _, body, prio, _ = reminder.RenderMessage(d); prio != 3 || !strings.HasSuffix(body, "\n\n"+staleText) {
		t.Fatalf("today only: priority %d body:\n%s", prio, body)
	}
}

// The 4000-byte cut applies to items only; the line stays, in the limit.
func TestStaleBackupLineSurvivesCut(t *testing.T) {
	d := &service.ReminderData{Today: today, StaleBackup: true}
	for i := 0; i < 300; i++ {
		d.DueToday = append(d.DueToday, item(fmt.Sprintf("bill-%03d", i), "10000.00", today, "outflow", 0))
	}
	_, body, _, omitted := reminder.RenderMessage(d)
	if omitted == 0 {
		t.Fatal("test data too small to force a cut")
	}
	if len(body) > reminder.MaxBodyBytes {
		t.Fatalf("body is %d bytes, over %d", len(body), reminder.MaxBodyBytes)
	}
	if !strings.HasSuffix(body, staleText) || strings.Count(body, staleText) != 1 {
		t.Fatalf("the stale line must end the body once:\n%s", body)
	}
	if !strings.Contains(body, fmt.Sprintf("... and %d more items not shown", omitted)) {
		t.Fatalf("no omitted-count line for %d:\n%s", omitted, body)
	}
	// The omitted count is the same as without the stale line plus the room it takes.
	d.StaleBackup = false
	_, plain, _, base := reminder.RenderMessage(d)
	if strings.Contains(plain, staleText) || omitted < base {
		t.Fatalf("omitted %d with the line, %d without", omitted, base)
	}
}

// R37.3b: no line when the flag is off, in the unit and through the job.
func TestNoBackupLineWhenFresh(t *testing.T) {
	_, body, _, _ := reminder.RenderMessage(richData())
	if strings.Contains(body, "backup") {
		t.Fatalf("unexpected line:\n%s", body)
	}
	r := newRig(t)
	svc := r.realService()
	r.backupTok("export", 30*dayLen)
	r.backupAck(2 * dayLen)
	// Nothing due and a fresh backup: nothing is sent.
	if err := r.tick(r.job()); err != nil {
		t.Fatal(err)
	}
	r.wantRequests(0)
	// With an item due, the message has no line.
	r2 := newRig(t)
	svc2 := r2.realService()
	r2.backupTok("export", 30*dayLen)
	r2.backupAck(2 * dayLen)
	r2.bill(svc2, "rent", today, "1200000", false)
	if err := r2.tick(r2.job()); err != nil {
		t.Fatal(err)
	}
	r2.wantRequests(1)
	if b := r2.requests()[0].Body; strings.Contains(b, "backup") || !strings.Contains(b, "rent") {
		t.Fatalf("body:\n%s", b)
	}
	_ = svc
}

// R37.3, R37.3c: a stale backup alone makes the job send, once.
func TestStaleLineAloneIsSent(t *testing.T) {
	r := newRig(t)
	r.realService()
	r.backupTok("export", 8*dayLen)
	j := r.job()
	if err := r.tick(j); err != nil {
		t.Fatal(err)
	}
	r.wantRequests(1)
	req := r.requests()[0]
	if req.Body != staleText || req.Header.Get("Priority") != "3" {
		t.Fatalf("body %q priority %q", req.Body, req.Header.Get("Priority"))
	}
	if st := r.state(); st.LastRunOn != today {
		t.Fatalf("state = %+v", st)
	}
	r.set(at("22:00"))
	_ = r.tick(j)
	r.wantRequests(1)

	// A stale ack (receipt older than 7 days) behaves the same.
	r2 := newRig(t)
	r2.realService()
	r2.backupTok("export", 30*dayLen)
	r2.backupAck(8 * dayLen)
	_ = r2.tick(r2.job())
	r2.wantRequests(1)

	// A fake source with only the flag is sent too.
	r3 := newRig(t)
	r3.src.data = &service.ReminderData{Today: today, StaleBackup: true}
	_ = r3.tick(r3.job())
	r3.wantRequests(1)
	if r3.requests()[0].Body != staleText {
		t.Fatalf("body %q", r3.requests()[0].Body)
	}
}

// R37.3d: without a live export token old enough there is no line, and with
// nothing else to report nothing is sent.
func TestNoLineWithoutBackupSetup(t *testing.T) {
	cases := map[string]func(*rig){
		"no token":    func(r *rig) {},
		"young token": func(r *rig) { r.backupTok("export", 3*dayLen) },
		"read token":  func(r *rig) { r.backupTok("read", 30*dayLen) },
		"write token": func(r *rig) { r.backupTok("write", 30*dayLen) },
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			svc := r.realService()
			setup(r)
			if err := r.tick(r.job()); err != nil {
				t.Fatal(err)
			}
			r.wantRequests(0)
			// With an item due the message goes out without the line.
			r2 := newRig(t)
			svc2 := r2.realService()
			setup(r2)
			r2.bill(svc2, "rent", today, "1200000", false)
			if err := r2.tick(r2.job()); err != nil {
				t.Fatal(err)
			}
			r2.wantRequests(1)
			if b := r2.requests()[0].Body; strings.Contains(b, "backup") {
				t.Fatalf("body has the line:\n%s", b)
			}
			_ = svc
		})
	}
}

// R37.3e: no ntfy variables, no job, no warning: the stale data is never read
// or published.
func TestStaleLineNeedsReminders(t *testing.T) {
	logger, _ := newLogger()
	for name, vars := range map[string]map[string]string{
		"neither": {},
		"no url":  {"LUKA_NTFY_TOKEN": token},
		"no tok":  {"LUKA_NTFY_URL": "https://ntfy.example.com/t"},
	} {
		if _, ok := reminder.ConfigFromEnv(env(vars), cot, logger); ok {
			t.Fatalf("%s: reminders are on", name)
		}
	}
	r := newRig(t)
	r.realService()
	r.backupTok("export", 30*dayLen)
	r.cfg = reminder.Config{Location: cot}
	if err := r.tick(r.job()); err != nil {
		t.Fatal(err)
	}
	r.wantRequests(0)
}
