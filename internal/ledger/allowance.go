package ledger

import (
	"fmt"
	"time"

	"github.com/rprecigapuentes/luka/internal/money"
)

// AllowanceRule is a weekly spending allowance. Weeks start on WeekStart and
// the first week begins on StartsOn, which must fall on that weekday. EndsOn is
// zero while the rule is open.
type AllowanceRule struct {
	Amount    money.Amount
	WeekStart time.Weekday
	StartsOn  Date
	EndsOn    Date
}

// NewAllowanceRule validates a rule.
func NewAllowanceRule(amount money.Amount, weekStart time.Weekday, startsOn Date) (AllowanceRule, error) {
	if !amount.IsPositive() {
		return AllowanceRule{}, fmt.Errorf("%w: allowance must be positive, got %s", money.ErrNotPositive, amount)
	}
	if _, err := money.ParseCurrency(string(amount.Currency())); err != nil {
		return AllowanceRule{}, err
	}
	if weekStart < time.Sunday || weekStart > time.Saturday {
		return AllowanceRule{}, fmt.Errorf("%w: week start day %d", ErrInvalid, weekStart)
	}
	if startsOn.IsZero() || startsOn.Weekday() != weekStart {
		return AllowanceRule{}, fmt.Errorf("%w: a rule starting on a %s must start on that weekday, got %s (%s)",
			ErrInvalid, weekStart, startsOn, startsOn.Weekday())
	}
	return AllowanceRule{Amount: amount, WeekStart: weekStart, StartsOn: startsOn}, nil
}

// WeekRange returns the first and last day of the week containing d, for
// weeks that start on start.
func WeekRange(d Date, start time.Weekday) (from, to Date) {
	back := (int(d.Weekday()) - int(start) + 7) % 7
	from = d.AddDays(-back)
	return from, from.AddDays(6)
}

// AllowanceReport is the state of one week of the allowance.
type AllowanceReport struct {
	From, To Date
	Base     money.Amount // the rule's weekly amount
	Carried  money.Amount // unspent (positive) or overspent (negative) from earlier weeks
	Spent    money.Amount // non-voided expenses in allowance categories this week
	Left     money.Amount // Base + Carried - Spent
}

// Allowance computes the week containing today under rule. Each week's
// leftover, positive or negative, moves to the next week (R3.4). Only expenses
// in the rule's currency whose category satisfies counts are spent.
func Allowance(rule AllowanceRule, txs []Transaction, counts func(category string) bool, today Date) (AllowanceReport, error) {
	if today.Before(rule.StartsOn) {
		return AllowanceReport{}, fmt.Errorf("%w: %s is before the allowance starts on %s", ErrInvalid, today, rule.StartsOn)
	}
	cur := rule.Amount.Currency()
	spentBy := map[string]money.Amount{} // week start -> spent
	for _, t := range txs {
		if t.Voided() || t.Kind != Expense || t.Date.Before(rule.StartsOn) || !counts(t.Category) {
			continue
		}
		a := t.Amount()
		if a.Currency() != cur {
			continue
		}
		from, _ := WeekRange(t.Date, rule.WeekStart)
		key := from.String()
		sum, ok := spentBy[key]
		if !ok {
			sum = money.Zero(cur)
		}
		sum, err := sum.Add(a)
		if err != nil {
			return AllowanceReport{}, fmt.Errorf("transaction %s: %w", t.ID, err)
		}
		spentBy[key] = sum
	}

	thisFrom, thisTo := WeekRange(today, rule.WeekStart)
	carried := money.Zero(cur)
	for w := rule.StartsOn; w.Before(thisFrom); w = w.AddDays(7) {
		spent, ok := spentBy[w.String()]
		if !ok {
			spent = money.Zero(cur)
		}
		avail, err := rule.Amount.Add(carried)
		if err != nil {
			return AllowanceReport{}, err
		}
		if carried, err = avail.Sub(spent); err != nil {
			return AllowanceReport{}, err
		}
	}
	spent, ok := spentBy[thisFrom.String()]
	if !ok {
		spent = money.Zero(cur)
	}
	avail, err := rule.Amount.Add(carried)
	if err != nil {
		return AllowanceReport{}, err
	}
	left, err := avail.Sub(spent)
	if err != nil {
		return AllowanceReport{}, err
	}
	return AllowanceReport{From: thisFrom, To: thisTo, Base: rule.Amount, Carried: carried, Spent: spent, Left: left}, nil
}
