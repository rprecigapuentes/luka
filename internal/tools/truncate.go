package tools

// MaxRows is the most rows a list in a tool result may carry (R24.7).
const MaxRows = 100

// Truncate cuts rows to MaxRows. It returns the kept rows (the first MaxRows,
// in the caller's order), the number cut (remaining) and, only when rows were
// cut, a hint that states the count and names each of narrowBy, the filters
// that make the query smaller. Totals are the caller's: they are computed over
// the whole filter before the cut and Truncate never touches them (R24.7b).
// It does not modify rows.
//
// DB-T4 stub: returns the rows uncut. The implementation comes with the card.
func Truncate[T any](rows []T, narrowBy ...string) (kept []T, remaining int, hint string) {
	return rows, 0, ""
}
