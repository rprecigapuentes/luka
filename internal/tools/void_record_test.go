package tools_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/rprecigapuentes/luka/internal/tools"
)

// DB-T5c: the void_record tool, over the fixtures of debts_test.go.

// The tool is a write tool, hidden and uncallable while writes are off, with a
// closed input schema that offers no `source`, a short description with an
// example (R24.5), and an output schema describing what was voided.
func TestVoidRecordToolRegistration(t *testing.T) {
	r := tools.New(newService(t), true)
	tl := tool(t, r, "void_record")
	if tl.Risk != tools.Write {
		t.Errorf("risk = %s, want write", tl.Risk)
	}
	if n := len(tl.Description); n >= 600 {
		t.Errorf("description has %d characters, want fewer than 600 (R24.5)", n)
	}
	if d := strings.ToLower(tl.Description); !strings.Contains(d, "example") && !strings.Contains(d, "e.g.") {
		t.Errorf("description has no example: %q", tl.Description)
	}
	var in struct {
		Type       string                     `json:"type"`
		Additional *bool                      `json:"additionalProperties"`
		Required   []string                   `json:"required"`
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(tl.Input, &in); err != nil {
		t.Fatal(err)
	}
	if in.Type != "object" || in.Additional == nil || *in.Additional {
		t.Errorf("input schema = %s, want a closed object", tl.Input)
	}
	for _, name := range []string{"kind", "id", "reason", "idempotency_key"} {
		if !contains(in.Required, name) {
			t.Errorf("%s is not required: %v", name, in.Required)
		}
		var p struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(in.Properties[name], &p); err != nil || p.Type != "string" {
			t.Errorf("%s: type = %q, want string", name, p.Type)
		}
	}
	var kind struct {
		Enum []string `json:"enum"`
	}
	if err := json.Unmarshal(in.Properties["kind"], &kind); err != nil || len(kind.Enum) != 2 || !contains(kind.Enum, "debt_event") || !contains(kind.Enum, "debt") {
		t.Errorf("kind = %s, want an enum of debt_event and debt", in.Properties["kind"])
	}
	if _, ok := in.Properties["source"]; ok {
		t.Error("the input schema offers source")
	}
	var out struct {
		Properties map[string]json.RawMessage `json:"properties"`
		Required   []string                   `json:"required"`
	}
	if err := json.Unmarshal(tl.Output, &out); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"kind", "id", "debt_id", "voided_at", "void_reason", "voided_source", "principal_transaction", "cost_transaction", "origination_transaction", "progress", "replayed"} {
		if out.Properties[name] == nil {
			t.Errorf("output schema has no %s: %s", name, tl.Output)
		}
	}
	for _, name := range []string{"kind", "id", "debt_id", "voided_at", "void_reason", "voided_source"} {
		if !contains(out.Required, name) {
			t.Errorf("output schema does not require %s: %v", name, out.Required)
		}
	}

	ro := tools.New(newService(t), false)
	for _, x := range ro.List() {
		if x.Name == "void_record" {
			t.Error("void_record listed while writes are disabled")
		}
	}
	_, err := ro.Call(context.Background(), "void_record", json.RawMessage(`{"kind":"debt","id":"x","reason":"r",`+debtKey+`"k"}`), "mcp")
	if !errors.Is(err, tools.ErrUnknownTool) {
		t.Errorf("void_record while disabled: %v, want ErrUnknownTool", err)
	}
}

// A payment voided and a debt voided through the registry: results, source,
// replay, balances.
func TestVoidRecordToolFlow(t *testing.T) {
	r := debtRegistry(t)
	loan := obj(t, callJSON(t, r, "record_debt", loanArgs+debtKey+`"d1"}`), "debt")["id"].(string)
	pay := callJSON(t, r, "record_debt_payment", `{"debt_id":"`+loan+`","date":"2026-12-20","principal":"50000.00","interest":"1055.82","account":"nu",`+debtKey+`"p1"}`)
	ev := obj(t, pay, "event")
	if obj(t, pay, "progress")["closed_on"] != "2026-12-20" {
		t.Fatalf("setup: progress = %v", obj(t, pay, "progress"))
	}
	args := `{"kind":"debt_event","id":"` + ev["id"].(string) + `","reason":"wrong amount",` + debtKey + `"v1"}`
	res := callJSON(t, r, "void_record", args)
	if res["kind"] != "debt_event" || res["id"] != ev["id"] || res["debt_id"] != loan || res["void_reason"] != "wrong amount" ||
		res["voided_source"] != "mcp" || res["voided_at"] == "" || res["voided_at"] == nil {
		t.Fatalf("result = %v", res)
	}
	tr, cost := obj(t, res, "principal_transaction"), obj(t, res, "cost_transaction")
	if tr["id"] != ev["principal_transaction_id"] || cost["id"] != ev["cost_transaction_id"] || tr["voided_at"] == nil || cost["voided_at"] == nil {
		t.Fatalf("transactions = %v and %v, want the event's, voided", tr, cost)
	}
	pr := obj(t, res, "progress")
	if pr["remaining_principal"] != "50000.00" || pr["installments_paid"] != float64(0) || pr["interest_paid"] != "0.00" || pr["closed_on"] != nil {
		t.Fatalf("progress = %v, want the debt open again with nothing paid", pr)
	}
	if got := obj(t, callJSON(t, r, "balances", `{}`), "totals", "COP")["net_worth"]; got != "200000.00" {
		t.Fatalf("net worth = %v, want 200000.00 again", got)
	}
	again := callJSON(t, r, "void_record", args)
	if again["replayed"] != true || again["id"] != ev["id"] || again["voided_at"] != res["voided_at"] {
		t.Fatalf("replay = %v", again)
	}
	for _, in := range []string{`"source":"cli",`, `"colour":"red",`} {
		name := strings.Split(strings.Trim(in, `",`), `"`)[0]
		e := callErr(t, r, "void_record", `{"kind":"debt","id":"`+loan+`","reason":"r",`+in+debtKey+`"k-`+name+`"}`)
		if e.Code != "invalid_input" || e.Field != name {
			t.Errorf("%s: error = %+v, want invalid_input naming it", name, e)
		}
	}
	dv := callJSON(t, r, "void_record", `{"kind":"debt","id":"`+loan+`","reason":"never signed",`+debtKey+`"v2"}`)
	if dv["kind"] != "debt" || dv["id"] != loan || dv["debt_id"] != loan || dv["void_reason"] != "never signed" {
		t.Fatalf("debt void = %v", dv)
	}
	if _, has := dv["progress"]; has {
		t.Errorf("a debt void returned progress: %v", dv)
	}
}

