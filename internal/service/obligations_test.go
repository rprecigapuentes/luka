package service_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/rprecigapuentes/luka/internal/service"
	"github.com/rprecigapuentes/luka/internal/store"
)

// obFixture is a service over a SQLite file with synthetic accounts and
// categories. The clock is 2026-12-23 03:00 UTC, which is 2026-12-22 in Bogotá.
type obFixture struct {
	svc  *service.Service
	db   *store.Store
	path string
}

func obSetup(t *testing.T) obFixture {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "luka.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	clock := func() time.Time { return time.Date(2026, 12, 23, 3, 0, 0, 0, time.UTC) }
	var n atomic.Int64
	svc := service.New(db, service.WithClock(clock), service.WithIDs(func() string { return fmt.Sprintf("ob%d", n.Add(1)) }))
	for _, a := range []service.AccountInput{
		{ID: "nu", Name: "Nu", Kind: "savings", Currency: "COP", Opening: "200000", OpeningDate: "2026-12-01"},
		{ID: "old", Name: "Old", Kind: "savings", Currency: "COP", Opening: "0", OpeningDate: "2026-12-01"},
		{ID: "usd", Name: "USD", Kind: "savings", Currency: "USD", Opening: "10", OpeningDate: "2026-12-01"},
	} {
		if _, err := svc.CreateAccount(ctx, a); err != nil {
			t.Fatalf("CreateAccount %s: %v", a.ID, err)
		}
	}
	for _, c := range []service.CategoryInput{{ID: "home", Name: "Home"}, {ID: "fun", Name: "Fun"}} {
		if err := svc.CreateCategory(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	return obFixture{svc, db, path}
}

func ip(n int) *int               { return &n }
func sp(s string) *string         { return &s }
func bp(b bool) *bool             { return &b }
func intIs(p *int, want int) bool { return p != nil && *p == want }

// monthly is a valid monthly outflow obligation: the base of most tests.
func monthly(key string) service.ObligationInput {
	return service.ObligationInput{Name: "internet", Amount: "90000", Currency: "COP",
		Frequency: "monthly", DueDay: ip(15), IdempotencyKey: key, Source: "mcp"}
}

// oneOff is a valid one-off obligation.
func oneOff(key string) service.ObligationInput {
	return service.ObligationInput{Kind: "one_off", Name: "invoice", Amount: "250000", Currency: "COP",
		DueOn: "2027-01-10", IdempotencyKey: key, Source: "mcp"}
}

func (f obFixture) record(t *testing.T, in service.ObligationInput) service.ObligationView {
	t.Helper()
	res, err := f.svc.RecordObligation(context.Background(), in)
	if err != nil {
		t.Fatalf("RecordObligation(%+v): %v", in, err)
	}
	return res.Obligation
}

func (f obFixture) update(t *testing.T, in service.UpdateObligationInput) *service.ObligationResult {
	t.Helper()
	res, err := f.svc.UpdateObligation(context.Background(), in)
	if err != nil {
		t.Fatalf("UpdateObligation(%+v): %v", in, err)
	}
	return res
}

func (f obFixture) get(t *testing.T, id string) service.ObligationView {
	t.Helper()
	v, err := f.svc.GetObligation(context.Background(), id)
	if err != nil {
		t.Fatalf("GetObligation(%s): %v", id, err)
	}
	return v
}

// count is how many obligations are stored.
func (f obFixture) count(t *testing.T) int {
	t.Helper()
	list, err := f.svc.ListObligations(context.Background())
	if err != nil {
		t.Fatalf("ListObligations: %v", err)
	}
	return len(list)
}

// wantInvalid fails unless err is an invalid_argument naming field, and
// unless nothing has been stored since want obligations existed.
func (f obFixture) wantInvalid(t *testing.T, err error, field string, want int) {
	t.Helper()
	if got := fieldOf(err); got != field {
		t.Fatalf("error = %v, want invalid_argument naming %q", err, field)
	}
	if n := f.count(t); n != want {
		t.Fatalf("%d obligations stored after a rejected call, want %d", n, want)
	}
}

// R28.1
func TestRecordObligation(t *testing.T) {
	f := obSetup(t)
	in := monthly("k1")
	in.Payee = "ISP"
	in.Account = "nu"
	in.Category = "home"
	in.WeekendRule = "next"
	in.Notes = "plan 300 Mb"
	in.StartsOn = "2026-12-01"
	in.EndsOn = "2027-12-01"
	res, err := f.svc.RecordObligation(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if res.Replayed {
		t.Fatal("first call reported as a replay")
	}
	v := res.Obligation
	if v.ID == "" {
		t.Fatal("no id returned")
	}
	if v.Kind != "recurring" || v.Direction != "outflow" || v.Name != "internet" || v.Payee != "ISP" ||
		v.AmountKind != "fixed" || v.Amount != "90000.00" || v.Currency != "COP" ||
		v.Account != "nu" || v.Category != "home" || v.Frequency != "monthly" ||
		!intIs(v.Interval, 1) || !intIs(v.DueDay, 15) || v.WeekendRule != "next" ||
		v.StartsOn != "2026-12-01" || v.EndsOn != "2027-12-01" || v.Notes != "plan 300 Mb" || v.AutoDebit {
		t.Fatalf("view = %+v", v)
	}
	got := f.get(t, v.ID)
	if got.ID != v.ID || got.Name != "internet" || got.Amount != "90000.00" || !intIs(got.DueDay, 15) {
		t.Fatalf("stored = %+v", got)
	}
	if f.count(t) != 1 {
		t.Fatalf("stored %d obligations, want 1", f.count(t))
	}
	if _, err := f.svc.GetObligation(context.Background(), "nope"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown id: %v, want store.ErrNotFound", err)
	}
}

// R28.2
func TestRecordObligationOnce(t *testing.T) {
	f := obSetup(t)
	a := f.record(t, monthly("k1"))
	res, err := f.svc.RecordObligation(context.Background(), monthly("k1"))
	if err != nil {
		t.Fatal(err)
	}
	if res.Obligation.ID != a.ID || !res.Replayed {
		t.Fatalf("replay = %+v (first id %s)", res, a.ID)
	}
	if f.count(t) != 1 {
		t.Fatalf("stored %d obligations, want 1", f.count(t))
	}
}

// R28.2b
func TestRecordObligationReplayResponse(t *testing.T) {
	f := obSetup(t)
	first := f.record(t, monthly("k1"))
	f.update(t, service.UpdateObligationInput{ID: first.ID, Name: sp("fiber"), Amount: sp("120000"), IdempotencyKey: "u1", Source: "mcp"})
	res, err := f.svc.RecordObligation(context.Background(), monthly("k1"))
	if err != nil {
		t.Fatal(err)
	}
	if !res.Replayed || res.Obligation.ID != first.ID || res.Obligation.Name != "internet" ||
		res.Obligation.Amount != "90000.00" || res.Obligation.Rev != first.Rev {
		t.Fatalf("replay returned %+v, want the first response %+v", res.Obligation, first)
	}
	if now := f.get(t, first.ID); now.Name != "fiber" {
		t.Fatalf("stored name = %q, the update must stand", now.Name)
	}
}

// R28.3
func TestRecordObligationKeyConflict(t *testing.T) {
	f := obSetup(t)
	f.record(t, monthly("k1"))
	other := monthly("k1")
	other.Amount = "95000"
	if _, err := f.svc.RecordObligation(context.Background(), other); !errors.Is(err, service.ErrIdempotencyConflict) {
		t.Fatalf("err = %v, want ErrIdempotencyConflict", err)
	}
	other = monthly("k1")
	other.Name = "water"
	if _, err := f.svc.RecordObligation(context.Background(), other); !errors.Is(err, service.ErrIdempotencyConflict) {
		t.Fatalf("different name: err = %v, want ErrIdempotencyConflict", err)
	}
	if f.count(t) != 1 {
		t.Fatalf("stored %d obligations, want 1", f.count(t))
	}
}

// R28.3b; run under -race.
func TestRecordObligationConcurrentKey(t *testing.T) {
	f := obSetup(t)
	const n = 8
	var wg sync.WaitGroup
	start := make(chan struct{})
	results := make([]*service.ObligationResult, n)
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			results[i], errs[i] = f.svc.RecordObligation(context.Background(), monthly("same-key"))
		}()
	}
	close(start)
	wg.Wait()
	fresh := 0
	for i := 0; i < n; i++ {
		if errs[i] != nil {
			t.Fatalf("call %d: %v", i, errs[i])
		}
		if results[i].Obligation.ID != results[0].Obligation.ID {
			t.Fatalf("call %d returned id %s, call 0 returned %s", i, results[i].Obligation.ID, results[0].Obligation.ID)
		}
		if !results[i].Replayed {
			fresh++
		}
	}
	if fresh != 1 {
		t.Fatalf("%d calls reported the first write, want exactly 1", fresh)
	}
	if f.count(t) != 1 {
		t.Fatalf("stored %d obligations, want 1", f.count(t))
	}
}

// R28.4
func TestFixedAmountRequired(t *testing.T) {
	f := obSetup(t)
	for i, amount := range []string{"", "0", "0.00", "-5", "abc"} {
		in := monthly(fmt.Sprintf("k%d", i))
		in.Amount = amount
		_, err := f.svc.RecordObligation(context.Background(), in)
		if fieldOf(err) != "amount" {
			t.Fatalf("amount %q: err = %v, want invalid_argument naming amount", amount, err)
		}
	}
	explicit := monthly("kx")
	explicit.AmountKind = "fixed"
	explicit.AmountMin = "80000"
	_, err := f.svc.RecordObligation(context.Background(), explicit)
	f.wantInvalid(t, err, "amount_min", 0)
	explicit = monthly("ky")
	explicit.AmountKind = "fixed"
	explicit.AmountMax = "100000"
	_, err = f.svc.RecordObligation(context.Background(), explicit)
	f.wantInvalid(t, err, "amount_max", 0)
	bad := monthly("kz")
	bad.AmountKind = "approximate"
	_, err = f.svc.RecordObligation(context.Background(), bad)
	f.wantInvalid(t, err, "amount_kind", 0)
}

// R28.5
func TestVariableAmountRange(t *testing.T) {
	f := obSetup(t)
	in := monthly("k1")
	in.Name = "electricity"
	in.AmountKind = "variable"
	in.Amount = "120000"
	in.AmountMin = "80000"
	in.AmountMax = "200000"
	v := f.record(t, in)
	if v.AmountKind != "variable" || v.Amount != "120000.00" || v.AmountMin != "80000.00" || v.AmountMax != "200000.00" {
		t.Fatalf("view = %+v", v)
	}
	// Bounds are optional, and a bound may equal the typical amount.
	for i, c := range []struct{ min, max string }{{"", ""}, {"80000", ""}, {"", "200000"}, {"120000", "120000"}} {
		in := monthly(fmt.Sprintf("v%d", i))
		in.AmountKind, in.Amount, in.AmountMin, in.AmountMax = "variable", "120000", c.min, c.max
		got := f.record(t, in)
		if (c.min == "") != (got.AmountMin == "") || (c.max == "") != (got.AmountMax == "") {
			t.Fatalf("bounds %+v stored as %q..%q", c, got.AmountMin, got.AmountMax)
		}
	}
}

// R28.5b
func TestVariableAmountRangeRejected(t *testing.T) {
	f := obSetup(t)
	cases := []struct {
		name, amount, min, max, field string
	}{
		{"no typical amount", "", "80000", "200000", "amount"},
		{"min above amount", "120000", "130000", "200000", "amount_min"},
		{"max below amount", "120000", "80000", "110000", "amount_max"},
		{"min above max, amount below both", "50000", "80000", "70000", "amount_min"},
		{"zero min", "120000", "0", "200000", "amount_min"},
		{"negative max", "120000", "80000", "-1", "amount_max"},
	}
	for i, c := range cases {
		in := monthly(fmt.Sprintf("k%d", i))
		in.AmountKind, in.Amount, in.AmountMin, in.AmountMax = "variable", c.amount, c.min, c.max
		_, err := f.svc.RecordObligation(context.Background(), in)
		if got := fieldOf(err); got != c.field {
			t.Errorf("%s: err = %v, want invalid_argument naming %s", c.name, err, c.field)
		}
	}
	if f.count(t) != 0 {
		t.Fatalf("%d obligations stored after rejected calls", f.count(t))
	}
}

// R28.6
func TestObligationAccountRules(t *testing.T) {
	f := obSetup(t)
	ctx := context.Background()
	in := monthly("k1")
	in.Account = "nu"
	if v := f.record(t, in); v.Account != "nu" {
		t.Fatalf("account = %q", v.Account)
	}
	// An obligation may have no account.
	if v := f.record(t, monthly("k2")); v.Account != "" {
		t.Fatalf("account = %q, want none", v.Account)
	}
	in = monthly("k3")
	in.Account = "ghost"
	_, err := f.svc.RecordObligation(ctx, in)
	f.wantInvalid(t, err, "account", 2)
	in = monthly("k4")
	in.Account = "usd" // COP obligation on a USD account
	_, err = f.svc.RecordObligation(ctx, in)
	f.wantInvalid(t, err, "account", 2)
	// An archived account is refused.
	raw, err := sql.Open("sqlite", "file:"+filepath.ToSlash(f.path))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = raw.Close() }()
	if _, err := raw.Exec(`UPDATE accounts SET archived_at = '2026-12-10T00:00:00Z' WHERE id = 'old'`); err != nil {
		t.Fatal(err)
	}
	in = monthly("k5")
	in.Account = "old"
	_, err = f.svc.RecordObligation(ctx, in)
	f.wantInvalid(t, err, "account", 2)
	// The same rules apply on update.
	v := f.get(t, f.record(t, monthly("k6")).ID)
	for _, bad := range []string{"ghost", "usd", "old"} {
		_, err = f.svc.UpdateObligation(ctx, service.UpdateObligationInput{ID: v.ID, Account: sp(bad), IdempotencyKey: "u-" + bad, Source: "mcp"})
		if fieldOf(err) != "account" {
			t.Fatalf("update account %q: err = %v, want invalid_argument naming account", bad, err)
		}
	}
	// A USD obligation on the USD account is fine.
	usd := monthly("k7")
	usd.Currency, usd.Amount, usd.Account = "USD", "12.34", "usd"
	if got := f.record(t, usd); got.Account != "usd" || got.Currency != "USD" {
		t.Fatalf("usd view = %+v", got)
	}
}

