// Package debt computes French schedules and replays payments without I/O.
package debt

import (
	"fmt"
	"math"
	"math/big"
	"sort"
	"time"

	"github.com/rprecigapuentes/luka/internal/decimal"
)

// Terms contains monetary amounts in integer minor units.
type Terms struct {
	ScheduleKind      string // Empty means french.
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
	if t.ScheduleKind != "" && t.ScheduleKind != "french" {
		return nil, fmt.Errorf("schedule_kind: unsupported kind")
	}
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
	insuranceField := "insurance_fixed"
	if t.InsuranceKind == "per_mille_balance" {
		insuranceField = "insurance_per_mille"
	}
	interestSum, insuranceSum, feeSum := new(big.Int), new(big.Int), new(big.Int)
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
		interestSum.Add(interestSum, interest)
		insuranceSum.Add(insuranceSum, insurance)
		feeSum.Add(feeSum, big.NewInt(t.Fee))
		// Non-negative components are bounded by the aggregate check below.
		if !total.IsInt64() {
			field := "principal"
			subtotal := new(big.Int).Set(principal)
			for _, cost := range []struct {
				field  string
				amount *big.Int
			}{
				{"rate", interest}, {insuranceField, insurance}, {"fee", big.NewInt(t.Fee)},
			} {
				subtotal.Add(subtotal, cost.amount)
				if !subtotal.IsInt64() {
					field = cost.field
					break
				}
			}
			return nil, fmt.Errorf("%s: amount overflows minor units", field)
		}
		balance -= principal.Int64()
		month := time.Date(first.Year(), first.Month()+time.Month(k), 1, 0, 0, 0, 0, time.UTC)
		last := month.AddDate(0, 1, -1).Day()
		day := min(t.DueDay, last)
		due := time.Date(month.Year(), month.Month(), day, 0, 0, 0, 0, time.UTC)
		out = append(out, Installment{N: k + 1, Due: due.Format("2006-01-02"), Principal: principal.Int64(), Interest: interest.Int64(), Insurance: insurance.Int64(), Fee: t.Fee, Total: total.Int64(), Balance: balance})
	}
	// Check the full payment total as well as each cost category. Adding
	// categories in order identifies the terms that exceed the int64 budget.
	aggregate := big.NewInt(t.Principal)
	for _, cost := range []struct {
		field  string
		amount *big.Int
	}{
		{"rate", interestSum}, {insuranceField, insuranceSum}, {"fee", feeSum},
	} {
		aggregate.Add(aggregate, cost.amount)
		if !aggregate.IsInt64() {
			return nil, fmt.Errorf("%s: schedule total overflows minor units", cost.field)
		}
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
		st.RemainingPrincipal = addNonNegative(st.RemainingPrincipal, v.Principal)
		st.InterestToPay = addNonNegative(st.InterestToPay, v.Interest)
		st.FeesToPay = addNonNegative(st.FeesToPay, v.Insurance)
		st.FeesToPay = addNonNegative(st.FeesToPay, v.Fee)
	}
	credit := new(big.Int)
	for _, e := range ordered {
		credit.Add(credit, big.NewInt(e.Principal))
		st.RemainingPrincipal = max(0, st.RemainingPrincipal-e.Principal)
		st.InterestToPay = max(0, st.InterestToPay-e.Interest)
		// Subtract separately to avoid overflowing when both paid amounts are large.
		st.FeesToPay = max(0, st.FeesToPay-e.Insurance)
		st.FeesToPay = max(0, st.FeesToPay-e.Fees)
		for st.Paid < len(s) && credit.Cmp(big.NewInt(s[st.Paid].Principal)) >= 0 {
			credit.Sub(credit, big.NewInt(s[st.Paid].Principal))
			st.Paid++
		}
	}
	st.Credit = math.MaxInt64
	if credit.IsInt64() {
		st.Credit = credit.Int64()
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

// addNonNegative checks sums defensively even for schedules not made by Schedule.
// Replay has no error result, so unrepresentable amounts saturate at MaxInt64.
func addNonNegative(a, b int64) int64 {
	if a > math.MaxInt64-b {
		return math.MaxInt64
	}
	return a + b
}
