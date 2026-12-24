package store

import (
	"context"
	"errors"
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
	return ReminderState{}, errors.New("not implemented")
}

// SaveReminderState writes the singleton row (id = 1), replacing what was there.
func (s *Store) SaveReminderState(ctx context.Context, st ReminderState) error {
	return errors.New("not implemented")
}
