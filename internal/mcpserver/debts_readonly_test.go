package mcpserver_test

import (
	"context"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// DB-T7: the three debt write tools together, with writes disabled.
var debtWriteTools = []string{"record_debt", "record_debt_payment", "void_record"}

// R24.4: with writes off the three debt write tools are not listed and debts_summary is.
func TestReadOnlyHidesDebtWrites(t *testing.T) {
	got := listNames(t, connect(t, false))
	for _, n := range debtWriteTools {
		if has(got, n) {
			t.Errorf("%s listed while writes are disabled", n)
		}
	}
	if !has(got, "debts_summary") {
		t.Error("debts_summary missing from the read-only list")
	}
	// With writes on, all four exist.
	all := listNames(t, connect(t, true))
	for _, n := range append([]string{"debts_summary"}, debtWriteTools...) {
		if !has(all, n) {
			t.Errorf("%s missing with writes enabled", n)
		}
	}
}

// R24.4b: a direct call to each debt write tool is rejected and writes nothing.
func TestReadOnlyRejectsDebtCalls(t *testing.T) {
	cs := connect(t, false)
	calls := map[string]map[string]any{
		"record_debt":         loanCall("k1"),
		"record_debt_payment": loanPayment("x", "k2"),
		"void_record":         {"kind": "debt", "id": "x", "reason": "r", "idempotency_key": "k3"},
	}
	for _, name := range debtWriteTools {
		if _, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: calls[name]}); err == nil {
			t.Errorf("%s accepted while writes are disabled", name)
		}
	}
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "debts_summary", Arguments: map[string]any{}})
	if err != nil || res.IsError {
		t.Fatalf("debts_summary = %+v, %v", res, err)
	}
	m := structured(t, res)
	if d, _ := m["debts"].([]any); len(d) != 0 {
		t.Fatalf("a rejected call wrote a debt: %v", m)
	}
}
