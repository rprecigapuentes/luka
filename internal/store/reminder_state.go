package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// ReminderState is the single row of reminder_state (R26.10): the state of the
// daily reminder job. LastRunOn and AttemptDay are YYYY-MM-DD in the service
// location; NextAttemptAt is zero when unset. The zero ReminderState means no
// row has been saved yet.
type ReminderState struct {
	LastRunOn     string
	AttemptDay    string
	Attempts      int
	NextAttemptAt time.Time
}

// ReminderState returns the reminder row, or the zero value when none exists.
func (s *Store) ReminderState(ctx context.Context) (ReminderState, error) {
	var lastRun, attemptDay, next sql.NullString
	var st ReminderState
	err := s.db.QueryRowContext(ctx,
		`SELECT last_run_on, attempt_day, attempts, next_attempt_at FROM reminder_state WHERE id = 1`).
		Scan(&lastRun, &attemptDay, &st.Attempts, &next)
	if errors.Is(err, sql.ErrNoRows) {
		return ReminderState{}, nil
	}
	if err != nil {
		return ReminderState{}, fmt.Errorf("read reminder state: %w", err)
	}
	st.LastRunOn, st.AttemptDay = lastRun.String, attemptDay.String
	if next.Valid && next.String != "" {
		t, err := parseTS(next.String)
		if err != nil {
			return ReminderState{}, fmt.Errorf("read reminder state: next_attempt_at: %w", err)
		}
		st.NextAttemptAt = t
	}
	return st, nil
}

// SaveReminderState writes the singleton row (id = 1), replacing what was there.
func (s *Store) SaveReminderState(ctx context.Context, st ReminderState) error {
	nz := func(v string) any {
		if v == "" {
			return nil
		}
		return v
	}
	var next any
	if !st.NextAttemptAt.IsZero() {
		next = ts(st.NextAttemptAt)
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO reminder_state(id, last_run_on, attempt_day, attempts, next_attempt_at)
VALUES (1, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET last_run_on = excluded.last_run_on, attempt_day = excluded.attempt_day,
 attempts = excluded.attempts, next_attempt_at = excluded.next_attempt_at`,
		nz(st.LastRunOn), nz(st.AttemptDay), st.Attempts, next)
	if err != nil {
		return fmt.Errorf("save reminder state: %w", err)
	}
	return nil
}
