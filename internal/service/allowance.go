package service

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/rprecigapuentes/luka/internal/ledger"
	"github.com/rprecigapuentes/luka/internal/money"
)

// ErrNoAllowance means no weekly allowance has been set for the date.
var ErrNoAllowance = errors.New("service: no weekly allowance is set")

var weekdays = map[string]time.Weekday{
	"sunday": time.Sunday, "monday": time.Monday, "tuesday": time.Tuesday, "wednesday": time.Wednesday,
	"thursday": time.Thursday, "friday": time.Friday, "saturday": time.Saturday,
}

// AllowanceInput sets the weekly allowance. StartsOn defaults to the start of
// the current week and must fall on WeekStartDay.
type AllowanceInput struct {
	Amount, Currency, WeekStartDay, StartsOn string
}

// AllowanceView is one week of the allowance, already computed.
type AllowanceView struct {
	WeekFrom    string `json:"week_from"`
	WeekTo      string `json:"week_to"`
	Currency    string `json:"currency"`
	Allowance   string `json:"allowance"`
	CarriedOver string `json:"carried_over"`
	Spent       string `json:"spent"`
	Left        string `json:"left"`
}

// SetAllowance stores a new allowance rule; the previous one ends the day before.
func (s *Service) SetAllowance(ctx context.Context, in AllowanceInput) (AllowanceView, error) {
	cur, err := money.ParseCurrency(in.Currency)
	if err != nil {
		return AllowanceView{}, field("currency", err)
	}
	amt, err := amount("amount", in.Amount, cur)
	if err != nil {
		return AllowanceView{}, err
	}
	wd, ok := weekdays[strings.ToLower(in.WeekStartDay)]
	if !ok {
		return AllowanceView{}, invalid("week_start_day", "want a weekday name such as tuesday, got %q", in.WeekStartDay)
	}
	var startsOn ledger.Date
	if in.StartsOn == "" {
		startsOn, _ = ledger.WeekRange(s.Today(), wd)
	} else if startsOn, err = s.date("starts_on", in.StartsOn); err != nil {
		return AllowanceView{}, err
	}
	rule, err := ledger.NewAllowanceRule(amt, wd, startsOn)
	if err != nil {
		return AllowanceView{}, field("starts_on", err)
	}
	if err := s.db.AddAllowanceRule(ctx, rule); err != nil {
		if errors.Is(err, ledger.ErrInvalid) {
			return AllowanceView{}, field("starts_on", err)
		}
		return AllowanceView{}, err
	}
	return s.WeekAllowance(ctx, startsOn.String())
}

// WeekAllowance reports the week containing date (default: today in Bogotá).
func (s *Service) WeekAllowance(ctx context.Context, date string) (AllowanceView, error) {
	d, err := s.date("date", date)
	if err != nil {
		return AllowanceView{}, err
	}
	v, err := s.weekAt(ctx, d)
	if err != nil {
		return AllowanceView{}, err
	}
	return *v, nil
}

// weekAt computes the allowance week containing d. It returns ErrNoAllowance
// when no rule exists and a FieldError when d precedes the first rule.
func (s *Service) weekAt(ctx context.Context, d ledger.Date) (*AllowanceView, error) {
	rules, err := s.db.AllowanceRules(ctx)
	if err != nil {
		return nil, err
	}
	var rule *ledger.AllowanceRule
	for i := range rules {
		if !rules[i].StartsOn.After(d) {
			rule = &rules[i]
		}
	}
	if rule == nil {
		if len(rules) > 0 {
			return nil, invalid("date", "%s is before the allowance starts on %s", d, rules[0].StartsOn)
		}
		return nil, ErrNoAllowance
	}
	cats, err := s.db.Categories(ctx)
	if err != nil {
		return nil, err
	}
	in := map[string]bool{}
	for _, c := range cats {
		in[c.ID] = c.InAllowance
	}
	txs, err := s.ledgerTxs(ctx)
	if err != nil {
		return nil, err
	}
	rep, err := ledger.Allowance(*rule, txs, func(c string) bool { return in[c] }, d)
	if err != nil {
		return nil, err
	}
	return &AllowanceView{
		WeekFrom: rep.From.String(), WeekTo: rep.To.String(), Currency: string(rep.Base.Currency()),
		Allowance: rep.Base.String(), CarriedOver: rep.Carried.String(), Spent: rep.Spent.String(), Left: rep.Left.String(),
	}, nil
}
