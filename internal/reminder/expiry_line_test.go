package reminder_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/rprecigapuentes/luka/internal/reminder"
	"github.com/rprecigapuentes/luka/internal/service"
)

// The token-expiry lines of the morning message. Synthetic data.

func TestExpiryLineRendered(t *testing.T) {
	if got, want := reminder.ExpiryLine("laptop", "2026-12-30"),
		"your backup token for laptop expires on 2026-12-30, renew it with `luka token create`"; got != want {
		t.Fatalf("ExpiryLine = %q, want %q", got, want)
	}
	l1 := reminder.ExpiryLine("laptop", "2026-12-30")
	l2 := reminder.ExpiryLine("nas", "2027-01-02")

	// With items: items, blank line, one line per token (single newlines), nothing else.
	_, plain, _, _ := reminder.RenderMessage(richData())
	d := richData()
	d.ExpiringTokens = []service.TokenExpiry{{Label: "laptop", ExpiresOn: "2026-12-30"}, {Label: "nas", ExpiresOn: "2027-01-02"}}
	_, body, prio, omitted := reminder.RenderMessage(d)
	if body != plain+"\n\n"+l1+"\n"+l2 || prio != 4 || omitted != 0 {
		t.Fatalf("priority %d omitted %d body:\n%s", prio, omitted, body)
	}
	// The lines alone never raise the priority.
	d = todayOnly()
	d.ExpiringTokens = []service.TokenExpiry{{Label: "laptop", ExpiresOn: "2026-12-30"}}
	if _, body, prio, _ = reminder.RenderMessage(d); prio != 3 || !strings.HasSuffix(body, "\n\n"+l1) || strings.Count(body, l1) != 1 {
		t.Fatalf("priority %d body:\n%s", prio, body)
	}
}

// An expiring token alone makes the job send, once.
func TestExpiryLineAloneIsSent(t *testing.T) {
	line := reminder.ExpiryLine("laptop", "2026-12-30")
	if line == "" {
		t.Fatal("ExpiryLine is empty")
	}
	_, body, prio, omitted := reminder.RenderMessage(&service.ReminderData{Today: today,
		ExpiringTokens: []service.TokenExpiry{{Label: "laptop", ExpiresOn: "2026-12-30"}}})
	if body != line || prio != 3 || omitted != 0 {
		t.Fatalf("alone: body %q priority %d omitted %d", body, prio, omitted)
	}
	r := newRig(t)
	r.src.data = &service.ReminderData{Today: today, ExpiringTokens: []service.TokenExpiry{{Label: "laptop", ExpiresOn: "2026-12-30"}}}
	j := r.job()
	if err := r.tick(j); err != nil {
		t.Fatal(err)
	}
	r.wantRequests(1)
	req := r.requests()[0]
	if req.Body != line || req.Header.Get("Priority") != "3" {
		t.Fatalf("body %q priority %q", req.Body, req.Header.Get("Priority"))
	}
	if st := r.state(); st.LastRunOn != today {
		t.Fatalf("state = %+v", st)
	}
	r.set(at("22:00"))
	_ = r.tick(j)
	r.wantRequests(1)

	// R37.3e: no ntfy variables, no job.
	r2 := newRig(t)
	r2.src.data = r.src.data
	r2.cfg = reminder.Config{Location: cot}
	if err := r2.tick(r2.job()); err != nil {
		t.Fatal(err)
	}
	r2.wantRequests(0)
}

// Both lines: expiry block first, then the stale line, blank lines between.
func TestExpiryAndStaleLinesTogether(t *testing.T) {
	line := reminder.ExpiryLine("laptop", "2026-12-30")
	d := &service.ReminderData{Today: today, StaleBackup: true,
		ExpiringTokens: []service.TokenExpiry{{Label: "laptop", ExpiresOn: "2026-12-30"}}}
	_, body, prio, _ := reminder.RenderMessage(d)
	if body != line+"\n\n"+staleText || prio != 3 {
		t.Fatalf("alone: priority %d body:\n%s", prio, body)
	}
	_, plain, _, _ := reminder.RenderMessage(richData())
	d2 := richData()
	d2.StaleBackup = true
	d2.ExpiringTokens = d.ExpiringTokens
	_, body, _, omitted := reminder.RenderMessage(d2)
	if body != plain+"\n\n"+line+"\n\n"+staleText || omitted != 0 {
		t.Fatalf("with items: omitted %d body:\n%s", omitted, body)
	}
	// Through the job: one message.
	r := newRig(t)
	r.src.data = d
	_ = r.tick(r.job())
	r.wantRequests(1)
	if r.requests()[0].Body != line+"\n\n"+staleText {
		t.Fatalf("body %q", r.requests()[0].Body)
	}
}

// The 4000-byte cut applies to items only; the expiry lines stay, in the limit.
func TestExpiryLinesSurviveCut(t *testing.T) {
	d := &service.ReminderData{Today: today, StaleBackup: true}
	for i := 0; i < 3; i++ {
		d.ExpiringTokens = append(d.ExpiringTokens, service.TokenExpiry{Label: fmt.Sprintf("machine-%d", i), ExpiresOn: "2026-12-30"})
	}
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
	for _, tk := range d.ExpiringTokens {
		if l := reminder.ExpiryLine(tk.Label, tk.ExpiresOn); strings.Count(body, l) != 1 {
			t.Fatalf("line %q must appear once:\n%s", l, body)
		}
	}
	if !strings.HasSuffix(body, staleText) || !strings.Contains(body, fmt.Sprintf("... and %d more items not shown", omitted)) {
		t.Fatalf("stale line or omitted count missing:\n%s", body)
	}
	// Items are cut harder than without the lines.
	d.ExpiringTokens, d.StaleBackup = nil, false
	if _, _, _, base := reminder.RenderMessage(d); omitted < base {
		t.Fatalf("omitted %d with lines, %d without", omitted, base)
	}
}
