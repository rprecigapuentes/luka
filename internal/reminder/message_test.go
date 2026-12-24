package reminder_test

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/rprecigapuentes/luka/internal/bills"
	"github.com/rprecigapuentes/luka/internal/reminder"
	"github.com/rprecigapuentes/luka/internal/service"
)

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// R33.4b: each item with name, amount, currency and due date, in the three
// sections, in the order due today, overdue, next 3 days; the inflows in a
// section of their own.
func TestMessageNamesItemsAndAmounts(t *testing.T) {
	d := richData()
	d.DueToday = append(d.DueToday, service.DueItemView{Name: "usd sub", Amount: "9.99", Currency: "USD", Due: today, Direction: "outflow", Source: "obligations"})
	title, body, _, omitted := reminder.RenderMessage(d)
	if omitted != 0 || title == "" {
		t.Fatalf("title %q omitted %d", title, omitted)
	}
	sec := sectionLines(body)
	for _, tc := range []struct {
		heading, name, amount, currency, due string
	}{
		{reminder.HeadingDueToday, "rent", "1200000.00", "COP", today},
		{reminder.HeadingDueToday, "usd sub", "9.99", "USD", today},
		{reminder.HeadingOverdue, "phone", "50000.00", "COP", "2026-12-20"},
		{reminder.HeadingUpcoming, "gym", "80000.00", "COP", "2026-12-25"},
	} {
		line := lineWith(sec[tc.heading], tc.name)
		if line == "" {
			t.Fatalf("%q is not under %q:\n%s", tc.name, tc.heading, body)
		}
		for _, want := range []string{tc.amount, tc.currency, tc.due} {
			if !strings.Contains(line, want) {
				t.Fatalf("line %q lacks %q", line, want)
			}
		}
	}
	// Order of the sections.
	last := -1
	for _, h := range []string{reminder.HeadingDueToday, reminder.HeadingOverdue, reminder.HeadingUpcoming, reminder.HeadingInflows} {
		i := strings.Index(body, h)
		if i < 0 || i < last {
			t.Fatalf("heading %q missing or out of order in:\n%s", h, body)
		}
		last = i
	}
	// An item is named once only.
	if strings.Count(body, "rent") != 1 {
		t.Fatalf("rent appears %d times:\n%s", strings.Count(body, "rent"), body)
	}
	// A section with no item has no heading.
	_, body, _, _ = reminder.RenderMessage(todayOnly())
	for _, h := range []string{reminder.HeadingOverdue, reminder.HeadingUpcoming, reminder.HeadingInflows} {
		if strings.Contains(body, h) {
			t.Fatalf("empty section %q is in the body:\n%s", h, body)
		}
	}
}

// R33.4e: unconfirmed inflows, in their own section, as a question.
func TestMessageIncludesUnconfirmedIncome(t *testing.T) {
	_, body, _, _ := reminder.RenderMessage(richData())
	line := lineWith(sectionLines(body)[reminder.HeadingInflows], "salary")
	if line == "" || !strings.Contains(line, "?") || !strings.Contains(line, "Did your salary come in?") {
		t.Fatalf("the salary question is missing from the inflow section:\n%s", body)
	}
	for _, h := range []string{reminder.HeadingDueToday, reminder.HeadingOverdue, reminder.HeadingUpcoming} {
		if lineWith(sectionLines(body)[h], "salary") != "" {
			t.Fatalf("the inflow is also listed under %q", h)
		}
	}
	// Without a question of its own the line still asks one, with the amount.
	d := &service.ReminderData{Today: today, Inflows: []service.DueItemView{item("salary", "4500000.00", today, "inflow", 0)}}
	_, body, _, _ = reminder.RenderMessage(d)
	line = lineWith(sectionLines(body)[reminder.HeadingInflows], "salary")
	if !strings.Contains(strings.ToLower(line), "did your salary come in?") || !strings.Contains(line, "4500000.00") {
		t.Fatalf("fallback question = %q", line)
	}
	// End to end: an unconfirmed salary due today and an overdue one reach the server.
	r := newRig(t)
	svc := r.realService()
	r.bill(svc, "salary", today, "4500000", true)
	r.bill(svc, "invoice", "2026-12-20", "800000", true)
	if err := r.tick(r.job()); err != nil {
		t.Fatal(err)
	}
	r.wantRequests(1)
	got := sectionLines(r.requests()[0].Body)[reminder.HeadingInflows]
	if lineWith(got, "salary") == "" || lineWith(got, "invoice") == "" {
		t.Fatalf("inflow section = %v", got)
	}
}

