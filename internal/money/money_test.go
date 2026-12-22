package money_test

import (
	"encoding/json"
	"errors"
	"math"
	"testing"

	"github.com/rprecigapuentes/luka/internal/money"
)

// R1.7: only COP, USD and EUR are accepted.
func TestParseCurrency(t *testing.T) {
	for _, s := range []string{"COP", "USD", "EUR"} {
		c, err := money.ParseCurrency(s)
		if err != nil || string(c) != s {
			t.Errorf("ParseCurrency(%q) = %q, %v; want %q, nil", s, c, err, s)
		}
	}
	for _, s := range []string{"", "cop", "MXN", "BTC", " COP"} {
		if _, err := money.ParseCurrency(s); !errors.Is(err, money.ErrCurrency) {
			t.Errorf("ParseCurrency(%q) error = %v; want ErrCurrency", s, err)
		}
	}
}

// R1.9: amounts are exact decimals; canonical text has two decimals.
func TestParseValid(t *testing.T) {
	tests := []struct{ in, want string }{
		{"35000", "35000.00"},
		{"35000.5", "35000.50"},
		{"35000.50", "35000.50"},
		{"902254.93", "902254.93"},
		{"0.01", "0.01"},
		{"0", "0.00"},
		{"-1453204.88", "-1453204.88"},
		{"0.10", "0.10"},
		{"007", "7.00"},
	}
	for _, tt := range tests {
		a, err := money.Parse(tt.in, money.COP)
		if err != nil {
			t.Errorf("Parse(%q) error = %v", tt.in, err)
			continue
		}
		if got := a.String(); got != tt.want {
			t.Errorf("Parse(%q).String() = %q; want %q", tt.in, got, tt.want)
		}
		if a.Currency() != money.COP {
			t.Errorf("Parse(%q).Currency() = %q; want COP", tt.in, a.Currency())
		}
	}
}

// R1.6: more than two decimals, or anything that is not a plain decimal, is rejected.
func TestParseInvalid(t *testing.T) {
	for _, in := range []string{
		"", " ", "35000.001", "35.000,00", "35,000", "1e3", "+5", "--5", "5.", ".5",
		"abc", "35000 ", " 35000", "NaN", "Inf", "0x10", "1_000",
		"999999999999999999999", // overflows int64 minor units
	} {
		if _, err := money.Parse(in, money.COP); !errors.Is(err, money.ErrAmount) {
			t.Errorf("Parse(%q) error = %v; want ErrAmount", in, err)
		}
	}
	if _, err := money.Parse("10", money.Currency("MXN")); !errors.Is(err, money.ErrCurrency) {
		t.Errorf("Parse with MXN error = %v; want ErrCurrency", err)
	}
}

// R1.6: transaction amounts must be strictly positive.
func TestParsePositive(t *testing.T) {
	if _, err := money.ParsePositive("35000", money.COP); err != nil {
		t.Errorf("ParsePositive(35000) error = %v", err)
	}
	for _, in := range []string{"0", "0.00", "-1", "-0.01"} {
		if _, err := money.ParsePositive(in, money.COP); !errors.Is(err, money.ErrNotPositive) {
			t.Errorf("ParsePositive(%q) error = %v; want ErrNotPositive", in, err)
		}
	}
}

func mustParse(t *testing.T, s string, c money.Currency) money.Amount {
	t.Helper()
	a, err := money.Parse(s, c)
	if err != nil {
		t.Fatalf("Parse(%q): %v", s, err)
	}
	return a
}

