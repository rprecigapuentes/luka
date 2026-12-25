package service

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode"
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
	// StaleBackup is true when the backup has gone unverified for more than
	// 7 days (R37.3); the message then ends with its own line.
	StaleBackup bool
	// ExpiringTokens are the active export tokens that expire within 14 days.
	ExpiringTokens []TokenExpiry
}

// TokenExpiry is one expiring export token: its label (the id when the label
// is empty) and the expiry date, YYYY-MM-DD in the service location.
type TokenExpiry struct {
	Label     string
	ExpiresOn string
}

// Empty reports whether there is nothing to report (R33.5).
func (d *ReminderData) Empty() bool {
	return d == nil || (len(d.DueToday)+len(d.Overdue)+len(d.Upcoming)+len(d.Inflows) == 0 && !d.StaleBackup && len(d.ExpiringTokens) == 0)
}

// ReminderItems returns the due data of the reminder, built from the complete
// collection (obligations and registered due sources), not from the
// UpcomingLimit-capped view. It writes nothing.
func (s *Service) ReminderItems(ctx context.Context) (*ReminderData, error) {
	today := s.Today()
	c, err := s.collect(ctx, today.AddDays(-DefaultOverdueDays).String(), today.AddDays(ReminderHorizonDays).String())
	if err != nil {
		return nil, err
	}
	d := &ReminderData{Today: c.today, Warnings: c.warnings}
	for _, r := range c.rows {
		if r.settled {
			continue
		}
		v := r.view
		v.Status = ""
		if v.Direction == "inflow" {
			if v.Due > c.today {
				continue // future income is never reminded (R33.4f)
			}
			if v.Question == "" {
				v.Question = fmt.Sprintf("Did your %s come in?", v.Name)
			}
			d.Inflows = append(d.Inflows, v)
			continue
		}
		switch {
		case v.Due < c.today:
			d.Overdue = append(d.Overdue, v)
		case v.Due == c.today:
			d.DueToday = append(d.DueToday, v)
		default:
			d.Upcoming = append(d.Upcoming, v)
		}
	}
	stale, err := s.db.BackupStale(ctx, s.now())
	if err != nil {
		return nil, err
	}
	d.StaleBackup = stale
	toks, err := s.db.ExpiringExportTokens(ctx, s.now(), 14*24*time.Hour)
	if err != nil {
		return nil, err
	}
	for _, t := range toks {
		if len(d.ExpiringTokens) >= maxExpiryLines {
			break
		}
		label := cleanLabel(t.Label)
		if label == "" {
			label = t.ID
		}
		e, err := time.Parse(time.RFC3339Nano, t.ExpiresAt)
		if err != nil {
			return nil, err
		}
		d.ExpiringTokens = append(d.ExpiringTokens, TokenExpiry{Label: label, ExpiresOn: e.In(s.loc).Format("2006-01-02")})
	}
	return d, nil
}

// maxExpiryLines and maxLabelRunes keep the expiry lines short whatever the
// owner typed as a token label; the message limit holds with them.
const (
	maxExpiryLines = 5
	maxLabelRunes  = 64
)

// cleanLabel turns control characters (newlines included) into spaces and cuts
// the label to maxLabelRunes runes, so a label cannot fake a line of the message.
func cleanLabel(s string) string {
	r := []rune(strings.Map(func(c rune) rune {
		if unicode.IsControl(c) {
			return ' '
		}
		return c
	}, s))
	if len(r) > maxLabelRunes {
		r = r[:maxLabelRunes]
	}
	return strings.TrimSpace(string(r))
}