// R28.7
func TestObligationCategoryRules(t *testing.T) {
	f := obSetup(t)
	ctx := context.Background()
	in := monthly("k1")
	in.Category = "home"
	if v := f.record(t, in); v.Category != "home" {
		t.Fatalf("category = %q", v.Category)
	}
	in = monthly("k2")
	in.Category = "ghost"
	_, err := f.svc.RecordObligation(ctx, in)
	f.wantInvalid(t, err, "category", 1)
	// An inflow takes no category, even an existing one.
	in = monthly("k3")
	in.Direction = "inflow"
	in.Category = "home"
	_, err = f.svc.RecordObligation(ctx, in)
	f.wantInvalid(t, err, "category", 1)
	in.Category = ""
	if v := f.record(t, in); v.Direction != "inflow" || v.Category != "" {
		t.Fatalf("inflow view = %+v", v)
	}
	// On update: unknown category is rejected, "" clears, and an inflow cannot gain one.
	out := f.record(t, monthly("k4"))
	_, err = f.svc.UpdateObligation(ctx, service.UpdateObligationInput{ID: out.ID, Category: sp("ghost"), IdempotencyKey: "u1", Source: "mcp"})
	if fieldOf(err) != "category" {
		t.Fatalf("update unknown category: %v", err)
	}
	f.update(t, service.UpdateObligationInput{ID: out.ID, Category: sp("fun"), IdempotencyKey: "u2", Source: "mcp"})
	if f.get(t, out.ID).Category != "fun" {
		t.Fatal("category not updated")
	}
	f.update(t, service.UpdateObligationInput{ID: out.ID, Category: sp(""), IdempotencyKey: "u3", Source: "mcp"})
	if f.get(t, out.ID).Category != "" {
		t.Fatal("category not cleared")
	}
	salary := f.record(t, func() service.ObligationInput {
		x := monthly("k5")
		x.Direction = "inflow"
		return x
	}())
	_, err = f.svc.UpdateObligation(ctx, service.UpdateObligationInput{ID: salary.ID, Category: sp("home"), IdempotencyKey: "u4", Source: "mcp"})
	if fieldOf(err) != "category" {
		t.Fatalf("inflow gaining a category: %v", err)
	}
}

