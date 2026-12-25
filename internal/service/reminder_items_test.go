package service_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/rprecigapuentes/luka/internal/bills"
	"github.com/rprecigapuentes/luka/internal/service"
	"github.com/rprecigapuentes/luka/internal/store"
)

func (f obFixture) reminder(t *testing.T) *service.ReminderData {
	t.Helper()
	d, err := f.svc.ReminderItems(context.Background())
	if err != nil {
		t.Fatalf("ReminderItems: %v", err)
	}
	return d
}

func asInflow(in *service.ObligationInput) { in.Direction = "inflow" }

// R33.4, R33.4b: the three outflow sections hold the right items, with the
// fields the message needs. Today is 2026-12-23.
func TestReminderItemsSections(t *testing.T) {
	f := vSetup(t)
	f.oneOffBill(t, "rent", "2026-12-23", "1200000", nil)
	f.oneOffBill(t, "phone", "2026-12-20", "50000", nil)
	f.oneOffBill(t, "gym", "2026-12-24", "80000", nil)
	f.oneOffBill(t, "water", "2026-12-26", "30000", nil) // day 3: in
	f.oneOffBill(t, "later", "2026-12-27", "30000", nil) // day 4: out
	f.oneOffBill(t, "usd-sub", "2026-12-23", "9.99", func(in *service.ObligationInput) { in.Currency = "USD" })
	d := f.reminder(t)
	if d.Today != viewToday {
		t.Fatalf("Today = %q", d.Today)
	}
	wantNames(t, "due today", d.DueToday, "rent", "usd-sub")
	wantNames(t, "overdue", d.Overdue, "phone")
	wantNames(t, "upcoming", d.Upcoming, "gym", "water")
	wantNames(t, "inflows", d.Inflows)
	rent := d.DueToday[0]
	if rent.Amount != "1200000.00" || rent.Currency != "COP" || rent.Due != "2026-12-23" || rent.Direction != "outflow" || rent.DaysOverdue != 0 {
		t.Fatalf("rent = %+v", rent)
	}
	if usd := d.DueToday[1]; usd.Amount != "9.99" || usd.Currency != "USD" {
		t.Fatalf("usd = %+v", usd)
	}
	if ph := d.Overdue[0]; ph.DaysOverdue != 3 || ph.Name != "phone" {
		t.Fatalf("phone = %+v", ph)
	}
}

// R33.4e, R33.4f: unconfirmed inflows due today or overdue only, with a question.
func TestReminderItemsInflows(t *testing.T) {
	f := vSetup(t)
	f.oneOffBill(t, "salary", "2026-12-23", "4500000", asInflow)
	f.oneOffBill(t, "invoice", "2026-12-20", "800000", asInflow)
	f.oneOffBill(t, "bonus", "2026-12-24", "100000", asInflow) // future: never listed
	f.oneOffBill(t, "rent", "2026-12-23", "1200000", nil)
	d := f.reminder(t)
	wantNames(t, "inflows", d.Inflows, "invoice", "salary")
	for _, it := range d.Inflows {
		if it.Direction != "inflow" || it.Question == "" || !strings.HasSuffix(strings.TrimSpace(it.Question), "?") {
			t.Fatalf("inflow %+v lacks a question", it)
		}
	}
	for _, sec := range [][]service.DueItemView{d.DueToday, d.Overdue, d.Upcoming} {
		for _, it := range sec {
			if it.Direction == "inflow" {
				t.Fatalf("inflow %q in an outflow section", it.Name)
			}
		}
	}
	wantNames(t, "due today", d.DueToday, "rent")
}

// R33.4g: overdue only within the 60-day default horizon.
func TestReminderItemsOverdueHorizon(t *testing.T) {
	f := vSetup(t)
	f.oneOffBill(t, "edge", "2026-10-24", "1000", nil)   // 60 days: in
	f.oneOffBill(t, "toofar", "2026-10-23", "1000", nil) // 61 days: out
	f.oneOffBill(t, "edge-in", "2026-10-24", "1000", asInflow)
	f.oneOffBill(t, "far-in", "2026-10-23", "1000", asInflow)
	d := f.reminder(t)
	wantNames(t, "overdue", d.Overdue, "edge")
	wantNames(t, "inflows", d.Inflows, "edge-in")
}

