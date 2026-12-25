package tools_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/rprecigapuentes/luka/internal/tools"
)

// DB-T5a: the record_debt tool. The legacy tests that list tool names skip
// debtToolNames, as they skip the bill tools.
var debtToolNames = []string{"record_debt", "record_debt_payment", "void_record", "debts_summary"}

const debtKey = `"idempotency_key":`

// debtRegistry is a registry with the loan account the fixture lacks.
func debtRegistry(t *testing.T) *tools.Registry {
	t.Helper()
	r := tools.New(newService(t), true)
	callJSON(t, r, "create_account", `{"id":"loan","name":"Car loan","kind":"loan","currency":"COP","opening":"0","opening_date":"2026-12-01"}`)
	return r
}

const loanArgs = `{"kind":"loan","name":"car loan","account":"loan","principal":"50000.00","currency":"COP","rate":"28.5","rate_convention":"ea","installments":12,"first_due_date":"2026-01-15","due_day":15,`
const informalArgs = `{"kind":"informal","account":"nu","principal":"100000.00","currency":"COP","counterparty":"Ana","direction":"owed_to_me","opened_on":"2026-12-22",`

// The tool is a write tool, hidden and uncallable while writes are off, with a
// well-formed input schema that offers no `source`, a short description with
// an example (R24.5), and an output schema.
func TestRecordDebtToolRegistration(t *testing.T) {
	r := tools.New(newService(t), true)
	tl := tool(t, r, "record_debt")
	if tl.Risk != tools.Write {
		t.Errorf("risk = %s, want write", tl.Risk)
	}
	if n := len(tl.Description); n >= 600 {
		t.Errorf("description has %d characters, want fewer than 600", n)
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
	for _, name := range []string{"kind", "idempotency_key"} {
		if !contains(in.Required, name) {
			t.Errorf("%s is not required: %v", name, in.Required)
		}
	}
	for _, name := range []string{"kind", "name", "notes", "account", "principal", "currency", "rate", "rate_convention", "schedule_kind",
		"installments", "first_due_date", "due_day", "insurance_kind", "insurance_fixed", "insurance_per_mille", "fee_per_installment",
		"purchase_transaction_id", "counterparty", "direction", "opened_on", "idempotency_key"} {
		if _, ok := in.Properties[name]; !ok {
			t.Errorf("input schema has no property %s", name)
		}
	}
	if _, ok := in.Properties["source"]; ok {
		t.Error("the input schema offers `source`: the adapter sets it, a client may not")
	}
	for name, typ := range map[string]string{"installments": "integer", "due_day": "integer", "principal": "string", "rate": "string"} {
		var p struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(in.Properties[name], &p); err != nil || p.Type != typ {
			t.Errorf("%s: type = %q, want %s (money and rates are strings, never numbers)", name, p.Type, typ)
		}
	}
	if s := string(in.Properties["schedule_kind"]); strings.Contains(s, "constant_principal") {
		t.Errorf("schedule_kind offers the deferred constant_principal: %s", s)
	}
	var out struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(tl.Output, &out); err != nil || out.Properties["debt"] == nil {
		t.Errorf("output schema = %s, want an object with a debt", tl.Output)
	}

	ro := tools.New(newService(t), false)
	for _, x := range ro.List() {
		if x.Name == "record_debt" {
			t.Error("record_debt listed while writes are disabled")
		}
	}
	_, err := ro.Call(context.Background(), "record_debt", json.RawMessage(loanArgs+debtKey+`"k"}`), "mcp")
	if !errors.Is(err, tools.ErrUnknownTool) {
		t.Errorf("record_debt while disabled: %v, want ErrUnknownTool", err)
	}
}

// A loan and an informal debt through the registry: results, source, replay.
func TestRecordDebtToolFlow(t *testing.T) {
	r := debtRegistry(t)
	loan := callJSON(t, r, "record_debt", loanArgs+debtKey+`"d1"}`)
	debt := obj(t, loan, "debt")
	if debt["id"] == "" || debt["kind"] != "loan" || debt["principal"] != "50000.00" || debt["rate"] != "28.5" ||
		debt["installments"] != float64(12) || debt["source"] != "mcp" || debt["account"] != "loan" {
		t.Fatalf("debt = %v", debt)
	}
	sched := obj(t, loan, "schedule")
	if sched["installment_amount"] != "4760.46" || sched["total_interest"] != "7125.45" || sched["total_to_pay"] != "57125.45" ||
		sched["last_due_date"] != "2026-12-15" {
		t.Fatalf("schedule = %v", sched)
	}
	if _, has := loan["transaction"]; has {
		t.Errorf("a loan returned a transaction: %v", loan)
	}
	again := callJSON(t, r, "record_debt", loanArgs+debtKey+`"d1"}`)
	if again["replayed"] != true || obj(t, again, "debt")["id"] != debt["id"] {
		t.Fatalf("replay = %v", again)
	}

	informal := callJSON(t, r, "record_debt", informalArgs+debtKey+`"d2"}`)
	d2 := obj(t, informal, "debt")
	tx := obj(t, informal, "transaction")
	if d2["kind"] != "informal" || d2["counterparty"] != "Ana" || d2["direction"] != "owed_to_me" ||
		d2["origination_transaction_id"] != tx["id"] || tx["kind"] != "transfer" || tx["amount"] != "100000.00" || tx["source"] != "mcp" {
		t.Fatalf("informal = %v", informal)
	}
	// Lending moves the money; it is not spending: net worth is what it was.
	bal := callJSON(t, r, "balances", `{}`)
	totals := obj(t, bal, "totals", "COP")
	if totals["net_worth"] != "200000.00" {
		t.Fatalf("totals = %v, want net worth 200000.00", totals)
	}
}

// The adapter sets `source`; a client that sends it is rejected naming it.
func TestRecordDebtToolRejectsClientSource(t *testing.T) {
	r := debtRegistry(t)
	e := callErr(t, r, "record_debt", loanArgs+`"source":"cli",`+debtKey+`"d1"}`)
	if e.Code != "invalid_input" || e.Field != "source" {
		t.Fatalf("error = %+v, want invalid_input naming source", e)
	}
	e = callErr(t, r, "record_debt", loanArgs+`"colour":"red",`+debtKey+`"d2"}`)
	if e.Code != "invalid_input" || e.Field != "colour" {
		t.Fatalf("error = %+v, want invalid_input naming colour", e)
	}
}

// Wrong types and invalid terms are structured errors that name the field.
func TestRecordDebtToolInputErrors(t *testing.T) {
	r := debtRegistry(t)
	for name, c := range map[string]struct{ args, field string }{
		"principal as a number": {`{"kind":"loan","account":"loan","principal":50000,"currency":"COP","rate":"0","rate_convention":"em","installments":3,"first_due_date":"2026-01-31","due_day":31,` + debtKey + `"e1"}`, "principal"},
		"installments as text":  {`{"kind":"loan","account":"loan","principal":"100.00","currency":"COP","rate":"0","rate_convention":"em","installments":"3","first_due_date":"2026-01-31","due_day":31,` + debtKey + `"e2"}`, "installments"},
		"no key":                {loanArgs[:len(loanArgs)-1] + `}`, "idempotency_key"},
		"unknown kind":          {`{"kind":"mortgage",` + debtKey + `"e3"}`, "kind"},
		"constant principal":    {loanArgs + `"schedule_kind":"constant_principal",` + debtKey + `"e4"}`, "schedule_kind"},
		"unknown account":       {strings.Replace(loanArgs, `"account":"loan"`, `"account":"ghost"`, 1) + debtKey + `"e5"}`, "account"},
	} {
		e := callErr(t, r, "record_debt", c.args)
		if e.Code != "invalid_input" || e.Field != c.field || e.Message == "" || e.Hint == "" {
			t.Errorf("%s: error = %+v, want invalid_input naming %s, with a message and a hint", name, e, c.field)
		}
	}
}

// R24.11 through the tool: its own code, naming the field.
func TestRecordDebtTooLargeCode(t *testing.T) {
	r := debtRegistry(t)
	for field, value := range map[string]string{"name": strings.Repeat("x", 201), "notes": strings.Repeat("x", 2001)} {
		args := loanArgs + `"` + field + `":"` + value + `",` + debtKey + `"big-` + field + `"}`
		if field == "name" {
			args = strings.Replace(loanArgs, `"name":"car loan",`, "", 1) + `"name":"` + value + `",` + debtKey + `"big-name"}`
		}
		e := callErr(t, r, "record_debt", args)
		if e.Code != "too_large" || e.Field != field || e.Hint == "" || e.Message == "" {
			t.Errorf("%s: error = %+v, want too_large naming %s, with a hint", field, e, field)
		}
	}
	// At the limit it still works.
	args := strings.Replace(loanArgs, `"name":"car loan",`, `"name":"`+strings.Repeat("x", 200)+`",`, 1) + debtKey + `"ok"}`
	callJSON(t, r, "record_debt", args)
}

// Conflict and precondition codes of record_debt.
func TestRecordDebtToolErrorCodes(t *testing.T) {
	r := debtRegistry(t)
	callJSON(t, r, "record_debt", loanArgs+debtKey+`"k1"}`)
	other := strings.Replace(loanArgs, `"principal":"50000.00"`, `"principal":"50001.00"`, 1)
	if e := callErr(t, r, "record_debt", other+debtKey+`"k1"}`); e.Code != "idempotency_conflict" || e.Hint == "" {
		t.Errorf("reused key: error = %+v, want idempotency_conflict", e)
	}
	// Two plans that together exceed one purchase: precondition_failed.
	callJSON(t, r, "create_category", `{"id":"home","name":"Home"}`)
	p := obj(t, callJSON(t, r, "record_expense", `{"amount":"600000.00","account":"card","category":"home","date":"2026-12-10",`+debtKey+`"p1"}`), "transaction")["id"].(string)
	plan := func(key, principal string) string {
		return `{"kind":"card_plan","account":"card","purchase_transaction_id":"` + p + `","principal":"` + principal +
			`","rate":"0","rate_convention":"em","installments":6,"first_due_date":"2027-01-31","due_day":31,` + debtKey + `"` + key + `"}`
	}
	callJSON(t, r, "record_debt", plan("c1", "400000.00"))
	if e := callErr(t, r, "record_debt", plan("c2", "200000.01")); e.Code != "precondition_failed" || e.Hint == "" {
		t.Errorf("plans above the purchase: error = %+v, want precondition_failed", e)
	}
	if e := callErr(t, r, "record_debt", plan("c3", "600000.01")); e.Code != "invalid_input" || e.Field != "principal" {
		t.Errorf("plan above the purchase: error = %+v, want invalid_input naming principal", e)
	}
}