// R33.4f: inflows due only in the next 3 days are not listed.
func TestMessageOmitsFutureIncome(t *testing.T) {
	r := newRig(t)
	svc := r.realService()
	r.bill(svc, "bonus", "2026-12-24", "100000", true)
	r.bill(svc, "rent", today, "1200000", false)
	if err := r.tick(r.job()); err != nil {
		t.Fatal(err)
	}
	r.wantRequests(1)
	body := r.requests()[0].Body
	if strings.Contains(body, "bonus") || strings.Contains(body, reminder.HeadingInflows) {
		t.Fatalf("a future inflow is in the message:\n%s", body)
	}
	if !strings.Contains(body, "rent") {
		t.Fatalf("rent is missing:\n%s", body)
	}
	// Only a future inflow: nothing to report, nothing sent, day handled.
	r2 := newRig(t)
	svc2 := r2.realService()
	r2.bill(svc2, "bonus", "2026-12-24", "100000", true)
	_ = r2.tick(r2.job())
	r2.wantRequests(0)
	if r2.state().LastRunOn != today {
		t.Fatal("the day was not handled")
	}
}

// R33.4g: overdue items only within 60 days.
func TestMessageOverdueHorizon(t *testing.T) {
	r := newRig(t)
	svc := r.realService()
	r.bill(svc, "edge60", "2026-10-24", "1000", false)
	r.bill(svc, "far61", "2026-10-23", "1000", false)
	r.bill(svc, "edgein60", "2026-10-24", "1000", true)
	r.bill(svc, "farin61", "2026-10-23", "1000", true)
	if err := r.tick(r.job()); err != nil {
		t.Fatal(err)
	}
	r.wantRequests(1)
	body := r.requests()[0].Body
	for _, want := range []string{"edge60", "edgein60"} {
		if !strings.Contains(body, want) {
			t.Fatalf("%s (60 days overdue) is missing:\n%s", want, body)
		}
	}
	for _, not := range []string{"far61", "farin61"} {
		if strings.Contains(body, not) {
			t.Fatalf("%s (61 days overdue) is in the message:\n%s", not, body)
		}
	}
	// Only items beyond the horizon: nothing to report.
	r2 := newRig(t)
	svc2 := r2.realService()
	r2.bill(svc2, "far61", "2026-10-23", "1000", false)
	_ = r2.tick(r2.job())
	r2.wantRequests(0)
}

// R33.4c: items of a registered due source reach the message.
func TestMessageIncludesSources(t *testing.T) {
	r := newRig(t)
	svc := r.realService()
	r.bill(svc, "rent", today, "1200000", false)
	svc.RegisterDueSource(dueSource{name: "card", items: []bills.Item{
		{ID: "c1", Name: "visa payment", Due: today, Amount: 300000, Currency: "COP", Direction: "outflow", Source: "card"},
		{ID: "c2", Name: "visa old", Due: "2026-12-18", Amount: 100000, Currency: "COP", Direction: "outflow", Source: "card"},
		{ID: "c3", Name: "visa soon", Due: "2026-12-25", Amount: 50000, Currency: "COP", Direction: "outflow", Source: "card"},
		{ID: "c4", Name: "visa paid", Due: today, Amount: 50000, Currency: "COP", Direction: "outflow", Source: "card", Paid: true},
	}})
	if err := r.tick(r.job()); err != nil {
		t.Fatal(err)
	}
	r.wantRequests(1)
	sec := sectionLines(r.requests()[0].Body)
	if lineWith(sec[reminder.HeadingDueToday], "visa payment") == "" || lineWith(sec[reminder.HeadingOverdue], "visa old") == "" ||
		lineWith(sec[reminder.HeadingUpcoming], "visa soon") == "" || lineWith(sec[reminder.HeadingDueToday], "rent") == "" {
		t.Fatalf("sections = %v", sec)
	}
	if strings.Contains(r.requests()[0].Body, "visa paid") {
		t.Fatal("a paid source item is in the message")
	}
}

