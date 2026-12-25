package mcpserver_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// DB-T5c: void_record over MCP. TestStructuredContentValidates covers the
// void of an informal settlement and of an informal debt in the scenario; these
// cover a loan payment with costs (both transactions in the result), the
// annotations and the errors.

// The result validates against the outputSchema a client reads from
// tools/list, its text block is the same JSON, and the annotations say it is a
// write that sets a state, so repeating it changes nothing more (R24.3).
func TestVoidRecordOverMCP(t *testing.T) {
	cs := connect(t, true)
	debt := recordLoan(t, cs)
	pay := structured(t, call(t, cs, "record_debt_payment", loanPayment(debt, "p1")))
	event := path(pay, "event", "id")
	res := call(t, cs, "void_record", map[string]any{"kind": "debt_event", "id": event, "reason": "wrong amount", "idempotency_key": "vr1"})
	if res.IsError {
		t.Fatalf("void_record failed: %v", structured(t, res))
	}
	m := structured(t, res)
	if path(m, "kind") != "debt_event" || path(m, "id") != event || path(m, "voided_source") != "mcp" || path(m, "void_reason") != "wrong amount" ||
		path(m, "principal_transaction", "id") != path(pay, "event", "principal_transaction_id") || path(m, "cost_transaction", "category") != "debt_costs" ||
		path(m, "progress", "remaining_principal") != "50000.00" {
		t.Fatalf("result = %v", m)
	}
	tool := listed(t, cs)["void_record"]
	if tool == nil || tool.OutputSchema == nil || tool.Annotations == nil {
		t.Fatalf("tools/list entry = %+v", tool)
	}
	a := tool.Annotations
	if a.ReadOnlyHint || !a.IdempotentHint || a.DestructiveHint == nil || *a.DestructiveHint || a.OpenWorldHint == nil || *a.OpenWorldHint {
		t.Errorf("annotations = %+v: a write that sets a state: idempotent, never destructive or open-world", a)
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
	validate := func(what string, r *mcp.CallToolResult) {
		t.Helper()
		b, _ := json.Marshal(r.StructuredContent)
		var inst any
		_ = json.Unmarshal(b, &inst)
		if err := rs.Validate(inst); err != nil {
			t.Fatalf("%s: structuredContent does not match the outputSchema: %v\n%s", what, err, b)
		}
	}
	validate("event void", res)
	// A debt void has no progress and no transactions: the optional parts are absent.
	dv := call(t, cs, "void_record", map[string]any{"kind": "debt", "id": debt, "reason": "never signed", "idempotency_key": "vr2"})
	if dv.IsError {
		t.Fatalf("voiding the debt failed: %v", structured(t, dv))
	}
	validate("debt void", dv)
	// A replay validates too.
	replay := call(t, cs, "void_record", map[string]any{"kind": "debt_event", "id": event, "reason": "wrong amount", "idempotency_key": "vr1"})
	if replay.IsError || structured(t, replay)["replayed"] != true {
		t.Fatalf("replay = %v", structured(t, replay))
	}
	validate("replay", replay)
	tc, ok := res.Content[0].(*mcp.TextContent)
	if !ok || len(res.Content) != 1 {
		t.Fatalf("content = %v, want one text block", res.Content)
	}
	var fromText, fromStructured any
	if err := json.Unmarshal([]byte(tc.Text), &fromText); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(res.StructuredContent)
	_ = json.Unmarshal(b, &fromStructured)
	if x, y := mustJSON(fromText), mustJSON(fromStructured); x != y {
		t.Fatalf("text and structuredContent differ:\n%s\n%s", x, y)
	}
}

// R24.6: the error codes come back as {code, field, message, hint}, also for
// the void_transaction guard.
func TestVoidRecordErrorShapeOverMCP(t *testing.T) {
	cs := connect(t, true)
	debt := recordLoan(t, cs)
	first := structured(t, call(t, cs, "record_debt_payment", loanPayment(debt, "p1")))
	second := structured(t, call(t, cs, "record_debt_payment", loanPayment(debt, "p2")))
	call(t, cs, "void_record", map[string]any{"kind": "debt_event", "id": path(second, "event", "id"), "reason": "dup", "idempotency_key": "same"})
	for name, c := range map[string]struct {
		tool        string
		args        map[string]any
		code, field string
	}{
		"unknown kind":         {"void_record", map[string]any{"kind": "payment", "id": "x", "reason": "r", "idempotency_key": "e1"}, "invalid_input", "kind"},
		"unknown event":        {"void_record", map[string]any{"kind": "debt_event", "id": "ghost", "reason": "r", "idempotency_key": "e2"}, "invalid_input", "id"},
		"no reason":            {"void_record", map[string]any{"kind": "debt", "id": debt, "reason": "", "idempotency_key": "e3"}, "invalid_input", "reason"},
		"idempotency conflict": {"void_record", map[string]any{"kind": "debt_event", "id": path(first, "event", "id"), "reason": "dup", "idempotency_key": "same"}, "idempotency_conflict", ""},
		"debt with events":     {"void_record", map[string]any{"kind": "debt", "id": debt, "reason": "r", "idempotency_key": "e4"}, "precondition_failed", ""},
		"linked transaction":   {"void_transaction", map[string]any{"id": path(first, "event", "principal_transaction_id"), "reason": "oops"}, "precondition_failed", ""},
	} {
		res := call(t, cs, c.tool, c.args)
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

// R24.4 and R24.4b for void_record: with writes off it is not listed and a direct call is rejected.
func TestVoidRecordHiddenWhenReadOnly(t *testing.T) {
	cs := connect(t, false)
	if has(listNames(t, cs), "void_record") {
		t.Error("void_record listed while writes are disabled")
	}
	if _, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "void_record",
		Arguments: map[string]any{"kind": "debt", "id": "x", "reason": "r", "idempotency_key": "k"}}); err == nil {
		t.Error("void_record accepted while writes are disabled")
	}
}