// Error codes of void_record, and the guard of void_transaction: each is
// structured, names its field where one is at fault and carries a hint.
func TestVoidRecordToolErrorCodes(t *testing.T) {
	r := debtRegistry(t)
	loan := obj(t, callJSON(t, r, "record_debt", loanArgs+debtKey+`"d1"}`), "debt")["id"].(string)
	informal := callJSON(t, r, "record_debt", informalArgs+debtKey+`"d2"}`)
	origination := obj(t, informal, "transaction")["id"].(string)
	informalID := obj(t, informal, "debt")["id"].(string)
	pay := func(key string) map[string]any {
		return callJSON(t, r, "record_debt_payment", `{"debt_id":"`+loan+`","principal":"100.00","account":"nu",`+debtKey+`"`+key+`"}`)
	}
	first, second := obj(t, pay("p1"), "event"), obj(t, pay("p2"), "event")
	void := func(kind, id, reason, key string) string {
		return `{"kind":"` + kind + `","id":"` + id + `","reason":"` + reason + `",` + debtKey + `"` + key + `"}`
	}
	for name, c := range map[string]struct{ args, field string }{
		"unknown kind":      {void("transaction", "x", "r", "e1"), "kind"},
		"no id":             {void("debt", "", "r", "e2"), "id"},
		"unknown debt":      {void("debt", "ghost", "r", "e3"), "id"},
		"no reason":         {void("debt", informalID, "", "e4"), "reason"},
		"no key":            {`{"kind":"debt","id":"` + informalID + `","reason":"r"}`, "idempotency_key"},
		"event as debt":     {void("debt", first["id"].(string), "r", "e5"), "id"},
		"kind as a number":  {`{"kind":1,"id":"x","reason":"r",` + debtKey + `"e6"}`, "kind"},
		"missing arguments": {`{}`, ""},
	} {
		e := callErr(t, r, "void_record", c.args)
		if e.Code != "invalid_input" || e.Message == "" || e.Hint == "" || (c.field != "" && e.Field != c.field) {
			t.Errorf("%s: error = %+v, want invalid_input naming %q, with a message and a hint", name, e, c.field)
		}
	}
	// Not the latest event; a debt with events.
	if e := callErr(t, r, "void_record", void("debt_event", first["id"].(string), "r", "e7")); e.Code != "precondition_failed" || e.Hint == "" {
		t.Errorf("voiding an event that is not the latest: error = %+v, want precondition_failed", e)
	}
	if e := callErr(t, r, "void_record", void("debt", loan, "r", "e8")); e.Code != "precondition_failed" || e.Hint == "" {
		t.Errorf("voiding a debt with events: error = %+v, want precondition_failed", e)
	}
	// Already voided, and a reused key.
	callJSON(t, r, "void_record", void("debt_event", second["id"].(string), "r", "v1"))
	if e := callErr(t, r, "void_record", void("debt_event", second["id"].(string), "r", "e9")); e.Code != "precondition_failed" {
		t.Errorf("voiding a voided event: error = %+v, want precondition_failed", e)
	}
	if e := callErr(t, r, "void_record", void("debt_event", first["id"].(string), "r", "v1")); e.Code != "idempotency_conflict" || e.Hint == "" {
		t.Errorf("reused key: error = %+v, want idempotency_conflict", e)
	}
	// void_transaction refuses the transactions debt records own, and says what to use.
	for name, id := range map[string]string{"origination": origination, "principal transfer": obj(t, pay("p3"), "principal_transaction")["id"].(string)} {
		e := callErr(t, r, "void_transaction", `{"id":"`+id+`","reason":"oops"}`)
		if e.Code != "precondition_failed" || !strings.Contains(e.Message, "void_record") || e.Hint == "" {
			t.Errorf("void_transaction on the %s: error = %+v, want precondition_failed naming void_record", name, e)
		}
	}
}