// R28.8
func TestLateFeeStored(t *testing.T) {
	f := obSetup(t)
	ctx := context.Background()
	in := monthly("k1")
	in.LateFee = "5000"
	if v := f.record(t, in); v.LateFee != "5000.00" {
		t.Fatalf("late fee = %q", v.LateFee)
	}
	in = monthly("k2")
	in.LateFee = "0"
	if v := f.record(t, in); v.LateFee != "0.00" {
		t.Fatalf("zero late fee = %q, a zero fee is allowed and kept", v.LateFee)
	}
	if v := f.record(t, monthly("k3")); v.LateFee != "" {
		t.Fatalf("late fee = %q, want none", v.LateFee)
	}
	usd := monthly("k4")
	usd.Currency, usd.Amount, usd.LateFee = "USD", "30", "2.5"
	if v := f.record(t, usd); v.LateFee != "2.50" {
		t.Fatalf("usd late fee = %q", v.LateFee)
	}
	in = monthly("k5")
	in.LateFee = "-1"
	_, err := f.svc.RecordObligation(ctx, in)
	if fieldOf(err) != "late_fee" {
		t.Fatalf("negative late fee: %v", err)
	}
	// Stored in the obligation's currency, and editable.
	v := f.record(t, monthly("k6"))
	f.update(t, service.UpdateObligationInput{ID: v.ID, LateFee: sp("7000.50"), IdempotencyKey: "u1", Source: "mcp"})
	if got := f.get(t, v.ID).LateFee; got != "7000.50" {
		t.Fatalf("updated late fee = %q", got)
	}
	f.update(t, service.UpdateObligationInput{ID: v.ID, LateFee: sp(""), IdempotencyKey: "u2", Source: "mcp"})
	if got := f.get(t, v.ID).LateFee; got != "" {
		t.Fatalf("cleared late fee = %q", got)
	}
}

