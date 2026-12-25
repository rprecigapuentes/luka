package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"time"
	"unicode/utf8"

	"github.com/rprecigapuentes/luka/internal/ledger"
	"github.com/rprecigapuentes/luka/internal/money"
	"github.com/rprecigapuentes/luka/internal/store"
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

const (
	opRecordObligation = "record_obligation"
	opUpdateObligation = "update_obligation"
	maxNameRunes       = 200
	maxNotesRunes      = 2000
)

// RecordObligation validates and stores an obligation (R28.1-R28.11, R28.17-R28.22).
func (s *Service) RecordObligation(ctx context.Context, in ObligationInput) (*ObligationResult, error) {
	if err := checkWrite(in.IdempotencyKey, in.Source); err != nil {
		return nil, err
	}
	hash, err := requestHash(opRecordObligation, in)
	if err != nil {
		return nil, err
	}
	// The idempotency lookup comes before build: build reads the clock (the
	// default starts_on), and a replay on a later day must still return the
	// stored response.
	return s.write(ctx, in.IdempotencyKey, opRecordObligation, hash, func(tx *store.ObligationTx) (ObligationView, error) {
		ob, err := s.build(in)
		if err != nil {
			return ObligationView{}, err
		}
		if err := checkRefs(tx, ob, true, true); err != nil {
			return ObligationView{}, err
		}
		ob.ID = s.newID()
		ob.CreatedAt = s.now().UTC().Format(time.RFC3339)
		ob.Source = in.Source
		if err := tx.Insert(ob); err != nil {
			return ObligationView{}, err
		}
		return obligationView(ob), nil
	})
}

// UpdateObligation changes an obligation (R28.12-R28.16, R28.18, R28.19).
func (s *Service) UpdateObligation(ctx context.Context, in UpdateObligationInput) (*ObligationResult, error) {
	if err := checkWrite(in.IdempotencyKey, in.Source); err != nil {
		return nil, err
	}
	if in.ID == "" {
		return nil, invalid("id", "required")
	}
	hash, err := requestHash(opUpdateObligation, in)
	if err != nil {
		return nil, err
	}
	return s.write(ctx, in.IdempotencyKey, opUpdateObligation, hash, func(tx *store.ObligationTx) (ObligationView, error) {
		cur, err := tx.Obligation(in.ID)
		if errors.Is(err, store.ErrNotFound) {
			return ObligationView{}, field("id", err)
		}
		if err != nil {
			return ObligationView{}, err
		}
		ob, err := s.build(mergeUpdate(obligationView(cur), in))
		if err != nil {
			return ObligationView{}, err
		}
		ob.ID, ob.CreatedAt, ob.Source, ob.Rev = cur.ID, cur.CreatedAt, cur.Source, cur.Rev
		if reflect.DeepEqual(ob, cur) {
			return obligationView(cur), nil // nothing changes: no write, no new rev
		}
		if err := checkRefs(tx, ob, ob.AccountID != cur.AccountID || ob.Currency != cur.Currency, ob.CategoryID != cur.CategoryID); err != nil {
			return ObligationView{}, err
		}
		if err := checkPaidHistory(tx, cur, ob); err != nil {
			return ObligationView{}, err
		}
		if err := tx.Update(ob); err != nil {
			return ObligationView{}, err
		}
		ob.Rev = cur.Rev + 1
		return obligationView(ob), nil
	})
}

// GetObligation returns one obligation; an unknown id wraps store.ErrNotFound.
func (s *Service) GetObligation(ctx context.Context, id string) (ObligationView, error) {
	o, err := s.db.Obligation(ctx, id)
	if err != nil {
		return ObligationView{}, err
	}
	return obligationView(o), nil
}

// ListObligations returns every obligation in creation order.
func (s *Service) ListObligations(ctx context.Context) ([]ObligationView, error) {
	list, err := s.db.Obligations(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]ObligationView, len(list))
	for i, o := range list {
		out[i] = obligationView(o)
	}
	return out, nil
}

// write runs fn in the store's idempotent transaction and turns its answer into a result.
func (s *Service) write(ctx context.Context, key, op, hash string, fn func(*store.ObligationTx) (ObligationView, error)) (*ObligationResult, error) {
	resp, replayed, err := s.db.WriteObligation(ctx, key, op, hash, s.now(), func(tx *store.ObligationTx) ([]byte, error) {
		v, err := fn(tx)
		if err != nil {
			return nil, err
		}
		return json.Marshal(v)
	})
	if errors.Is(err, store.ErrIdempotencyMismatch) {
		return nil, fmt.Errorf("%w: key %q", ErrIdempotencyConflict, key)
	}
	if err != nil {
		return nil, err
	}
	var v ObligationView
	if err := json.Unmarshal(resp, &v); err != nil {
		return nil, err
	}
	return &ObligationResult{Obligation: v, Replayed: replayed}, nil
}