// R33.4d: more than 100 short items all appear, through the real collection.
func TestMessageNotLimitedByViewCap(t *testing.T) {
	r := newRig(t)
	svc := r.realService()
	for i := 0; i < 120; i++ {
		r.bill(svc, fmt.Sprintf("b%03d", i), today, "1", false)
	}
	if err := r.tick(r.job()); err != nil {
		t.Fatal(err)
	}
	r.wantRequests(1)
	body := r.requests()[0].Body
	if len(body) >= reminder.MaxBodyBytes {
		t.Fatalf("body is %d bytes: the fixture must stay under the limit", len(body))
	}
	for i := 0; i < 120; i++ {
		if name := fmt.Sprintf("b%03d", i); !strings.Contains(body, name) {
			t.Fatalf("%s is missing from the message (the 100-item cap leaked in?)", name)
		}
	}
	// And the pure renderer on the same shape.
	d := &service.ReminderData{Today: today}
	for i := 0; i < 120; i++ {
		d.DueToday = append(d.DueToday, item(fmt.Sprintf("b%03d", i), "1.00", today, "outflow", 0))
	}
	_, out, _, omitted := reminder.RenderMessage(d)
	if omitted != 0 || len(out) >= reminder.MaxBodyBytes || strings.Count(out, "COP") != 120 {
		t.Fatalf("render: omitted %d, %d bytes, %d items", omitted, len(out), strings.Count(out, "COP"))
	}
}

// R33.10: cut at an item boundary below 4,000 bytes, ending with the count left out.
func TestMessageTruncation(t *testing.T) {
	long := strings.Repeat("pagó-ñandú-€-", 4)
	d := &service.ReminderData{Today: today}
	var order []string
	add := func(dst *[]service.DueItemView, prefix string, n int, dir string, days int) {
		for i := 0; i < n; i++ {
			name := fmt.Sprintf("%s%03d %s", prefix, i, long)
			*dst = append(*dst, item(name, "1234567.89", today, dir, days))
			order = append(order, name)
		}
	}
	add(&d.DueToday, "t", 100, "outflow", 0)
	add(&d.Overdue, "o", 100, "outflow", 5)
	add(&d.Upcoming, "u", 100, "outflow", 0)
	add(&d.Inflows, "i", 100, "inflow", 0)
	total := len(order)

	title, body, priority, omitted := reminder.RenderMessage(d)
	if len(body) > reminder.MaxBodyBytes || len(body) < reminder.MaxBodyBytes-400 {
		t.Fatalf("body is %d bytes, want just under %d", len(body), reminder.MaxBodyBytes)
	}
	if !utf8.ValidString(body) || !isASCII(title) || priority != 4 {
		t.Fatalf("valid utf8 %v, title %q, priority %d", utf8.ValidString(body), title, priority)
	}
	shown := strings.Count(body, "1234567.89")
	if omitted <= 0 || shown+omitted != total {
		t.Fatalf("shown %d + omitted %d != %d", shown, omitted, total)
	}
	// The cut is at an item boundary: the shown items are the first ones in
	// section order, each whole; no half item is left.
	for i, name := range order[:shown] {
		if !strings.Contains(body, name) {
			t.Fatalf("item %d (%q) is missing though %d are shown", i, name, shown)
		}
	}
	for _, name := range order[shown:] {
		if strings.Contains(body, name[:6]) && strings.Contains(body, name) {
			t.Fatalf("item %q should have been cut", name)
		}
	}
	for _, l := range strings.Split(strings.TrimSpace(body), "\n") {
		if strings.Contains(l, "1234567.89") && !strings.Contains(l, today) {
			t.Fatalf("a half line was left: %q", l)
		}
	}
	lines := strings.Split(strings.TrimSpace(body), "\n")
	if lastLine := lines[len(lines)-1]; !strings.Contains(lastLine, strconv.Itoa(omitted)) || strings.Contains(lastLine, "1234567.89") {
		t.Fatalf("the last line %q must give the %d items left out", lastLine, omitted)
	}

	// Short enough: nothing is cut and no count line is added.
	_, body, _, omitted = reminder.RenderMessage(richData())
	if omitted != 0 {
		t.Fatalf("omitted %d for a short message", omitted)
	}
	lines = strings.Split(strings.TrimSpace(body), "\n")
	if !strings.Contains(lines[len(lines)-1], "salary") {
		t.Fatalf("a short message must end with its last item, got %q", lines[len(lines)-1])
	}

	// End to end: the request body is the cut one.
	r := newRig(t)
	r.src.data = d
	if err := r.tick(r.job()); err != nil {
		t.Fatal(err)
	}
	r.wantRequests(1)
	if got := len(r.requests()[0].Body); got > reminder.MaxBodyBytes {
		t.Fatalf("the request body is %d bytes", got)
	}
}

