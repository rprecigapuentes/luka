package store_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/rprecigapuentes/luka/internal/store"
)

// R26.10: reminder_state holds at most one row; the store reads and writes it.
func TestReminderStateTable(t *testing.T) {
	s, path := open(t)
	ctx := context.Background()

	// No row yet: the zero state, no error.
	got, err := s.ReminderState(ctx)
	if err != nil {
		t.Fatalf("ReminderState on an empty table: %v", err)
	}
	if got.LastRunOn != "" || got.AttemptDay != "" || got.Attempts != 0 || !got.NextAttemptAt.IsZero() {
		t.Fatalf("empty state = %+v, want the zero value", got)
	}

	next := time.Date(2026, 12, 23, 12, 45, 0, 0, time.UTC)
	want := store.ReminderState{LastRunOn: "2026-12-22", AttemptDay: "2026-12-23", Attempts: 2, NextAttemptAt: next}
	if err := s.SaveReminderState(ctx, want); err != nil {
		t.Fatalf("SaveReminderState: %v", err)
	}
	got, err = s.ReminderState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got.LastRunOn != want.LastRunOn || got.AttemptDay != want.AttemptDay || got.Attempts != 2 || !got.NextAttemptAt.Equal(next) {
		t.Fatalf("state = %+v, want %+v", got, want)
	}

	// A second save replaces the row; there is still exactly one, with id 1.
	cleared := store.ReminderState{LastRunOn: "2026-12-23"}
	if err := s.SaveReminderState(ctx, cleared); err != nil {
		t.Fatal(err)
	}
	got, err = s.ReminderState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got.LastRunOn != "2026-12-23" || got.AttemptDay != "" || got.Attempts != 0 || !got.NextAttemptAt.IsZero() {
		t.Fatalf("after clearing, state = %+v", got)
	}
	raw, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = raw.Close() }()
	var n, id int
	if err := raw.QueryRow(`SELECT count(*), min(id) FROM reminder_state`).Scan(&n, &id); err != nil {
		t.Fatal(err)
	}
	if n != 1 || id != 1 {
		t.Fatalf("reminder_state has %d rows, min id %d, want one row with id 1", n, id)
	}

	// The table refuses a second row, and attempts defaults to 0 for a row
	// written without it, which the store reads back as such.
	if _, err := raw.Exec(`INSERT INTO reminder_state(id) VALUES (2)`); err == nil {
		t.Fatal("a second reminder_state row was accepted")
	}
	if _, err := raw.Exec(`DELETE FROM reminder_state`); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`INSERT INTO reminder_state(id, last_run_on) VALUES (1, '2026-12-01')`); err != nil {
		t.Fatal(err)
	}
	got, err = s.ReminderState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got.LastRunOn != "2026-12-01" || got.Attempts != 0 || !got.NextAttemptAt.IsZero() {
		t.Fatalf("defaulted row = %+v", got)
	}
}
