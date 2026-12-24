package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rprecigapuentes/luka/internal/bills"
	"github.com/rprecigapuentes/luka/internal/service"
)

// The views tests run on 2026-12-23 (a Wednesday), noon in Bogotá, which is
// the date of the vectors in the spec. Everything is synthetic.
var viewNow = time.Date(2026, 12, 23, 17, 0, 0, 0, time.UTC)

const viewToday = "2026-12-23"

// vSetup is obSetup with the clock on viewNow: f.svc records and reads.
func vSetup(t *testing.T) obFixture {
	t.Helper()
	f := obSetup(t)
	f.svc = f.at(t, viewNow)
	return f
}

// fakeDue is a DueSource over a fixed list. Like an honest source it returns
// only the items whose due date is inside the requested window, and it
// remembers the windows it was asked for. SourceName makes it a bills.Named.
type fakeDue struct {
	name  string
	items []bills.Item
	err   error

	mu    sync.Mutex
	calls [][2]string
}

var _ bills.DueSource = (*fakeDue)(nil)
var _ bills.Named = (*fakeDue)(nil)

func (d *fakeDue) SourceName() string { return d.name }

func (d *fakeDue) Due(_ context.Context, from, to string) ([]bills.Item, error) {
	d.mu.Lock()
	d.calls = append(d.calls, [2]string{from, to})
	d.mu.Unlock()
	if d.err != nil {
		return nil, d.err
	}
	var out []bills.Item
	for _, it := range d.items {
		if it.Due >= from && it.Due <= to {
			out = append(out, it)
		}
	}
	return out, nil
}

func (d *fakeDue) windows() [][2]string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([][2]string(nil), d.calls...)
}

// sitem is an unpaid COP outflow of a source; amount is in minor units.
func sitem(source, id, name, due string, minor int64) bills.Item {
	return bills.Item{ID: id, Name: name, Due: due, Amount: minor, Currency: "COP", Direction: "outflow", Source: source}
}

// oneOffBill records a one-off COP outflow.
func (f obFixture) oneOffBill(t *testing.T, name, due, amount string, mut func(*service.ObligationInput)) service.ObligationView {
	t.Helper()
	in := service.ObligationInput{Kind: "one_off", Name: name, Amount: amount, Currency: "COP", DueOn: due,
		IdempotencyKey: k("oo"), Source: "mcp"}
	if mut != nil {
		mut(&in)
	}
	return f.record(t, in)
}

func (f obFixture) upcoming(t *testing.T, days int, overdue *int) *service.UpcomingResult {
	t.Helper()
	res, err := f.svc.UpcomingPayments(context.Background(), service.UpcomingInput{Days: days, OverdueDays: overdue})
	if err != nil {
		t.Fatalf("UpcomingPayments(days %d): %v", days, err)
	}
	return res
}

func (f obFixture) pending(t *testing.T, overdue *int) *service.PendingResult {
	t.Helper()
	res, err := f.svc.PendingConfirmations(context.Background(), service.PendingInput{OverdueDays: overdue})
	if err != nil {
		t.Fatalf("PendingConfirmations: %v", err)
	}
	return res
}

func (f obFixture) commitments(t *testing.T, month string) *service.CommitmentsResult {
	t.Helper()
	res, err := f.svc.CommitmentsSummary(context.Background(), month)
	if err != nil {
		t.Fatalf("CommitmentsSummary(%s): %v", month, err)
	}
	return res
}

func names(list []service.DueItemView) []string {
	out := []string{}
	for _, it := range list {
		out = append(out, it.Name)
	}
	return out
}

func wantNames(t *testing.T, what string, list []service.DueItemView, want ...string) {
	t.Helper()
	got := names(list)
	if want == nil {
		want = []string{}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s = %v, want %v", what, got, want)
	}
}

func dueDates(list []service.DueItemView) []string {
	out := []string{}
	for _, it := range list {
		out = append(out, it.Due)
	}
	return out
}

func wantDirTotals(t *testing.T, what string, s service.SectionTotals, currency, outflow, inflow string) {
	t.Helper()
	got, ok := s[currency]
	if !ok || got.Outflow != outflow || got.Inflow != inflow {
		t.Fatalf("%s[%s] = %+v (present %v), want outflow %s inflow %s; whole section %+v", what, currency, got, ok, outflow, inflow, s)
	}
}