// R33.9: POST, UTF-8 text, ASCII Title, priority 4 when anything is overdue
// else 3, 10-second timeout.
func TestRequestShape(t *testing.T) {
	if reminder.RequestTimeout != 10*1e9 {
		t.Fatalf("RequestTimeout = %v", reminder.RequestTimeout)
	}
	d := richData()
	d.DueToday[0].Name = "Café ñandú 🏠"
	r := newRig(t)
	r.src.data = d
	if r.client.Timeout != 0 {
		t.Fatal("the test client must have no timeout of its own, so the job's 10 s deadline is what is measured")
	}
	if err := r.tick(r.job()); err != nil {
		t.Fatal(err)
	}
	r.wantRequests(1)
	req := r.requests()[0]
	if req.Method != "POST" || req.Path != topicPath || req.RawQuery != "" {
		t.Fatalf("request = %s %s?%s", req.Method, req.Path, req.RawQuery)
	}
	ct := strings.ToLower(req.Header.Get("Content-Type"))
	if !strings.HasPrefix(ct, "text/plain") || !strings.Contains(ct, "charset=utf-8") {
		t.Fatalf("Content-Type = %q", ct)
	}
	title := req.Header.Get("Title")
	if title == "" || !isASCII(title) {
		t.Fatalf("Title = %q", title)
	}
	if !utf8.ValidString(req.Body) || !strings.Contains(req.Body, "Café ñandú 🏠") {
		t.Fatalf("the UTF-8 name did not survive: %q", req.Body)
	}
	if got := req.Header.Get("Priority"); got != "4" {
		t.Fatalf("Priority with an overdue item = %q, want 4", got)
	}
	r.guard.mu.Lock()
	dl := r.guard.deadlines
	r.guard.mu.Unlock()
	if len(dl) != 1 || dl[0] <= 0 || dl[0] > reminder.RequestTimeout {
		t.Fatalf("the request carried a deadline of %v, want within (0, 10s]", dl)
	}

	// Nothing overdue: priority 3.
	r2 := newRig(t)
	r2.src.data = todayOnly()
	_ = r2.tick(r2.job())
	r2.wantRequests(1)
	if got := r2.requests()[0].Header.Get("Priority"); got != "3" {
		t.Fatalf("Priority without an overdue item = %q, want 3", got)
	}
	// An overdue inflow counts as overdue.
	d3 := &service.ReminderData{Today: today, Inflows: []service.DueItemView{item("invoice", "800000.00", "2026-12-20", "inflow", 3)}}
	if _, _, p, _ := reminder.RenderMessage(d3); p != 4 {
		t.Fatalf("priority with only an overdue inflow = %d, want 4", p)
	}
	// An inflow due today is not overdue.
	d4 := &service.ReminderData{Today: today, Inflows: []service.DueItemView{item("salary", "800000.00", today, "inflow", 0)}}
	if _, _, p, _ := reminder.RenderMessage(d4); p != 3 {
		t.Fatalf("priority with only an inflow due today = %d, want 3", p)
	}
}