// Settled items (paid or skipped) are not reminded.
func TestReminderItemsSkipsSettled(t *testing.T) {
	f := vSetup(t)
	a := f.oneOffBill(t, "paid-bill", "2026-12-23", "1000", nil)
	f.oneOffBill(t, "open-bill", "2026-12-23", "1000", nil)
	b := f.oneOffBill(t, "got-salary", "2026-12-22", "1000", asInflow)
	in := mp(a.ID, "2026-12-23")
	in.Skip = true
	f.mark(t, in)
	in = mp(b.ID, "2026-12-22")
	in.Skip = true
	f.mark(t, in)
	d := f.reminder(t)
	wantNames(t, "due today", d.DueToday, "open-bill")
	wantNames(t, "inflows", d.Inflows)
}

// R33.4c: items of registered due sources are included, inflows too.
func TestReminderItemsIncludesSources(t *testing.T) {
	f := vSetup(t)
	f.svc.RegisterDueSource(&fakeDue{name: "card", items: []bills.Item{
		sitem("card", "c1", "visa payment", "2026-12-23", 300000),
		sitem("card", "c2", "visa later", "2026-12-25", 100000),
		sitem("card", "c3", "visa old", "2026-12-10", 100000),
		sitem("card", "c4", "visa far", "2027-02-01", 100000),
	}})
	d := f.reminder(t)
	wantNames(t, "due today", d.DueToday, "visa payment")
	wantNames(t, "overdue", d.Overdue, "visa old")
	wantNames(t, "upcoming", d.Upcoming, "visa later")
	if d.DueToday[0].Source != "card" {
		t.Fatalf("source = %q", d.DueToday[0].Source)
	}
}

// A failing source does not hide the obligations (warnings name it).
func TestReminderItemsSourceFailure(t *testing.T) {
	f := vSetup(t)
	f.oneOffBill(t, "rent", "2026-12-23", "1000", nil)
	f.svc.RegisterDueSource(&fakeDue{name: "broken", err: fmt.Errorf("boom")})
	d := f.reminder(t)
	wantNames(t, "due today", d.DueToday, "rent")
	if len(d.Warnings) != 1 || !strings.Contains(d.Warnings[0], "broken") {
		t.Fatalf("warnings = %v", d.Warnings)
	}
}

// R33.4d: the collection is not cut at UpcomingLimit.
func TestReminderItemsNotLimitedByViewCap(t *testing.T) {
	f := vSetup(t)
	for i := 0; i < 150; i++ {
		f.oneOffBill(t, fmt.Sprintf("b%03d", i), viewToday, "1.00", nil)
	}
	if res := f.upcoming(t, 3, nil); len(res.DueToday) != service.UpcomingLimit || res.Remaining != 50 {
		t.Fatalf("view: %d items, remaining %d (the test needs the cap to bite)", len(res.DueToday), res.Remaining)
	}
	d := f.reminder(t)
	if len(d.DueToday) != 150 {
		t.Fatalf("ReminderItems returned %d due-today items, want 150", len(d.DueToday))
	}
	seen := map[string]bool{}
	for _, it := range d.DueToday {
		seen[it.Name] = true
	}
	if len(seen) != 150 {
		t.Fatalf("%d distinct names", len(seen))
	}
}

// R33.11: building the reminder data writes nothing.
func TestReminderItemsWritesNothing(t *testing.T) {
	f := vSetup(t)
	f.oneOffBill(t, "rent", "2026-12-23", "1000", nil)
	f.oneOffBill(t, "salary", "2026-12-23", "1000", asInflow)
	before := f.dumpTables(t)
	f.reminder(t)
	if after := f.dumpTables(t); after != before {
		t.Fatal("ReminderItems changed the database")
	}
}

