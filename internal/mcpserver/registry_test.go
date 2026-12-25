package mcpserver_test

import (
	"context"
	"encoding/json"
	"reflect"
	"sort"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// step is one call of the scenario that exercises every tool. save names a
// value of the result (a dotted path) to keep for later steps.
type step struct {
	tool string
	args func(vars map[string]string) map[string]any
	save map[string]string
}

func fixed(a map[string]any) func(map[string]string) map[string]any {
	return func(map[string]string) map[string]any { return a }
}

func path(v any, p ...string) string {
	for _, k := range p {
		m, _ := v.(map[string]any)
		v = m[k]
	}
	s, _ := v.(string)
	return s
}

// scenario calls all 23 tools at least once, reads before and after the data
// exists (empty lists are where output schemas usually break), and every call
// succeeds.
func scenario() []step {
	return []step{
		{tool: "list_accounts", args: fixed(nil)},
		{tool: "list_categories", args: fixed(nil)},
		{tool: "list_transactions", args: fixed(nil)},
		{tool: "balances", args: fixed(nil)},
		{tool: "pending_confirmations", args: fixed(nil)},
		{tool: "upcoming_payments", args: fixed(map[string]any{"days": 30})},
		{tool: "commitments_summary", args: fixed(map[string]any{"month": "2026-12"})},
		{tool: "debts_summary", args: fixed(nil)},
		{tool: "create_account", args: fixed(map[string]any{"id": "card", "name": "Card", "kind": "credit_card", "currency": "COP", "opening": "-80000", "opening_date": "2026-12-01"})},
		{tool: "create_category", args: fixed(map[string]any{"id": "rent", "name": "Rent", "in_allowance": false})},
		{tool: "set_allowance", args: fixed(map[string]any{"amount": "250000", "currency": "COP", "week_start_day": "tuesday", "starts_on": "2026-12-22"})},
		{tool: "week_allowance", args: fixed(map[string]any{"date": "2026-12-22"})},
		{tool: "record_expense", args: fixed(map[string]any{"amount": "50000", "account": "nu", "category": "food", "description": "lunch", "idempotency_key": "e1"})},
		{tool: "record_income", args: fixed(map[string]any{"amount": "1000000", "account": "nu", "description": "pay", "idempotency_key": "i1"}),
			save: map[string]string{"income_id": "transaction.id"}},
		{tool: "transfer", args: fixed(map[string]any{"amount": "30000", "from": "nu", "to": "card", "idempotency_key": "x1"})},
		{tool: "list_transactions", args: fixed(map[string]any{"limit": 2})},
		{tool: "balances", args: fixed(nil)},
		{tool: "void_transaction", args: func(v map[string]string) map[string]any {
			return map[string]any{"id": v["income_id"], "reason": "typo"}
		}},
		{tool: "record_obligation", args: fixed(map[string]any{"name": "internet", "amount": "90000", "currency": "COP", "frequency": "monthly", "due_day": 15, "starts_on": "2026-12-01", "account": "nu", "category": "food", "idempotency_key": "o1"}),
			save: map[string]string{"obl": "obligation.id"}},
		{tool: "update_obligation", args: func(v map[string]string) map[string]any {
			return map[string]any{"id": v["obl"], "notes": "price rise", "idempotency_key": "o2"}
		}},
		{tool: "pending_confirmations", args: fixed(nil)},
		{tool: "upcoming_payments", args: fixed(map[string]any{"days": 60})},
		{tool: "commitments_summary", args: fixed(map[string]any{"month": "2026-12"})},
		{tool: "mark_obligation_paid", args: func(v map[string]string) map[string]any {
			return map[string]any{"obligation_id": v["obl"], "due_date": "2026-12-15", "idempotency_key": "o3"}
		}},
		{tool: "void_obligation_payment", args: func(v map[string]string) map[string]any {
			return map[string]any{"obligation_id": v["obl"], "due_date": "2026-12-15", "reason": "mistake", "idempotency_key": "o4"}
		}},
		{tool: "record_debt", args: fixed(map[string]any{"kind": "informal", "name": "lent to Ana", "counterparty": "Ana", "direction": "owed_to_me", "account": "nu", "principal": "20000", "currency": "COP", "opened_on": "2026-12-22", "idempotency_key": "d1"}),
			save: map[string]string{"debt": "debt.id"}},
		{tool: "record_debt_payment", args: func(v map[string]string) map[string]any {
			return map[string]any{"debt_id": v["debt"], "principal": "5000.00", "account": "nu", "date": "2026-12-22", "idempotency_key": "dp1"}
		}, save: map[string]string{"event": "event.id"}},
		{tool: "debts_summary", args: fixed(map[string]any{"response_format": "detailed"})},
		{tool: "void_record", args: func(v map[string]string) map[string]any {
			return map[string]any{"kind": "debt_event", "id": v["event"], "reason": "wrong amount", "idempotency_key": "vr1"}
		}},
		{tool: "void_record", args: func(v map[string]string) map[string]any {
			return map[string]any{"kind": "debt", "id": v["debt"], "reason": "lent by mistake", "idempotency_key": "vr2"}
		}},
		{tool: "debts_summary", args: fixed(map[string]any{"response_format": "concise"})},
	}
}

type outcome struct {
	tool string
	res  *mcp.CallToolResult
}

// runScenario returns every result in call order and fails if a step errors.
func runScenario(t *testing.T, cs *mcp.ClientSession) []outcome {
	t.Helper()
	vars := map[string]string{}
	var out []outcome
	for i, s := range scenario() {
		res := call(t, cs, s.tool, s.args(vars))
		if res.IsError {
			t.Fatalf("step %d %s failed: %v", i, s.tool, structured(t, res))
		}
		m := structured(t, res)
		for name, p := range s.save {
			vars[name] = path(m, splitDots(p)...)
			if vars[name] == "" {
				t.Fatalf("step %d %s: nothing at %q in %v", i, s.tool, p, m)
			}
		}
		out = append(out, outcome{s.tool, res})
	}
	return out
}

func splitDots(p string) []string {
	var parts []string
	cur := ""
	for _, c := range p {
		if c == '.' {
			parts = append(parts, cur)
			cur = ""
			continue
		}
		cur += string(c)
	}
	return append(parts, cur)
}

func listed(t *testing.T, cs *mcp.ClientSession) map[string]*mcp.Tool {
	t.Helper()
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]*mcp.Tool{}
	for _, tool := range res.Tools {
		out[tool.Name] = tool
	}
	return out
}