// R33.8: the token only travels in the Authorization header.
func TestTokenOnlyInAuthorizationHeader(t *testing.T) {
	r := newRig(t)
	if err := r.tick(r.job()); err != nil {
		t.Fatal(err)
	}
	r.wantRequests(1)
	req := r.requests()[0]
	if got := req.Header.Get("Authorization"); got != "Bearer "+token {
		t.Fatalf("Authorization = %q", got)
	}
	if strings.Contains(req.Path+req.RawQuery, token) || strings.Contains(req.Body, token) {
		t.Fatal("the token is in the URL or the body")
	}
	for name, vals := range req.Header {
		if name == "Authorization" {
			continue
		}
		for _, v := range vals {
			if strings.Contains(v, token) {
				t.Fatalf("the token is in header %s", name)
			}
		}
	}
}

// R33.8b: the token is in no log, whatever happens.
func TestTokenNotLogged(t *testing.T) {
	for name, setup := range map[string]func(r *rig){
		"success":        func(r *rig) {},
		"failure":        func(r *rig) { r.status.Store(500) },
		"echoing server": func(r *rig) { r.status.Store(401); r.echo.Store(true) },
		"unreachable":    func(r *rig) { r.srv.Close() },
		"nothing to say": func(r *rig) { r.src.data = &service.ReminderData{Today: today} },
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			setup(r)
			j := r.job()
			_ = r.tick(j)
			r.advance(15 * 60e9)
			_ = r.tick(j)
			if strings.Contains(r.logs.String(), token) {
				t.Fatalf("the token is in the logs:\n%s", r.logs.String())
			}
		})
	}
	logger, buf := newLogger()
	reminder.ConfigFromEnv(env(map[string]string{"LUKA_NTFY_URL": "https://ntfy.example.com/t", "LUKA_NTFY_TOKEN": token, "LUKA_REMINDER_TIME": "bad"}), cot, logger)
	reminder.ConfigFromEnv(env(map[string]string{"LUKA_NTFY_URL": "https://ntfy.example.com/t", "LUKA_NTFY_TOKEN": token}), cot, logger)
	if strings.Contains(buf.String(), token) {
		t.Fatalf("the token is in the config logs:\n%s", buf.String())
	}
}

// R33.8c: the topic URL is logged by host only (the path is the topic, a secret).
func TestLogsHostOnly(t *testing.T) {
	for name, setup := range map[string]func(r *rig){
		"success":     func(r *rig) {},
		"failure":     func(r *rig) { r.status.Store(500) },
		"unreachable": func(r *rig) { r.srv.Close() }, // Go's own error text carries the full URL
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			setup(r)
			j := r.job()
			_ = r.tick(j)
			r.advance(15 * 60e9)
			_ = r.tick(j)
			logs := r.logs.String()
			if strings.Contains(logs, "very-secret-topic") {
				t.Fatalf("the topic path is in the logs:\n%s", logs)
			}
			if name != "success" && !strings.Contains(logs, "127.0.0.1") {
				t.Fatalf("a failure should name the host:\n%s", logs)
			}
		})
	}
	logger, buf := newLogger()
	reminder.ConfigFromEnv(env(map[string]string{"LUKA_NTFY_URL": "https://ntfy.example.com/very-secret-topic", "LUKA_NTFY_TOKEN": token}), cot, logger)
	if strings.Contains(buf.String(), "very-secret-topic") {
		t.Fatalf("the topic path is in the config logs:\n%s", buf.String())
	}
}
