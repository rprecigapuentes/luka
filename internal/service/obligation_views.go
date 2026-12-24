package service

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/rprecigapuentes/luka/internal/bills"
	"github.com/rprecigapuentes/luka/internal/money"
	"github.com/rprecigapuentes/luka/internal/store"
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

// RegisterDueSource adds a source whose items the views merge with the
// obligations (R30.5). Registering the same source twice is the caller's concern.
func (s *Service) RegisterDueSource(src bills.DueSource) {
	if src == nil {
		return
	}
	s.srcMu.Lock()
	defer s.srcMu.Unlock()
	s.sources = append(s.sources, src)
}

// dueRow is an item of a view with what the sums and the sort need.
type dueRow struct {
	view     DueItemView
	sortID   string // the obligation id, or the source's item id
	minor    int64
	variable bool
	settled  bool // paid or skipped: it has a live payment (obligations) or Paid (sources)
}

// collected is what one view call read.
type collected struct {
	today    string
	rows     []dueRow
	warnings []string
}

func sourceName(src bills.DueSource) string {
	if n, ok := src.(bills.Named); ok {
		if name := n.SourceName(); name != "" {
			return name
		}
	}
	t := reflect.TypeOf(src)
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return t.Name()
}

func daysBetween(from, to string) int {
	a, errA := time.Parse(time.DateOnly, from)
	b, errB := time.Parse(time.DateOnly, to)
	if errA != nil || errB != nil {
		return 0
	}
	return int(b.Sub(a).Hours() / 24)
}

func sortRows(rows []dueRow) {
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.view.Due != b.view.Due {
			return a.view.Due < b.view.Due
		}
		if a.view.Name != b.view.Name {
			return a.view.Name < b.view.Name
		}
		if a.view.Source != b.view.Source {
			return a.view.Source < b.view.Source
		}
		return a.sortID < b.sortID
	})
}

// collect reads, in one consistent read, the occurrences of every obligation
// and the items of every registered source whose due date is in [from, to].
// Settled items are kept (the callers filter); it writes nothing.
func (s *Service) collect(ctx context.Context, from, to string) (*collected, error) {
	today := s.Today().String()
	obs, payments, err := s.db.ViewData(ctx, from, to)
	if err != nil {
		return nil, err
	}
	type pkey struct{ ob, due string }
	live := make(map[pkey]store.Payment, len(payments))
	for _, p := range payments {
		live[pkey{p.ObligationID, p.DueDate}] = p
	}
	out := &collected{today: today}
	for _, o := range obs {
		dues, err := bills.Occurrences(ruleOf(o), from, to)
		if err != nil {
			return nil, fmt.Errorf("occurrences of obligation %s: %w", o.ID, err)
		}
		cur := money.Currency(o.Currency)
		base := obligationView(o)
		for _, due := range dues {
			v := DueItemView{ObligationID: o.ID, ItemID: o.ID + ":" + due, Name: o.Name, Payee: o.Payee, Due: due,
				Amount: base.Amount, AmountKind: o.AmountKind, AmountMin: base.AmountMin, AmountMax: base.AmountMax,
				Currency: o.Currency, Direction: o.Direction, Source: ObligationsSource, AutoDebit: o.AutoDebit,
				LateFee: base.LateFee}
			row := dueRow{view: v, sortID: o.ID, minor: o.Amount, variable: o.AmountKind == "variable"}
			if p, ok := live[pkey{o.ID, due}]; ok {
				row.settled = true
				row.view.Status = p.Status
				row.minor = p.ExpectedAmount
				row.view.Amount = money.FromMinor(p.ExpectedAmount, cur).String()
			} else if due < today {
				row.view.Status = "overdue"
				row.view.DaysOverdue = daysBetween(due, today)
			} else {
				row.view.Status = "pending"
			}
			out.rows = append(out.rows, row)
		}
	}
	s.srcMu.RLock()
	srcs := append([]bills.DueSource(nil), s.sources...)
	s.srcMu.RUnlock()
	for _, src := range srcs {
		name := sourceName(src)
		items, err := src.Due(ctx, from, to)
		if err != nil {
			out.warnings = append(out.warnings, fmt.Sprintf("due source %q failed: its items are missing", name))
			continue
		}
		rows, err := sourceRows(items, name, from, to, today)
		if err != nil {
			out.warnings = append(out.warnings, fmt.Sprintf("due source %q returned an invalid item: its items are missing", name))
			continue
		}
		out.rows = append(out.rows, rows...)
	}
	sortRows(out.rows)
	return out, nil
}

