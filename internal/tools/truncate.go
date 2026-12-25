package tools

import (
	"fmt"
	"strings"
)

// MaxRows is the most rows a list in a tool result may carry (R24.7).
const MaxRows = 100

// Truncate cuts rows to MaxRows. It returns the kept rows (the first MaxRows,
// in the caller's order), the number cut (remaining) and, only when rows were
// cut, a hint that states the count and names each of narrowBy, the filters
// that make the query smaller. Totals are the caller's: they are computed over
// the whole filter before the cut and Truncate never touches them (R24.7b).
// It does not modify rows.
func Truncate[T any](rows []T, narrowBy ...string) (kept []T, remaining int, hint string) {
	if len(rows) <= MaxRows {
		return rows, 0, ""
	}
	remaining = len(rows) - MaxRows
	hint = fmt.Sprintf("%d more rows were left out; only the first %d are shown", remaining, MaxRows)
	if len(narrowBy) > 0 {
		hint += ". Narrow the query with " + strings.Join(narrowBy, ", ")
	}
	return append([]T(nil), rows[:MaxRows]...), remaining, hint
}
