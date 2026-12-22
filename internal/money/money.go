// Package money holds exact monetary amounts.
//
// An Amount is an integer number of minor units (hundredths) plus a currency.
// Floating point is never used. Every interface carries amounts as decimal
// strings with two decimals ("35000.00") and an explicit currency.
package money

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Currency is an ISO 4217 code supported by Luka.
type Currency string

// Supported currencies.
const (
	COP Currency = "COP"
	USD Currency = "USD"
	EUR Currency = "EUR"
)

// Errors returned by this package. Callers match them with errors.Is.
var (
	ErrCurrency         = errors.New("money: unsupported currency")
	ErrAmount           = errors.New("money: invalid amount")
	ErrNotPositive      = errors.New("money: amount must be greater than zero")
	ErrCurrencyMismatch = errors.New("money: currencies differ")
	ErrOverflow         = errors.New("money: amount out of range")
)

// ParseCurrency accepts exactly "COP", "USD" or "EUR".
func ParseCurrency(s string) (Currency, error) {
	c := Currency(s)
	if !c.valid() {
		return "", fmt.Errorf("%w: %q", ErrCurrency, s)
	}
	return c, nil
}

func (c Currency) valid() bool {
	return c == COP || c == USD || c == EUR
}

// Amount is an exact amount of money. The zero value is not valid: build
// amounts with Parse, ParsePositive, FromMinor or Zero.
type Amount struct {
	minor int64
	cur   Currency
}

// Zero returns a zero amount in c.
func Zero(c Currency) Amount { return Amount{cur: c} }

// FromMinor builds an amount from minor units (hundredths).
func FromMinor(minor int64, c Currency) Amount { return Amount{minor: minor, cur: c} }

// Parse reads a plain decimal: an optional leading minus, digits, and at most
// two decimals after a dot. Thousands separators, exponents, spaces and a
// leading plus are rejected.
func Parse(s string, c Currency) (Amount, error) {
	if !c.valid() {
		return Amount{}, fmt.Errorf("%w: %q", ErrCurrency, string(c))
	}
	neg := strings.HasPrefix(s, "-")
	body := strings.TrimPrefix(s, "-")
	intPart, frac, hasDot := strings.Cut(body, ".")
	if intPart == "" || !digits(intPart) || (hasDot && (frac == "" || len(frac) > 2 || !digits(frac))) {
		return Amount{}, fmt.Errorf("%w: %q", ErrAmount, s)
	}
	for len(frac) < 2 {
		frac += "0"
	}
	sign := ""
	if neg {
		sign = "-"
	}
	// Parsing the sign with the digits accepts the full int64 range, MinInt64 included.
	minor, err := strconv.ParseInt(sign+intPart+frac, 10, 64)
	if err != nil {
		return Amount{}, fmt.Errorf("%w: %q", ErrAmount, s)
	}
	return Amount{minor: minor, cur: c}, nil
}

// ParsePositive is Parse that also rejects zero and negative amounts.
func ParsePositive(s string, c Currency) (Amount, error) {
	a, err := Parse(s, c)
	if err != nil {
		return Amount{}, err
	}
	if !a.IsPositive() {
		return Amount{}, fmt.Errorf("%w: %q", ErrNotPositive, s)
	}
	return a, nil
}

func digits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// Currency returns the amount's currency.
func (a Amount) Currency() Currency { return a.cur }

// Minor returns the amount in minor units (hundredths).
func (a Amount) Minor() int64 { return a.minor }

// IsZero reports whether the amount is zero.
func (a Amount) IsZero() bool { return a.minor == 0 }

// IsPositive reports whether the amount is greater than zero.
func (a Amount) IsPositive() bool { return a.minor > 0 }

// IsNegative reports whether the amount is less than zero.
func (a Amount) IsNegative() bool { return a.minor < 0 }

// Neg returns -a. Negating the most negative amount saturates to the most positive.
func (a Amount) Neg() Amount {
	if a.minor == math.MinInt64 {
		return Amount{minor: math.MaxInt64, cur: a.cur}
	}
	return Amount{minor: -a.minor, cur: a.cur}
}

// Add returns a + b. Both must share a currency.
func (a Amount) Add(b Amount) (Amount, error) {
	if a.cur != b.cur {
		return Amount{}, fmt.Errorf("%w: %s and %s", ErrCurrencyMismatch, a.cur, b.cur)
	}
	if (b.minor > 0 && a.minor > math.MaxInt64-b.minor) || (b.minor < 0 && a.minor < math.MinInt64-b.minor) {
		return Amount{}, ErrOverflow
	}
	return Amount{minor: a.minor + b.minor, cur: a.cur}, nil
}

// Sub returns a - b. Both must share a currency.
func (a Amount) Sub(b Amount) (Amount, error) {
	if a.cur != b.cur {
		return Amount{}, fmt.Errorf("%w: %s and %s", ErrCurrencyMismatch, a.cur, b.cur)
	}
	if (b.minor < 0 && a.minor > math.MaxInt64+b.minor) || (b.minor > 0 && a.minor < math.MinInt64+b.minor) {
		return Amount{}, ErrOverflow
	}
	return Amount{minor: a.minor - b.minor, cur: a.cur}, nil
}

// Cmp returns -1, 0 or 1 as a is less than, equal to or greater than b.
func (a Amount) Cmp(b Amount) (int, error) {
	if a.cur != b.cur {
		return 0, fmt.Errorf("%w: %s and %s", ErrCurrencyMismatch, a.cur, b.cur)
	}
	switch {
	case a.minor < b.minor:
		return -1, nil
	case a.minor > b.minor:
		return 1, nil
	}
	return 0, nil
}

// String returns the canonical decimal text, without currency: "35000.00".
func (a Amount) String() string {
	m := a.minor
	sign := ""
	var u uint64
	if m < 0 {
		sign = "-"
		u = uint64(-(m + 1)) + 1 // safe for MinInt64
	} else {
		u = uint64(m)
	}
	return fmt.Sprintf("%s%d.%02d", sign, u/100, u%100)
}

type wire struct {
	Amount   *string `json:"amount"`
	Currency *string `json:"currency"`
}

// MarshalJSON writes {"amount":"35000.00","currency":"COP"}.
func (a Amount) MarshalJSON() ([]byte, error) {
	s, c := a.String(), string(a.cur)
	return json.Marshal(wire{Amount: &s, Currency: &c})
}

// UnmarshalJSON reads the form MarshalJSON writes and validates it.
func (a *Amount) UnmarshalJSON(b []byte) error {
	var w wire
	if err := json.Unmarshal(b, &w); err != nil {
		return fmt.Errorf("%w: %v", ErrAmount, err)
	}
	if w.Amount == nil || w.Currency == nil {
		return fmt.Errorf("%w: amount and currency are required", ErrAmount)
	}
	c, err := ParseCurrency(*w.Currency)
	if err != nil {
		return err
	}
	v, err := Parse(*w.Amount, c)
	if err != nil {
		return err
	}
	*a = v
	return nil
}
