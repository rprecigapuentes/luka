package mcpserver_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// DB-T5b: record_debt_payment over MCP. TestStructuredContentValidates covers
// the informal settlement of the scenario; these cover a loan payment with
// costs (both transactions in the result) and the errors.

func loanPayment(debt, key string) map[string]any {
	return map[string]any{"debt_id": debt, "date": "2026-12-20", "principal": "3704.64", "interest": "1055.82", "account": "nu", "idempotency_key": key}
}

// recordLoan creates the loan account and the loan of loanCall and returns the debt id.
func recordLoan(t *testing.T, cs *mcp.ClientSession) string {
	t.Helper()
	call(t, cs, "create_account", map[string]any{"id": "loan", "name": "Car loan", "kind": "loan", "currency": "COP", "opening": "0", "opening_date": "2026-12-01"})
	res := call(t, cs, "record_debt", loanCall("d1"))
	if res.IsError {
		t.Fatalf("record_debt failed: %v", structured(t, res))
	}
	return path(structured(t, res), "debt", "id")
}

// The result validates against the outputSchema a client reads from
// tools/list, its text block is the same JSON, and the annotations say it is a
// write that adds a row each time.
func TestRecordDebtPaymentOverMCP(t *testing.T) {
	cs := connect(t, true)
	debt := recordLoan(t, cs)
	res := call(t, cs, "record_debt_payment", loanPayment(debt, "p1"))
	if res.IsError {
		t.Fatalf("record_debt_payment failed: %v", structured(t, res))
	}
	m := structured(t, res)
	if path(m, "event", "kind") != "payment" || path(m, "event", "source") != "mcp" || path(m, "progress", "remaining_principal") != "46295.36" ||
		path(m, "principal_transaction", "kind") != "transfer" || path(m, "cost_transaction", "category") != "debt_costs" {
		t.Fatalf("result = %v", m)
	}
	tool := listed(t, cs)["record_debt_payment"]
	if tool == nil || tool.OutputSchema == nil || tool.Annotations == nil {
		t.Fatalf("tools/list entry = %+v", tool)
	}
	a := tool.Annotations
	if a.ReadOnlyHint || a.IdempotentHint || a.DestructiveHint == nil || *a.DestructiveHint || a.OpenWorldHint == nil || *a.OpenWorldHint {
		t.Errorf("annotations = %+v: a write that adds rows each time, never destructive or open-world", a)
	}
	raw, _ := json.Marshal(tool.OutputSchema)
	var s jsonschema.Schema
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	rs, err := s.Resolve(nil)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(res.StructuredContent)
	var inst any
	_ = json.Unmarshal(b, &inst)
	if err := rs.Validate(inst); err != nil {
		t.Fatalf("structuredContent does not match the outputSchema: %v\n%s", err, b)
	}
	// A payment without an account and without costs validates too (the optional parts are absent).
	bare := call(t, cs, "record_debt_payment", map[string]any{"debt_id": debt, "principal": "10.00", "idempotency_key": "p2"})
	if bare.IsError {
		t.Fatalf("payment without an account failed: %v", structured(t, bare))
	}
	b2, _ := json.Marshal(bare.StructuredContent)
	var inst2 any
	_ = json.Unmarshal(b2, &inst2)
	if err := rs.Validate(inst2); err != nil {
		t.Fatalf("structuredContent does not match the outputSchema: %v\n%s", err, b2)
	}
	tc, ok := res.Content[0].(*mcp.TextContent)
	if !ok || len(res.Content) != 1 {
		t.Fatalf("content = %v, want one text block", res.Content)
	}
	var fromText, fromStructured any
	if err := json.Unmarshal([]byte(tc.Text), &fromText); err != nil {
		t.Fatal(err)
	}
	_ = json.Unmarshal(b, &fromStructured)
	if x, y := mustJSON(fromText), mustJSON(fromStructured); x != y {
		t.Fatalf("text and structuredContent differ:\n%s\n%s", x, y)
	}
}

// R24.6: the error codes come back as {code, field, message, hint}.
func TestRecordDebtPaymentErrorShapeOverMCP(t *testing.T) {
	cs := connect(t, true)
	debt := recordLoan(t, cs)
	call(t, cs, "record_debt_payment", loanPayment(debt, "same"))
	conflict := loanPayment(debt, "same")
	conflict["principal"] = "3704.65"
	negative := loanPayment(debt, "neg")
	negative["interest"] = "-1.00"
	over := loanPayment(debt, "over")
	over["principal"] = "50000.00"
	prepay := loanPayment(debt, "pre")
	prepay["prepayment"] = true
	for name, c := range map[string]struct {
		args        map[string]any
		code, field string
	}{
		"negative amount":      {negative, "invalid_input", "interest"},
		"prepayment":           {prepay, "invalid_input", "prepayment"},
		"idempotency conflict": {conflict, "idempotency_conflict", ""},
		"above the remaining":  {over, "precondition_failed", ""},
	} {
		res := call(t, cs, "record_debt_payment", c.args)
		if !res.IsError {
			t.Errorf("%s: IsError = false: %v", name, structured(t, res))
			continue
		}
		e, _ := structured(t, res)["error"].(map[string]any)
		if e["code"] != c.code {
			t.Errorf("%s: code = %v, want %s", name, e["code"], c.code)
		}
		if f, _ := e["field"].(string); f != c.field {
			t.Errorf("%s: field = %q, want %q", name, f, c.field)
		}
		if m, _ := e["message"].(string); m == "" {
			t.Errorf("%s: no message in %v", name, e)
		}
		if h, _ := e["hint"].(string); h == "" {
			t.Errorf("%s: no hint in %v", name, e)
		}
	}
}

// R24.4 and R24.4b for record_debt_payment: with writes off it is not listed and a direct call is rejected.
func TestRecordDebtPaymentHiddenWhenReadOnly(t *testing.T) {
	cs := connect(t, false)
	if has(listNames(t, cs), "record_debt_payment") {
		t.Error("record_debt_payment listed while writes are disabled")
	}
	if _, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "record_debt_payment", Arguments: loanPayment("x", "k")}); err == nil {
		t.Error("record_debt_payment accepted while writes are disabled")
	}
}