// R37.3-R37.3d: ReminderItems sets StaleBackup from the store at the service
// clock (2026-12-23 17:00 UTC), and a stale backup alone is not Empty (R37.3c).
func TestReminderItemsStaleBackup(t *testing.T) {
	ctx := context.Background()
	stamp := func(d time.Duration) string { return viewNow.Add(-d).UTC().Format(time.RFC3339Nano) }
	day := 24 * time.Hour

	f := vSetup(t)
	d := f.reminder(t)
	if d.StaleBackup || !d.Empty() {
		t.Fatalf("no token: StaleBackup=%v Empty=%v, want false, true", d.StaleBackup, d.Empty())
	}

	if err := f.db.AddAPIToken(ctx, store.APIToken{ID: "t1", Hash: strings.Repeat("a", 64), Scope: "export", CreatedAt: stamp(8 * day)}); err != nil {
		t.Fatal(err)
	}
	d = f.reminder(t)
	if !d.StaleBackup || d.Empty() {
		t.Fatalf("old token, no ack: StaleBackup=%v Empty=%v, want true, false", d.StaleBackup, d.Empty())
	}
	if len(d.DueToday)+len(d.Overdue)+len(d.Upcoming)+len(d.Inflows) != 0 {
		t.Fatalf("the stale line is not an item: %+v", d)
	}

	// With items too, still flagged.
	f.oneOffBill(t, "rent", viewToday, "1200000", nil)
	if d = f.reminder(t); !d.StaleBackup || d.Empty() || len(d.DueToday) != 1 {
		t.Fatalf("with a bill: %+v", d)
	}

	// A fresh acknowledgement (receipt time) clears it.
	if _, err := f.db.AddBackupAck(ctx, store.BackupAck{Machine: "m", SHA256: strings.Repeat("b", 64),
		VerifiedAt: stamp(30 * day), CreatedAt: stamp(day)}); err != nil {
		t.Fatal(err)
	}
	if d = f.reminder(t); d.StaleBackup {
		t.Fatal("a fresh ack must clear StaleBackup")
	}
}

func TestReminderDataEmptyWithStaleBackup(t *testing.T) {
	if (&service.ReminderData{StaleBackup: true}).Empty() {
		t.Fatal("StaleBackup alone must not be Empty")
	}
	if !(&service.ReminderData{}).Empty() {
		t.Fatal("zero data is Empty")
	}
}

// Expiring export tokens: active, expiring within 14 days, Bogota date, label
// falling back to the id.
func TestReminderItemsExpiringTokens(t *testing.T) {
	ctx := context.Background()
	day := 24 * time.Hour
	stamp := func(d time.Duration) string { return viewNow.Add(d).UTC().Format(time.RFC3339Nano) }
	f := vSetup(t)
	if d := f.reminder(t); len(d.ExpiringTokens) != 0 || !d.Empty() {
		t.Fatalf("no tokens: %+v", d)
	}
	add := func(id, label, scope string, expIn time.Duration, revoked bool) {
		t.Helper()
		tk := store.APIToken{ID: id, Label: label, Hash: strings.Repeat(id[:1], 64), Scope: scope,
			CreatedAt: stamp(-30 * day), ExpiresAt: stamp(expIn)}
		if err := f.db.AddAPIToken(ctx, tk); err != nil {
			t.Fatal(err)
		}
		if revoked {
			if err := f.db.RevokeAPIToken(ctx, id, stamp(-time.Hour)); err != nil {
				t.Fatal(err)
			}
		}
	}
	// 2026-12-31T02:00Z is 2026-12-30 21:00 in Bogota: the date is the 30th.
	laptop := viewNow.Add(7*day + 9*time.Hour) // 2026-12-31T02:00:00Z
	if got := laptop.UTC().Format("2006-01-02T15"); got != "2026-12-31T02" {
		t.Fatalf("test clock: %s", got)
	}
	add("a1", "laptop", "export", laptop.Sub(viewNow), false)
	add("zz9", "", "export", 14*day, false)             // no label: the id; exactly 14 days
	add("b2", "far", "export", 14*day+time.Hour, false) // out
	add("c3", "gone", "export", -time.Hour, false)      // expired: out
	add("d4", "dead", "export", 3*day, true)            // revoked: out
	add("e5", "reader", "read", 3*day, false)           // scope: out
	d := f.reminder(t)
	want := []service.TokenExpiry{{Label: "laptop", ExpiresOn: "2026-12-30"}, {Label: "zz9", ExpiresOn: "2027-01-06"}}
	if fmt.Sprint(d.ExpiringTokens) != fmt.Sprint(want) {
		t.Fatalf("ExpiringTokens = %+v, want %+v", d.ExpiringTokens, want)
	}
	if d.Empty() {
		t.Fatal("expiring tokens alone must not be Empty")
	}
	if !d.StaleBackup {
		t.Fatal("export tokens older than 7 days and no ack: StaleBackup must be true")
	}
}

