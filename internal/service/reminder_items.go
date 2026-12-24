package service

import (
	"context"
	"errors"
)

// ReminderHorizonDays is how many days ahead the reminder lists outflows (R33.4).
const ReminderHorizonDays = 3

// ReminderData is the complete, uncapped due data the daily reminder needs
// (R33.4d). Items are DueItemView values, sorted like the views (due date,
// name, source, item id); settled (paid or skipped) items are left out.
type ReminderData struct {
	// Today is the service-location date, YYYY-MM-DD.
	Today string
	// DueToday are the outflows due today.
	DueToday []DueItemView
	// Overdue are the outflows due before today, within DefaultOverdueDays.
	Overdue []DueItemView
	// Upcoming are the outflows due in the next ReminderHorizonDays days (after today).
	Upcoming []DueItemView
	// Inflows are the unconfirmed inflows due today or overdue (within
	// DefaultOverdueDays), each with a non-empty Question. Future inflows are never here.
	Inflows []DueItemView
	// Warnings names each due source that failed.
	Warnings []string
}

// Empty reports whether there is nothing to report (R33.5).
func (d *ReminderData) Empty() bool {
	return d == nil || len(d.DueToday)+len(d.Overdue)+len(d.Upcoming)+len(d.Inflows) == 0
}

// ReminderItems returns the due data of the reminder, built from the complete
// collection (obligations and registered due sources), not from the
// UpcomingLimit-capped view. It writes nothing.
func (s *Service) ReminderItems(ctx context.Context) (*ReminderData, error) {
	return nil, errors.New("not implemented")
}
