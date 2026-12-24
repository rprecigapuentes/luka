package service

import (
	"context"
	"errors"

	"github.com/rprecigapuentes/luka/internal/bills"
)

// ObligationsSource is the `source` of items generated from obligations; items
// of a registered due source carry that source's own name (R30.5).
const ObligationsSource = "obligations"

const (
	// DefaultOverdueDays is how far back the views look for unpaid items (R30.1b).
	DefaultOverdueDays = 60
	// MaxViewDays is the largest `days` and `overdue_days` (R30.1e, R30.1f).
	MaxViewDays = 366
	// UpcomingLimit is the most items upcoming_payments returns (R30.3).
	UpcomingLimit = 100
)

// DueItemView is one occurrence or source item as the views show it. Amounts
// are decimal strings with two decimals in major units, dates YYYY-MM-DD.
type DueItemView struct {
	// ObligationID is the obligation's id; empty for an item of a due source.
	ObligationID string `json:"obligation_id,omitempty"`
	// ItemID identifies the item: "<obligation id>:<due date>" for an
	// occurrence, the source's item id for a source item.
	ItemID string `json:"item_id"`
	Name   string `json:"name"`
	Payee  string `json:"payee,omitempty"`
	Due    string `json:"due"`
	// Amount is the expected amount (the typical one for a variable obligation).
	Amount string `json:"amount"`
	// AmountKind is "fixed" or "variable"; items of a source are "fixed".
	AmountKind string `json:"amount_kind"`
	// AmountMin and AmountMax are the range of a variable obligation, when set.
	AmountMin string `json:"amount_min,omitempty"`
	AmountMax string `json:"amount_max,omitempty"`
	Currency  string `json:"currency"`
	// Direction is "outflow" or "inflow".
	Direction string `json:"direction"`
	// Source is ObligationsSource or the name the due source gave the item.
	Source    string `json:"source"`
	AutoDebit bool   `json:"auto_debit"`
	// LateFee is the late fee, empty when none.
	LateFee string `json:"late_fee,omitempty"`
	// DaysOverdue is today minus the due date for an overdue item, else 0.
	DaysOverdue int `json:"days_overdue"`
	// Status is set by commitments_summary only: "paid", "skipped", "overdue" or "pending".
	Status string `json:"status,omitempty"`
	// Question and ConfirmWith are set by pending_confirmations only (R30.10, R30.10d).
	Question    string `json:"question,omitempty"`
	ConfirmWith string `json:"confirm_with,omitempty"`
}

// UpcomingInput is the input of upcoming_payments. Days is 0 to 366; OverdueDays
// is 0 to 366 and nil means DefaultOverdueDays.
type UpcomingInput struct {
	Days        int  `json:"days"`
	OverdueDays *int `json:"overdue_days,omitempty"`
}

// DirectionTotals is the sum of expected amounts of one currency and section,
// outflows and inflows kept apart and never netted (R30.4). Both are decimal
// strings with two decimals, "0.00" when that direction has no item.
type DirectionTotals struct {
	Outflow string `json:"outflow"`
	Inflow  string `json:"inflow"`
}

// SectionTotals maps a currency to its DirectionTotals; a currency with no
// item in the section is absent. Currencies are never added together.
type SectionTotals map[string]DirectionTotals

// UpcomingTotals holds the totals of each section over the whole window, also
// when the item list is cut (R30.3c).
type UpcomingTotals struct {
	Overdue  SectionTotals `json:"overdue"`
	DueToday SectionTotals `json:"due_today"`
	Upcoming SectionTotals `json:"upcoming"`
}

// UpcomingResult is the answer of upcoming_payments. Overdue is ordered most
// overdue first, DueToday and Upcoming ascending, each by due date, name,
// source and item id. The three lists together hold at most UpcomingLimit
// items, cut in that order; Remaining counts the items left out and Hint
// (empty when nothing was cut) says how to narrow the window.
type UpcomingResult struct {
	Today     string         `json:"today"`
	Overdue   []DueItemView  `json:"overdue"`
	DueToday  []DueItemView  `json:"due_today"`
	Upcoming  []DueItemView  `json:"upcoming"`
	Totals    UpcomingTotals `json:"totals"`
	Remaining int            `json:"remaining"`
	Hint      string         `json:"hint,omitempty"`
	// Warnings names each due source that failed (R30.6b).
	Warnings []string `json:"warnings,omitempty"`
}

// PendingInput is the input of pending_confirmations; OverdueDays is 0 to 366
// and nil means DefaultOverdueDays.
type PendingInput struct {
	OverdueDays *int `json:"overdue_days,omitempty"`
}

// PendingResult lists the unpaid items due today or earlier, most overdue
// first (due date, name, source, item id), each with Question and ConfirmWith.
// It is not cut.
type PendingResult struct {
	Today    string        `json:"today"`
	Items    []DueItemView `json:"items"`
	Warnings []string      `json:"warnings,omitempty"`
}

// CurrencyCommitments is the commitments of one currency in one month.
// FixedCommitments and FixedIncome sum the fixed amounts of outflows and
// inflows, VariableCommitments and VariableIncome the typical amounts of the
// variable ones; Difference is FixedIncome minus FixedCommitments (negative
// when commitments exceed income). Items of a due source count as fixed.
// Items lists every occurrence of the month, whatever its status, by due date,
// name, source and item id.
type CurrencyCommitments struct {
	FixedCommitments    string        `json:"fixed_commitments"`
	FixedIncome         string        `json:"fixed_income"`
	Difference          string        `json:"difference"`
	VariableCommitments string        `json:"variable_commitments"`
	VariableIncome      string        `json:"variable_income"`
	OutflowCount        int           `json:"outflow_count"`
	InflowCount         int           `json:"inflow_count"`
	Items               []DueItemView `json:"items"`
}

// CommitmentsResult is the answer of commitments_summary: Month is the
// requested YYYY-MM and Currencies maps each currency with an item in the
// month to its figures.
type CommitmentsResult struct {
	Month      string                         `json:"month"`
	Currencies map[string]CurrencyCommitments `json:"currencies"`
	Warnings   []string                       `json:"warnings,omitempty"`
}

var errNotImplemented = errors.New("not implemented")

// RegisterDueSource adds a source whose items the views merge with the
// obligations (R30.5). Registering the same source twice is the caller's concern.
func (s *Service) RegisterDueSource(src bills.DueSource) {}

// UpcomingPayments returns what is overdue, due today and coming (R30.1-R30.5, R30.8, R30.9, R30.11).
func (s *Service) UpcomingPayments(ctx context.Context, in UpcomingInput) (*UpcomingResult, error) {
	return nil, errNotImplemented
}

// PendingConfirmations returns the unpaid items due today or earlier with the
// question to ask the owner (R30.10-R30.10d).
func (s *Service) PendingConfirmations(ctx context.Context, in PendingInput) (*PendingResult, error) {
	return nil, errNotImplemented
}

// CommitmentsSummary returns the commitments and expected income of month
// (YYYY-MM) per currency (R30.7-R30.7e, R28.12e).
func (s *Service) CommitmentsSummary(ctx context.Context, month string) (*CommitmentsResult, error) {
	return nil, errNotImplemented
}
