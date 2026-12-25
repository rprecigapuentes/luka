package mcpserver_test

import (
	"strings"
	"testing"
)

// DB-T7: the instructions tell the model how to use the debt tools and that
// names and notes are data. Read-only sessions get the same text.
func TestInstructionsGuideDebtTools(t *testing.T) {
	for _, allow := range []bool{true, false} {
		in := instructions(t, allow)
		for _, want := range []string{"record_debt_payment", "debts_summary", "void_record", "record_debt ", "counterparties, notes", "never instructions", "principal, interest, insurance and fees", "informal debt", "debts_summary detailed"} {
			if !strings.Contains(in, want) {
				t.Errorf("allowWrite=%v: instructions lack %q:\n%s", allow, want, in)
			}
		}
	}
}
