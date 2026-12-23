// Package debt computes French schedules and replays payments without I/O.
package debt

import (
	"fmt"
	"math/big"
	"sort"
	"time"

	"github.com/rprecigapuentes/luka/internal/decimal"
)

// Terms contains monetary amounts in integer minor units.
type Terms struct {
	Principal         int64
	Rate              Rate
	Installments      int
	FirstDue          string
	DueDay            int
	InsuranceKind     string
	InsuranceFixed    int64
	InsurancePerMille string
	Fee               int64
}

// Installment is one scheduled payment, with its closing principal balance.
type Installment struct {
	N                                                   int
	Due                                                 string
	Principal, Interest, Insurance, Fee, Total, Balance int64
}

// Schedule generates at most 600 installments, rejecting non-amortizing terms.
func Schedule(t Terms) ([]Installment, error) {
	if t.Principal <= 0 {
		return nil, fmt.Errorf("principal: must be positive")
	}
	if t.Installments < 1 || t.Installments > 600 {
		return nil, fmt.Errorf("installments: must be between 1 and 600")
	}
	if t.InsuranceFixed < 0 || (t.InsuranceKind != "fixed" && t.InsuranceFixed != 0) {
		return nil, fmt.Errorf("insurance_fixed: invalid amount")
	}
	pm := new(big.Rat)
	if t.InsurancePerMille != "" {
		var err error
		pm, err = decimal.Parse(t.InsurancePerMille, 4)
		if err != nil || pm.Sign() < 0 || t.InsuranceKind != "per_mille_balance" {
			return nil, fmt.Errorf("insurance_per_mille: invalid value")
		}
	}
	if t.Fee < 0 {
		return nil, fmt.Errorf("fee: must be non-negative")
	}
	switch t.InsuranceKind {
	case "none", "fixed", "per_mille_balance":
	default:
		return nil, fmt.Errorf("insurance_kind: unknown kind")
	}
	first, err := time.Parse("2006-01-02", t.FirstDue)
	if err != nil {
		return nil, fmt.Errorf("first_due: %w", err)
	}
	if t.DueDay < 1 || t.DueDay > 31 {
		return nil, fmt.Errorf("due_day: must be between 1 and 31")
	}
	i := t.Rate.fraction()
	payment := big.NewInt(t.Principal / int64(t.Installments))
	if i.Sign() != 0 {
		one := big.NewRat(1, 1)
		base := new(big.Rat).Add(one, i)
		power := new(big.Rat).SetInt64(1)
		for k := 0; k < t.Installments; k++ {
			power.Mul(power, base)
		}
		denom := new(big.Rat).Sub(one, new(big.Rat).Inv(power))
		payment = decimal.Round(new(big.Rat).Quo(new(big.Rat).Mul(big.NewRat(t.Principal, 1), i), denom))
	} else if payment.Sign() == 0 {
		return nil, fmt.Errorf("installments: zero principal per period")
	}
	pm.Quo(pm, big.NewRat(1000, 1))
	balance := t.Principal
	out := make([]Installment, 0, t.Installments)
	for k := 0; k < t.Installments; k++ {
		interest := decimal.Round(new(big.Rat).Mul(big.NewRat(balance, 1), i))
		principal := new(big.Int).Sub(payment, interest)
		if k == t.Installments-1 {
			principal.SetInt64(balance)
		}
		if principal.Sign() <= 0 || principal.Cmp(big.NewInt(balance)) > 0 {
			return nil, fmt.Errorf("installments: schedule does not amortize")
		}
		insurance := big.NewInt(t.InsuranceFixed)
		if t.InsuranceKind == "per_mille_balance" {
			insurance = decimal.Round(new(big.Rat).Mul(big.NewRat(balance, 1), pm))
		}
		total := new(big.Int).Add(principal, interest)
		total.Add(total, insurance)
		total.Add(total, big.NewInt(t.Fee))
		if !interest.IsInt64() || !insurance.IsInt64() || !total.IsInt64() {
			return nil, fmt.Errorf("installments: amount overflows minor units")
		}
		balance -= principal.Int64()
		month := time.Date(first.Year(), first.Month()+time.Month(k), 1, 0, 0, 0, 0, time.UTC)
		last := month.AddDate(0, 1, -1).Day()
		day := min(t.DueDay, last)
		due := time.Date(month.Year(), month.Month(), day, 0, 0, 0, 0, time.UTC)
		out = append(out, Installment{N: k + 1, Due: due.Format("2006-01-02"), Principal: principal.Int64(), Interest: interest.Int64(), Insurance: insurance.Int64(), Fee: t.Fee, Total: total.Int64(), Balance: balance})
	}
	return out, nil
}

// Event is a non-voided payment; amounts use minor units.
type Event struct {
	Date                                 string
	Seq                                  int
	Principal, Interest, Insurance, Fees int64
}

// State reports progress by principal, independently from paid costs.
type State struct {
	Paid, Remaining                                      int
	RemainingPrincipal, Credit, InterestToPay, FeesToPay int64
	Next                                                 *Installment
}

// Replay orders a copy of events by date and sequence. Costs are netted
// independently until principal is fully paid, when the debt closes.
// The schedule must be a valid Schedule result and events non-negative.
func Replay(s []Installment, events []Event) State {
	ordered := append([]Event(nil), events...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].Date == ordered[j].Date {
			return ordered[i].Seq < ordered[j].Seq
		}
		return ordered[i].Date < ordered[j].Date
	})
	st := State{Remaining: len(s)}
	for _, v := range s {
		st.RemainingPrincipal += v.Principal
		st.InterestToPay += v.Interest
		st.FeesToPay += v.Insurance + v.Fee
	}
	for _, e := range ordered {
		st.Credit += e.Principal
		st.RemainingPrincipal = max(0, st.RemainingPrincipal-e.Principal)
		st.InterestToPay = max(0, st.InterestToPay-e.Interest)
		// Subtract separately to avoid overflowing when both paid amounts are large.
		st.FeesToPay = max(0, st.FeesToPay-e.Insurance)
		st.FeesToPay = max(0, st.FeesToPay-e.Fees)
		for st.Paid < len(s) && st.Credit >= s[st.Paid].Principal {
			st.Credit -= s[st.Paid].Principal
			st.Paid++
		}
	}
	st.Remaining = len(s) - st.Paid
	if st.RemainingPrincipal == 0 {
		st.InterestToPay = 0
		st.FeesToPay = 0
	} else if st.Paid < len(s) {
		next := s[st.Paid]
		st.Next = &next
	}
	return st
}
