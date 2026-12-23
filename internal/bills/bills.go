// Package bills holds the pure due-date rules for recurring and one-off
// obligations: given a rule and a date window it lists the occurrence dates.
// It does no I/O and uses only the standard library.
package bills

import (
	"errors"
	"fmt"
	"sort"
	"time"
)

// Frequency is how often a recurring obligation falls due.
type Frequency string

// Supported frequencies.
const (
	Weekly  Frequency = "weekly"
	Monthly Frequency = "monthly"
	Yearly  Frequency = "yearly"
)

// WeekendRule says how an occurrence that lands on Saturday or Sunday moves.
type WeekendRule string

// Supported weekend rules.
const (
	WeekendNone     WeekendRule = "none"
	WeekendPrevious WeekendRule = "previous"
	WeekendNext     WeekendRule = "next"
)

const (
	dateLayout    = "2006-01-02"
	maxWindowDays = 3660
	maxIterations = 600
	slackDays     = 3
)

// Rule describes when an obligation falls due. Dates are YYYY-MM-DD.
type Rule struct {
	// OneOff marks a single occurrence on DueOn; frequency fields are ignored.
	OneOff bool
	// Frequency is weekly, monthly or yearly (recurring rules).
	Frequency Frequency
	// Interval is the step in weeks, months or years, 1 to 60.
	Interval int
	// DueDay is the day of month, 1 to 31 (monthly, yearly); clamped to the month length.
	DueDay int
	// DueMonth is the month, 1 to 12 (yearly).
	DueMonth int
	// DueWeekday is 0 (Sunday) to 6 (Saturday) (weekly).
	DueWeekday int
	// WeekendRule moves Saturday and Sunday occurrences.
	WeekendRule WeekendRule
	// StartsOn is the first date an occurrence may have (after the weekend shift).
	StartsOn string
	// EndsOn, when set, is the last date an occurrence may have (after the shift).
	EndsOn string
	// DueOn is the date of a one-off obligation.
	DueOn string
}

func parseDate(field, s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, fmt.Errorf("%s is required", field)
	}
	t, err := time.Parse(dateLayout, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("%s must be a date YYYY-MM-DD: %q", field, s)
	}
	return t, nil
}

