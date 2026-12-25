// Package reminder is the daily ntfy reminder job that runs inside `luka serve`
// (R33). It reads the complete due data, publishes at most one message a day
// and keeps its state in the database so a restart neither resends nor resets
// the retry bound.
package reminder

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/rprecigapuentes/luka/internal/service"
	"github.com/rprecigapuentes/luka/internal/store"
)

const (
	// RequestTimeout bounds one publish (R33.9). The job applies it as a
	// context deadline on the request, so a shorter client.Timeout still wins.
	RequestTimeout = 10 * time.Second
	// RetryDelay is the wait after a failed attempt (R33.7f).
	RetryDelay = 15 * time.Minute
	// MaxAttempts is the most publish attempts in one day (R33.7h).
	MaxAttempts = 4
	// MaxBodyBytes is the most a message body may hold (R33.10).
	MaxBodyBytes = 4000
	// DefaultAt is the send time when LUKA_REMINDER_TIME is unset (R33.3).
	DefaultAt = "07:00"
	// Title is the ASCII Title header (R33.9).
	Title = "Luka payments"
)

// Section headings of the body, each on its own line, in this order (R33.4, R33.4e).
const (
	HeadingDueToday = "Due today:"
	HeadingOverdue  = "Overdue:"
	HeadingUpcoming = "Next 3 days:"
	HeadingInflows  = "Income to confirm:"
)

// StaleBackupLine is the line added when no backup copy was verified for more
// than 7 days (R37.3). It is not an item and is never cut.
const StaleBackupLine = "No verified backup copy in 7 days"

// ExpiryLine is the line for one export token about to expire. Stub.
func ExpiryLine(label, date string) string {
	return "your backup token for " + label + " expires on " + date + ", renew it with `luka token create`"
}

// Config is the reminder configuration. Interval is optional: zero means one minute.
type Config struct {
	URL, Token string
	// At is the send time as HH:MM in Location.
	At       string
	Location *time.Location
	Interval time.Duration
}

// ConfigFromEnv reads LUKA_NTFY_URL, LUKA_NTFY_TOKEN and LUKA_REMINDER_TIME
// (R33.1-R33.3b). It reports false, after logging once why, when reminders are off.
func ConfigFromEnv(getenv func(string) string, loc *time.Location, logger *slog.Logger) (Config, bool) {
	rawURL, token := strings.TrimSpace(getenv("LUKA_NTFY_URL")), strings.TrimSpace(getenv("LUKA_NTFY_TOKEN"))
	if rawURL == "" || token == "" {
		var missing []string
		if rawURL == "" {
			missing = append(missing, "LUKA_NTFY_URL")
		}
		if token == "" {
			missing = append(missing, "LUKA_NTFY_TOKEN")
		}
		logger.Info("reminders are off: variable not set", "missing", strings.Join(missing, ", "))
		return Config{}, false
	}
	if err := checkURL(rawURL); err != nil {
		logger.Error("reminders are off: LUKA_NTFY_URL is not usable", "reason", err.Error())
		return Config{}, false
	}
	at := strings.TrimSpace(getenv("LUKA_REMINDER_TIME"))
	if at == "" {
		at = DefaultAt
	}
	if _, _, err := parseClock(at); err != nil {
		logger.Error("reminders are off: LUKA_REMINDER_TIME is invalid", "reason", err.Error())
		return Config{}, false
	}
	if loc == nil {
		loc = time.UTC
	}
	return Config{URL: rawURL, Token: token, At: at, Location: loc}, true
}

// checkURL accepts an https URL with a host, or http on a loopback host. The
// error never repeats the URL: its path is the secret topic.
func checkURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("it does not parse as a URL")
	}
	host := u.Hostname()
	if host == "" {
		return errors.New("it has no host")
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		if host == "localhost" || strings.HasSuffix(host, ".localhost") {
			return nil
		}
		if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
			return nil
		}
		return errors.New("plain http is only allowed for loopback hosts")
	}
	return errors.New("the scheme must be https")
}

// parseClock parses a strict HH:MM.
func parseClock(s string) (h, m int, err error) {
	bad := fmt.Errorf("want HH:MM between 00:00 and 23:59")
	if len(s) != 5 || s[2] != ':' {
		return 0, 0, bad
	}
	for _, i := range []int{0, 1, 3, 4} {
		if s[i] < '0' || s[i] > '9' {
			return 0, 0, bad
		}
	}
	h, _ = strconv.Atoi(s[:2])
	m, _ = strconv.Atoi(s[3:])
	if h > 23 || m > 59 {
		return 0, 0, bad
	}
	return h, m, nil
}

// ItemSource gives the complete due data; *service.Service implements it.
type ItemSource interface {
	ReminderItems(ctx context.Context) (*service.ReminderData, error)
}

// StateStore holds the reminder_state row; *store.Store implements it.
type StateStore interface {
	ReminderState(ctx context.Context) (store.ReminderState, error)
	SaveReminderState(ctx context.Context, st store.ReminderState) error
}

