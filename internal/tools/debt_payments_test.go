package tools_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/rprecigapuentes/luka/internal/tools"
)

// DB-T5b: the record_debt_payment tool, over the fixtures of debts_test.go.

// The tool is a write tool, hidden and uncallable while writes are off, with a
// closed input schema that offers no `source` and none of the deferred
// prepayment fields, a short description with an example (R24.5), and an
// output schema describing the event and the progress.
func TestRecordDebtPaymentToolRegistration(t *testing.T) {
	r := tools.New(newService(t), true)
	tl := tool(t, r, "record_debt_payment")
	if tl.Risk != tools.Write {
		t.Errorf("risk = %s, want write", tl.Risk)
	}
	if n := len(tl.Description); n >= 700 {
		t.Errorf("description has %d characters, want fewer than 700", n)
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
	for _, name := range []string{"debt_id", "idempotency_key"} {
		if !contains(in.Required, name) {
			t.Errorf("%s is not required: %v", name, in.Required)
		}
	}
	for _, name := range []string{"debt_id", "date", "principal", "interest", "insurance", "fees", "account", "notes", "idempotency_key"} {
		var p struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(in.Properties[name], &p); err != nil || p.Type != "string" {
			t.Errorf("%s: type = %q, want string (money is a decimal string, never a number)", name, p.Type)
		}
	}
	for _, name := range []string{"source", "prepayment", "effect"} {
		if _, ok := in.Properties[name]; ok {
			t.Errorf("the input schema offers %s", name)
		}
	}
	var out struct {
		Properties map[string]json.RawMessage `json:"properties"`
		Required   []string                   `json:"required"`
	}
	if err := json.Unmarshal(tl.Output, &out); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"event", "progress", "principal_transaction", "cost_transaction", "replayed"} {
		if out.Properties[name] == nil {
			t.Errorf("output schema has no %s: %s", name, tl.Output)
		}
	}
	if !contains(out.Required, "event") || !contains(out.Required, "progress") {
		t.Errorf("output schema requires %v, want event and progress", out.Required)
	}

	ro := tools.New(newService(t), false)
	for _, x := range ro.List() {
		if x.Name == "record_debt_payment" {
			t.Error("record_debt_payment listed while writes are disabled")
		}
	}
	_, err := ro.Call(context.Background(), "record_debt_payment", json.RawMessage(`{"debt_id":"x","principal":"1.00",`+debtKey+`"k"}`), "mcp")
	if !errors.Is(err, tools.ErrUnknownTool) {
		t.Errorf("record_debt_payment while disabled: %v, want ErrUnknownTool", err)
	}
}

// A loan payment and an informal settlement through the registry: results,
// source, the ledger rows, replay.
func TestRecordDebtPaymentToolFlow(t *testing.T) {
	r := debtRegistry(t)
	loan := obj(t, callJSON(t, r, "record_debt", loanArgs+debtKey+`"d1"}`), "debt")["id"].(string)
	args := `{"debt_id":"` + loan + `","date":"2026-12-20","principal":"3704.64","interest":"1055.82","account":"nu",` + debtKey
	res := callJSON(t, r, "record_debt_payment", args+`"p1"}`)
	ev := obj(t, res, "event")
	if ev["id"] == "" || ev["debt_id"] != loan || ev["kind"] != "payment" || ev["date"] != "2026-12-20" || ev["principal"] != "3704.64" ||
		ev["interest"] != "1055.82" || ev["insurance"] != "0.00" || ev["fees"] != "0.00" || ev["source"] != "mcp" {
		t.Fatalf("event = %v", ev)
	}
	pr := obj(t, res, "progress")
	if pr["remaining_principal"] != "46295.36" || pr["installments_paid"] != float64(1) || pr["installments_remaining"] != float64(11) ||
		pr["interest_paid"] != "1055.82" || pr["interest_to_pay"] != "6069.63" || pr["next_due_date"] != "2026-02-15" ||
		pr["next_due_amount"] != "4760.46" || pr["latest_event_id"] != ev["id"] {
		t.Fatalf("progress = %v", pr)
	}
	tr, cost := obj(t, res, "principal_transaction"), obj(t, res, "cost_transaction")
	if tr["kind"] != "transfer" || tr["amount"] != "3704.64" || tr["id"] != ev["principal_transaction_id"] ||
		cost["kind"] != "expense" || cost["category"] != "debt_costs" || cost["amount"] != "1055.82" || cost["id"] != ev["cost_transaction_id"] {
		t.Fatalf("transactions = %v and %v", tr, cost)
	}
	again := callJSON(t, r, "record_debt_payment", args+`"p1"}`)
	if again["replayed"] != true || obj(t, again, "event")["id"] != ev["id"] {
		t.Fatalf("replay = %v", again)
	}
	cats := callJSON(t, r, "list_categories", `{}`)
	found := false
	for _, c := range list(t, cats, "categories") {
		if m := c.(map[string]any); m["id"] == "debt_costs" {
			found = true
			if m["in_allowance"] == true {
				t.Errorf("debt_costs counts against the allowance: %v", m)
			}
		}
	}
	if !found {
		t.Errorf("no debt_costs category in %v", cats)
	}

	informal := obj(t, callJSON(t, r, "record_debt", informalArgs+debtKey+`"d2"}`), "debt")["id"].(string)
	set := callJSON(t, r, "record_debt_payment", `{"debt_id":"`+informal+`","principal":"40000.00","account":"nu",`+debtKey+`"s1"}`)
	if obj(t, set, "event")["kind"] != "settlement" || obj(t, set, "progress")["remaining_principal"] != "60000.00" {
		t.Fatalf("settlement = %v", set)
	}
	if _, has := set["cost_transaction"]; has {
		t.Errorf("a settlement returned a cost transaction: %v", set)
	}
	// Paying principal and settling move money; only the interest is spent.
	if got := obj(t, callJSON(t, r, "balances", `{}`), "totals", "COP")["net_worth"]; got != "198944.18" {
		t.Fatalf("net worth = %v, want 200000.00 - 1055.82 of interest", got)
	}
}

