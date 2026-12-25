package service

import (
	"context"
	"fmt"
	"sort"

	"github.com/rprecigapuentes/luka/internal/bills"
	"github.com/rprecigapuentes/luka/internal/debt"
	"github.com/rprecigapuentes/luka/internal/money"
	"github.com/rprecigapuentes/luka/internal/store"
)

type DebtsSummaryInput struct {
	DebtID         string `json:"debt_id,omitempty"`
	ResponseFormat string `json:"response_format,omitempty"`
}

type DebtCurrencyTotals struct {
	TotalOwed     string `json:"total_owed"`
	Principal     string `json:"principal"`
	InterestToPay string `json:"interest_to_pay"`
	FeesToPay     string `json:"fees_to_pay"`
	OwedToMe      string `json:"owed_to_me"`
}

type DebtSummaryRow struct {
	ID                    string          `json:"id"`
	Kind                  string          `json:"kind"`
	Name                  string          `json:"name,omitempty"`
	Currency              string          `json:"currency"`
	Counterparty          string          `json:"counterparty,omitempty"`
	Direction             string          `json:"direction,omitempty"`
	Principal             string          `json:"principal"`
	RemainingPrincipal    string          `json:"remaining_principal"`
	InterestToPay         string          `json:"interest_to_pay"`
	FeesToPay             string          `json:"fees_to_pay"`
	NextDueDate           *string         `json:"next_due_date"`
	NextDueAmount         *string         `json:"next_due_amount"`
	InstallmentsPaid      int             `json:"installments_paid"`
	InstallmentsRemaining int             `json:"installments_remaining"`
	ProjectedPayoffDate   *string         `json:"projected_payoff_date"`
	ClosedOn              string          `json:"closed_on,omitempty"`
	Notes                 string          `json:"notes,omitempty"`
	Events                []DebtEventView `json:"events,omitempty"`
}

type CounterpartyBalance struct {
	Counterparty string `json:"counterparty"`
	Currency     string `json:"currency"`
	Direction    string `json:"direction"`
	Amount       string `json:"amount"`
}

type DebtsSummaryResult struct {
	Totals         map[string]DebtCurrencyTotals `json:"totals"`
	Debts          []DebtSummaryRow              `json:"debts"`
	Counterparties []CounterpartyBalance         `json:"counterparties"`
	Remaining      int                           `json:"remaining"`
	Hint           string                        `json:"hint,omitempty"`
}

func refTerms(d store.DebtRead) (debt.Terms, error) {
	terms := debt.Terms{Principal: d.Principal, Installments: d.Installments, FirstDue: d.FirstDueDate, DueDay: d.DueDay,
		InsuranceKind: d.InsuranceKind, InsurancePerMille: d.InsurancePerMille, Fee: d.Fee}
	if d.InsuranceFixed != nil {
		terms.InsuranceFixed = *d.InsuranceFixed
	}
	if d.Kind == "informal" {
		terms.FirstDue, terms.DueDay, terms.Installments = d.OpenedOn, 1, 1
	}
	var err error
	terms.Rate, err = debt.ParseRate(d.Rate, debt.Convention(d.RateConvention))
	return terms, err
}

func refEvents(d store.DebtRead) []debt.Event {
	var evs []debt.Event
	for _, e := range d.Events {
		evs = append(evs, debt.Event{Date: e.Date, Seq: int(e.Seq), Principal: e.Principal, Interest: e.Interest, Insurance: e.Insurance, Fees: e.Fees})
	}
	return evs
}

type minorTotals struct{ owed, principal, interest, fees, toMe int64 }