func TestArithmetic(t *testing.T) {
	a := mustParse(t, "200000", money.COP)
	b := mustParse(t, "50000", money.COP)
	sum, err := a.Add(b)
	if err != nil || sum.String() != "250000.00" {
		t.Errorf("Add = %v, %v; want 250000.00", sum, err)
	}
	diff, err := a.Sub(b)
	if err != nil || diff.String() != "150000.00" {
		t.Errorf("Sub = %v, %v; want 150000.00", diff, err)
	}
	if got := b.Neg().String(); got != "-50000.00" {
		t.Errorf("Neg = %q; want -50000.00", got)
	}
	// 0.1 + 0.2 is exactly 0.3: no floating point anywhere.
	x, _ := mustParse(t, "0.10", money.USD).Add(mustParse(t, "0.20", money.USD))
	if x.String() != "0.30" {
		t.Errorf("0.10 + 0.20 = %q; want 0.30", x.String())
	}
	if !money.Zero(money.EUR).IsZero() || money.Zero(money.EUR).Currency() != money.EUR {
		t.Error("Zero(EUR) is not a zero EUR amount")
	}
	if !b.IsPositive() || b.Neg().IsPositive() || !b.Neg().IsNegative() {
		t.Error("sign predicates are wrong")
	}
	if c, _ := a.Cmp(b); c != 1 {
		t.Errorf("Cmp(200000, 50000) = %d; want 1", c)
	}
}

// R1.7: amounts in different currencies never mix.
func TestCurrencyMismatch(t *testing.T) {
	cop := mustParse(t, "1", money.COP)
	usd := mustParse(t, "1", money.USD)
	if _, err := cop.Add(usd); !errors.Is(err, money.ErrCurrencyMismatch) {
		t.Errorf("Add COP+USD error = %v; want ErrCurrencyMismatch", err)
	}
	if _, err := cop.Sub(usd); !errors.Is(err, money.ErrCurrencyMismatch) {
		t.Errorf("Sub COP-USD error = %v; want ErrCurrencyMismatch", err)
	}
	if _, err := cop.Cmp(usd); !errors.Is(err, money.ErrCurrencyMismatch) {
		t.Errorf("Cmp COP/USD error = %v; want ErrCurrencyMismatch", err)
	}
}

func TestOverflow(t *testing.T) {
	big := money.FromMinor(math.MaxInt64, money.COP)
	one := money.FromMinor(1, money.COP)
	if _, err := big.Add(one); !errors.Is(err, money.ErrOverflow) {
		t.Errorf("MaxInt64 + 1 error = %v; want ErrOverflow", err)
	}
	if _, err := big.Neg().Sub(money.FromMinor(2, money.COP)); !errors.Is(err, money.ErrOverflow) {
		t.Errorf("-MaxInt64 - 2 error = %v; want ErrOverflow", err)
	}
}

func TestMinorUnits(t *testing.T) {
	a := mustParse(t, "35000.50", money.COP)
	if a.Minor() != 3500050 {
		t.Errorf("Minor() = %d; want 3500050", a.Minor())
	}
	if got := money.FromMinor(-5, money.COP).String(); got != "-0.05" {
		t.Errorf("FromMinor(-5) = %q; want -0.05", got)
	}
}

// R1.9: every interface carries amounts as decimal strings with an explicit currency.
func TestJSON(t *testing.T) {
	a := mustParse(t, "35000", money.COP)
	b, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != `{"amount":"35000.00","currency":"COP"}` {
		t.Errorf("Marshal = %s", b)
	}
	var back money.Amount
	if err := json.Unmarshal(b, &back); err != nil || back != a {
		t.Errorf("Unmarshal = %v, %v; want %v", back, err, a)
	}
	for _, bad := range []string{
		`{"amount":35000,"currency":"COP"}`,       // number, not string
		`{"amount":"35000.001","currency":"COP"}`, // three decimals
		`{"amount":"1","currency":"MXN"}`,         // unsupported currency
		`{"amount":"1"}`,                          // missing currency
	} {
		var x money.Amount
		if err := json.Unmarshal([]byte(bad), &x); err == nil {
			t.Errorf("Unmarshal(%s) succeeded; want error", bad)
		}
	}
}

// Property: any int64 of minor units survives String and Parse unchanged.
func FuzzRoundTrip(f *testing.F) {
	for _, m := range []int64{0, 1, -1, 99, 100, 3500050, math.MaxInt64, math.MinInt64} {
		f.Add(m)
	}
	f.Fuzz(func(t *testing.T, m int64) {
		a := money.FromMinor(m, money.COP)
		b, err := money.Parse(a.String(), money.COP)
		if err != nil {
			t.Fatalf("Parse(%q): %v", a.String(), err)
		}
		if b != a {
			t.Fatalf("round trip %d -> %q -> %d", m, a.String(), b.Minor())
		}
	})
}
