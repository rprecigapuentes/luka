package tools_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/rprecigapuentes/luka/internal/tools"
)

func rows(n int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = i
	}
	return out
}

// R24.7: the cap is 100 rows.
func TestTruncateCapIs100(t *testing.T) {
	if tools.MaxRows != 100 {
		t.Fatalf("MaxRows = %d, want 100", tools.MaxRows)
	}
}

// Up to the cap nothing is cut: no remaining, no hint.
func TestTruncateWithinCapKeepsEverything(t *testing.T) {
	for _, n := range []int{0, 1, 99, 100} {
		in := rows(n)
		kept, remaining, hint := tools.Truncate(in, "from", "to")
		if len(kept) != n || remaining != 0 || hint != "" {
			t.Errorf("%d rows: kept %d, remaining %d, hint %q; want all kept, 0, empty", n, len(kept), remaining, hint)
		}
		if n > 0 && !reflect.DeepEqual(kept, in) {
			t.Errorf("%d rows: kept rows differ from the input", n)
		}
	}
}

// Above the cap the first 100 rows stay, in order, and the rest is counted.
func TestTruncateCutsToTheCapAndCountsTheRest(t *testing.T) {
	for _, tc := range []struct{ n, remaining int }{{101, 1}, {150, 50}, {1000, 900}} {
		in := rows(tc.n)
		kept, remaining, hint := tools.Truncate(in, "from", "to")
		if len(kept) != 100 || !reflect.DeepEqual(kept, in[:100]) {
			t.Errorf("%d rows: kept %d rows, want the first 100 in order", tc.n, len(kept))
		}
		if remaining != tc.remaining {
			t.Errorf("%d rows: remaining = %d, want %d", tc.n, remaining, tc.remaining)
		}
		if hint == "" {
			t.Errorf("%d rows: no hint although rows were cut", tc.n)
		}
	}
}

// R17.8: the hint says how many rows were cut and names the filters that
// narrow the query.
func TestTruncateHintNamesTheCountAndTheFilters(t *testing.T) {
	_, remaining, hint := tools.Truncate(rows(137), "from", "to", "account")
	if remaining != 37 {
		t.Fatalf("remaining = %d, want 37", remaining)
	}
	for _, want := range []string{"37", "from", "to", "account"} {
		if !strings.Contains(hint, want) {
			t.Errorf("hint %q lacks %q", hint, want)
		}
	}
}

// With no filters to suggest the hint is still given.
func TestTruncateHintWithoutFilters(t *testing.T) {
	_, remaining, hint := tools.Truncate(rows(101))
	if remaining != 1 || !strings.Contains(hint, "1") {
		t.Fatalf("remaining %d, hint %q", remaining, hint)
	}
}

// Truncate is generic and never mutates what it is given.
func TestTruncateDoesNotModifyTheInput(t *testing.T) {
	type row struct{ ID string }
	in := make([]row, 120)
	for i := range in {
		in[i] = row{ID: string(rune('a' + i%26))}
	}
	snapshot := append([]row(nil), in...)
	kept, remaining, _ := tools.Truncate(in, "category")
	if len(kept) != 100 || remaining != 20 {
		t.Fatalf("kept %d, remaining %d", len(kept), remaining)
	}
	kept[0] = row{ID: "changed"}
	if !reflect.DeepEqual(in[1:], snapshot[1:]) || len(in) != 120 {
		t.Fatal("input was modified")
	}
	if in[0] != snapshot[0] {
		t.Fatal("writing to the kept rows changed the input")
	}
}

// A nil list is fine and stays empty.
func TestTruncateNil(t *testing.T) {
	kept, remaining, hint := tools.Truncate[int](nil, "from")
	if len(kept) != 0 || remaining != 0 || hint != "" {
		t.Fatalf("nil: %v %d %q", kept, remaining, hint)
	}
}
