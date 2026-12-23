package debt

import (
	"fmt"
	"math/big"

	"github.com/rprecigapuentes/luka/internal/decimal"
)

// Convention identifies the period and compounding of a percentage rate.
type Convention string

const (
	EA  Convention = "ea"
	NMV Convention = "nmv"
	EM  Convention = "em"
)

// Rate stores the monthly fraction rounded half-even to twelve decimals.
// Its zero value represents zero interest. Values are immutable after parsing.
type Rate struct{ monthly string }

// ParseRate parses a non-negative percentage no greater than 500.
func ParseRate(s string, c Convention) (Rate, error) {
	r, err := decimal.Parse(s, 8)
	if err != nil || r.Sign() < 0 || r.Cmp(big.NewRat(500, 1)) > 0 {
		return Rate{}, fmt.Errorf("rate: invalid percentage")
	}
	r.Quo(r, big.NewRat(100, 1))
	switch c {
	case EM:
	case NMV:
		r.Quo(r, big.NewRat(12, 1))
	case EA:
		// Newton's method for x^12 = 1+r. Starting at 2 is above
		// every root in the allowed range; 200 bits exceeds decimal precision.
		target := new(big.Float).SetPrec(200).SetRat(new(big.Rat).Add(r, big.NewRat(1, 1)))
		x := new(big.Float).SetPrec(200).SetInt64(2)
		for k := 0; k < 100; k++ {
			power := new(big.Float).SetPrec(200).SetInt64(1)
			for j := 0; j < 11; j++ {
				power.Mul(power, x)
			}
			next := new(big.Float).SetPrec(200).Quo(target, power)
			next.Add(next, new(big.Float).SetPrec(200).Mul(x, new(big.Float).SetPrec(200).SetInt64(11)))
			next.Quo(next, new(big.Float).SetPrec(200).SetInt64(12))
			if next.Cmp(x) == 0 {
				x = next
				break
			}
			x = next
		}
		x.Sub(x, new(big.Float).SetPrec(200).SetInt64(1))
		r, _ = x.Rat(nil)
	default:
		return Rate{}, fmt.Errorf("rate: unknown convention")
	}
	return Rate{monthly: decimal.Format(r, 12)}, nil
}

// Monthly returns the effective monthly fraction with twelve decimals.
func (r Rate) Monthly() string {
	if r.monthly == "" {
		return "0.000000000000"
	}
	return r.monthly
}

// NMV returns the nominal annual fraction compounded monthly.
func (r Rate) NMV() string {
	return decimal.Format(new(big.Rat).Mul(r.fraction(), big.NewRat(12, 1)), 12)
}
func (r Rate) fraction() *big.Rat { v, _ := new(big.Rat).SetString(r.Monthly()); return v }
