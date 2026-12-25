package main

import (
	"testing"
	"time"
)

func TestFormatAge(t *testing.T) {
	for _, c := range []struct {
		d    time.Duration
		want string
	}{
		{-time.Minute, "0m"},
		{0, "0m"},
		{7 * time.Minute, "7m"},
		{59*time.Minute + 59*time.Second, "59m"},
		{time.Hour, "0d1h"},
		{65 * time.Minute, "0d1h"},
		{22*time.Hour + 7*time.Minute, "0d22h"},
		{49 * time.Hour, "2d1h"},
	} {
		if got := formatAge(c.d); got != c.want {
			t.Errorf("formatAge(%v) = %q, want %q", c.d, got, c.want)
		}
	}
}