// Job is the daily reminder.
type Job struct {
	cfg      Config
	source   ItemSource
	state    StateStore
	client   *http.Client
	now      func() time.Time
	log      *slog.Logger
	host     string
	hour     int
	minute   int
	cfgErr   error
	disabled bool
}

// New builds a job. client and now are injected (R33.12).
func New(cfg Config, source ItemSource, state StateStore, client *http.Client, now func() time.Time, logger *slog.Logger) *Job {
	if cfg.Location == nil {
		cfg.Location = time.UTC
	}
	if cfg.Interval <= 0 {
		cfg.Interval = time.Minute
	}
	if cfg.At == "" {
		cfg.At = DefaultAt
	}
	if client == nil {
		client = &http.Client{}
	}
	// A redirect must not carry the token to another host: refuse them all.
	c := *client
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if now == nil {
		now = time.Now
	}
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	j := &Job{cfg: cfg, source: source, state: state, client: &c, now: now, log: logger}
	j.disabled = cfg.URL == "" || cfg.Token == ""
	if !j.disabled {
		if err := checkURL(cfg.URL); err != nil {
			j.cfgErr = fmt.Errorf("reminder URL: %w", err)
		} else if u, err := url.Parse(cfg.URL); err == nil {
			j.host = u.Host
		}
	}
	if j.hour, j.minute, j.cfgErr = parseClockKeep(cfg.At, j.cfgErr); j.cfgErr != nil {
		j.disabled = true
	}
	return j
}

func parseClockKeep(at string, prev error) (int, int, error) {
	h, m, err := parseClock(at)
	if prev != nil {
		return h, m, prev
	}
	if err != nil {
		return 0, 0, fmt.Errorf("reminder time: %w", err)
	}
	return h, m, nil
}

// Tick makes one scheduling decision at now() (R33.4-R33.7h) and returns nil
// when it sent, had nothing to do or the publish failed (the failure is logged
// and stored). It returns an error only for a failure of the source, the state
// store or a panic, which it recovers.
func (j *Job) Tick(ctx context.Context) (err error) {
	if j.disabled {
		return j.cfgErr
	}
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("reminder panic: %v", p)
			j.log.Error("reminder job panicked", "panic", fmt.Sprint(p))
			// Count it as a failed attempt so a panicking source is not retried every minute.
			if st, serr := j.state.ReminderState(ctx); serr == nil {
				_ = j.recordFailure(ctx, st, j.now().In(j.cfg.Location), j.dayOf(j.now()))
			}
		}
	}()
	now := j.now().In(j.cfg.Location)
	day := now.Format(time.DateOnly)
	if now.Hour() < j.hour || (now.Hour() == j.hour && now.Minute() < j.minute) {
		return nil
	}
	st, err := j.state.ReminderState(ctx)
	if err != nil {
		return err
	}
	if st.LastRunOn >= day {
		return nil
	}
	if st.AttemptDay == day {
		if st.Attempts >= MaxAttempts || now.Before(st.NextAttemptAt) {
			return nil
		}
	}
	data, err := j.source.ReminderItems(ctx)
	if err != nil {
		j.log.Error("reminder: reading the due items failed", "error", err.Error())
		if serr := j.recordFailure(ctx, st, now, day); serr != nil {
			return errors.Join(err, serr)
		}
		return err
	}
	for _, w := range dataWarnings(data) {
		j.log.Warn("reminder: " + w)
	}
	if data.Empty() {
		return j.state.SaveReminderState(ctx, store.ReminderState{LastRunOn: day})
	}
	title, body, priority, _ := RenderMessage(data)
	if perr := j.publish(ctx, title, body, priority); perr != nil {
		j.log.Warn("reminder: publish failed", "host", j.host, "error", perr.Error())
		return j.recordFailure(ctx, st, now, day)
	}
	j.log.Info("reminder sent", "host", j.host)
	return j.state.SaveReminderState(ctx, store.ReminderState{LastRunOn: day})
}

func dataWarnings(d *service.ReminderData) []string {
	if d == nil {
		return nil
	}
	return d.Warnings
}

func (j *Job) dayOf(t time.Time) string { return t.In(j.cfg.Location).Format(time.DateOnly) }

// recordFailure stores one more attempt for day and the next allowed time.
func (j *Job) recordFailure(ctx context.Context, st store.ReminderState, now time.Time, day string) error {
	attempts := 0
	if st.AttemptDay == day {
		attempts = st.Attempts
	}
	return j.state.SaveReminderState(ctx, store.ReminderState{
		LastRunOn: st.LastRunOn, AttemptDay: day, Attempts: attempts + 1, NextAttemptAt: now.Add(RetryDelay)})
}