func requestHash(op string, in any) (string, error) {
	b, err := json.Marshal(in)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(append([]byte(op+"\x00"), b...))
	return hex.EncodeToString(sum[:]), nil
}

// build validates the input that needs no database and returns the row to store
// (without id, creation data and rev).
func (s *Service) build(in ObligationInput) (store.Obligation, error) {
	var o store.Obligation
	kind := in.Kind
	if kind == "" {
		kind = "recurring"
		if in.Frequency == "" && in.DueOn != "" {
			kind = "one_off"
		}
	}
	if kind != "recurring" && kind != "one_off" {
		return o, invalid("kind", "must be recurring or one_off; got %q", in.Kind)
	}
	o.Kind = kind
	o.Direction = in.Direction
	if o.Direction == "" {
		o.Direction = "outflow"
	}
	if o.Direction != "outflow" && o.Direction != "inflow" {
		return o, invalid("direction", "must be outflow or inflow; got %q", in.Direction)
	}
	for _, t := range []struct {
		name, v string
		max     int
	}{{"name", in.Name, maxNameRunes}, {"payee", in.Payee, maxNameRunes}, {"notes", in.Notes, maxNotesRunes}} {
		if n := utf8.RuneCountInString(t.v); n > t.max {
			return o, invalid(t.name, "at most %d characters; got %d", t.max, n)
		}
	}
	if in.Name == "" {
		return o, invalid("name", "required")
	}
	o.Name, o.Payee, o.Notes = in.Name, in.Payee, in.Notes
	cur, err := money.ParseCurrency(in.Currency)
	if err != nil {
		return o, field("currency", err)
	}
	o.Currency = string(cur)
	if err := buildAmounts(&o, in, cur); err != nil {
		return o, err
	}
	if in.LateFee != "" {
		if o.Direction == "inflow" {
			return o, invalid("late_fee", "not allowed on an inflow")
		}
		fee, err := money.Parse(in.LateFee, cur)
		if err != nil {
			return o, field("late_fee", err)
		}
		if fee.IsNegative() {
			return o, invalid("late_fee", "must not be negative")
		}
		m := fee.Minor()
		o.LateFee = &m
	}
	if in.AutoDebit && o.Direction == "inflow" {
		return o, invalid("auto_debit", "not allowed on an inflow")
	}
	o.AutoDebit = in.AutoDebit
	if in.Category != "" && o.Direction == "inflow" {
		return o, invalid("category", "an inflow takes no category")
	}
	o.AccountID, o.CategoryID = in.Account, in.Category
	if err := s.buildSchedule(&o, in); err != nil {
		return o, err
	}
	return o, nil
}

func buildAmounts(o *store.Obligation, in ObligationInput, cur money.Currency) error {
	o.AmountKind = in.AmountKind
	if o.AmountKind == "" {
		o.AmountKind = "fixed"
	}
	if o.AmountKind != "fixed" && o.AmountKind != "variable" {
		return invalid("amount_kind", "must be fixed or variable; got %q", in.AmountKind)
	}
	if o.AmountKind == "fixed" {
		if in.AmountMin != "" {
			return invalid("amount_min", "only for a variable amount")
		}
		if in.AmountMax != "" {
			return invalid("amount_max", "only for a variable amount")
		}
	}
	amt, err := amount("amount", in.Amount, cur)
	if err != nil {
		return err
	}
	o.Amount = amt.Minor()
	if in.AmountMin != "" {
		m, err := amount("amount_min", in.AmountMin, cur)
		if err != nil {
			return err
		}
		if m.Minor() > o.Amount {
			return invalid("amount_min", "must not exceed amount")
		}
		v := m.Minor()
		o.AmountMin = &v
	}
	if in.AmountMax != "" {
		m, err := amount("amount_max", in.AmountMax, cur)
		if err != nil {
			return err
		}
		if m.Minor() < o.Amount {
			return invalid("amount_max", "must not be below amount")
		}
		v := m.Minor()
		o.AmountMax = &v
	}
	return nil
}