// R28.9
func TestObligationValidation(t *testing.T) {
	f := obSetup(t)
	cases := []struct {
		name  string
		field string
		edit  func(*service.ObligationInput)
	}{
		{"ends before starts", "ends_on", func(in *service.ObligationInput) { in.StartsOn, in.EndsOn = "2026-12-10", "2026-12-09" }},
		{"due_day 0", "due_day", func(in *service.ObligationInput) { in.DueDay = ip(0) }},
		{"due_day 32", "due_day", func(in *service.ObligationInput) { in.DueDay = ip(32) }},
		{"due_weekday -1", "due_weekday", func(in *service.ObligationInput) {
			in.Frequency, in.DueDay, in.DueWeekday = "weekly", nil, ip(-1)
		}},
		{"due_weekday 7", "due_weekday", func(in *service.ObligationInput) {
			in.Frequency, in.DueDay, in.DueWeekday = "weekly", nil, ip(7)
		}},
		{"interval 0", "interval", func(in *service.ObligationInput) { in.Interval = ip(0) }},
		{"interval 61", "interval", func(in *service.ObligationInput) { in.Interval = ip(61) }},
		{"monthly without due_day", "due_day", func(in *service.ObligationInput) { in.DueDay = nil }},
		{"yearly without due_month", "due_month", func(in *service.ObligationInput) { in.Frequency, in.DueDay = "yearly", ip(10) }},
		{"yearly without due_day", "due_day", func(in *service.ObligationInput) { in.Frequency, in.DueMonth, in.DueDay = "yearly", ip(3), nil }},
		{"yearly due_month 13", "due_month", func(in *service.ObligationInput) { in.Frequency, in.DueMonth = "yearly", ip(13) }},
		{"weekly without due_weekday", "due_weekday", func(in *service.ObligationInput) { in.Frequency, in.DueDay = "weekly", nil }},
		{"recurring without frequency", "frequency", func(in *service.ObligationInput) { in.Kind, in.Frequency = "recurring", "" }},
		{"unknown frequency", "frequency", func(in *service.ObligationInput) { in.Frequency = "daily" }},
		{"unknown weekend rule", "weekend_rule", func(in *service.ObligationInput) { in.WeekendRule = "sometimes" }},
		{"bad starts_on", "starts_on", func(in *service.ObligationInput) { in.StartsOn = "15/01/2027" }},
		{"bad ends_on", "ends_on", func(in *service.ObligationInput) { in.EndsOn = "2027-02-30" }},
		{"unknown kind", "kind", func(in *service.ObligationInput) { in.Kind = "sometimes" }},
		{"empty name", "name", func(in *service.ObligationInput) { in.Name = "" }},
		{"missing key", "idempotency_key", func(in *service.ObligationInput) { in.IdempotencyKey = "" }},
		{"bad source", "source", func(in *service.ObligationInput) { in.Source = "carrier-pigeon" }},
	}
	for i, c := range cases {
		in := monthly(fmt.Sprintf("k%d", i))
		c.edit(&in)
		_, err := f.svc.RecordObligation(context.Background(), in)
		if got := fieldOf(err); got != c.field {
			t.Errorf("%s: err = %v, want invalid_argument naming %s", c.name, err, c.field)
		}
	}
	if f.count(t) != 0 {
		t.Fatalf("%d obligations stored after rejected calls", f.count(t))
	}
	// Boundaries that are valid.
	for i, edit := range []func(*service.ObligationInput){
		func(in *service.ObligationInput) { in.DueDay = ip(1) },
		func(in *service.ObligationInput) { in.DueDay = ip(31) },
		func(in *service.ObligationInput) { in.Interval = ip(1) },
		func(in *service.ObligationInput) { in.Interval = ip(60) },
		func(in *service.ObligationInput) { in.Frequency, in.DueDay, in.DueWeekday = "weekly", nil, ip(0) },
		func(in *service.ObligationInput) { in.Frequency, in.DueDay, in.DueWeekday = "weekly", nil, ip(6) },
		func(in *service.ObligationInput) { in.Frequency, in.DueMonth, in.DueDay = "yearly", ip(2), ip(29) },
		func(in *service.ObligationInput) { in.StartsOn, in.EndsOn = "2026-12-10", "2026-12-10" },
	} {
		in := monthly(fmt.Sprintf("ok%d", i))
		edit(&in)
		f.record(t, in)
	}
}