func sourceRows(items []bills.Item, name, from, to, today string) ([]dueRow, error) {
	var rows []dueRow
	for _, it := range items {
		if it.Due < from || it.Due > to {
			continue
		}
		if _, err := time.Parse(time.DateOnly, it.Due); err != nil {
			return nil, err
		}
		cur, err := money.ParseCurrency(it.Currency)
		if err != nil {
			return nil, err
		}
		if it.Amount <= 0 || (it.Direction != "outflow" && it.Direction != "inflow") || it.ID == "" {
			return nil, errors.New("invalid source item")
		}
		src := it.Source
		if src == "" {
			src = name
		}
		v := DueItemView{ItemID: it.ID, Name: it.Name, Payee: it.Payee, Due: it.Due,
			Amount: money.FromMinor(it.Amount, cur).String(), AmountKind: "fixed", Currency: it.Currency,
			Direction: it.Direction, Source: src, AutoDebit: it.AutoDebit, ConfirmWith: it.ConfirmWith, Question: it.Question}
		if it.LateFee != nil {
			v.LateFee = money.FromMinor(*it.LateFee, cur).String()
		}
		switch {
		case it.Paid:
			v.Status = "paid"
		case it.Due < today:
			v.Status = "overdue"
			v.DaysOverdue = daysBetween(it.Due, today)
		default:
			v.Status = "pending"
		}
		rows = append(rows, dueRow{view: v, sortID: it.ID, minor: it.Amount, settled: it.Paid})
	}
	return rows, nil
}

func checkDays(name string, n int) error {
	if n < 0 || n > MaxViewDays {
		return invalid(name, "must be between 0 and %d, got %d", MaxViewDays, n)
	}
	return nil
}

func overdueDays(p *int) (int, error) {
	if p == nil {
		return DefaultOverdueDays, nil
	}
	return *p, checkDays("overdue_days", *p)
}

// sums accumulates per currency with checked arithmetic.
type sums map[string]*[2]money.Amount // [outflow, inflow]

func (m sums) add(r dueRow) error {
	cur := money.Currency(r.view.Currency)
	e, ok := m[r.view.Currency]
	if !ok {
		e = &[2]money.Amount{money.Zero(cur), money.Zero(cur)}
		m[r.view.Currency] = e
	}
	i := 0
	if r.view.Direction == "inflow" {
		i = 1
	}
	next, err := e[i].Add(money.FromMinor(r.minor, cur))
	if err != nil {
		return invalid("totals", "the %s total in %s overflows", r.view.Direction, r.view.Currency)
	}
	e[i] = next
	return nil
}

func (m sums) section() SectionTotals {
	out := SectionTotals{}
	for c, e := range m {
		out[c] = DirectionTotals{Outflow: e[0].String(), Inflow: e[1].String()}
	}
	return out
}

// UpcomingPayments returns what is overdue, due today and coming (R30.1-R30.5, R30.8, R30.9, R30.11).
func (s *Service) UpcomingPayments(ctx context.Context, in UpcomingInput) (*UpcomingResult, error) {
	if err := checkDays("days", in.Days); err != nil {
		return nil, err
	}
	od, err := overdueDays(in.OverdueDays)
	if err != nil {
		return nil, err
	}
	today := s.Today()
	c, err := s.collect(ctx, today.AddDays(-od).String(), today.AddDays(in.Days).String())
	if err != nil {
		return nil, err
	}
	var overdue, dueToday, upcoming []dueRow
	for _, r := range c.rows {
		if r.settled {
			continue
		}
		switch {
		case r.view.Due < c.today:
			overdue = append(overdue, r)
		case r.view.Due == c.today:
			dueToday = append(dueToday, r)
		default:
			upcoming = append(upcoming, r)
		}
	}
	res := &UpcomingResult{Today: c.today, Overdue: []DueItemView{}, DueToday: []DueItemView{}, Upcoming: []DueItemView{},
		Warnings: c.warnings}
	for _, sec := range []struct {
		rows []dueRow
		set  *SectionTotals
	}{{overdue, &res.Totals.Overdue}, {dueToday, &res.Totals.DueToday}, {upcoming, &res.Totals.Upcoming}} {
		m := sums{}
		for _, r := range sec.rows {
			if err := m.add(r); err != nil {
				return nil, err
			}
		}
		*sec.set = m.section()
	}
	room := UpcomingLimit
	take := func(rows []dueRow, dst *[]DueItemView) {
		for _, r := range rows {
			if room == 0 {
				res.Remaining++
				continue
			}
			room--
			v := r.view
			v.Status = "" // only commitments_summary sets it
			*dst = append(*dst, v)
		}
	}
	take(overdue, &res.Overdue)
	take(dueToday, &res.DueToday)
	take(upcoming, &res.Upcoming)
	if res.Remaining > 0 {
		res.Hint = fmt.Sprintf("%d more items are not shown; narrow the window with a smaller days or overdue_days", res.Remaining)
	}
	return res, nil
}