// dumpTables returns every row of the given tables (all tables when none is
// given) as one string, to compare the database before and after a call.
func (f obFixture) dumpTables(t *testing.T, tables ...string) string {
	t.Helper()
	raw := f.raw(t)
	if len(tables) == 0 {
		rows, err := raw.Query(`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var n string
			if err := rows.Scan(&n); err != nil {
				t.Fatal(err)
			}
			tables = append(tables, n)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		_ = rows.Close()
	}
	var b strings.Builder
	for _, tbl := range tables {
		rows, err := raw.Query(fmt.Sprintf(`SELECT * FROM %q ORDER BY 1`, tbl))
		if err != nil {
			t.Fatalf("dump %s: %v", tbl, err)
		}
		cols, _ := rows.Columns()
		fmt.Fprintf(&b, "== %s %v\n", tbl, cols)
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			fmt.Fprintln(&b, vals...)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		_ = rows.Close()
	}
	return b.String()
}

// R30.1, R27.11
func TestUpcomingWindow(t *testing.T) {
	f := vSetup(t)
	f.oneOffBill(t, "past", "2026-12-22", "100", nil)
	f.oneOffBill(t, "today", viewToday, "100", nil)
	f.oneOffBill(t, "d24", "2026-12-24", "100", nil)
	f.oneOffBill(t, "d26", "2026-12-26", "100", nil)
	f.oneOffBill(t, "d27", "2026-12-27", "100", nil)
	f.oneOffBill(t, "d25", "2026-12-25", "100", nil)

	res := f.upcoming(t, 3, nil)
	if res.Today != viewToday {
		t.Fatalf("today = %q, want %s", res.Today, viewToday)
	}
	// Today + 3 = 2026-12-26 is in, 2026-12-27 is out; ascending by due date.
	wantNames(t, "upcoming", res.Upcoming, "d24", "d25", "d26")
	if got := dueDates(res.Upcoming); !reflect.DeepEqual(got, []string{"2026-12-24", "2026-12-25", "2026-12-26"}) {
		t.Fatalf("due dates = %v", got)
	}
	wantNames(t, "due_today", res.DueToday, "today")
	wantNames(t, "overdue", res.Overdue, "past")

	// A wider window brings the rest in; a source is asked for the same window.
	src := &fakeDue{name: "debts"}
	f.svc.RegisterDueSource(src)
	f.upcoming(t, 4, nil)
	if got := src.windows(); len(got) == 0 || got[0] != [2]string{"2026-10-24", "2026-12-27"} {
		t.Fatalf("source windows = %v, want [2026-10-24 2026-12-27] (today-60, today+4)", got)
	}
	wantNames(t, "days 4", f.upcoming(t, 4, nil).Upcoming, "d24", "d25", "d26", "d27")
}

// R30.1b
func TestOverdueSection(t *testing.T) {
	f := vSetup(t)
	f.oneOffBill(t, "d20", "2026-12-20", "100", nil)
	f.oneOffBill(t, "d01", "2026-12-01", "100", nil)
	f.oneOffBill(t, "edge", "2026-10-24", "100", nil)
	f.oneOffBill(t, "toofar", "2026-10-23", "100", nil)
	f.oneOffBill(t, "today", viewToday, "100", nil)

	// Default 60 days: 2026-10-24 in, 2026-10-23 out; most overdue first.
	res := f.upcoming(t, 7, nil)
	wantNames(t, "overdue default", res.Overdue, "edge", "d01", "d20")
	if res.Overdue[0].DaysOverdue != 60 || res.Overdue[1].DaysOverdue != 22 || res.Overdue[2].DaysOverdue != 3 {
		t.Fatalf("days_overdue = %d %d %d, want 60 22 3", res.Overdue[0].DaysOverdue, res.Overdue[1].DaysOverdue, res.Overdue[2].DaysOverdue)
	}
	wantNames(t, "overdue 22", f.upcoming(t, 7, ip(22)).Overdue, "d01", "d20")
	wantNames(t, "overdue 21", f.upcoming(t, 7, ip(21)).Overdue, "d20")
	wantNames(t, "overdue 366", f.upcoming(t, 7, ip(366)).Overdue, "toofar", "edge", "d01", "d20")
	res = f.upcoming(t, 7, ip(0))
	wantNames(t, "overdue 0", res.Overdue)
	wantNames(t, "overdue 0 keeps due today", res.DueToday, "today")
}

// R30.1c
func TestDueTodaySection(t *testing.T) {
	f := vSetup(t)
	f.oneOffBill(t, "once", viewToday, "100", nil)
	f.bill(t, func(in *service.ObligationInput) { in.Name, in.DueDay = "monthly23", ip(23) })
	f.oneOffBill(t, "yesterday", "2026-12-22", "100", nil)
	f.oneOffBill(t, "tomorrow", "2026-12-24", "100", nil)

	res := f.upcoming(t, 7, nil)
	wantNames(t, "due_today", res.DueToday, "monthly23", "once")
	for _, it := range res.DueToday {
		if it.Due != viewToday || it.DaysOverdue != 0 {
			t.Fatalf("due today item %+v", it)
		}
	}
	wantNames(t, "overdue", res.Overdue, "yesterday")
	wantNames(t, "upcoming", res.Upcoming, "tomorrow")
}

// R30.1d
func TestUpcomingDaysZero(t *testing.T) {
	f := vSetup(t)
	f.oneOffBill(t, "late", "2026-12-10", "100", nil)
	f.oneOffBill(t, "today", viewToday, "200", nil)
	f.oneOffBill(t, "tomorrow", "2026-12-24", "300", nil)

	res := f.upcoming(t, 0, nil)
	wantNames(t, "overdue", res.Overdue, "late")
	wantNames(t, "due_today", res.DueToday, "today")
	wantNames(t, "upcoming", res.Upcoming)
	if len(res.Totals.Upcoming) != 0 {
		t.Fatalf("upcoming totals with days 0 = %+v, want none", res.Totals.Upcoming)
	}
	wantDirTotals(t, "due_today totals", res.Totals.DueToday, "COP", "200.00", "0.00")
}

// R30.1e
func TestUpcomingDaysRange(t *testing.T) {
	f := vSetup(t)
	for _, days := range []int{-1, 367, math.MaxInt32} {
		_, err := f.svc.UpcomingPayments(context.Background(), service.UpcomingInput{Days: days})
		if fieldOf(err) != "days" {
			t.Fatalf("days %d: err = %v, want invalid_argument naming days", days, err)
		}
	}
	for _, days := range []int{0, 1, 366} {
		f.upcoming(t, days, nil)
	}
}

// R30.1f
func TestOverdueDaysRange(t *testing.T) {
	f := vSetup(t)
	for _, od := range []int{-1, 367} {
		_, err := f.svc.UpcomingPayments(context.Background(), service.UpcomingInput{Days: 7, OverdueDays: ip(od)})
		if fieldOf(err) != "overdue_days" {
			t.Fatalf("overdue_days %d: err = %v, want invalid_argument naming overdue_days", od, err)
		}
	}
	for _, od := range []int{0, 366} {
		f.upcoming(t, 7, ip(od))
	}
}

// R30.2
func TestUpcomingItemFields(t *testing.T) {
	f := vSetup(t)
	variable := f.bill(t, func(in *service.ObligationInput) {
		in.Name, in.Payee, in.AmountKind = "internet", "ISP", "variable"
		in.Amount, in.AmountMin, in.AmountMax = "90000", "80000", "120000"
		in.AutoDebit, in.LateFee = true, "15000"
	})
	fixed := f.bill(t, func(in *service.ObligationInput) {
		in.Name, in.DueDay, in.Amount = "rent", ip(30), "1200000"
	})

	res := f.upcoming(t, 10, nil)
	if len(res.Overdue) != 1 || len(res.Upcoming) != 1 || len(res.DueToday) != 0 {
		t.Fatalf("overdue %v upcoming %v due_today %v", names(res.Overdue), names(res.Upcoming), names(res.DueToday))
	}
	got := res.Overdue[0]
	want := service.DueItemView{
		ObligationID: variable.ID, ItemID: variable.ID + ":2026-12-15", Name: "internet", Payee: "ISP", Due: "2026-12-15",
		Amount: "90000.00", AmountKind: "variable", AmountMin: "80000.00", AmountMax: "120000.00", Currency: "COP",
		Direction: "outflow", Source: service.ObligationsSource, AutoDebit: true, LateFee: "15000.00", DaysOverdue: 8,
	}
	if got != want {
		t.Fatalf("overdue item =\n%+v\nwant\n%+v", got, want)
	}
	got = res.Upcoming[0]
	want = service.DueItemView{
		ObligationID: fixed.ID, ItemID: fixed.ID + ":2026-12-30", Name: "rent", Due: "2026-12-30", Amount: "1200000.00",
		AmountKind: "fixed", Currency: "COP", Direction: "outflow", Source: service.ObligationsSource,
	}
	if got != want {
		t.Fatalf("upcoming item =\n%+v\nwant\n%+v", got, want)
	}
	b, err := json.Marshal(res.Overdue[0])
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"obligation_id"`, `"item_id"`, `"name"`, `"payee"`, `"due"`, `"amount"`, `"amount_kind"`, `"currency"`, `"auto_debit"`, `"late_fee"`, `"days_overdue"`, `"source"`} {
		if !strings.Contains(string(b), key) {
			t.Fatalf("JSON %s lacks %s", b, key)
		}
	}
}

// R30.2b
func TestUpcomingExcludesSettled(t *testing.T) {
	f := vSetup(t)
	ob := f.bill(t, nil) // 2026-12-15 overdue, 2027-01-15 next
	f.oneOffBill(t, "invoice", "2026-12-28", "5000", nil)
	skipped := f.oneOffBill(t, "skipme", "2026-12-20", "5000", nil)
	f.oneOffBill(t, "open", "2026-12-21", "5000", nil)

	wantNames(t, "before", f.upcoming(t, 30, nil).Overdue, "internet", "skipme", "open")
	f.mark(t, mp(ob.ID, billDue))
	skip := mp(skipped.ID, "2026-12-20")
	skip.Skip = true
	f.mark(t, skip)
	res := f.upcoming(t, 30, nil)
	wantNames(t, "overdue after paid and skipped", res.Overdue, "open")
	wantNames(t, "upcoming after", res.Upcoming, "invoice", "internet")
	wantDirTotals(t, "overdue totals", res.Totals.Overdue, "COP", "5000.00", "0.00")

	// Voiding the payment brings the occurrence back (R29.8c).
	f.voidPayment(t, vp(ob.ID, billDue))
	wantNames(t, "after void", f.upcoming(t, 30, nil).Overdue, "internet", "open")
}

// R30.2d: the vector, today 2026-12-23, ends_on 2026-12-20, unpaid due 2026-12-15.
func TestEndedObligationOverdueStillListed(t *testing.T) {
	f := vSetup(t)
	ended := f.bill(t, func(in *service.ObligationInput) { in.Name, in.EndsOn = "ended", "2026-12-20" })
	f.bill(t, func(in *service.ObligationInput) { in.Name, in.DueDay, in.EndsOn = "after-end", ip(22), "2026-12-20" })

	res := f.upcoming(t, 60, nil)
	wantNames(t, "overdue", res.Overdue, "ended")
	if res.Overdue[0].Due != "2026-12-15" || res.Overdue[0].ObligationID != ended.ID || res.Overdue[0].DaysOverdue != 8 {
		t.Fatalf("item = %+v", res.Overdue[0])
	}
	wantNames(t, "upcoming (nothing after ends_on)", res.Upcoming)
	wantNames(t, "due_today", res.DueToday)
	wantNames(t, "pending", itemsOf(f.pending(t, nil)), "ended")
	// Out of overdue_days (8 days ago) it is not listed.
	wantNames(t, "overdue 7", f.upcoming(t, 60, ip(7)).Overdue)
}

func itemsOf(p *service.PendingResult) []service.DueItemView { return p.Items }

// R30.2c
func TestUpcomingAutoDebitListed(t *testing.T) {
	f := vSetup(t)
	f.bill(t, func(in *service.ObligationInput) { in.Name, in.DueDay, in.AutoDebit = "autopay", ip(23), true })
	f.bill(t, func(in *service.ObligationInput) { in.Name, in.DueDay, in.AutoDebit = "autopay-late", ip(20), true })

	res := f.upcoming(t, 7, nil)
	wantNames(t, "due_today", res.DueToday, "autopay")
	wantNames(t, "overdue", res.Overdue, "autopay-late")
	if !res.DueToday[0].AutoDebit || !res.Overdue[0].AutoDebit {
		t.Fatalf("auto_debit not flagged: %+v %+v", res.DueToday[0], res.Overdue[0])
	}
	wantNames(t, "pending keeps auto-debit", itemsOf(f.pending(t, nil)), "autopay-late", "autopay")
	// Nothing is deducted: the account keeps its balance (R29.12).
	if got := f.balance(t, "nu"); got != "200000.00" {
		t.Fatalf("balance = %s, want 200000.00", got)
	}
}

// bulk records n one-off obligations "n000".. due on 2026-12-24 + i, amount 1000.
func (f obFixture) bulk(t *testing.T, n int) {
	t.Helper()
	start, _ := time.Parse("2006-01-02", "2026-12-24")
	for i := 0; i < n; i++ {
		f.oneOffBill(t, fmt.Sprintf("n%03d", i), start.AddDate(0, 0, i).Format("2006-01-02"), "1000", nil)
	}
}

// R30.3
func TestUpcomingTruncation(t *testing.T) {
	f := vSetup(t)
	f.bulk(t, 120) // due 2026-12-24 .. 2027-04-22

	// days 100 reaches the 100th item (2027-04-03): nothing is cut.
	res := f.upcoming(t, 100, nil)
	if len(res.Upcoming) != 100 || res.Remaining != 0 || res.Hint != "" {
		t.Fatalf("days 100: %d items, remaining %d, hint %q", len(res.Upcoming), res.Remaining, res.Hint)
	}
	res = f.upcoming(t, 101, nil)
	if len(res.Upcoming) != 100 || res.Remaining != 1 {
		t.Fatalf("days 101: %d items, remaining %d", len(res.Upcoming), res.Remaining)
	}
	res = f.upcoming(t, 366, nil)
	if len(res.Upcoming) != 100 || res.Remaining != 20 {
		t.Fatalf("days 366: %d items, remaining %d", len(res.Upcoming), res.Remaining)
	}
	for i, it := range res.Upcoming {
		if it.Name != fmt.Sprintf("n%03d", i) {
			t.Fatalf("item %d = %s, want the first 100 by date", i, it.Name)
		}
	}

	// The cut runs over the three sections in order: overdue, due today, upcoming.
	f.oneOffBill(t, "late1", "2026-12-01", "1000", nil)
	f.oneOffBill(t, "late2", "2026-12-02", "1000", nil)
	f.oneOffBill(t, "late3", "2026-12-03", "1000", nil)
	f.oneOffBill(t, "today", viewToday, "1000", nil)
	res = f.upcoming(t, 366, nil)
	if len(res.Overdue) != 3 || len(res.DueToday) != 1 || len(res.Upcoming) != 96 || res.Remaining != 24 {
		t.Fatalf("sections %d/%d/%d, remaining %d; want 3/1/96, 24", len(res.Overdue), len(res.DueToday), len(res.Upcoming), res.Remaining)
	}
}

// R30.3b
func TestUpcomingRemainingHint(t *testing.T) {
	f := vSetup(t)
	f.bulk(t, 120)
	res := f.upcoming(t, 366, nil)
	if res.Remaining != 20 || res.Hint == "" {
		t.Fatalf("remaining %d, hint %q; want 20 and a hint", res.Remaining, res.Hint)
	}
	res = f.upcoming(t, 30, nil)
	if res.Remaining != 0 || res.Hint != "" {
		t.Fatalf("uncut: remaining %d, hint %q", res.Remaining, res.Hint)
	}
	b, _ := json.Marshal(f.upcoming(t, 366, nil))
	if !strings.Contains(string(b), `"remaining":20`) || !strings.Contains(string(b), `"hint":`) {
		t.Fatalf("JSON lacks remaining/hint: %.300s", b)
	}
}

// R30.3c
func TestUpcomingTotalsFullWindow(t *testing.T) {
	f := vSetup(t)
	f.bulk(t, 120)
	f.oneOffBill(t, "late", "2026-12-01", "7", nil)
	res := f.upcoming(t, 366, nil)
	if len(res.Upcoming) != 99 || res.Remaining != 21 { // 1 overdue + 99 upcoming shown
		t.Fatalf("shown %d upcoming, remaining %d", len(res.Upcoming), res.Remaining)
	}
	wantDirTotals(t, "upcoming totals", res.Totals.Upcoming, "COP", "120000.00", "0.00")
	wantDirTotals(t, "overdue totals", res.Totals.Overdue, "COP", "7.00", "0.00")
}

// R30.4
func TestUpcomingTotalsPerCurrency(t *testing.T) {
	f := vSetup(t)
	f.bill(t, nil) // COP outflow 90000, overdue 2026-12-15
	f.salary(t)    // COP inflow 4500000, overdue 2026-12-15
	f.oneOffBill(t, "cop2", "2026-12-16", "10", nil)
	f.oneOffBill(t, "usd", "2026-12-17", "12.50", func(in *service.ObligationInput) { in.Currency = "USD" })
	f.oneOffBill(t, "usd-today", viewToday, "3", func(in *service.ObligationInput) { in.Currency = "USD" })
	f.oneOffBill(t, "eur", "2026-12-25", "40", func(in *service.ObligationInput) { in.Currency = "EUR" })
	f.oneOffBill(t, "eur-in", "2026-12-26", "5.25", func(in *service.ObligationInput) { in.Currency, in.Direction = "EUR", "inflow" })

	res := f.upcoming(t, 10, nil)
	wantDirTotals(t, "overdue", res.Totals.Overdue, "COP", "90010.00", "4500000.00")
	wantDirTotals(t, "overdue", res.Totals.Overdue, "USD", "12.50", "0.00")
	if _, ok := res.Totals.Overdue["EUR"]; ok || len(res.Totals.Overdue) != 2 {
		t.Fatalf("overdue totals = %+v, want COP and USD only", res.Totals.Overdue)
	}
	wantDirTotals(t, "due_today", res.Totals.DueToday, "USD", "3.00", "0.00")
	if len(res.Totals.DueToday) != 1 {
		t.Fatalf("due_today totals = %+v, want USD only", res.Totals.DueToday)
	}
	wantDirTotals(t, "upcoming", res.Totals.Upcoming, "EUR", "40.00", "5.25")
	if len(res.Totals.Upcoming) != 1 {
		t.Fatalf("upcoming totals = %+v, want EUR only", res.Totals.Upcoming)
	}
}

// R30.4b, R29.13: an unconfirmed inflow is listed, marked, and moves no balance.
func TestUpcomingShowsInflowMarked(t *testing.T) {
	f := vSetup(t)
	before, err := f.svc.Balances(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	f.bill(t, func(in *service.ObligationInput) { in.Name, in.DueDay = "internet", ip(26) })
	f.salary(t) // due the 15th: overdue now, 2027-01-15 later
	f.record(t, service.ObligationInput{Name: "client payment", Direction: "inflow", Amount: "800000", Currency: "COP",
		Frequency: "monthly", DueDay: ip(28), StartsOn: "2026-12-01", IdempotencyKey: k("cl"), Source: "mcp"})

	res := f.upcoming(t, 10, nil)
	wantNames(t, "overdue", res.Overdue, "salary")
	wantNames(t, "upcoming", res.Upcoming, "internet", "client payment")
	if res.Overdue[0].Direction != "inflow" || res.Upcoming[0].Direction != "outflow" || res.Upcoming[1].Direction != "inflow" {
		t.Fatalf("directions: %+v %+v", res.Overdue, res.Upcoming)
	}
	if res.Overdue[0].LateFee != "" || res.Overdue[0].AutoDebit {
		t.Fatalf("an inflow has no late fee or auto-debit: %+v", res.Overdue[0])
	}
	wantDirTotals(t, "overdue totals", res.Totals.Overdue, "COP", "0.00", "4500000.00")
	wantDirTotals(t, "upcoming totals", res.Totals.Upcoming, "COP", "90000.00", "800000.00")
	after, err := f.svc.Balances(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) || len(f.txs(t)) != 0 {
		t.Fatalf("an unconfirmed inflow changed balances or wrote a transaction: %+v -> %+v", before, after)
	}
}

// R30.5
func TestUpcomingMergesSources(t *testing.T) {
	f := vSetup(t)
	f.oneOffBill(t, "ob26", "2026-12-26", "100", nil)
	f.oneOffBill(t, "ob28", "2026-12-28", "100", nil)
	f.oneOffBill(t, "obold", "2026-12-20", "100", nil)
	late := int64(5000)
	src := &fakeDue{name: "debts", items: []bills.Item{
		sitem("debts", "i27", "loan", "2026-12-27", 15000000),
		{ID: "iauto", Name: "card", Due: "2026-12-29", Amount: 2500000, Currency: "COP", Direction: "outflow", Source: "debts", AutoDebit: true, LateFee: &late},
		sitem("debts", "iold", "old loan", "2026-12-10", 15000000),
		{ID: "iin", Name: "owed to me", Due: "2026-12-30", Amount: 100000, Currency: "COP", Direction: "inflow", Source: "debts"},
	}}
	f.svc.RegisterDueSource(src)

	res := f.upcoming(t, 10, nil)
	wantNames(t, "overdue", res.Overdue, "old loan", "obold")
	wantNames(t, "upcoming", res.Upcoming, "ob26", "loan", "ob28", "card", "owed to me")
	loan, card := res.Upcoming[1], res.Upcoming[3]
	if loan.Source != "debts" || loan.AutoDebit || loan.ItemID != "i27" || loan.ObligationID != "" || loan.Amount != "150000.00" || loan.Currency != "COP" || loan.Direction != "outflow" {
		t.Fatalf("source item = %+v", loan)
	}
	if card.Source != "debts" || !card.AutoDebit || card.LateFee != "50.00" || card.Amount != "25000.00" {
		t.Fatalf("source item with auto-debit = %+v", card)
	}
	if res.Upcoming[0].Source != service.ObligationsSource || res.Overdue[1].DaysOverdue != 3 || res.Overdue[0].DaysOverdue != 13 {
		t.Fatalf("obligation item or days overdue: %+v %+v", res.Upcoming[0], res.Overdue)
	}
	wantDirTotals(t, "upcoming totals", res.Totals.Upcoming, "COP", "175200.00", "1000.00") // 100+150000+100+25000 outflow
	// The source is asked for the whole window: today-60 to today+10.
	if got := src.windows(); len(got) != 1 || got[0] != [2]string{"2026-10-24", "2027-01-02"} {
		t.Fatalf("source windows = %v, want [[2026-10-24 2027-01-02]]", got)
	}
}

// R30.5b: ties on due date go by name, then source, then id, so the 100-item cut is stable.
func TestUpcomingTieBreakDeterministic(t *testing.T) {
	f := vSetup(t)
	const due = "2026-12-30"
	type key struct{ name, source, id string }
	var all []key
	// Two obligations with one name; ids are consecutive so neither is a prefix of the other.
	a := f.oneOffBill(t, "dup", due, "1", nil)
	b := f.oneOffBill(t, "dup", due, "1", nil)
	all = append(all, key{"dup", service.ObligationsSource, a.ID}, key{"dup", service.ObligationsSource, b.ID})
	for i := 104; i >= 0; i-- { // recorded in reverse name order
		ob := f.oneOffBill(t, fmt.Sprintf("n%03d", i), due, "1", nil)
		all = append(all, key{ob.Name, service.ObligationsSource, ob.ID})
	}
	src := &fakeDue{name: "mixed", items: []bills.Item{
		sitem("zzz", "a", "n000", due, 100), sitem("aaa", "x", "n000", due, 100), sitem("aaa", "b", "n000", due, 100),
		sitem("zzz", "q", "dup", due, 100), sitem("aaa", "q", "dup", due, 100),
	}}
	f.svc.RegisterDueSource(src)
	for _, it := range src.items {
		all = append(all, key{it.Name, it.Source, it.ID})
	}
	sort.Slice(all, func(i, j int) bool {
		x, y := all[i], all[j]
		if x.name != y.name {
			return x.name < y.name
		}
		if x.source != y.source {
			return x.source < y.source
		}
		return x.id < y.id
	})

	res := f.upcoming(t, 10, nil)
	if len(res.Upcoming) != 100 || res.Remaining != len(all)-100 {
		t.Fatalf("%d items, remaining %d, want 100 and %d", len(res.Upcoming), res.Remaining, len(all)-100)
	}
	for i, it := range res.Upcoming {
		id := it.ObligationID
		if id == "" {
			id = it.ItemID
		}
		if got := (key{it.Name, it.Source, id}); got != all[i] {
			t.Fatalf("item %d = %+v, want %+v (name, then source, then id)", i, got, all[i])
		}
	}
	for n := 0; n < 3; n++ {
		if again := f.upcoming(t, 10, nil); !reflect.DeepEqual(again, res) {
			t.Fatalf("call %d differs from the first", n+2)
		}
	}
}

// R30.6c
func TestSourceMultipleItemsInWindow(t *testing.T) {
	f := vSetup(t)
	src := &fakeDue{name: "debts", items: []bills.Item{
		sitem("debts", "inst-1", "car loan", "2026-12-28", 30000000),
		sitem("debts", "inst-2", "car loan", "2026-12-28", 30000000), // same name and date, other id
		sitem("debts", "inst-3", "car loan", "2026-12-29", 30000000),
	}}
	f.svc.RegisterDueSource(src)
	res := f.upcoming(t, 10, nil)
	if len(res.Upcoming) != 3 {
		t.Fatalf("listed %v, want all three installments (nothing is deduplicated)", names(res.Upcoming))
	}
	got := []string{res.Upcoming[0].ItemID, res.Upcoming[1].ItemID, res.Upcoming[2].ItemID}
	if !reflect.DeepEqual(got, []string{"inst-1", "inst-2", "inst-3"}) {
		t.Fatalf("item ids = %v", got)
	}
	wantDirTotals(t, "totals", res.Totals.Upcoming, "COP", "900000.00", "0.00")
	if c := f.commitments(t, "2026-12").Currencies["COP"]; c.OutflowCount != 3 || c.FixedCommitments != "900000.00" {
		t.Fatalf("commitments = %+v", c)
	}
}

// R30.6d
func TestSourcePaidItemFiltering(t *testing.T) {
	f := vSetup(t)
	paid := sitem("debts", "p", "paid installment", "2026-12-05", 10000000)
	paid.Paid = true
	paidFuture := sitem("debts", "pf", "paid ahead", "2026-12-28", 10000000)
	paidFuture.Paid = true
	src := &fakeDue{name: "debts", items: []bills.Item{
		paid, paidFuture,
		sitem("debts", "u1", "late installment", "2026-12-10", 10000000),
		sitem("debts", "u2", "next installment", "2026-12-30", 10000000),
	}}
	f.svc.RegisterDueSource(src)

	res := f.upcoming(t, 10, nil)
	wantNames(t, "overdue", res.Overdue, "late installment")
	wantNames(t, "upcoming", res.Upcoming, "next installment")
	wantNames(t, "pending", itemsOf(f.pending(t, nil)), "late installment")
	wantDirTotals(t, "overdue totals", res.Totals.Overdue, "COP", "100000.00", "0.00")

	c := f.commitments(t, "2026-12").Currencies["COP"]
	wantNames(t, "commitments items", c.Items, "paid installment", "late installment", "paid ahead", "next installment")
	if c.OutflowCount != 4 || c.FixedCommitments != "400000.00" {
		t.Fatalf("commitments = %+v, want the paid items counted too", c)
	}
}

// R30.6f: a source returns the paid items of closed debts; commitments counts them, an unpaid view does not.
func TestSourceClosedDebtInCommitments(t *testing.T) {
	f := vSetup(t)
	closed := sitem("debts", "closed-1", "closed loan", "2026-12-12", 20000000)
	closed.Paid = true
	src := &fakeDue{name: "debts", items: []bills.Item{closed, sitem("debts", "open-1", "open loan", "2026-12-20", 5000000)}}
	f.svc.RegisterDueSource(src)

	res := f.commitments(t, "2026-12")
	c := res.Currencies["COP"]
	wantNames(t, "items", c.Items, "closed loan", "open loan")
	if c.FixedCommitments != "250000.00" || c.OutflowCount != 2 {
		t.Fatalf("commitments = %+v", c)
	}
	if got := src.windows(); len(got) != 1 || got[0] != [2]string{"2026-12-01", "2026-12-31"} {
		t.Fatalf("source windows = %v, want [[2026-12-01 2026-12-31]] (the month)", got)
	}
	wantNames(t, "upcoming", f.upcoming(t, 10, nil).Overdue, "open loan")
}

// R30.6b
func TestUpcomingSourceFailure(t *testing.T) {
	f := vSetup(t)
	f.oneOffBill(t, "ob26", "2026-12-26", "100", nil)
	f.oneOffBill(t, "obold", "2026-12-20", "100", nil)
	bad := &fakeDue{name: "debts", err: errors.New("database is locked")}
	good := &fakeDue{name: "cards", items: []bills.Item{sitem("cards", "c1", "visa", "2026-12-27", 100)}}
	f.svc.RegisterDueSource(bad)
	f.svc.RegisterDueSource(good)

	res, err := f.svc.UpcomingPayments(context.Background(), service.UpcomingInput{Days: 10})
	if err != nil {
		t.Fatalf("a failing source must not fail the view: %v", err)
	}
	wantNames(t, "upcoming", res.Upcoming, "ob26", "visa")
	wantNames(t, "overdue", res.Overdue, "obold")
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "debts") || strings.Contains(res.Warnings[0], "cards") {
		t.Fatalf("warnings = %v, want one naming the failed source debts", res.Warnings)
	}
	p := f.pending(t, nil)
	wantNames(t, "pending", p.Items, "obold")
	if len(p.Warnings) != 1 || !strings.Contains(p.Warnings[0], "debts") {
		t.Fatalf("pending warnings = %v", p.Warnings)
	}
	c := f.commitments(t, "2026-12")
	if len(c.Warnings) != 1 || !strings.Contains(c.Warnings[0], "debts") || c.Currencies["COP"].OutflowCount != 3 {
		t.Fatalf("commitments warnings = %v, currencies %+v", c.Warnings, c.Currencies)
	}
	// No failure, no warnings.
	bad.err = nil
	if res := f.upcoming(t, 10, nil); len(res.Warnings) != 0 {
		t.Fatalf("warnings = %v, want none", res.Warnings)
	}
}

// R30.6e
func TestSourceDataNotCopied(t *testing.T) {
	f := vSetup(t)
	ob := f.bill(t, nil)
	f.mark(t, mp(ob.ID, billDue))
	f.salary(t)
	paid := sitem("debts", "p", "paid installment", "2026-12-05", 10000000)
	paid.Paid = true
	f.svc.RegisterDueSource(&fakeDue{name: "debts", items: []bills.Item{
		paid, sitem("debts", "u1", "late installment", "2026-12-10", 10000000), sitem("debts", "u2", "next installment", "2026-12-30", 10000000),
	}})

	tables := []string{"obligations", "obligation_payments"}
	before := f.dumpTables(t, tables...)
	if f.count(t) != 2 {
		t.Fatalf("%d obligations, want 2", f.count(t))
	}
	calls := map[string]func(){
		"upcoming":    func() { f.upcoming(t, 30, nil) },
		"upcoming 0":  func() { f.upcoming(t, 0, ip(366)) },
		"pending":     func() { f.pending(t, nil) },
		"commitments": func() { f.commitments(t, "2026-12") },
	}
	for _, name := range []string{"upcoming", "upcoming 0", "pending", "commitments"} {
		calls[name]()
		if after := f.dumpTables(t, tables...); after != before {
			t.Fatalf("%s changed the obligation tables:\n%s\n--- after ---\n%s", name, before, after)
		}
	}
	if !strings.Contains(before, "== obligations") || strings.Contains(before, "installment") {
		t.Fatalf("unexpected dump: %s", before)
	}
}

// R30.7
func TestCommitmentsSummary(t *testing.T) {
	f := vSetup(t)
	f.bill(t, nil) // internet 90000, 2026-12-15
	f.bill(t, func(in *service.ObligationInput) { in.Name, in.DueDay, in.Amount = "rent", ip(1), "1200000" })
	f.bill(t, func(in *service.ObligationInput) {
		in.Name, in.DueDay, in.AmountKind, in.Amount, in.AmountMin, in.AmountMax = "electricity", ip(10), "variable", "150000", "100000", "250000"
	})
	f.bill(t, func(in *service.ObligationInput) { // Mondays of December 2026: 7, 14, 21, 28
		in.Name, in.Frequency, in.DueDay, in.DueWeekday, in.Amount = "gym", "weekly", nil, ip(1), "20000"
	})
	f.oneOffBill(t, "invoice", "2026-12-18", "50000", nil)
	f.oneOffBill(t, "january invoice", "2027-01-05", "999", nil)
	f.salary(t) // 4500000, the 15th
	f.record(t, service.ObligationInput{Name: "freelance", Direction: "inflow", AmountKind: "variable", Amount: "1000000",
		AmountMin: "500000", AmountMax: "2000000", Currency: "COP", Frequency: "monthly", DueDay: ip(20),
		StartsOn: "2026-12-01", IdempotencyKey: k("fr"), Source: "mcp"})
	f.oneOffBill(t, "usd sub", "2026-12-05", "12.50", func(in *service.ObligationInput) { in.Currency = "USD" })

	res := f.commitments(t, "2026-12")
	if res.Month != "2026-12" || len(res.Currencies) != 2 {
		t.Fatalf("month %q, currencies %v", res.Month, res.Currencies)
	}
	c := res.Currencies["COP"]
	// Fixed: 90000 + 1200000 + 4*20000 + 50000. Variable: electricity 150000.
	if c.FixedCommitments != "1420000.00" || c.VariableCommitments != "150000.00" || c.FixedIncome != "4500000.00" ||
		c.VariableIncome != "1000000.00" || c.Difference != "3080000.00" || c.OutflowCount != 8 || c.InflowCount != 2 {
		t.Fatalf("COP = %+v", c)
	}
	if len(c.Items) != 10 {
		t.Fatalf("%d COP items, want 10: %v", len(c.Items), names(c.Items))
	}
	wantDue := []string{"2026-12-01", "2026-12-07", "2026-12-10", "2026-12-14", "2026-12-15", "2026-12-15", "2026-12-18", "2026-12-20", "2026-12-21", "2026-12-28"}
	if got := dueDates(c.Items); !reflect.DeepEqual(got, wantDue) {
		t.Fatalf("item dates = %v, want %v", got, wantDue)
	}
	for _, it := range c.Items {
		if it.Source != service.ObligationsSource || it.Status == "" {
			t.Fatalf("item %+v lacks source or status", it)
		}
	}
	u := res.Currencies["USD"]
	if u.FixedCommitments != "12.50" || u.FixedIncome != "0.00" || u.Difference != "-12.50" || u.VariableCommitments != "0.00" ||
		u.VariableIncome != "0.00" || u.OutflowCount != 1 || u.InflowCount != 0 {
		t.Fatalf("USD = %+v", u)
	}
	// January sees the monthly ones and the January invoice, not December's.
	jan := f.commitments(t, "2027-01").Currencies["COP"]
	if jan.OutflowCount != 8 || jan.FixedCommitments != "1370999.00" || jan.VariableCommitments != "150000.00" || jan.InflowCount != 2 {
		t.Fatalf("january = %+v", jan)
	}
	if got := f.commitments(t, "2026-11"); len(got.Currencies) != 0 {
		t.Fatalf("november (before every starts_on) = %+v, want no currencies", got.Currencies)
	}
}

// R30.7e
func TestCommitmentsDifference(t *testing.T) {
	f := vSetup(t)
	usd := func(in *service.ObligationInput) { in.Currency = "USD" }
	f.oneOffBill(t, "income", "2026-12-20", "100.10", func(in *service.ObligationInput) { usd(in); in.Direction = "inflow" })
	f.oneOffBill(t, "bill", "2026-12-21", "100.07", usd)
	f.oneOffBill(t, "eur bill", "2026-12-21", "1500.50", func(in *service.ObligationInput) { in.Currency = "EUR" })
	f.oneOffBill(t, "eur in", "2026-12-22", "1000.00", func(in *service.ObligationInput) { in.Currency, in.Direction = "EUR", "inflow" })
	f.oneOffBill(t, "cop in", "2026-12-22", "300.00", func(in *service.ObligationInput) { in.Direction = "inflow" })
	res := f.commitments(t, "2026-12")
	if got := res.Currencies["USD"].Difference; got != "0.03" {
		t.Fatalf("USD difference = %s, want 0.03 (exact minor units)", got)
	}
	if got := res.Currencies["EUR"].Difference; got != "-500.50" {
		t.Fatalf("EUR difference = %s, want -500.50", got)
	}
	cop := res.Currencies["COP"]
	if cop.Difference != "300.00" || cop.FixedCommitments != "0.00" {
		t.Fatalf("COP = %+v, want income 300.00 and no commitments", cop)
	}
	// Currencies are never added together.
	if res.Currencies["EUR"].FixedIncome != "1000.00" || res.Currencies["USD"].FixedIncome != "100.10" {
		t.Fatalf("incomes: %+v %+v", res.Currencies["EUR"], res.Currencies["USD"])
	}
}

// R30.7b
func TestCommitmentsCountsAllStatuses(t *testing.T) {
	f := vSetup(t)
	gym := f.bill(t, func(in *service.ObligationInput) { // Mondays of December 2026: 7, 14, 21, 28
		in.Name, in.Frequency, in.DueDay, in.DueWeekday, in.Amount = "gym", "weekly", nil, ip(1), "20000"
	})
	paid := mp(gym.ID, "2026-12-07")
	paid.Amount = "25000" // the transaction differs from the expected amount
	f.mark(t, paid)
	skip := mp(gym.ID, "2026-12-14")
	skip.Skip = true
	f.mark(t, skip)

	c := f.commitments(t, "2026-12").Currencies["COP"]
	if c.OutflowCount != 4 || c.FixedCommitments != "80000.00" {
		t.Fatalf("COP = %+v, want 4 occurrences at 20000 (the stored expected amount, not the 25000 paid)", c)
	}
	var status []string
	for _, it := range c.Items {
		status = append(status, it.Status)
	}
	if want := []string{"paid", "skipped", "overdue", "pending"}; !reflect.DeepEqual(status, want) {
		t.Fatalf("statuses = %v, want %v", status, want)
	}

	// Terms change: stored amounts stay, the others follow the new terms.
	amt := "30000"
	f.update(t, service.UpdateObligationInput{ID: gym.ID, Amount: &amt, IdempotencyKey: k("up"), Source: "mcp"})
	c = f.commitments(t, "2026-12").Currencies["COP"]
	if c.FixedCommitments != "100000.00" { // paid 20000 + skipped 20000 + 2 x 30000
		t.Fatalf("after update: %+v, want 100000.00", c)
	}
	// Voiding a payment keeps the occurrence counted, now at the current terms.
	f.voidPayment(t, vp(gym.ID, "2026-12-14"))
	c = f.commitments(t, "2026-12").Currencies["COP"]
	if c.OutflowCount != 4 || c.FixedCommitments != "110000.00" {
		t.Fatalf("after void: %+v, want 4 and 110000.00", c)
	}
}

// R28.12e: paid in January at 100, amount updated to 200, January commitments stay 100.
func TestPaidMonthCommitmentsStable(t *testing.T) {
	f := obSetup(t)
	f.svc = f.at(t, time.Date(2027, 1, 20, 17, 0, 0, 0, time.UTC))
	ob := f.bill(t, func(in *service.ObligationInput) { in.Name, in.Amount, in.StartsOn = "streaming", "100", "2027-01-01" })
	f.mark(t, mp(ob.ID, "2027-01-15"))

	if c := f.commitments(t, "2027-01").Currencies["COP"]; c.FixedCommitments != "100.00" || c.OutflowCount != 1 {
		t.Fatalf("january before the update = %+v", c)
	}
	amt := "200"
	f.update(t, service.UpdateObligationInput{ID: ob.ID, Amount: &amt, IdempotencyKey: k("up"), Source: "mcp"})
	if ps := f.live(t, ob.ID); len(ps) != 1 || ps[0].ExpectedAmount != "100.00" {
		t.Fatalf("stored expected amount = %+v, want 100.00", ps)
	}
	if c := f.commitments(t, "2027-01").Currencies["COP"]; c.FixedCommitments != "100.00" {
		t.Fatalf("january after the update = %+v, want 100.00", c)
	}
	// An unpaid month follows the current terms.
	if c := f.commitments(t, "2027-02").Currencies["COP"]; c.FixedCommitments != "200.00" {
		t.Fatalf("february = %+v, want 200.00", c)
	}
}

// R30.7c
func TestCommitmentsIncludesSources(t *testing.T) {
	f := vSetup(t)
	f.bill(t, nil) // 90000 on 2026-12-15
	paid := sitem("debts", "p1", "loan", "2026-12-05", 15000000)
	paid.Paid = true
	src := &fakeDue{name: "debts", items: []bills.Item{
		paid, sitem("debts", "u1", "loan", "2026-12-28", 15000000),
		sitem("debts", "jan", "loan", "2027-01-28", 15000000),
		{ID: "in1", Name: "repayment", Due: "2026-12-29", Amount: 200000, Currency: "COP", Direction: "inflow", Source: "debts"},
	}}
	f.svc.RegisterDueSource(src)

	c := f.commitments(t, "2026-12").Currencies["COP"]
	if c.FixedCommitments != "390000.00" || c.OutflowCount != 3 || c.FixedIncome != "2000.00" || c.InflowCount != 1 || c.Difference != "-388000.00" {
		t.Fatalf("COP = %+v", c)
	}
	wantNames(t, "items", c.Items, "loan", "internet", "loan", "repayment")
	if c.Items[0].Source != "debts" || c.Items[0].Status != "paid" || c.Items[1].Source != service.ObligationsSource ||
		c.Items[2].Source != "debts" || c.Items[2].Status == "paid" || c.Items[3].Direction != "inflow" {
		t.Fatalf("items = %+v", c.Items)
	}
}

// R30.7d
func TestCommitmentsMonthValidation(t *testing.T) {
	f := vSetup(t)
	for _, month := range []string{"", "2026", "2026-13", "2026-00", "2026-1", "2026-12-01", "12-2026", "abcd-ef", " 2026-12", "2026-12 ", "2026/12", "26-12"} {
		if _, err := f.svc.CommitmentsSummary(context.Background(), month); fieldOf(err) != "month" {
			t.Fatalf("month %q: err = %v, want invalid_argument naming month", month, err)
		}
	}
	for _, month := range []string{"2026-12", "2027-02", "2024-02", "0001-01"} {
		if got := f.commitments(t, month); got.Month != month {
			t.Fatalf("month %q answered as %q", month, got.Month)
		}
	}
}

// R30.8, R29.13
func TestViewsWriteNothing(t *testing.T) {
	f := vSetup(t)
	ob := f.bill(t, func(in *service.ObligationInput) { in.AutoDebit = true })
	f.mark(t, mp(ob.ID, billDue))
	f.bill(t, func(in *service.ObligationInput) { in.Name, in.DueDay = "other", ip(20) })
	f.salary(t)
	f.oneOffBill(t, "today", viewToday, "100", nil)
	f.svc.RegisterDueSource(&fakeDue{name: "debts", items: []bills.Item{sitem("debts", "u1", "loan", "2026-12-28", 100)}})

	before := f.dumpTables(t)
	balances, err := f.svc.Balances(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	txs := len(f.txs(t))
	for i := 0; i < 2; i++ {
		f.upcoming(t, 366, ip(366))
		f.upcoming(t, 0, nil)
		f.pending(t, nil)
		f.commitments(t, "2026-12")
	}
	if after := f.dumpTables(t); after != before {
		t.Fatalf("the views changed the database:\n%s\n--- after ---\n%s", before, after)
	}
	if after, _ := f.svc.Balances(context.Background()); !reflect.DeepEqual(after, balances) || len(f.txs(t)) != txs {
		t.Fatalf("the views changed balances or transactions")
	}
}

// R30.9
func TestViewsDeterministic(t *testing.T) {
	f := vSetup(t)
	f.bulk(t, 30)
	f.bill(t, nil)
	f.salary(t)
	f.oneOffBill(t, "same-day", "2026-12-24", "1", nil)
	f.svc.RegisterDueSource(&fakeDue{name: "debts", items: []bills.Item{
		sitem("debts", "u1", "loan", "2026-12-24", 100), sitem("debts", "u2", "loan", "2026-12-24", 100),
	}})

	snapshot := func(svc *service.Service) string {
		ctx := context.Background()
		up, err := svc.UpcomingPayments(ctx, service.UpcomingInput{Days: 60})
		if err != nil {
			t.Fatal(err)
		}
		pe, err := svc.PendingConfirmations(ctx, service.PendingInput{})
		if err != nil {
			t.Fatal(err)
		}
		co, err := svc.CommitmentsSummary(ctx, "2026-12")
		if err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal([]any{up, pe, co})
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	first := snapshot(f.svc)
	for i := 0; i < 3; i++ {
		if again := snapshot(f.svc); again != first {
			t.Fatalf("call %d differs:\n%s\n%s", i+2, first, again)
		}
	}
	// The same date at another time of the day, through another service, answers the same.
	other := f.at(t, time.Date(2026, 12, 23, 14, 5, 0, 0, time.UTC)) // 09:05 in Bogotá
	other.RegisterDueSource(&fakeDue{name: "debts", items: []bills.Item{
		sitem("debts", "u1", "loan", "2026-12-24", 100), sitem("debts", "u2", "loan", "2026-12-24", 100),
	}})
	if got := snapshot(other); got != first {
		t.Fatalf("same date, other clock time:\n%s\n%s", first, got)
	}
}

// R30.11
func TestTotalsOverflowRejected(t *testing.T) {
	const big = "50000000000000000.00" // 5e18 minor units; two of them exceed int64
	f := vSetup(t)
	f.oneOffBill(t, "big1", "2026-12-26", big, nil)
	// Alone it is fine, and an inflow of the same size is a separate sum.
	if got := f.upcoming(t, 10, nil).Totals.Upcoming["COP"]; got.Outflow != big {
		t.Fatalf("one big item: %+v", got)
	}
	f.oneOffBill(t, "bigin", "2026-12-26", big, func(in *service.ObligationInput) { in.Direction = "inflow" })
	f.upcoming(t, 10, nil)
	if c := f.commitments(t, "2026-12").Currencies["COP"]; c.Difference != "0.00" {
		t.Fatalf("difference = %s, want 0.00", c.Difference)
	}

	f.oneOffBill(t, "big2", "2026-12-27", big, nil)
	if _, err := f.svc.UpcomingPayments(context.Background(), service.UpcomingInput{Days: 10}); fieldOf(err) == "" {
		t.Fatalf("upcoming totals overflow: err = %v, want invalid_argument", err)
	}
	if _, err := f.svc.CommitmentsSummary(context.Background(), "2026-12"); fieldOf(err) == "" {
		t.Fatalf("commitments overflow: err = %v, want invalid_argument", err)
	}
	// A window that holds only the first two big items still works.
	f.upcoming(t, 3, nil)

	// A source item can overflow too.
	g := vSetup(t)
	g.oneOffBill(t, "one cent", "2026-12-26", "0.01", nil)
	g.svc.RegisterDueSource(&fakeDue{name: "debts", items: []bills.Item{sitem("debts", "m", "max", "2026-12-26", math.MaxInt64)}})
	if _, err := g.svc.UpcomingPayments(context.Background(), service.UpcomingInput{Days: 10}); fieldOf(err) == "" {
		t.Fatalf("source overflow: err = %v, want invalid_argument", err)
	}
	if _, err := g.svc.CommitmentsSummary(context.Background(), "2026-12"); fieldOf(err) == "" {
		t.Fatalf("source overflow in commitments: err = %v, want invalid_argument", err)
	}
}

// R30.10
func TestPendingConfirmations(t *testing.T) {
	f := vSetup(t)
	f.bill(t, nil) // internet 90000, due 2026-12-15
	f.record(t, service.ObligationInput{Name: "salary", Direction: "inflow", Amount: "4500000", Currency: "COP",
		Account: "nu", Frequency: "monthly", DueDay: ip(20), StartsOn: "2026-12-01", IdempotencyKey: k("sal"), Source: "mcp"})
	f.bill(t, func(in *service.ObligationInput) { in.Name, in.DueDay, in.Amount = "phone", ip(23), "45000" })
	f.bill(t, func(in *service.ObligationInput) { in.Name, in.DueDay = "future", ip(30) })
	f.oneOffBill(t, "edge", "2026-10-24", "10", nil)
	f.oneOffBill(t, "toofar", "2026-10-23", "10", nil)

	res := f.pending(t, nil)
	if res.Today != viewToday {
		t.Fatalf("today = %q", res.Today)
	}
	wantNames(t, "pending", res.Items, "edge", "internet", "salary", "phone")
	q := map[string]string{}
	for _, it := range res.Items {
		q[it.Name] = it.Question
	}
	if want := "Your internet bill of 90000.00 COP was due on 2026-12-15: did you pay it?"; q["internet"] != want {
		t.Fatalf("outflow question = %q, want %q", q["internet"], want)
	}
	if want := "Your salary of 4500000.00 COP was due on 2026-12-20: did you get paid?"; q["salary"] != want {
		t.Fatalf("inflow question = %q, want %q", q["salary"], want)
	}
	if want := "Your phone bill of 45000.00 COP was due on 2026-12-23: did you pay it?"; q["phone"] != want {
		t.Fatalf("due-today question = %q, want %q", q["phone"], want)
	}
	if res.Items[1].DaysOverdue != 8 || res.Items[3].DaysOverdue != 0 {
		t.Fatalf("days overdue: %+v", res.Items)
	}
	// overdue_days narrows it.
	wantNames(t, "overdue_days 8", f.pending(t, ip(8)).Items, "internet", "salary", "phone")
	wantNames(t, "overdue_days 7", f.pending(t, ip(7)).Items, "salary", "phone")
	wantNames(t, "overdue_days 366", f.pending(t, ip(366)).Items, "toofar", "edge", "internet", "salary", "phone")
}

// R30.10b
func TestPendingConfirmationsExcludesSettled(t *testing.T) {
	f := vSetup(t)
	paid := f.bill(t, nil)
	skipped := f.oneOffBill(t, "skipme", "2026-12-18", "10", nil)
	f.oneOffBill(t, "open", "2026-12-19", "10", nil)
	f.oneOffBill(t, "tomorrow", "2026-12-24", "10", nil)
	paidSrc := sitem("debts", "p", "settled installment", "2026-12-10", 100)
	paidSrc.Paid = true
	f.svc.RegisterDueSource(&fakeDue{name: "debts", items: []bills.Item{paidSrc, sitem("debts", "f", "future installment", "2026-12-25", 100)}})

	wantNames(t, "before", f.pending(t, nil).Items, "internet", "skipme", "open")
	f.mark(t, mp(paid.ID, billDue))
	skip := mp(skipped.ID, "2026-12-18")
	skip.Skip = true
	f.mark(t, skip)
	wantNames(t, "after", f.pending(t, nil).Items, "open")
	f.voidPayment(t, vp(paid.ID, billDue))
	wantNames(t, "after void", f.pending(t, nil).Items, "internet", "open")
}

// R30.10c
func TestPendingVariableHint(t *testing.T) {
	f := vSetup(t)
	f.bill(t, func(in *service.ObligationInput) {
		in.Name, in.AmountKind, in.Amount, in.AmountMin, in.AmountMax = "electricity", "variable", "150000", "100000", "200000"
	})
	f.bill(t, func(in *service.ObligationInput) { in.Name, in.DueDay = "rent", ip(14) })

	res := f.pending(t, nil)
	wantNames(t, "pending", res.Items, "rent", "electricity")
	v, fixed := res.Items[1], res.Items[0]
	if v.AmountKind != "variable" || v.Amount != "150000.00" || v.AmountMin != "100000.00" || v.AmountMax != "200000.00" {
		t.Fatalf("variable item = %+v, want typical amount and range", v)
	}
	if !strings.Contains(v.Question, "electricity") || !strings.Contains(v.Question, "2026-12-15") {
		t.Fatalf("variable question = %q", v.Question)
	}
	if fixed.AmountKind != "fixed" || fixed.AmountMin != "" || fixed.AmountMax != "" {
		t.Fatalf("fixed item = %+v", fixed)
	}
}

// R30.10d
func TestPendingConfirmWithField(t *testing.T) {
	f := vSetup(t)
	f.bill(t, nil)
	src := sitem("debts", "i1", "car loan", "2026-12-20", 30000000)
	src.ConfirmWith = "record_debt_payment"
	src.Question = "Your car loan installment of 300000.00 COP was due on 2026-12-20: did you pay it?"
	f.svc.RegisterDueSource(&fakeDue{name: "debts", items: []bills.Item{src}})

	res := f.pending(t, nil)
	wantNames(t, "pending", res.Items, "internet", "car loan")
	if res.Items[0].ConfirmWith != "mark_obligation_paid" || res.Items[0].Source != service.ObligationsSource {
		t.Fatalf("obligation item = %+v", res.Items[0])
	}
	got := res.Items[1]
	if got.ConfirmWith != "record_debt_payment" || got.Source != "debts" || got.Question != src.Question || got.ObligationID != "" || got.ItemID != "i1" {
		t.Fatalf("source item = %+v", got)
	}
}

// R30.1g
func TestPendingOverdueDaysRange(t *testing.T) {
	f := vSetup(t)
	for _, od := range []int{-1, 367} {
		_, err := f.svc.PendingConfirmations(context.Background(), service.PendingInput{OverdueDays: ip(od)})
		if fieldOf(err) != "overdue_days" {
			t.Fatalf("overdue_days %d: err = %v, want invalid_argument naming overdue_days", od, err)
		}
	}
	f.oneOffBill(t, "late", "2026-12-22", "10", nil)
	f.oneOffBill(t, "today", viewToday, "10", nil)
	wantNames(t, "overdue_days 0", f.pending(t, ip(0)).Items, "today")
	wantNames(t, "overdue_days 366", f.pending(t, ip(366)).Items, "late", "today")
}

// R27.12 at service level: a weekend shift across a month boundary counts in the month of the shifted date.
func TestWeekendShiftCommitmentsMonth(t *testing.T) {
	f := vSetup(t)
	// Due the 1st from January 2027. 2027-05-01 is a Saturday.
	f.bill(t, func(in *service.ObligationInput) {
		in.Name, in.DueDay, in.StartsOn, in.WeekendRule = "next-rule", ip(1), "2027-01-01", "next"
	})
	f.bill(t, func(in *service.ObligationInput) {
		in.Name, in.DueDay, in.StartsOn, in.WeekendRule = "prev-rule", ip(1), "2027-01-01", "previous"
	})
	has := func(c service.CurrencyCommitments, name, due string) bool {
		for _, it := range c.Items {
			if it.Name == name && it.Due == due {
				return true
			}
		}
		return false
	}
	may := f.commitments(t, "2027-05").Currencies["COP"]
	if !has(may, "next-rule", "2027-05-03") || has(may, "prev-rule", "2027-05-01") || has(may, "prev-rule", "2027-04-30") {
		t.Fatalf("may = %v %v: next must give Monday 2027-05-03, previous nothing", names(may.Items), dueDates(may.Items))
	}
	if may.OutflowCount != 1 || may.FixedCommitments != "90000.00" {
		t.Fatalf("may = %+v, want only the next-rule occurrence", may)
	}
	apr := f.commitments(t, "2027-04").Currencies["COP"]
	if !has(apr, "prev-rule", "2027-04-30") || !has(apr, "prev-rule", "2027-04-01") || has(apr, "next-rule", "2027-05-03") {
		t.Fatalf("april = %v %v: previous must give Friday 2027-04-30 as well as 2027-04-01", names(apr.Items), dueDates(apr.Items))
	}
	if apr.OutflowCount != 3 || apr.FixedCommitments != "270000.00" {
		t.Fatalf("april = %+v, want next-rule 04-01 and prev-rule 04-01 and 04-30", apr)
	}
}