// R24.5b over the wire: tools/list carries an outputSchema for every tool.
func TestListedToolsCarryAnOutputSchema(t *testing.T) {
	for name, tool := range listed(t, connect(t, true)) {
		if tool.OutputSchema == nil {
			t.Errorf("%s: no outputSchema in tools/list", name)
		}
	}
}

// R24.5c: the structured content of every tool validates against the tool's
// outputSchema as a client receives it. The validator is the SDK's own
// dependency github.com/google/jsonschema-go.
func TestStructuredContentValidates(t *testing.T) {
	cs := connect(t, true)
	tl := listed(t, cs)
	seen := map[string]bool{}
	for i, o := range runScenario(t, cs) {
		seen[o.tool] = true
		tool := tl[o.tool]
		if tool == nil || tool.OutputSchema == nil {
			t.Errorf("step %d %s: no outputSchema", i, o.tool)
			continue
		}
		raw, err := json.Marshal(tool.OutputSchema)
		if err != nil {
			t.Fatal(err)
		}
		var s jsonschema.Schema
		if err := json.Unmarshal(raw, &s); err != nil {
			t.Errorf("step %d %s: outputSchema is not a JSON Schema: %v", i, o.tool, err)
			continue
		}
		rs, err := s.Resolve(nil)
		if err != nil {
			t.Errorf("step %d %s: outputSchema does not resolve: %v", i, o.tool, err)
			continue
		}
		if o.res.StructuredContent == nil {
			t.Errorf("step %d %s: no structuredContent", i, o.tool)
			continue
		}
		// Validate the JSON a client sees, not Go values.
		b, _ := json.Marshal(o.res.StructuredContent)
		var inst any
		if err := json.Unmarshal(b, &inst); err != nil {
			t.Fatal(err)
		}
		if err := rs.Validate(inst); err != nil {
			t.Errorf("step %d %s: structuredContent does not match its outputSchema: %v\n%s", i, o.tool, err, b)
		}
	}
	for name := range tl {
		if !seen[name] {
			t.Errorf("scenario never called %s", name)
		}
	}
	if len(tl) != 23 {
		t.Errorf("%d tools listed, want the 23 existing ones", len(tl))
	}
}

// R24.5d: every result, success or error, has one text block holding the same
// JSON as structuredContent.
func TestTextBlockMatches(t *testing.T) {
	cs := connect(t, true)
	results := runScenario(t, cs)
	bad := call(t, cs, "record_expense", map[string]any{"amount": "10.001", "account": "nu", "category": "food", "idempotency_key": "bad"})
	results = append(results, outcome{"record_expense (error)", bad})
	for i, o := range results {
		if len(o.res.Content) != 1 {
			t.Errorf("step %d %s: %d content blocks, want 1", i, o.tool, len(o.res.Content))
			continue
		}
		tc, ok := o.res.Content[0].(*mcp.TextContent)
		if !ok {
			t.Errorf("step %d %s: content is %T, want text", i, o.tool, o.res.Content[0])
			continue
		}
		var fromText any
		if err := json.Unmarshal([]byte(tc.Text), &fromText); err != nil {
			t.Errorf("step %d %s: text is not JSON: %v", i, o.tool, err)
			continue
		}
		b, _ := json.Marshal(o.res.StructuredContent)
		var fromStructured any
		_ = json.Unmarshal(b, &fromStructured)
		if !reflect.DeepEqual(fromText, fromStructured) {
			t.Errorf("step %d %s: text and structuredContent differ:\n%s\n%s", i, o.tool, tc.Text, b)
		}
	}
}