// R28.10
func TestObligationKindFields(t *testing.T) {
	f := obSetup(t)
	ctx := context.Background()
	if v := f.record(t, oneOff("k0")); v.Kind != "one_off" || v.DueOn != "2027-01-10" || v.StartsOn != "2027-01-10" ||
		v.EndsOn != "" || v.Frequency != "" || v.Interval != nil || v.DueDay != nil || v.DueMonth != nil || v.DueWeekday != nil {
		t.Fatalf("one-off view = %+v", v)
	}
	// The kind is inferred when omitted: a due date and no frequency is a one-off.
	inferred := oneOff("k0b")
	inferred.Kind = ""
	if v := f.record(t, inferred); v.Kind != "one_off" {
		t.Fatalf("inferred kind = %q", v.Kind)
	}
	oneOffCases := []struct {
		field string
		edit  func(*service.ObligationInput)
	}{
		{"frequency", func(in *service.ObligationInput) { in.Frequency = "monthly" }},
		{"interval", func(in *service.ObligationInput) { in.Interval = ip(1) }},
		{"due_day", func(in *service.ObligationInput) { in.DueDay = ip(10) }},
		{"due_month", func(in *service.ObligationInput) { in.DueMonth = ip(1) }},
		{"due_weekday", func(in *service.ObligationInput) { in.DueWeekday = ip(1) }},
		{"due_on", func(in *service.ObligationInput) { in.DueOn = "" }},
		{"due_on", func(in *service.ObligationInput) { in.DueOn = "2027-13-01" }},
	}
	for i, c := range oneOffCases {
		in := oneOff(fmt.Sprintf("o%d", i))
		c.edit(&in)
		_, err := f.svc.RecordObligation(ctx, in)
		if got := fieldOf(err); got != c.field {
			t.Errorf("one-off case %d: err = %v, want invalid_argument naming %s", i, err, c.field)
		}
	}
	rec := monthly("r0")
	rec.DueOn = "2027-01-10"
	_, err := f.svc.RecordObligation(ctx, rec)
	if fieldOf(err) != "due_on" {
		t.Fatalf("recurring with due_on: %v", err)
	}
	rec = monthly("r1")
	rec.Kind = "recurring"
	rec.DueOn = "2027-01-10"
	_, err = f.svc.RecordObligation(ctx, rec)
	if fieldOf(err) != "due_on" {
		t.Fatalf("explicit recurring with due_on: %v", err)
	}
	if f.count(t) != 2 {
		t.Fatalf("stored %d obligations, want the 2 valid one-offs", f.count(t))
	}
}

// R28.11
func TestObligationCurrency(t *testing.T) {
	f := obSetup(t)
	for i, cur := range []string{"COP", "USD", "EUR"} {
		in := monthly(fmt.Sprintf("k%d", i))
		in.Currency = cur
		if v := f.record(t, in); v.Currency != cur {
			t.Fatalf("currency = %q, want %s", v.Currency, cur)
		}
	}
	for i, cur := range []string{"GBP", "XXX", ""} {
		in := monthly(fmt.Sprintf("bad%d", i))
		in.Currency = cur
		_, err := f.svc.RecordObligation(context.Background(), in)
		if fieldOf(err) != "currency" {
			t.Errorf("currency %q: err = %v, want invalid_argument naming currency", cur, err)
		}
	}
	if f.count(t) != 3 {
		t.Fatalf("stored %d obligations, want 3", f.count(t))
	}
}

// R28.12
func TestUpdateObligation(t *testing.T) {
	f := obSetup(t)
	in := monthly("k1")
	in.Payee = "ISP"
	in.Category = "home"
	in.Notes = "old"
	in.EndsOn = "2027-06-01"
	v := f.record(t, in)
	res := f.update(t, service.UpdateObligationInput{
		ID: v.ID, Name: sp("fiber"), Payee: sp("Fiber Co"), AmountKind: sp("variable"), Amount: sp("100000"),
		AmountMin: sp("90000"), AmountMax: sp("130000.50"), Account: sp("nu"), Category: sp("fun"),
		AutoDebit: bp(true), LateFee: sp("3000"), Notes: sp("new notes"), EndsOn: sp("2027-12-31"),
		IdempotencyKey: "u1", Source: "mcp"})
	if res.Replayed {
		t.Fatal("first update reported as a replay")
	}
	got := f.get(t, v.ID)
	if got.Name != "fiber" || got.Payee != "Fiber Co" || got.AmountKind != "variable" || got.Amount != "100000.00" ||
		got.AmountMin != "90000.00" || got.AmountMax != "130000.50" || got.Account != "nu" || got.Category != "fun" ||
		!got.AutoDebit || got.LateFee != "3000.00" || got.Notes != "new notes" || got.EndsOn != "2027-12-31" {
		t.Fatalf("stored = %+v", got)
	}
	if res.Obligation.Name != "fiber" || res.Obligation.Amount != "100000.00" {
		t.Fatalf("result = %+v", res.Obligation)
	}
	// Fields not named stay as they were.
	if got.Currency != "COP" || got.Frequency != "monthly" || !intIs(got.DueDay, 15) || got.StartsOn != v.StartsOn ||
		got.CreatedAt != v.CreatedAt || got.Source != "mcp" || got.Direction != "outflow" || got.Kind != "recurring" {
		t.Fatalf("untouched fields changed: %+v", got)
	}
	if got.Rev <= v.Rev {
		t.Fatalf("rev = %d after the update, was %d", got.Rev, v.Rev)
	}
	// Optional fields clear with "".
	f.update(t, service.UpdateObligationInput{ID: v.ID, Payee: sp(""), Notes: sp(""), EndsOn: sp(""), Account: sp(""),
		AmountMin: sp(""), AmountMax: sp(""), AmountKind: sp("fixed"), IdempotencyKey: "u2", Source: "mcp"})
	got = f.get(t, v.ID)
	if got.Payee != "" || got.Notes != "" || got.EndsOn != "" || got.Account != "" || got.AmountMin != "" || got.AmountMax != "" || got.AmountKind != "fixed" {
		t.Fatalf("after clearing: %+v", got)
	}
	// Failures: unknown id, invalid values, missing key; nothing changes.
	ctx := context.Background()
	if _, err := f.svc.UpdateObligation(ctx, service.UpdateObligationInput{ID: "ghost", Name: sp("x"), IdempotencyKey: "u3", Source: "mcp"}); fieldOf(err) != "id" {
		t.Fatalf("unknown id: %v", err)
	}
	if _, err := f.svc.UpdateObligation(ctx, service.UpdateObligationInput{ID: v.ID, Amount: sp("0"), IdempotencyKey: "u4", Source: "mcp"}); fieldOf(err) != "amount" {
		t.Fatalf("zero amount: %v", err)
	}
	if _, err := f.svc.UpdateObligation(ctx, service.UpdateObligationInput{ID: v.ID, AmountMin: sp("100"), IdempotencyKey: "u5", Source: "mcp"}); fieldOf(err) != "amount_min" {
		t.Fatalf("min on a fixed obligation: %v", err)
	}
	if _, err := f.svc.UpdateObligation(ctx, service.UpdateObligationInput{ID: v.ID, EndsOn: sp("2026-01-01"), IdempotencyKey: "u6", Source: "mcp"}); fieldOf(err) != "ends_on" {
		t.Fatalf("ends before starts: %v", err)
	}
	if _, err := f.svc.UpdateObligation(ctx, service.UpdateObligationInput{ID: v.ID, Name: sp("x")}); fieldOf(err) != "idempotency_key" {
		t.Fatalf("missing key: %v", err)
	}
	if _, err := f.svc.UpdateObligation(ctx, service.UpdateObligationInput{ID: v.ID, Name: sp("x"), IdempotencyKey: "u7", Source: "bad"}); fieldOf(err) != "source" {
		t.Fatalf("bad source: %v", err)
	}
	if _, err := f.svc.UpdateObligation(ctx, service.UpdateObligationInput{ID: v.ID, Name: sp(strings.Repeat("a", 201)), IdempotencyKey: "u8", Source: "mcp"}); fieldOf(err) != "name" {
		t.Fatalf("long name: %v", err)
	}
	if after := f.get(t, v.ID); after.Name != "fiber" {
		t.Fatalf("rejected updates changed the obligation: %+v", after)
	}
	// An inflow cannot gain a late fee or auto-debit by update (R28.21).
	salary := monthly("k2")
	salary.Direction = "inflow"
	s := f.record(t, salary)
	if _, err := f.svc.UpdateObligation(ctx, service.UpdateObligationInput{ID: s.ID, LateFee: sp("100"), IdempotencyKey: "u9", Source: "mcp"}); fieldOf(err) != "late_fee" {
		t.Fatalf("inflow late fee: %v", err)
	}
	if _, err := f.svc.UpdateObligation(ctx, service.UpdateObligationInput{ID: s.ID, AutoDebit: bp(true), IdempotencyKey: "u10", Source: "mcp"}); fieldOf(err) != "auto_debit" {
		t.Fatalf("inflow auto-debit: %v", err)
	}
}