// publish POSTs the message. The error text never holds the URL path or the token.
func (j *Job) publish(ctx context.Context, title, body string, priority int) error {
	ctx, cancel := context.WithTimeout(ctx, RequestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, j.cfg.URL, strings.NewReader(body))
	if err != nil {
		return errors.New("could not build the request")
	}
	req.Header.Set("Authorization", "Bearer "+j.cfg.Token)
	req.Header.Set("Content-Type", "text/plain; charset=utf-8")
	req.Header.Set("Title", title)
	req.Header.Set("Priority", strconv.Itoa(priority))
	resp, err := j.client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return errors.New(j.scrub(err.Error()))
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("the server answered status %d", resp.StatusCode)
	}
	return nil
}

// scrub removes the topic URL, its path and the token from a message.
func (j *Job) scrub(s string) string {
	for _, secret := range []string{j.cfg.URL, j.cfg.Token} {
		if secret != "" {
			s = strings.ReplaceAll(s, secret, "[redacted]")
		}
	}
	if u, err := url.Parse(j.cfg.URL); err == nil && len(u.Path) > 1 {
		s = strings.ReplaceAll(s, u.Path, "[topic]")
	}
	return s
}

// Run calls Tick at once and then every cfg.Interval (a minute by default)
// until ctx is done, logging and surviving every error and panic (R33.7b).
func (j *Job) Run(ctx context.Context) {
	tick := func() {
		defer func() {
			if p := recover(); p != nil {
				j.log.Error("reminder tick panicked", "panic", fmt.Sprint(p))
			}
		}()
		if err := j.Tick(ctx); err != nil && ctx.Err() == nil {
			j.log.Error("reminder tick failed", "error", j.scrub(err.Error()))
		}
	}
	tick()
	t := time.NewTicker(j.cfg.Interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			tick()
		}
	}
}

// RenderMessage builds the Title, body, ntfy priority (4 when anything is
// overdue, else 3) and the number of items cut to stay under MaxBodyBytes (R33.4b, R33.9, R33.10).
func RenderMessage(d *service.ReminderData) (title, body string, priority int, omitted int) {
	if d == nil {
		return Title, "", 3, 0
	}
	type section struct {
		heading string
		items   []service.DueItemView
	}
	secs := []section{{HeadingDueToday, d.DueToday}, {HeadingOverdue, d.Overdue}, {HeadingUpcoming, d.Upcoming}, {HeadingInflows, d.Inflows}}
	priority = 3
	if len(d.Overdue) > 0 {
		priority = 4
	}
	for _, it := range d.Inflows {
		if it.DaysOverdue > 0 || (it.Due != "" && it.Due < d.Today) {
			priority = 4
		}
	}
	total := 0
	for _, s := range secs {
		total += len(s.items)
	}
	render := func(limit int) (string, int) {
		var b strings.Builder
		shown := 0
		for _, s := range secs {
			if len(s.items) == 0 || shown >= limit {
				continue
			}
			if b.Len() > 0 {
				b.WriteString("\n")
			}
			b.WriteString(s.heading)
			for _, it := range s.items {
				if shown >= limit {
					break
				}
				b.WriteString("\n" + itemLine(s.heading == HeadingInflows, it))
				shown++
			}
		}
		return b.String(), shown
	}
	var parts []string
	var ex []string
	for _, e := range d.ExpiringTokens {
		ex = append(ex, ExpiryLine(e.Label, e.ExpiresOn))
	}
	if len(ex) > 0 {
		parts = append(parts, strings.Join(ex, "\n"))
	}
	if d.StaleBackup {
		parts = append(parts, StaleBackupLine)
	}
	tail, room := strings.Join(parts, "\n\n"), MaxBodyBytes
	if tail != "" {
		room = MaxBodyBytes - len(tail) - 2
	}
	join := func(items string) string {
		if tail == "" {
			return items
		}
		if items == "" {
			return tail
		}
		return items + "\n\n" + tail
	}
	full, _ := render(total)
	if len(full) <= room {
		return Title, join(full), priority, 0
	}
	// Cut at an item boundary, leaving room for the line with the count.
	for n := total - 1; n >= 0; n-- {
		text, shown := render(n)
		left := total - shown
		line := fmt.Sprintf("... and %d more items not shown", left)
		out := line
		if text != "" {
			out = text + "\n\n" + line
		}
		if len(out) <= room {
			return Title, join(out), priority, left
		}
	}
	return Title, join(fmt.Sprintf("... and %d more items not shown", total)), priority, total
}

func itemLine(inflow bool, it service.DueItemView) string {
	if inflow {
		q := it.Question
		if q == "" {
			q = fmt.Sprintf("Did your %s come in?", it.Name)
		}
		return fmt.Sprintf("- %s %s %s due %s", q, it.Amount, it.Currency, it.Due)
	}
	line := fmt.Sprintf("- %s %s %s due %s", it.Name, it.Amount, it.Currency, it.Due)
	if it.DaysOverdue > 0 {
		line += fmt.Sprintf(" (overdue %dd)", it.DaysOverdue)
	}
	return line
}
