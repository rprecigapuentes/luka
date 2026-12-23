// Package decimal provides exact decimal parsing and half-even rounding.
package decimal

import (
	"fmt"
	"math/big"
	"strings"
)

// Parse accepts plain signed decimals with at most scale fractional digits.
// Exponents, fractions and surrounding whitespace are rejected.
func Parse(s string, scale int) (*big.Rat, error) {
	digits := s
	if strings.HasPrefix(digits, "-") || strings.HasPrefix(digits, "+") {
		digits = digits[1:]
	}
	parts := strings.Split(digits, ".")
	if scale < 0 || len(parts) > 2 || parts[0] == "" {
		return nil, fmt.Errorf("invalid decimal")
	}
	if len(parts) == 2 && (len(parts[1]) == 0 || len(parts[1]) > scale) {
		return nil, fmt.Errorf("invalid decimal scale")
	}
	for _, p := range parts {
		for _, c := range p {
			if c < '0' || c > '9' {
				return nil, fmt.Errorf("invalid decimal")
			}
		}
	}
	r, ok := new(big.Rat).SetString(s)
	if !ok {
		return nil, fmt.Errorf("invalid decimal")
	}
	return r, nil
}

// Round returns r rounded to the nearest integer, resolving ties to even.
func Round(r *big.Rat) *big.Int {
	n := new(big.Int).Abs(r.Num())
	q, rem := new(big.Int), new(big.Int)
	q.QuoRem(n, r.Denom(), rem)
	cmp := new(big.Int).Lsh(rem, 1).Cmp(r.Denom())
	if cmp > 0 || (cmp == 0 && q.Bit(0) == 1) {
		q.Add(q, big.NewInt(1))
	}
	if r.Sign() < 0 {
		q.Neg(q)
	}
	return q
}

// Format rounds half-even and writes exactly scale fractional digits.
func Format(r *big.Rat, scale int) string {
	factor := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(scale)), nil)
	n := Round(new(big.Rat).Mul(r, new(big.Rat).SetInt(factor)))
	sign := ""
	if n.Sign() < 0 {
		sign = "-"
		n.Abs(n)
	}
	s := n.String()
	if scale == 0 {
		return sign + s
	}
	if len(s) <= scale {
		s = strings.Repeat("0", scale+1-len(s)) + s
	}
	return sign + s[:len(s)-scale] + "." + s[len(s)-scale:]
}