// R28.14
func TestScheduleFieldsEditableBeforePayment(t *testing.T) {
	f := obSetup(t)
	v := f.record(t, monthly("k1"))
	f.update(t, service.UpdateObligationInput{ID: v.ID, Frequency: sp("weekly"), DueWeekday: ip(5), Interval: ip(2),
		WeekendRule: sp("previous"), StartsOn: sp("2027-01-04"), IdempotencyKey: "u1", Source: "mcp"})
	got := f.get(t, v.ID)
	if got.Frequency != "weekly" || !intIs(got.DueWeekday, 5) || !intIs(got.Interval, 2) ||
		got.WeekendRule != "previous" || got.StartsOn != "2027-01-04" {
		t.Fatalf("after schedule edit: %+v", got)
	}
	f.update(t, service.UpdateObligationInput{ID: v.ID, Frequency: sp("yearly"), DueMonth: ip(3), DueDay: ip(20),
		Interval: ip(1), IdempotencyKey: "u2", Source: "mcp"})
	got = f.get(t, v.ID)
	if got.Frequency != "yearly" || !intIs(got.DueMonth, 3) || !intIs(got.DueDay, 20) {
		t.Fatalf("after second schedule edit: %+v", got)
	}
	// Moving to a frequency without its day field is still invalid.
	_, err := f.svc.UpdateObligation(context.Background(), service.UpdateObligationInput{ID: v.ID, Frequency: sp("weekly"), IdempotencyKey: "u3", Source: "mcp"})
	if fieldOf(err) != "due_weekday" {
		t.Fatalf("weekly without due_weekday: %v", err)
	}
	// Currency and direction are schedule-class fields: editable while nothing is paid.
	f.update(t, service.UpdateObligationInput{ID: v.ID, Currency: sp("EUR"), Direction: sp("inflow"), IdempotencyKey: "u4", Source: "mcp"})
	got = f.get(t, v.ID)
	if got.Currency != "EUR" || got.Direction != "inflow" {
		t.Fatalf("after currency and direction edit: %+v", got)
	}
}

// R28.15
func TestUpdateObligationIdempotent(t *testing.T) {
	f := obSetup(t)
	v := f.record(t, monthly("k1"))
	change := func(key string) service.UpdateObligationInput {
		return service.UpdateObligationInput{ID: v.ID, Name: sp("fiber"), Amount: sp("100000"), LateFee: sp("2000"),
			IdempotencyKey: key, Source: "mcp"}
	}
	f.update(t, change("u1"))
	once := f.get(t, v.ID)
	f.update(t, change("u2")) // same change, new key
	twice := f.get(t, v.ID)
	once.Rev, twice.Rev = 0, 0
	if once.Name != twice.Name || once.Amount != twice.Amount || once.LateFee != twice.LateFee ||
		once.StartsOn != twice.StartsOn || once.CreatedAt != twice.CreatedAt || once.Frequency != twice.Frequency ||
		once.Account != twice.Account || once.Notes != twice.Notes || once.Payee != twice.Payee ||
		!intIs(twice.DueDay, 15) || twice.Name != "fiber" || twice.Amount != "100000.00" || twice.LateFee != "2000.00" {
		t.Fatalf("state after one call %+v differs from after two %+v", once, twice)
	}
	if f.count(t) != 1 {
		t.Fatalf("stored %d obligations", f.count(t))
	}
}

// R28.15b
func TestUpdateObligationReplayResponse(t *testing.T) {
	f := obSetup(t)
	v := f.record(t, monthly("k1"))
	first := f.update(t, service.UpdateObligationInput{ID: v.ID, Name: sp("A"), IdempotencyKey: "u1", Source: "mcp"})
	f.update(t, service.UpdateObligationInput{ID: v.ID, Name: sp("B"), IdempotencyKey: "u2", Source: "mcp"})
	again, err := f.svc.UpdateObligation(context.Background(), service.UpdateObligationInput{ID: v.ID, Name: sp("A"), IdempotencyKey: "u1", Source: "mcp"})
	if err != nil {
		t.Fatal(err)
	}
	if !again.Replayed || first.Replayed {
		t.Fatalf("Replayed: first=%v again=%v", first.Replayed, again.Replayed)
	}
	if again.Obligation.Name != "A" || again.Obligation.Rev != first.Obligation.Rev || again.Obligation.ID != v.ID {
		t.Fatalf("replay = %+v, want the first response %+v", again.Obligation, first.Obligation)
	}
	if got := f.get(t, v.ID); got.Name != "B" {
		t.Fatalf("stored name = %q, the replay must not reapply the first update", got.Name)
	}
}