func inRange(p *int, lo, hi int) bool { return p != nil && *p >= lo && *p <= hi }

func (s *Service) buildSchedule(o *store.Obligation, in ObligationInput) error {
	o.WeekendRule = in.WeekendRule
	if o.WeekendRule == "" {
		o.WeekendRule = "none"
	}
	if o.WeekendRule != "none" && o.WeekendRule != "previous" && o.WeekendRule != "next" {
		return invalid("weekend_rule", "must be none, previous or next; got %q", in.WeekendRule)
	}
	if o.Kind == "one_off" {
		for _, f := range []struct {
			name string
			set  bool
		}{{"frequency", in.Frequency != ""}, {"interval", in.Interval != nil}, {"due_day", in.DueDay != nil},
			{"due_month", in.DueMonth != nil}, {"due_weekday", in.DueWeekday != nil}} {
			if f.set {
				return invalid(f.name, "not allowed on a one-off obligation")
			}
		}
		d, err := ledger.ParseDate(in.DueOn)
		if err != nil {
			return invalid("due_on", "want YYYY-MM-DD, got %q", in.DueOn)
		}
		o.DueOn = d.String()
		if in.StartsOn != "" && in.StartsOn != o.DueOn {
			return invalid("starts_on", "a one-off starts on its due_on")
		}
		if in.EndsOn != "" {
			return invalid("ends_on", "not allowed on a one-off obligation")
		}
		o.StartsOn = o.DueOn
		return nil
	}
	if in.DueOn != "" {
		return invalid("due_on", "not allowed on a recurring obligation")
	}
	switch in.Frequency {
	case "weekly", "monthly", "yearly":
		o.Frequency = in.Frequency
	case "":
		return invalid("frequency", "required for a recurring obligation")
	default:
		return invalid("frequency", "must be weekly, monthly or yearly; got %q", in.Frequency)
	}
	one := 1
	o.Interval = &one
	if in.Interval != nil {
		if !inRange(in.Interval, 1, 60) {
			return invalid("interval", "must be between 1 and 60; got %d", *in.Interval)
		}
		v := *in.Interval
		o.Interval = &v
	}
	switch o.Frequency {
	case "weekly":
		if !inRange(in.DueWeekday, 0, 6) {
			return invalid("due_weekday", "required, 0 (Sunday) to 6")
		}
		v := *in.DueWeekday
		o.DueWeekday = &v
	case "monthly", "yearly":
		if !inRange(in.DueDay, 1, 31) {
			return invalid("due_day", "required, 1 to 31")
		}
		v := *in.DueDay
		o.DueDay = &v
		if o.Frequency == "yearly" {
			if !inRange(in.DueMonth, 1, 12) {
				return invalid("due_month", "required, 1 to 12")
			}
			m := *in.DueMonth
			o.DueMonth = &m
		}
	}
	starts, err := s.date("starts_on", in.StartsOn)
	if err != nil {
		return err
	}
	o.StartsOn = starts.String()
	if in.EndsOn != "" {
		ends, err := s.date("ends_on", in.EndsOn)
		if err != nil {
			return err
		}
		if ends.Before(starts) {
			return invalid("ends_on", "must not be before starts_on")
		}
		o.EndsOn = ends.String()
	}
	return nil
}

// checkRefs checks, inside the write transaction, the account (exists, not
// archived, same currency) and the category (exists) when asked to.
func checkRefs(tx *store.ObligationTx, o store.Obligation, account, category bool) error {
	if account && o.AccountID != "" {
		a, err := tx.Account(o.AccountID)
		switch {
		case errors.Is(err, store.ErrNotFound):
			return invalid("account", "unknown account %q", o.AccountID)
		case err != nil:
			return err
		case a.Kind == string(ledger.Receivable) || a.Kind == string(ledger.Payable):
			return invalid("account", "account %q is system-managed; informal debts move its money", o.AccountID)
		case a.Archived:
			return invalid("account", "account %q is archived", o.AccountID)
		case a.Currency != o.Currency:
			return invalid("account", "account %q is in %s, the obligation in %s", o.AccountID, a.Currency, o.Currency)
		}
	}
	if category && o.CategoryID != "" {
		ok, err := tx.CategoryExists(o.CategoryID)
		if err != nil {
			return err
		}
		if !ok {
			return invalid("category", "unknown category %q", o.CategoryID)
		}
	}
	return nil
}