// R24.6 (and R17.9): a failing tool returns isError with {error: {code, field,
// message, hint}}. Message and field keep the text and names current tests
// assert; hint is new. The tool layer keeps `invalid_input` as its code for
// bad input (the HTTP API says invalid_argument; the tool layer has never
// said it and existing tests assert invalid_input).
func TestToolErrorShape(t *testing.T) {
	cs := connect(t, true)
	ob := structured(t, call(t, cs, "record_obligation", map[string]any{"name": "internet", "amount": "90000", "currency": "COP", "frequency": "monthly", "due_day": 15, "starts_on": "2026-12-01", "account": "nu", "category": "food", "idempotency_key": "ob1"}))
	obl := path(ob, "obligation", "id")

	cases := []struct {
		name  string
		tool  string
		args  map[string]any
		code  string
		field string // "" when the error names none
	}{
		{"decimals", "record_expense", map[string]any{"amount": "10.001", "account": "nu", "category": "food", "idempotency_key": "k1"}, "invalid_input", "amount"},
		{"unknown field", "record_expense", map[string]any{"amount": "1", "account": "nu", "category": "food", "idempotency_key": "k2", "colour": "red"}, "invalid_input", "colour"},
		{"bad enum", "create_account", map[string]any{"id": "x", "name": "X", "kind": "piggy", "currency": "COP", "opening": "0"}, "invalid_input", "kind"},
		{"duplicate id", "create_account", map[string]any{"id": "nu", "name": "Again", "kind": "cash", "currency": "COP", "opening": "0"}, "conflict", ""},
		{"idempotency", "record_obligation", map[string]any{"name": "internet", "amount": "95000", "currency": "COP", "frequency": "monthly", "due_day": 15, "starts_on": "2026-12-01", "account": "nu", "category": "food", "idempotency_key": "ob1"}, "idempotency_conflict", ""},
		{"no allowance", "week_allowance", map[string]any{"date": "2026-12-22"}, "not_configured", ""},
		{"precondition", "void_obligation_payment", map[string]any{"obligation_id": obl, "due_date": "2026-12-15", "reason": "r", "idempotency_key": "v1"}, "precondition_failed", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res := call(t, cs, c.tool, c.args)
			if !res.IsError {
				t.Fatalf("IsError = false: %v", structured(t, res))
			}
			top := structured(t, res)
			if len(top) != 1 {
				t.Fatalf("error result keys = %v, want only \"error\"", top)
			}
			e, ok := top["error"].(map[string]any)
			if !ok {
				t.Fatalf("no error object: %v", top)
			}
			var keys []string
			for k := range e {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				if k != "code" && k != "field" && k != "message" && k != "hint" {
					t.Errorf("unexpected error key %q", k)
				}
			}
			if e["code"] != c.code {
				t.Errorf("code = %v, want %s", e["code"], c.code)
			}
			if c.field != "" && e["field"] != c.field {
				t.Errorf("field = %v, want %s", e["field"], c.field)
			}
			if c.field == "" {
				if f, has := e["field"]; has && f != "" {
					t.Errorf("field = %v, want none", f)
				}
			}
			if m, _ := e["message"].(string); m == "" {
				t.Errorf("message missing: %v", e)
			}
			if h, _ := e["hint"].(string); h == "" {
				t.Errorf("hint missing: %v", e)
			}
		})
	}
}

// R24.3: reads are readOnly; no tool is destructive or open-world; idempotent
// is true for reads and for the set-state writes void_transaction and
// void_record, false for every other write.
func TestToolAnnotations(t *testing.T) {
	tl := listed(t, connect(t, true))
	if len(tl) != 23 {
		t.Fatalf("%d tools listed, want 23", len(tl))
	}
	for name, tool := range tl {
		a := tool.Annotations
		if a == nil {
			t.Errorf("%s: no annotations", name)
			continue
		}
		read := readTools[name] || has(billReads, name) || name == "debts_summary"
		if a.ReadOnlyHint != read {
			t.Errorf("%s: readOnlyHint = %v, want %v", name, a.ReadOnlyHint, read)
		}
		if a.DestructiveHint == nil || *a.DestructiveHint {
			t.Errorf("%s: destructiveHint must be false", name)
		}
		if a.OpenWorldHint == nil || *a.OpenWorldHint {
			t.Errorf("%s: openWorldHint must be false", name)
		}
		wantIdem := read || name == "void_transaction" || name == "void_record"
		if a.IdempotentHint != wantIdem {
			t.Errorf("%s: idempotentHint = %v, want %v", name, a.IdempotentHint, wantIdem)
		}
	}
}