// PendingConfirmations returns the unpaid items due today or earlier with the
// question to ask the owner (R30.10-R30.10d).
func (s *Service) PendingConfirmations(ctx context.Context, in PendingInput) (*PendingResult, error) {
	od, err := overdueDays(in.OverdueDays)
	if err != nil {
		return nil, err
	}
	today := s.Today()
	c, err := s.collect(ctx, today.AddDays(-od).String(), today.String())
	if err != nil {
		return nil, err
	}
	res := &PendingResult{Today: c.today, Items: []DueItemView{}, Warnings: c.warnings}
	for _, r := range c.rows {
		if r.settled {
			continue
		}
		v := r.view
		v.Status = ""
		if v.Source == ObligationsSource {
			v.ConfirmWith = "mark_obligation_paid"
		}
		if v.Question == "" {
			v.Question = question(v)
		}
		res.Items = append(res.Items, v)
	}
	return res, nil
}

// question is the plain question for an unpaid item.
func question(v DueItemView) string {
	if v.Direction == "inflow" {
		return fmt.Sprintf("Your %s of %s %s was due on %s: did you get paid?", v.Name, v.Amount, v.Currency, v.Due)
	}
	return fmt.Sprintf("Your %s bill of %s %s was due on %s: did you pay it?", v.Name, v.Amount, v.Currency, v.Due)
}

// parseMonth accepts exactly YYYY-MM with a month from 01 to 12.
func parseMonth(m string) (first, last string, err error) {
	bad := invalid("month", "want YYYY-MM, got %q", m)
	if len(m) != 7 || m[4] != '-' {
		return "", "", bad
	}
	for i, ch := range m {
		if i != 4 && (ch < '0' || ch > '9') {
			return "", "", bad
		}
	}
	t, perr := time.Parse("2006-01", m)
	if perr != nil || strings.TrimSpace(m) != m {
		return "", "", bad
	}
	end := time.Date(t.Year(), t.Month()+1, 0, 0, 0, 0, 0, time.UTC)
	return t.Format(time.DateOnly), end.Format(time.DateOnly), nil
}

// CommitmentsSummary returns the commitments and expected income of month
// (YYYY-MM) per currency (R30.7-R30.7e, R28.12e).
func (s *Service) CommitmentsSummary(ctx context.Context, month string) (*CommitmentsResult, error) {
	first, last, err := parseMonth(month)
	if err != nil {
		return nil, err
	}
	c, err := s.collect(ctx, first, last)
	if err != nil {
		return nil, err
	}
	type acc struct {
		fixed, variable [2]money.Amount // [outflow, inflow]
		count           [2]int
		items           []DueItemView
	}
	by := map[string]*acc{}
	for _, r := range c.rows {
		cur := money.Currency(r.view.Currency)
		a, ok := by[r.view.Currency]
		if !ok {
			z := money.Zero(cur)
			a = &acc{fixed: [2]money.Amount{z, z}, variable: [2]money.Amount{z, z}}
			by[r.view.Currency] = a
		}
		i := 0
		if r.view.Direction == "inflow" {
			i = 1
		}
		dst := &a.fixed
		if r.variable {
			dst = &a.variable
		}
		next, err := dst[i].Add(money.FromMinor(r.minor, cur))
		if err != nil {
			return nil, invalid("totals", "the %s total in %s overflows", r.view.Direction, r.view.Currency)
		}
		dst[i] = next
		a.count[i]++
		a.items = append(a.items, r.view)
	}
	res := &CommitmentsResult{Month: month, Currencies: map[string]CurrencyCommitments{}, Warnings: c.warnings}
	for cur, a := range by {
		diff, err := a.fixed[1].Sub(a.fixed[0])
		if err != nil {
			return nil, invalid("totals", "the difference in %s overflows", cur)
		}
		res.Currencies[cur] = CurrencyCommitments{
			FixedCommitments: a.fixed[0].String(), FixedIncome: a.fixed[1].String(), Difference: diff.String(),
			VariableCommitments: a.variable[0].String(), VariableIncome: a.variable[1].String(),
			OutflowCount: a.count[0], InflowCount: a.count[1], Items: a.items,
		}
	}
	return res, nil
}