// checkPaidHistory keeps the schedule and the end date from rewriting paid
// history (R28.12c, R28.13).
func checkPaidHistory(tx *store.ObligationTx, cur, next store.Obligation) error {
	last, err := tx.LatestPaymentDue(cur.ID)
	if err != nil || last == "" {
		return err
	}
	if next.EndsOn != "" && next.EndsOn < last {
		return fmt.Errorf("%w: ends_on %s is before the paid occurrence of %s", ErrPreconditionFailed, next.EndsOn, last)
	}
	a, b := cur, next
	a.Name, a.Payee, a.Notes, a.AmountKind, a.Amount, a.AmountMin, a.AmountMax = "", "", "", "", 0, nil, nil
	b.Name, b.Payee, b.Notes, b.AmountKind, b.Amount, b.AmountMin, b.AmountMax = "", "", "", "", 0, nil, nil
	a.AccountID, a.CategoryID, a.AutoDebit, a.LateFee, a.EndsOn = "", "", false, nil, ""
	b.AccountID, b.CategoryID, b.AutoDebit, b.LateFee, b.EndsOn = "", "", false, nil, ""
	if !reflect.DeepEqual(a, b) {
		return fmt.Errorf("%w: the schedule, currency and direction cannot change once a payment exists; set ends_on and record a new obligation", ErrPreconditionFailed)
	}
	return nil
}

// mergeUpdate applies the patch to the current view and returns the input the
// result must satisfy. Fields that do not apply to the kind are dropped so a
// stale value cannot block the change.
func mergeUpdate(cur ObligationView, in UpdateObligationInput) ObligationInput {
	str := func(p *string, v string) string {
		if p != nil {
			return *p
		}
		return v
	}
	num := func(p *int, v *int) *int {
		if p != nil {
			return p
		}
		return v
	}
	out := ObligationInput{
		Kind: cur.Kind, Direction: str(in.Direction, cur.Direction), Name: str(in.Name, cur.Name),
		Payee: str(in.Payee, cur.Payee), AmountKind: str(in.AmountKind, cur.AmountKind), Amount: str(in.Amount, cur.Amount),
		AmountMin: str(in.AmountMin, cur.AmountMin), AmountMax: str(in.AmountMax, cur.AmountMax),
		Currency: str(in.Currency, cur.Currency), Account: str(in.Account, cur.Account), Category: str(in.Category, cur.Category),
		Frequency: str(in.Frequency, cur.Frequency), Interval: num(in.Interval, cur.Interval),
		DueDay: num(in.DueDay, cur.DueDay), DueMonth: num(in.DueMonth, cur.DueMonth), DueWeekday: num(in.DueWeekday, cur.DueWeekday),
		WeekendRule: str(in.WeekendRule, cur.WeekendRule), DueOn: str(in.DueOn, cur.DueOn),
		StartsOn: str(in.StartsOn, cur.StartsOn), EndsOn: str(in.EndsOn, cur.EndsOn),
		AutoDebit: cur.AutoDebit, LateFee: str(in.LateFee, cur.LateFee), Notes: str(in.Notes, cur.Notes),
	}
	if in.AutoDebit != nil {
		out.AutoDebit = *in.AutoDebit
	}
	if cur.Kind == "one_off" && in.StartsOn == nil {
		out.StartsOn = "" // follows due_on
	}
	return out
}

func obligationView(o store.Obligation) ObligationView {
	cur := money.Currency(o.Currency)
	amt := func(m int64) string { return money.FromMinor(m, cur).String() }
	opt := func(m *int64) string {
		if m == nil {
			return ""
		}
		return amt(*m)
	}
	return ObligationView{
		ID: o.ID, Kind: o.Kind, Direction: o.Direction, Name: o.Name, Payee: o.Payee, AmountKind: o.AmountKind,
		Amount: amt(o.Amount), AmountMin: opt(o.AmountMin), AmountMax: opt(o.AmountMax), Currency: o.Currency,
		Account: o.AccountID, Category: o.CategoryID, Frequency: o.Frequency, Interval: o.Interval, DueDay: o.DueDay,
		DueMonth: o.DueMonth, DueWeekday: o.DueWeekday, WeekendRule: o.WeekendRule, DueOn: o.DueOn, StartsOn: o.StartsOn,
		EndsOn: o.EndsOn, AutoDebit: o.AutoDebit, LateFee: opt(o.LateFee), Notes: o.Notes, CreatedAt: o.CreatedAt,
		Source: o.Source, Rev: o.Rev,
	}
}