// R28.16
func TestUpdateObligationKeyConflict(t *testing.T) {
	f := obSetup(t)
	ctx := context.Background()
	v := f.record(t, monthly("k1"))
	f.update(t, service.UpdateObligationInput{ID: v.ID, Name: sp("A"), IdempotencyKey: "u1", Source: "mcp"})
	_, err := f.svc.UpdateObligation(ctx, service.UpdateObligationInput{ID: v.ID, Name: sp("C"), IdempotencyKey: "u1", Source: "mcp"})
	if !errors.Is(err, service.ErrIdempotencyConflict) {
		t.Fatalf("different input: err = %v, want ErrIdempotencyConflict", err)
	}
	other := f.record(t, monthly("k2"))
	_, err = f.svc.UpdateObligation(ctx, service.UpdateObligationInput{ID: other.ID, Name: sp("A"), IdempotencyKey: "u1", Source: "mcp"})
	if !errors.Is(err, service.ErrIdempotencyConflict) {
		t.Fatalf("same body on another obligation: err = %v, want ErrIdempotencyConflict", err)
	}
	// A key used by record_obligation cannot be reused for an update.
	_, err = f.svc.UpdateObligation(ctx, service.UpdateObligationInput{ID: v.ID, Name: sp("D"), IdempotencyKey: "k1", Source: "mcp"})
	if !errors.Is(err, service.ErrIdempotencyConflict) {
		t.Fatalf("record key reused for update: err = %v, want ErrIdempotencyConflict", err)
	}
	if got := f.get(t, v.ID); got.Name != "A" {
		t.Fatalf("name = %q, conflicts must change nothing", got.Name)
	}
}

// R28.17
func TestObligationSourceStored(t *testing.T) {
	f := obSetup(t)
	in := monthly("k1")
	in.Source = "cli"
	v := f.record(t, in)
	if v.Source != "cli" || v.CreatedAt != "2026-12-23T03:00:00Z" {
		t.Fatalf("source = %q, created_at = %q", v.Source, v.CreatedAt)
	}
	got := f.get(t, v.ID)
	if got.Source != "cli" || got.CreatedAt != "2026-12-23T03:00:00Z" {
		t.Fatalf("stored source = %q, created_at = %q", got.Source, got.CreatedAt)
	}
	// An update by another source leaves the origin of the row alone.
	f.update(t, service.UpdateObligationInput{ID: v.ID, Name: sp("x"), IdempotencyKey: "u1", Source: "agent"})
	if got := f.get(t, v.ID); got.Source != "cli" {
		t.Fatalf("source after update = %q, want the original cli", got.Source)
	}
}

// R28.18
func TestObligationTextLimits(t *testing.T) {
	f := obSetup(t)
	ctx := context.Background()
	long := func(n int) string { return strings.Repeat("a", n) }
	ok := monthly("k1")
	ok.Name, ok.Payee, ok.Notes = long(200), long(200), long(2000)
	f.record(t, ok)
	// Limits count characters, not bytes: 200 two-byte characters fit.
	multi := monthly("k2")
	multi.Name, multi.Payee, multi.Notes = strings.Repeat("é", 200), strings.Repeat("é", 200), strings.Repeat("é", 2000)
	f.record(t, multi)
	cases := []struct {
		field string
		edit  func(*service.ObligationInput)
	}{
		{"name", func(in *service.ObligationInput) { in.Name = long(201) }},
		{"payee", func(in *service.ObligationInput) { in.Payee = long(201) }},
		{"notes", func(in *service.ObligationInput) { in.Notes = long(2001) }},
		{"name", func(in *service.ObligationInput) { in.Name = strings.Repeat("é", 201) }},
	}
	for i, c := range cases {
		in := monthly(fmt.Sprintf("bad%d", i))
		c.edit(&in)
		_, err := f.svc.RecordObligation(ctx, in)
		f.wantInvalid(t, err, c.field, 2)
	}
	v := f.record(t, monthly("k3"))
	for i, c := range []struct {
		field string
		in    service.UpdateObligationInput
	}{
		{"name", service.UpdateObligationInput{Name: sp(long(201))}},
		{"payee", service.UpdateObligationInput{Payee: sp(long(201))}},
		{"notes", service.UpdateObligationInput{Notes: sp(long(2001))}},
	} {
		c.in.ID, c.in.IdempotencyKey, c.in.Source = v.ID, fmt.Sprintf("u%d", i), "mcp"
		if _, err := f.svc.UpdateObligation(ctx, c.in); fieldOf(err) != c.field {
			t.Errorf("update %s: err = %v", c.field, err)
		}
	}
}

