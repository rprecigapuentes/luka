package service

import (
	"context"
	"errors"
)

// Error kinds of the obligation use cases, matched with errors.Is. Invalid
// input is a *FieldError (invalid_argument) and a missing obligation wraps
// store.ErrNotFound.
var (
	// ErrIdempotencyConflict means the idempotency key was already used with
	// different input (idempotency_conflict, R28.3, R28.16).
	ErrIdempotencyConflict = errors.New("service: idempotency key reused with different input")
	// ErrPreconditionFailed means the current state forbids the change
	// (precondition_failed, R28.12c, R28.13).
	ErrPreconditionFailed = errors.New("service: precondition failed")
)

// ObligationInput records one obligation: a recurring rule or a one-off
// payment, expected outflow (default) or expected inflow (income).
// Amounts are decimal strings in major units with at most two decimals,
// dates are YYYY-MM-DD, text limits count characters (name, payee 200,
// notes 2,000). Optional integers are pointers so that 0 can be told from
// "not given".
type ObligationInput struct {
	// Kind is "recurring" or "one_off". When empty it is "one_off" if
	// Frequency is empty and DueOn is set, else "recurring".
	Kind string `json:"kind,omitempty"`
	// Direction is "outflow" (default when empty) or "inflow".
	Direction string `json:"direction,omitempty"`
	Name      string `json:"name"`
	Payee     string `json:"payee,omitempty"`
	// AmountKind is "fixed" (default when empty) or "variable".
	AmountKind string `json:"amount_kind,omitempty"`
	// Amount is the expected amount (fixed) or the typical one (variable); required, above zero.
	Amount string `json:"amount"`
	// AmountMin and AmountMax bound a variable amount; rejected for fixed ones.
	AmountMin string `json:"amount_min,omitempty"`
	AmountMax string `json:"amount_max,omitempty"`
	// Currency is COP, USD or EUR. Required, and it must equal the account's currency when Account is given.
	Currency string `json:"currency"`
	// Account and Category are optional ids; Category is rejected on an inflow.
	Account  string `json:"account,omitempty"`
	Category string `json:"category,omitempty"`
	// Frequency is "weekly", "monthly" or "yearly" (recurring only).
	Frequency string `json:"frequency,omitempty"`
	// Interval is every N periods, 1 to 60; nil means 1 (recurring only).
	Interval *int `json:"interval,omitempty"`
	// DueDay (1-31) for monthly and yearly, DueMonth (1-12) for yearly,
	// DueWeekday (0 = Sunday to 6) for weekly.
	DueDay     *int `json:"due_day,omitempty"`
	DueMonth   *int `json:"due_month,omitempty"`
	DueWeekday *int `json:"due_weekday,omitempty"`
	// WeekendRule is "none" (default when empty), "previous" or "next".
	WeekendRule string `json:"weekend_rule,omitempty"`
	// DueOn is the date of a one-off obligation (required for it, rejected for a recurring one).
	DueOn string `json:"due_on,omitempty"`
	// StartsOn defaults to today (service clock, Bogotá); for a one-off it is DueOn.
	StartsOn string `json:"starts_on,omitempty"`
	EndsOn   string `json:"ends_on,omitempty"`
	// AutoDebit flags that the bank charges it by itself; rejected on an inflow.
	AutoDebit bool `json:"auto_debit,omitempty"`
	// LateFee is the optional fee for paying late, zero or more; rejected on an inflow.
	LateFee string `json:"late_fee,omitempty"`
	Notes   string `json:"notes,omitempty"`

	IdempotencyKey string `json:"idempotency_key"`
	Source         string `json:"source"`
}

