package decimal

import (
	"math/big"
	"testing"
)

func TestParse(t *testing.T) {
	for _, tc := range []struct {
		s     string
		scale int
		want  string
	}{
		{"1.2500", 4, "5/4"}, {"0", 0, "0"}, {"-2.5", 1, "-5/2"},
		{"1.00001", 4, ""}, {"1e3", 8, ""}, {"", 8, ""}, {"1/2", 8, ""}, {" 1", 8, ""},
	} {
		t.Run(tc.s, func(t *testing.T) {
			r, err := Parse(tc.s, tc.scale)
			if tc.want == "" {
				if err == nil {
					t.Fatal("expected error")
				}
				return
			}
			if err != nil || r.RatString() != tc.want {
				t.Fatalf("got %v, %v", r, err)
			}
		})
	}
}

func TestRoundAndFormat(t *testing.T) {
	for _, tc := range []struct {
		s     string
		scale int
		want  string
	}{
		{"2.5", 0, "2"}, {"3.5", 0, "4"}, {"-2.5", 0, "-2"}, {"-3.5", 0, "-4"},
		{"1.2345", 3, "1.234"}, {"1.2355", 3, "1.236"}, {"0", 12, "0.000000000000"},
		{"-0.0001", 2, "0.00"}, {"9.999", 2, "10.00"},
	} {
		t.Run(tc.s, func(t *testing.T) {
			r, _ := new(big.Rat).SetString(tc.s)
			if got := Format(r, tc.scale); got != tc.want {
				t.Fatalf("got %s want %s", got, tc.want)
			}
		})
	}
}