func monthLen(y, m int) int {
	return time.Date(y, time.Month(m)+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

func dayIn(y, m, d int) time.Time {
	if l := monthLen(y, m); d > l {
		d = l
	}
	return time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC)
}

func shift(t time.Time, w WeekendRule) time.Time {
	switch t.Weekday() {
	case time.Saturday:
		switch w {
		case WeekendPrevious:
			return t.AddDate(0, 0, -1)
		case WeekendNext:
			return t.AddDate(0, 0, 2)
		}
	case time.Sunday:
		switch w {
		case WeekendPrevious:
			return t.AddDate(0, 0, -2)
		case WeekendNext:
			return t.AddDate(0, 0, 1)
		}
	}
	return t
}

func floorDiv(a, b int) int {
	q := a / b
	if a%b != 0 && (a < 0) != (b < 0) {
		q--
	}
	return q
}

// Occurrences returns the due dates of r inside [from, to] inclusive, ascending
// and without duplicates. The window may span at most 3660 days (to minus from).
func Occurrences(r Rule, from, to string) ([]string, error) {
	f, err := parseDate("window from", from)
	if err != nil {
		return nil, err
	}
	t, err := parseDate("window to", to)
	if err != nil {
		return nil, err
	}
	if t.Before(f) {
		return nil, errors.New("window to is before window from")
	}
	if t.Sub(f) > maxWindowDays*24*time.Hour {
		return nil, fmt.Errorf("window spans more than %d days", maxWindowDays)
	}
	starts, ends, err := validate(r)
	if err != nil {
		return nil, err
	}

	if r.OneOff {
		d, _ := time.Parse(dateLayout, r.DueOn)
		if d.Before(f) || d.After(t) {
			return []string{}, nil
		}
		return []string{r.DueOn}, nil
	}

	lo := f.AddDate(0, 0, -slackDays)
	hi := t.AddDate(0, 0, slackDays)
	var nominal []time.Time
	iter := 0
	switch r.Frequency {
	case Weekly:
		first := starts.AddDate(0, 0, (r.DueWeekday-int(starts.Weekday())+7)%7)
		step := 7 * r.Interval
		k := 0
		if lo.After(first) {
			k = int(lo.Sub(first).Hours()/24) / step
		}
		for ; iter < maxIterations; iter++ {
			d := first.AddDate(0, 0, (k+iter)*step)
			if d.After(hi) {
				break
			}
			nominal = append(nominal, d)
		}
	case Monthly:
		m0 := starts.Year()*12 + int(starts.Month()) - 1
		mlo := lo.Year()*12 + int(lo.Month()) - 1
		mhi := hi.Year()*12 + int(hi.Month()) - 1
		k := 0
		if mlo > m0 {
			k = floorDiv(mlo-m0, r.Interval)
		}
		for ; iter < maxIterations; iter++ {
			m := m0 + (k+iter)*r.Interval
			if m > mhi {
				break
			}
			nominal = append(nominal, dayIn(m/12, m%12+1, r.DueDay))
		}
	case Yearly:
		y0 := starts.Year()
		k := 0
		if lo.Year() > y0 {
			k = floorDiv(lo.Year()-y0, r.Interval)
		}
		for ; iter < maxIterations; iter++ {
			y := y0 + (k+iter)*r.Interval
			if y > hi.Year() {
				break
			}
			nominal = append(nominal, dayIn(y, r.DueMonth, r.DueDay))
		}
	}

	seen := map[string]bool{}
	out := []string{}
	for _, n := range nominal {
		d := shift(n, r.WeekendRule)
		if d.Before(f) || d.After(t) || d.Before(starts) || (!ends.IsZero() && d.After(ends)) {
			continue
		}
		s := d.Format(dateLayout)
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out, nil
}

// validate checks the rule and returns its parsed StartsOn and EndsOn
// (EndsOn is the zero time when empty).
func validate(r Rule) (starts, ends time.Time, err error) {
	if r.OneOff {
		if _, err = parseDate("due_on", r.DueOn); err != nil {
			return
		}
		return
	}
	switch r.Frequency {
	case Weekly, Monthly, Yearly:
	default:
		err = fmt.Errorf("frequency must be weekly, monthly or yearly: %q", r.Frequency)
		return
	}
	if r.Interval < 1 || r.Interval > 60 {
		err = fmt.Errorf("interval must be between 1 and 60: %d", r.Interval)
		return
	}
	switch r.Frequency {
	case Weekly:
		if r.DueWeekday < 0 || r.DueWeekday > 6 {
			err = fmt.Errorf("due_weekday must be between 0 and 6: %d", r.DueWeekday)
			return
		}
	case Monthly, Yearly:
		if r.DueDay < 1 || r.DueDay > 31 {
			err = fmt.Errorf("due_day must be between 1 and 31: %d", r.DueDay)
			return
		}
		if r.Frequency == Yearly && (r.DueMonth < 1 || r.DueMonth > 12) {
			err = fmt.Errorf("due_month must be between 1 and 12: %d", r.DueMonth)
			return
		}
	}
	switch r.WeekendRule {
	case WeekendNone, WeekendPrevious, WeekendNext:
	default:
		err = fmt.Errorf("weekend_rule must be none, previous or next: %q", r.WeekendRule)
		return
	}
	if starts, err = parseDate("starts_on", r.StartsOn); err != nil {
		return
	}
	if r.EndsOn != "" {
		if ends, err = parseDate("ends_on", r.EndsOn); err != nil {
			return
		}
		if ends.Before(starts) {
			err = errors.New("ends_on is before starts_on")
		}
	}
	return
}