// UpdateObligationInput changes an obligation. A nil field is left alone; a
// pointer to "" clears an optional field (payee, account, category, amount_min,
// amount_max, ends_on, late_fee, notes). Kind cannot change. The result must
// satisfy every rule of ObligationInput.
type UpdateObligationInput struct {
	ID string `json:"id"`

	Direction  *string `json:"direction,omitempty"`
	Name       *string `json:"name,omitempty"`
	Payee      *string `json:"payee,omitempty"`
	AmountKind *string `json:"amount_kind,omitempty"`
	Amount     *string `json:"amount,omitempty"`
	AmountMin  *string `json:"amount_min,omitempty"`
	AmountMax  *string `json:"amount_max,omitempty"`
	Currency   *string `json:"currency,omitempty"`
	Account    *string `json:"account,omitempty"`
	Category   *string `json:"category,omitempty"`

	Frequency   *string `json:"frequency,omitempty"`
	Interval    *int    `json:"interval,omitempty"`
	DueDay      *int    `json:"due_day,omitempty"`
	DueMonth    *int    `json:"due_month,omitempty"`
	DueWeekday  *int    `json:"due_weekday,omitempty"`
	WeekendRule *string `json:"weekend_rule,omitempty"`
	DueOn       *string `json:"due_on,omitempty"`
	StartsOn    *string `json:"starts_on,omitempty"`
	EndsOn      *string `json:"ends_on,omitempty"`

	AutoDebit *bool   `json:"auto_debit,omitempty"`
	LateFee   *string `json:"late_fee,omitempty"`
	Notes     *string `json:"notes,omitempty"`

	IdempotencyKey string `json:"idempotency_key"`
	Source         string `json:"source"`
}

// ObligationView is a stored obligation as adapters see it: amounts are
// decimal strings with two decimals, dates YYYY-MM-DD, CreatedAt RFC 3339 UTC.
// Fields that do not apply are empty (nil for the integers).
type ObligationView struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	Direction   string `json:"direction"`
	Name        string `json:"name"`
	Payee       string `json:"payee,omitempty"`
	AmountKind  string `json:"amount_kind"`
	Amount      string `json:"amount"`
	AmountMin   string `json:"amount_min,omitempty"`
	AmountMax   string `json:"amount_max,omitempty"`
	Currency    string `json:"currency"`
	Account     string `json:"account,omitempty"`
	Category    string `json:"category,omitempty"`
	Frequency   string `json:"frequency,omitempty"`
	Interval    *int   `json:"interval,omitempty"`
	DueDay      *int   `json:"due_day,omitempty"`
	DueMonth    *int   `json:"due_month,omitempty"`
	DueWeekday  *int   `json:"due_weekday,omitempty"`
	WeekendRule string `json:"weekend_rule"`
	DueOn       string `json:"due_on,omitempty"`
	StartsOn    string `json:"starts_on"`
	EndsOn      string `json:"ends_on,omitempty"`
	AutoDebit   bool   `json:"auto_debit"`
	LateFee     string `json:"late_fee,omitempty"`
	Notes       string `json:"notes,omitempty"`
	CreatedAt   string `json:"created_at"`
	Source      string `json:"source"`
	Rev         int64  `json:"rev"`
}

// ObligationResult is what record and update return. On a replay of an
// idempotency key it carries the first response unchanged except Replayed.
type ObligationResult struct {
	Obligation ObligationView `json:"obligation"`
	Replayed   bool           `json:"replayed,omitempty"`
}

var errNotImplemented = errors.New("not implemented")

// RecordObligation validates and stores an obligation (R28.1-R28.11, R28.17-R28.22).
func (s *Service) RecordObligation(ctx context.Context, in ObligationInput) (*ObligationResult, error) {
	return nil, errNotImplemented
}

// UpdateObligation changes an obligation (R28.12-R28.16, R28.18, R28.19).
func (s *Service) UpdateObligation(ctx context.Context, in UpdateObligationInput) (*ObligationResult, error) {
	return nil, errNotImplemented
}

// GetObligation returns one obligation; an unknown id wraps store.ErrNotFound.
func (s *Service) GetObligation(ctx context.Context, id string) (ObligationView, error) {
	return ObligationView{}, errNotImplemented
}

// ListObligations returns every obligation in creation order.
func (s *Service) ListObligations(ctx context.Context) ([]ObligationView, error) {
	return nil, errNotImplemented
}
