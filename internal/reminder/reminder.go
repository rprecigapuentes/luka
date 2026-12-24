// Package reminder is the daily ntfy reminder job that runs inside `luka serve`
// (R33). It reads the complete due data, publishes at most one message a day
// and keeps its state in the database so a restart neither resends nor resets
// the retry bound.
package reminder

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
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
	return Config{}, false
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
type Job struct{}

// New builds a job. client and now are injected (R33.12).
func New(cfg Config, source ItemSource, state StateStore, client *http.Client, now func() time.Time, logger *slog.Logger) *Job {
	return &Job{}
}

// Tick makes one scheduling decision at now() (R33.4-R33.7h) and returns nil
// when it sent, had nothing to do or the publish failed (the failure is logged
// and stored). It returns an error only for a failure of the source, the state
// store or a panic, which it recovers.
func (j *Job) Tick(ctx context.Context) error { return errors.New("not implemented") }

// Run calls Tick at once and then every cfg.Interval (a minute by default)
// until ctx is done, logging and surviving every error and panic (R33.7b).
func (j *Job) Run(ctx context.Context) {}

// RenderMessage builds the Title, body, ntfy priority (4 when anything is
// overdue, else 3) and the number of items cut to stay under MaxBodyBytes (R33.4b, R33.9, R33.10).
func RenderMessage(d *service.ReminderData) (title, body string, priority int, omitted int) {
	return "", "", 0, 0
}