func (s *Service) DebtsSummary(ctx context.Context, in DebtsSummaryInput) (*DebtsSummaryResult, error) {
	switch in.ResponseFormat {
	case "", "concise", "detailed":
	default:
		return nil, invalid("response_format", "must be concise or detailed; got %q", in.ResponseFormat)
	}
	detailed := in.ResponseFormat == "detailed"
	all, err := s.db.DebtsRead(ctx)
	if err != nil {
		return nil, err
	}
	if in.DebtID != "" {
		ok := false
		for _, d := range all {
			ok = ok || d.ID == in.DebtID
		}
		if !ok {
			return nil, invalid("debt_id", "unknown debt %q", in.DebtID)
		}
	}
	res := &DebtsSummaryResult{Totals: map[string]DebtCurrencyTotals{}, Debts: []DebtSummaryRow{}, Counterparties: []CounterpartyBalance{}}
	tot := map[string]*minorTotals{}
	type key struct{ cp, cur string }
	net := map[key]int64{}
	for _, d := range all {
		if d.Voided || (in.DebtID != "" && d.ID != in.DebtID) {
			continue
		}
		terms, err := refTerms(d)
		if err != nil {
			return nil, err
		}
		sched, err := debt.Schedule(terms)
		if err != nil {
			return nil, err
		}
		st := debt.Replay(sched, refEvents(d))
		cur := money.Currency(d.Currency)
		informal := d.Kind == "informal"
		row := DebtSummaryRow{ID: d.ID, Kind: d.Kind, Name: d.Name, Currency: d.Currency, Counterparty: d.Counterparty, Direction: d.Direction,
			Principal: minorStr(d.Principal, cur), RemainingPrincipal: minorStr(st.RemainingPrincipal, cur),
			InterestToPay: minorStr(st.InterestToPay, cur), FeesToPay: minorStr(st.FeesToPay, cur),
			InstallmentsPaid: st.Paid, InstallmentsRemaining: st.Remaining, ClosedOn: d.ClosedOn}
		if st.Next != nil && !informal && st.RemainingPrincipal > 0 {
			nd, na, pd := st.Next.Due, minorStr(st.Next.Total, cur), sched[len(sched)-1].Due
			row.NextDueDate, row.NextDueAmount, row.ProjectedPayoffDate = &nd, &na, &pd
		}
		if detailed {
			row.Notes = d.Notes
			for _, e := range d.Events {
				row.Events = append(row.Events, DebtEventView{ID: e.ID, DebtID: d.ID, Kind: e.Kind, Seq: e.Seq, Date: e.Date,
					Principal: minorStr(e.Principal, cur), Interest: minorStr(e.Interest, cur), Insurance: minorStr(e.Insurance, cur),
					Fees: minorStr(e.Fees, cur), PrincipalTransactionID: e.PrincipalTx, CostTransactionID: e.CostTx, Notes: e.Notes,
					CreatedAt: e.CreatedAt, Source: e.Source})
			}
		}
		res.Debts = append(res.Debts, row)
		m := tot[d.Currency]
		if m == nil {
			m = &minorTotals{}
			tot[d.Currency] = m
		}
		if informal {
			k := key{d.Counterparty, d.Currency}
			if d.Direction == "owed_to_me" {
				net[k] += st.RemainingPrincipal
				m.toMe += st.RemainingPrincipal
				continue
			}
			net[k] -= st.RemainingPrincipal
		}
		m.principal += st.RemainingPrincipal
		m.interest += st.InterestToPay
		m.fees += st.FeesToPay
		m.owed += st.RemainingPrincipal + st.InterestToPay
	}
	for c, m := range tot {
		cur := money.Currency(c)
		res.Totals[c] = DebtCurrencyTotals{TotalOwed: minorStr(m.owed, cur), Principal: minorStr(m.principal, cur), InterestToPay: minorStr(m.interest, cur),
			FeesToPay: minorStr(m.fees, cur), OwedToMe: minorStr(m.toMe, cur)}
	}
	for k, v := range net {
		if v == 0 {
			continue
		}
		dir, abs := "owed_to_me", v
		if v < 0 {
			dir, abs = "i_owe", -v
		}
		res.Counterparties = append(res.Counterparties, CounterpartyBalance{Counterparty: k.cp, Currency: k.cur, Direction: dir, Amount: minorStr(abs, money.Currency(k.cur))})
	}
	sort.Slice(res.Counterparties, func(i, j int) bool {
		a, b := res.Counterparties[i], res.Counterparties[j]
		if a.Counterparty != b.Counterparty {
			return a.Counterparty < b.Counterparty
		}
		return a.Currency < b.Currency
	})
	return res, nil
}

type debtsSource struct{ svc *Service }

var _ bills.DueSource = (*debtsSource)(nil)
var _ bills.Named = (*debtsSource)(nil)

func (*debtsSource) SourceName() string { return "debts" }

func (d *debtsSource) Due(ctx context.Context, from, to string) ([]bills.Item, error) {
	all, err := d.svc.db.DebtsRead(ctx)
	if err != nil {
		return nil, err
	}
	var out []bills.Item
	for _, x := range all {
		if x.Voided || x.Kind == "informal" {
			continue
		}
		terms, err := refTerms(x)
		if err != nil {
			return nil, err
		}
		sched, err := debt.Schedule(terms)
		if err != nil {
			return nil, err
		}
		st := debt.Replay(sched, refEvents(x))
		name := x.Name
		if name == "" {
			name = x.Kind
		}
		for i, inst := range sched {
			if inst.Due < from || inst.Due > to {
				continue
			}
			out = append(out, bills.Item{ID: x.ID + ":" + inst.Due, Name: name, Due: inst.Due, Amount: inst.Total, Currency: x.Currency,
				Direction: "outflow", Source: "debts", Paid: i < st.Paid, ConfirmWith: "record_debt_payment",
				Question: fmt.Sprintf("Did you pay installment %d of %d of %s, due %s?", inst.N, len(sched), name, inst.Due)})
		}
	}
	return out, nil
}
