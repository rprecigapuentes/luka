package mcpserver_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// DB-T5a: record_debt over MCP. TestStructuredContentValidates covers the
// informal call of the scenario; these cover the loan and the errors.

func loanCall(key string) map[string]any {
	return map[string]any{"kind": "loan", "name": "car loan", "account": "loan", "principal": "50000.00", "currency": "COP",
		"rate": "28.5", "rate_convention": "ea", "installments": 12, "first_due_date": "2026-01-15", "due_day": 15, "idempotency_key": key}
}

// A loan's result carries the schedule summary, validates against the
// outputSchema a client reads from tools/list, and its text block is the same JSON.
func TestRecordDebtOverMCP(t *testing.T) {
	cs := connect(t, true)
	call(t, cs, "create_account", map[string]any{"id": "loan", "name": "Car loan", "kind": "loan", "currency": "COP", "opening": "0", "opening_date": "2026-12-01"})
	res := call(t, cs, "record_debt", loanCall("d1"))
	if res.IsError {
		t.Fatalf("record_debt failed: %v", structured(t, res))
	}
	m := structured(t, res)
	sched, _ := m["schedule"].(map[string]any)
	if path(m, "debt", "kind") != "loan" || path(m, "debt", "source") != "mcp" || sched["installment_amount"] != "4760.46" || sched["total_to_pay"] != "57125.45" {
		t.Fatalf("result = %v", m)
	}

	tool := listed(t, cs)["record_debt"]
	if tool == nil || tool.OutputSchema == nil || tool.Annotations == nil {
		t.Fatalf("tools/list entry = %+v", tool)
	}
	if tool.Annotations.ReadOnlyHint || tool.Annotations.IdempotentHint {
		t.Errorf("annotations = %+v: record_debt is a write that adds a row each time", tool.Annotations)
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
	tc, ok := res.Content[0].(*mcp.TextContent)
	if !ok || len(res.Content) != 1 {
		t.Fatalf("content = %v, want one text block", res.Content)
	}
	var fromText any
	if err := json.Unmarshal([]byte(tc.Text), &fromText); err != nil {
		t.Fatal(err)
	}
	var fromStructured any
	_ = json.Unmarshal(b, &fromStructured)
	if a, c := mustJSON(fromText), mustJSON(fromStructured); a != c {
		t.Fatalf("text and structuredContent differ:\n%s\n%s", a, c)
	}
}

func mustJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

// R24.6 with R24.11: too_large and the other codes come back as {code, field, message, hint}.
func TestRecordDebtErrorShapeOverMCP(t *testing.T) {
	cs := connect(t, true)
	call(t, cs, "create_account", map[string]any{"id": "loan", "name": "Car loan", "kind": "loan", "currency": "COP", "opening": "0", "opening_date": "2026-12-01"})
	long := loanCall("big")
	long["name"] = strings.Repeat("x", 201)
	invalid := loanCall("inv")
	invalid["principal"] = "0.00"
	first := loanCall("same")
	call(t, cs, "record_debt", first)
	conflict := loanCall("same")
	conflict["principal"] = "50001.00"
	for name, c := range map[string]struct {
		args        map[string]any
		code, field string
	}{
		"too large":            {long, "too_large", "name"},
		"invalid principal":    {invalid, "invalid_input", "principal"},
		"idempotency conflict": {conflict, "idempotency_conflict", ""},
	} {
		res := call(t, cs, "record_debt", c.args)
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

// R24.4 and R24.4b for record_debt: with writes off it is not listed and a direct call is rejected.
func TestRecordDebtHiddenWhenReadOnly(t *testing.T) {
	cs := connect(t, false)
	if has(listNames(t, cs), "record_debt") {
		t.Error("record_debt listed while writes are disabled")
	}
	if _, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "record_debt", Arguments: loanCall("k")}); err == nil {
		t.Error("record_debt accepted while writes are disabled")
	}
}