// R28.19
func TestAmountPrecisionRejected(t *testing.T) {
	f := obSetup(t)
	ctx := context.Background()
	vectors := []struct {
		currency, amount string
		ok               bool
		want             string
	}{
		{"COP", "90000.555", false, ""},
		{"COP", "90000.50", true, "90000.50"},
		{"COP", "90000", true, "90000.00"},
		{"USD", "12.345", false, ""},
		{"USD", "12.34", true, "12.34"},
	}
	stored := 0
	for i, c := range vectors {
		in := monthly(fmt.Sprintf("k%d", i))
		in.Currency, in.Amount = c.currency, c.amount
		res, err := f.svc.RecordObligation(ctx, in)
		if c.ok {
			if err != nil || res.Obligation.Amount != c.want {
				t.Errorf("%s %s: %+v, %v, want accepted as %s", c.currency, c.amount, res, err, c.want)
			}
			stored++
			continue
		}
		if fieldOf(err) != "amount" {
			t.Errorf("%s %s: err = %v, want invalid_argument naming amount", c.currency, c.amount, err)
		}
	}
	if f.count(t) != stored {
		t.Fatalf("stored %d obligations, want %d", f.count(t), stored)
	}
	// Every amount field is checked, never rounded.
	for i, c := range []struct {
		field string
		edit  func(*service.ObligationInput)
	}{
		{"amount_min", func(in *service.ObligationInput) { in.AmountKind, in.AmountMin = "variable", "100.001" }},
		{"amount_max", func(in *service.ObligationInput) { in.AmountKind, in.AmountMax = "variable", "99999.999" }},
		{"late_fee", func(in *service.ObligationInput) { in.LateFee = "10.123" }},
	} {
		in := monthly(fmt.Sprintf("f%d", i))
		c.edit(&in)
		if _, err := f.svc.RecordObligation(ctx, in); fieldOf(err) != c.field {
			t.Errorf("%s: err = %v", c.field, err)
		}
	}
	v := f.record(t, monthly("u0"))
	if _, err := f.svc.UpdateObligation(ctx, service.UpdateObligationInput{ID: v.ID, Amount: sp("90000.555"), IdempotencyKey: "uu", Source: "mcp"}); fieldOf(err) != "amount" {
		t.Fatalf("update with 3 decimals: %v", err)
	}
	if got := f.get(t, v.ID).Amount; got != "90000.00" {
		t.Fatalf("amount = %s after a rejected update", got)
	}
}

// R28.20
func TestDirectionDefaultsToOutflow(t *testing.T) {
	f := obSetup(t)
	if v := f.record(t, monthly("k1")); v.Direction != "outflow" {
		t.Fatalf("direction = %q, want the default outflow", v.Direction)
	}
	in := monthly("k2")
	in.Direction = "outflow"
	if v := f.record(t, in); v.Direction != "outflow" {
		t.Fatalf("direction = %q", v.Direction)
	}
	in = monthly("k3")
	in.Direction = "inflow"
	if v := f.record(t, in); v.Direction != "inflow" {
		t.Fatalf("direction = %q", v.Direction)
	}
	for i, d := range []string{"sideways", "Outflow", "in", "income"} {
		in := monthly(fmt.Sprintf("bad%d", i))
		in.Direction = d
		_, err := f.svc.RecordObligation(context.Background(), in)
		f.wantInvalid(t, err, "direction", 3)
	}
}

// R28.21
func TestInflowRejectsLateFeeAndAutoDebit(t *testing.T) {
	f := obSetup(t)
	ctx := context.Background()
	in := monthly("k1")
	in.Direction, in.LateFee = "inflow", "1000"
	_, err := f.svc.RecordObligation(ctx, in)
	f.wantInvalid(t, err, "late_fee", 0)
	in = monthly("k2")
	in.Direction, in.LateFee = "inflow", "0"
	_, err = f.svc.RecordObligation(ctx, in)
	f.wantInvalid(t, err, "late_fee", 0)
	in = monthly("k3")
	in.Direction, in.AutoDebit = "inflow", true
	_, err = f.svc.RecordObligation(ctx, in)
	f.wantInvalid(t, err, "auto_debit", 0)
	// The same fields are fine on an outflow, and an inflow without them is fine.
	in = monthly("k4")
	in.LateFee, in.AutoDebit = "1000", true
	if v := f.record(t, in); !v.AutoDebit || v.LateFee != "1000.00" {
		t.Fatalf("outflow view = %+v", v)
	}
	in = monthly("k5")
	in.Direction = "inflow"
	if v := f.record(t, in); v.AutoDebit || v.LateFee != "" {
		t.Fatalf("inflow view = %+v", v)
	}
	// Turning an outflow with a late fee into an inflow is rejected.
	out := monthly("k6")
	out.LateFee = "500"
	o := f.record(t, out)
	_, err = f.svc.UpdateObligation(ctx, service.UpdateObligationInput{ID: o.ID, Direction: sp("inflow"), IdempotencyKey: "u1", Source: "mcp"})
	if fieldOf(err) != "late_fee" {
		t.Fatalf("outflow with late fee turned into inflow: %v", err)
	}
}

// R28.22
func TestRecordInflowExample(t *testing.T) {
	f := obSetup(t)
	v := f.record(t, service.ObligationInput{Name: "salary", Amount: "4500000", Direction: "inflow",
		Frequency: "monthly", DueDay: ip(30), Currency: "COP", IdempotencyKey: "k1", Source: "mcp"})
	if v.Direction != "inflow" || v.Kind != "recurring" || v.AmountKind != "fixed" || v.Amount != "4500000.00" ||
		v.Frequency != "monthly" || !intIs(v.DueDay, 30) || !intIs(v.Interval, 1) || v.Currency != "COP" ||
		v.AutoDebit || v.LateFee != "" || v.Category != "" {
		t.Fatalf("view = %+v", v)
	}
	if got := f.get(t, v.ID); got.Direction != "inflow" || !intIs(got.DueDay, 30) || got.Amount != "4500000.00" {
		t.Fatalf("stored = %+v", got)
	}
}

// R31.5 at the service level.
func TestRecordObligationNaturalExample(t *testing.T) {
	f := obSetup(t)
	v := f.record(t, service.ObligationInput{Name: "internet", Amount: "90000", Frequency: "monthly",
		DueDay: ip(15), Currency: "COP", IdempotencyKey: "k1", Source: "mcp"})
	if v.Kind != "recurring" || v.Direction != "outflow" || v.Name != "internet" || v.AmountKind != "fixed" ||
		v.Amount != "90000.00" || v.Frequency != "monthly" || !intIs(v.Interval, 1) || !intIs(v.DueDay, 15) ||
		v.Currency != "COP" || v.WeekendRule != "none" || v.StartsOn != "2026-12-22" || v.EndsOn != "" ||
		v.AutoDebit || v.LateFee != "" || v.Account != "" || v.Category != "" || v.Source != "mcp" {
		t.Fatalf("view = %+v", v)
	}
}