// The adapter sets `source`; a client that sends it is rejected naming it, and
// so are the deferred prepayment fields.
func TestRecordDebtPaymentToolRejectsClientFields(t *testing.T) {
	r := debtRegistry(t)
	loan := obj(t, callJSON(t, r, "record_debt", loanArgs+debtKey+`"d1"}`), "debt")["id"].(string)
	base := `{"debt_id":"` + loan + `","principal":"100.00",`
	for field, extra := range map[string]string{"source": `"source":"cli",`, "prepayment": `"prepayment":true,`, "effect": `"effect":"reduce_term",`, "colour": `"colour":"red",`} {
		e := callErr(t, r, "record_debt_payment", base+extra+debtKey+`"k-`+field+`"}`)
		if e.Code != "invalid_input" || e.Field != field {
			t.Errorf("%s: error = %+v, want invalid_input naming %s", field, e, field)
		}
	}
}

// Error codes of record_debt_payment: each is structured, names its field and carries a hint.
func TestRecordDebtPaymentToolErrorCodes(t *testing.T) {
	r := debtRegistry(t)
	loan := obj(t, callJSON(t, r, "record_debt", loanArgs+debtKey+`"d1"}`), "debt")["id"].(string)
	informal := obj(t, callJSON(t, r, "record_debt", informalArgs+debtKey+`"d2"}`), "debt")["id"].(string)
	pay := func(debt, parts, key string) string {
		return `{"debt_id":"` + debt + `",` + parts + debtKey + `"` + key + `"}`
	}
	for name, c := range map[string]struct{ args, field string }{
		"principal as a number": {`{"debt_id":"` + loan + `","principal":100,` + debtKey + `"e1"}`, "principal"},
		"negative interest":     {pay(loan, `"principal":"1.00","interest":"-1.00",`, "e2"), "interest"},
		"no debt":               {`{"principal":"1.00",` + debtKey + `"e3"}`, "debt_id"},
		"nothing paid":          {pay(loan, ``, "e4"), ""},
		"no key":                {`{"debt_id":"` + loan + `","principal":"1.00"}`, "idempotency_key"},
		"settlement no account": {pay(informal, `"principal":"1.00",`, "e5"), "account"},
		"settlement with costs": {pay(informal, `"principal":"1.00","fees":"1.00","account":"nu",`, "e6"), "fees"},
		"unknown account":       {pay(loan, `"principal":"1.00","account":"ghost",`, "e7"), "account"},
	} {
		e := callErr(t, r, "record_debt_payment", c.args)
		if e.Code != "invalid_input" || e.Message == "" || e.Hint == "" || (c.field != "" && e.Field != c.field) {
			t.Errorf("%s: error = %+v, want invalid_input naming %q, with a message and a hint", name, e, c.field)
		}
	}
	callJSON(t, r, "record_debt_payment", pay(loan, `"principal":"100.00","account":"nu",`, "k1"))
	if e := callErr(t, r, "record_debt_payment", pay(loan, `"principal":"100.01","account":"nu",`, "k1")); e.Code != "idempotency_conflict" || e.Hint == "" {
		t.Errorf("reused key: error = %+v, want idempotency_conflict", e)
	}
	if e := callErr(t, r, "record_debt_payment", pay(loan, `"principal":"50000.00",`, "k2")); e.Code != "precondition_failed" || e.Hint == "" {
		t.Errorf("payment above the remaining principal: error = %+v, want precondition_failed", e)
	}
	callJSON(t, r, "record_debt_payment", pay(informal, `"principal":"100000.00","account":"nu",`, "k3"))
	if e := callErr(t, r, "record_debt_payment", pay(informal, `"principal":"1.00","account":"nu",`, "k4")); e.Code != "precondition_failed" {
		t.Errorf("settlement of a settled debt: error = %+v, want precondition_failed", e)
	}
	long := `"principal":"1.00","notes":"` + strings.Repeat("x", 2001) + `",`
	if e := callErr(t, r, "record_debt_payment", pay(loan, long, "k5")); e.Code != "too_large" || e.Field != "notes" || e.Hint == "" {
		t.Errorf("long notes: error = %+v, want too_large naming notes", e)
	}
}