// An expired export token with no recent ack still raises the stale flag.
func TestReminderItemsExpiredTokenStale(t *testing.T) {
	ctx := context.Background()
	day := 24 * time.Hour
	stamp := func(d time.Duration) string { return viewNow.Add(d).UTC().Format(time.RFC3339Nano) }
	f := vSetup(t)
	if err := f.db.AddAPIToken(ctx, store.APIToken{ID: "x1", Hash: strings.Repeat("c", 64), Scope: "export",
		CreatedAt: stamp(-400 * day), ExpiresAt: stamp(-35 * day)}); err != nil {
		t.Fatal(err)
	}
	if err := f.db.AddAPIToken(ctx, store.APIToken{ID: "x2", Hash: strings.Repeat("d", 64), Scope: "export",
		CreatedAt: stamp(-40 * day), ExpiresAt: stamp(-20 * day), RevokedAt: ""}); err != nil {
		t.Fatal(err)
	}
	d := f.reminder(t)
	if !d.StaleBackup || d.Empty() || len(d.ExpiringTokens) != 0 {
		t.Fatalf("expired token, no ack: %+v", d)
	}
	if _, err := f.db.AddBackupAck(ctx, store.BackupAck{Machine: "m", SHA256: strings.Repeat("e", 64),
		VerifiedAt: stamp(-day), CreatedAt: stamp(-day)}); err != nil {
		t.Fatal(err)
	}
	if d = f.reminder(t); d.StaleBackup || !d.Empty() {
		t.Fatalf("recent ack: %+v", d)
	}
}

// A token label is owner data: control characters become spaces, it is cut to
// 64 runes (multibyte safe) and at most 5 expiry lines are shown.
func TestReminderItemsExpiryLabelsAreBounded(t *testing.T) {
	ctx := context.Background()
	f := vSetup(t)
	exp := viewNow.Add(24 * time.Hour).UTC().Format(time.RFC3339Nano)
	created := viewNow.Add(-30 * 24 * time.Hour).UTC().Format(time.RFC3339Nano)
	labels := []string{"evil\nNo verified backup copy in 7 days", strings.Repeat("ñ", 500), "c", "d", "e", "f", "g"}
	for i, l := range labels {
		tk := store.APIToken{ID: fmt.Sprintf("t%d", i), Label: l, Hash: strings.Repeat(fmt.Sprintf("%x", i), 64), Scope: "export", CreatedAt: created, ExpiresAt: exp}
		if err := f.db.AddAPIToken(ctx, tk); err != nil {
			t.Fatal(err)
		}
	}
	d := f.reminder(t)
	if len(d.ExpiringTokens) != 5 {
		t.Fatalf("lines = %d, want 5", len(d.ExpiringTokens))
	}
	for _, e := range d.ExpiringTokens {
		if strings.ContainsAny(e.Label, "\n\r\t") || len([]rune(e.Label)) > 64 {
			t.Fatalf("label not bounded: %q", e.Label)
		}
	}
}
