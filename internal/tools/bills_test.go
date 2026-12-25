package tools_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/rprecigapuentes/luka/internal/tools"
)

// The fixture clock (newService) reads 2026-12-22 in Bogota. A monthly bill
// due on the 15th that starts 2026-12-01 has its first occurrence, 2026-12-15,
// overdue by seven days, and the next one, 2027-01-15, upcoming.
const (
	dueDec  = "2026-12-15"
	dueJan  = "2027-01-15"
	billKey = `"idempotency_key":`
)

var (
	billWriteTools = []string{"record_obligation", "update_obligation", "mark_obligation_paid", "void_obligation_payment"}
	billReadTools  = []string{"upcoming_payments", "commitments_summary", "pending_confirmations"}
)

// callJSON runs a tool through the registry and returns its result as a map.
func callJSON(t *testing.T, r *tools.Registry, name, args string) map[string]any {
	t.Helper()
	res, err := r.Call(context.Background(), name, json.RawMessage(args), "mcp")
	if err != nil {
		t.Fatalf("%s(%s): %v", name, args, err)
	}
	b, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("%s result %s: %v", name, b, err)
	}
	return m
}

// callErr runs a tool that must fail and returns the structured error.
func callErr(t *testing.T, r *tools.Registry, name, args string) tools.Error {
	t.Helper()
	_, err := r.Call(context.Background(), name, json.RawMessage(args), "mcp")
	if err == nil {
		t.Fatalf("%s(%s) succeeded, want an error", name, args)
	}
	return tools.Describe(err)
}

func obj(t *testing.T, v any, path ...string) map[string]any {
	t.Helper()
	for _, p := range path {
		m, ok := v.(map[string]any)
		if !ok {
			t.Fatalf("%v is not an object at %q", v, p)
		}
		v = m[p]
	}
	m, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("%v is not an object", v)
	}
	return m
}

func list(t *testing.T, v any, key string) []any {
	t.Helper()
	m, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("%v is not an object", v)
	}
	l, ok := m[key].([]any)
	if !ok {
		t.Fatalf("%s is not a list in %v", key, m)
	}
	return l
}

func tool(t *testing.T, r *tools.Registry, name string) tools.Tool {
	t.Helper()
	for _, x := range r.List() {
		if x.Name == name {
			return x
		}
	}
	t.Fatalf("tool %q is not registered", name)
	return tools.Tool{}
}

// recordBill records the internet bill (fixed 90000, the 15th, from 2026-12-01)
// through the tool and returns the obligation id.
func recordBill(t *testing.T, r *tools.Registry, key string, extra string) string {
	t.Helper()
	args := `{"name":"internet","amount":"90000","currency":"COP","frequency":"monthly","due_day":15,"starts_on":"2026-12-01","account":"nu","category":"food",` + extra + billKey + `"` + key + `"}`
	res := callJSON(t, r, "record_obligation", args)
	return obj(t, res, "obligation")["id"].(string)
}

// R31.1
func TestBillToolsRegistered(t *testing.T) {
	r := tools.New(newService(t), true)
	have := map[string]bool{}
	for _, x := range r.List() {
		have[x.Name] = true
	}
	for _, name := range append(append([]string{}, billWriteTools...), billReadTools...) {
		if !have[name] {
			t.Errorf("tool %s is not registered", name)
		}
	}
	// Legacy tools stay (TestLegacyToolSchemas checks their schemas).
	if !have["record_expense"] {
		t.Error("legacy tools disappeared")
	}
}

// R31.2, R31.3
func TestBillToolsRisk(t *testing.T) {
	r := tools.New(newService(t), true)
	for _, name := range billWriteTools {
		if got := tool(t, r, name).Risk; got != tools.Write {
			t.Errorf("%s risk = %s, want write", name, got)
		}
	}
	for _, name := range billReadTools {
		if got := tool(t, r, name).Risk; got != tools.Read {
			t.Errorf("%s risk = %s, want read", name, got)
		}
	}
	// Read-only registry: the three reads exist, the four writes do not.
	ro := tools.New(newService(t), false)
	have := map[string]bool{}
	for _, x := range ro.List() {
		have[x.Name] = true
	}
	for _, name := range billReadTools {
		if !have[name] {
			t.Errorf("%s missing from the read-only registry", name)
		}
	}
	for _, name := range billWriteTools {
		if have[name] {
			t.Errorf("%s listed while writes are disabled", name)
		}
		_, err := ro.Call(context.Background(), name, json.RawMessage(`{}`), "mcp")
		if !errors.Is(err, tools.ErrUnknownTool) {
			t.Errorf("%s while disabled: %v, want ErrUnknownTool", name, err)
		}
	}
}

// R31.4: plain words and an example in every description.
func TestBillToolDescriptions(t *testing.T) {
	r := tools.New(newService(t), true)
	for _, name := range append(append([]string{}, billWriteTools...), billReadTools...) {
		d := strings.ToLower(tool(t, r, name).Description)
		if len(d) < 40 {
			t.Errorf("%s: description too short: %q", name, d)
		}
		if !strings.Contains(d, "example") && !strings.Contains(d, "e.g.") {
			t.Errorf("%s: description has no example: %q", name, d)
		}
	}
	if d := tool(t, r, "record_obligation").Description; !strings.Contains(d, "my internet bill is 90,000 a month on the 15th") {
		t.Errorf("record_obligation description lacks the natural example: %q", d)
	}
}

func props(t *testing.T, r *tools.Registry, name string) (map[string]map[string]any, []string) {
	t.Helper()
	var s struct {
		Properties map[string]map[string]any `json:"properties"`
		Required   []string                  `json:"required"`
		Additional *bool                     `json:"additionalProperties"`
	}
	if err := json.Unmarshal(tool(t, r, name).Input, &s); err != nil {
		t.Fatalf("%s schema: %v", name, err)
	}
	if s.Additional == nil || *s.Additional {
		t.Errorf("%s: additionalProperties must be false", name)
	}
	return s.Properties, s.Required
}

// Input schema contract: snake_case names of the service input JSON tags, no
// "source" (the adapter sets it), amounts as strings, writes require a key.
func TestBillToolSchemas(t *testing.T) {
	r := tools.New(newService(t), true)
	wantProps := map[string][]string{
		"record_obligation": {"kind", "direction", "name", "payee", "amount_kind", "amount", "amount_min", "amount_max", "currency",
			"account", "category", "frequency", "interval", "due_day", "due_month", "due_weekday", "weekend_rule", "due_on",
			"starts_on", "ends_on", "auto_debit", "late_fee", "notes", "idempotency_key"},
		"update_obligation": {"id", "direction", "name", "payee", "amount_kind", "amount", "amount_min", "amount_max", "currency",
			"account", "category", "frequency", "interval", "due_day", "due_month", "due_weekday", "weekend_rule", "due_on",
			"starts_on", "ends_on", "auto_debit", "late_fee", "notes", "idempotency_key"},
		"mark_obligation_paid":    {"obligation_id", "due_date", "transaction_id", "account", "amount", "category", "paid_on", "skip", "idempotency_key"},
		"void_obligation_payment": {"obligation_id", "due_date", "reason", "idempotency_key"},
		"upcoming_payments":       {"days", "overdue_days"},
		"pending_confirmations":   {"overdue_days"},
		"commitments_summary":     {"month"},
	}
	wantRequired := map[string][]string{
		"record_obligation":       {"name", "amount", "currency", "idempotency_key"},
		"update_obligation":       {"id", "idempotency_key"},
		"mark_obligation_paid":    {"obligation_id", "due_date", "idempotency_key"},
		"void_obligation_payment": {"obligation_id", "due_date", "reason", "idempotency_key"},
		"commitments_summary":     {"month"},
	}
	types := map[string]string{"amount": "string", "amount_min": "string", "amount_max": "string", "late_fee": "string",
		"due_day": "integer", "due_month": "integer", "due_weekday": "integer", "interval": "integer", "days": "integer", "overdue_days": "integer",
		"auto_debit": "boolean", "skip": "boolean", "name": "string", "month": "string"}
	for name, want := range wantProps {
		got, req := props(t, r, name)
		for _, p := range want {
			if _, ok := got[p]; !ok {
				t.Errorf("%s: missing property %q", name, p)
			}
		}
		for p, def := range got {
			if !contains(want, p) {
				t.Errorf("%s: unexpected property %q", name, p)
			}
			if want, ok := types[p]; ok && def["type"] != want {
				t.Errorf("%s.%s type = %v, want %s", name, p, def["type"], want)
			}
			if d, _ := def["description"].(string); d == "" {
				t.Errorf("%s.%s has no description", name, p)
			}
		}
		for _, p := range wantRequired[name] {
			if !contains(req, p) {
				t.Errorf("%s: %q must be required, required = %v", name, p, req)
			}
		}
	}
	if _, ok := props2(t, r, "record_obligation")["source"]; ok {
		t.Error("record_obligation must not expose source")
	}
}

func props2(t *testing.T, r *tools.Registry, name string) map[string]map[string]any {
	p, _ := props(t, r, name)
	return p
}

// R31.5b: direction explains income with its own example.
func TestRecordObligationDescribesIncome(t *testing.T) {
	r := tools.New(newService(t), true)
	dir, ok := props2(t, r, "record_obligation")["direction"]
	if !ok {
		t.Fatal("record_obligation has no direction property")
	}
	d, _ := dir["description"].(string)
	if !strings.Contains(d, "my salary is 4,500,000 on the 30th") {
		t.Errorf("direction description lacks the income example: %q", d)
	}
	enum, _ := dir["enum"].([]any)
	if len(enum) != 2 || enum[0] != "outflow" || enum[1] != "inflow" {
		t.Errorf("direction enum = %v, want [outflow inflow]", enum)
	}
}

// R31.5: "my internet bill is 90,000 a month on the 15th".
func TestRecordObligationNaturalExample(t *testing.T) {
	r := tools.New(newService(t), true)
	res := callJSON(t, r, "record_obligation",
		`{"name":"internet","amount":"90000","frequency":"monthly","due_day":15,"currency":"COP","idempotency_key":"nat-1"}`)
	o := obj(t, res, "obligation")
	if o["name"] != "internet" || o["amount"] != "90000.00" || o["amount_kind"] != "fixed" || o["frequency"] != "monthly" ||
		o["due_day"] != float64(15) || o["currency"] != "COP" || o["kind"] != "recurring" || o["direction"] != "outflow" || o["id"] == "" {
		t.Fatalf("obligation = %v", o)
	}
}

// R28.22 through the tool.
func TestRecordInflowThroughTool(t *testing.T) {
	r := tools.New(newService(t), true)
	res := callJSON(t, r, "record_obligation",
		`{"name":"salary","amount":"4500000","direction":"inflow","frequency":"monthly","due_day":30,"currency":"COP","idempotency_key":"sal-1"}`)
	o := obj(t, res, "obligation")
	if o["direction"] != "inflow" || o["amount"] != "4500000.00" || o["amount_kind"] != "fixed" || o["frequency"] != "monthly" || o["due_day"] != float64(30) {
		t.Fatalf("obligation = %v", o)
	}
}

// R31.7: every row written through the tools carries the call's source.
func TestBillWritesRecordSource(t *testing.T) {
	r := tools.New(newService(t), true)
	id := recordBill(t, r, "src-1", "")
	if got := obj(t, callJSON(t, r, "record_obligation", `{"name":"gym","amount":"50000","frequency":"monthly","due_day":5,"currency":"COP","idempotency_key":"src-2"}`), "obligation")["source"]; got != "mcp" {
		t.Errorf("record source = %v, want mcp", got)
	}
	upd := callJSON(t, r, "update_obligation", `{"id":"`+id+`","notes":"x",`+billKey+`"src-3"}`)
	if got := obj(t, upd, "obligation")["source"]; got != "mcp" {
		t.Errorf("obligation source after update = %v, want mcp", got)
	}
	paid := callJSON(t, r, "mark_obligation_paid", `{"obligation_id":"`+id+`","due_date":"`+dueDec+`",`+billKey+`"src-4"}`)
	if obj(t, paid, "payment")["source"] != "mcp" || obj(t, paid, "transaction")["source"] != "mcp" {
		t.Errorf("payment or transaction source is not mcp: %v", paid)
	}
	voided := callJSON(t, r, "void_obligation_payment", `{"obligation_id":"`+id+`","due_date":"`+dueDec+`","reason":"typo",`+billKey+`"src-5"}`)
	if obj(t, voided, "payment")["voided_source"] != "mcp" {
		t.Errorf("voided_source is not mcp: %v", voided)
	}
	// The source is the call's, not an argument the client may set.
	if e := callErr(t, r, "record_obligation", `{"name":"x","amount":"1","frequency":"monthly","due_day":1,"currency":"COP","source":"cli",`+billKey+`"src-6"}`); e.Code != "invalid_input" || e.Field != "source" {
		t.Errorf("source argument: %+v, want invalid_input on source", e)
	}
	cli, err := r.Call(context.Background(), "record_obligation", json.RawMessage(`{"name":"rent","amount":"1","frequency":"monthly","due_day":1,"currency":"COP",`+billKey+`"src-7"}`), "cli")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(cli)
	var back struct{ Obligation struct{ Source string } }
	_ = json.Unmarshal(b, &back)
	if back.Obligation.Source != "cli" {
		t.Errorf("source passed to Call = %q, want cli", back.Obligation.Source)
	}
}

// R31.8: the existing error shape, with the field name.
func TestBillErrorsNamed(t *testing.T) {
	r := tools.New(newService(t), true)
	id := recordBill(t, r, "err-0", "")
	cases := []struct{ name, tool, args, field string }{
		{"record: missing key", "record_obligation", `{"name":"a","amount":"1","frequency":"monthly","due_day":1,"currency":"COP"}`, "idempotency_key"},
		{"record: amount as number", "record_obligation", `{"name":"a","amount":90000,"frequency":"monthly","due_day":1,"currency":"COP",` + billKey + `"e1"}`, "amount"},
		{"record: three decimals", "record_obligation", `{"name":"a","amount":"1.234","frequency":"monthly","due_day":1,"currency":"COP",` + billKey + `"e2"}`, "amount"},
		{"record: unknown field", "record_obligation", `{"name":"a","amount":"1","frequency":"monthly","due_day":1,"currency":"COP","colour":"red",` + billKey + `"e3"}`, "colour"},
		{"record: due_day out of range", "record_obligation", `{"name":"a","amount":"1","frequency":"monthly","due_day":40,"currency":"COP",` + billKey + `"e4"}`, "due_day"},
		{"record: missing name", "record_obligation", `{"amount":"1","frequency":"monthly","due_day":1,"currency":"COP",` + billKey + `"e5"}`, "name"},
		{"update: missing key", "update_obligation", `{"id":"` + id + `","notes":"x"}`, "idempotency_key"},
		{"mark: missing key", "mark_obligation_paid", `{"obligation_id":"` + id + `","due_date":"` + dueDec + `"}`, "idempotency_key"},
		{"mark: bad date", "mark_obligation_paid", `{"obligation_id":"` + id + `","due_date":"15/12/2026",` + billKey + `"e6"}`, "due_date"},
		{"mark: date not an occurrence", "mark_obligation_paid", `{"obligation_id":"` + id + `","due_date":"2026-12-16",` + billKey + `"e7"}`, "due_date"},
		{"void: missing key", "void_obligation_payment", `{"obligation_id":"` + id + `","due_date":"` + dueDec + `","reason":"x"}`, "idempotency_key"},
		{"void: missing reason", "void_obligation_payment", `{"obligation_id":"` + id + `","due_date":"` + dueDec + `",` + billKey + `"e8"}`, "reason"},
		{"upcoming: days too large", "upcoming_payments", `{"days":5000}`, "days"},
		{"upcoming: overdue_days negative", "upcoming_payments", `{"days":1,"overdue_days":-1}`, "overdue_days"},
		{"pending: overdue_days as string", "pending_confirmations", `{"overdue_days":"60"}`, "overdue_days"},
		{"commitments: bad month", "commitments_summary", `{"month":"2026-13"}`, "month"},
		{"commitments: unknown field", "commitments_summary", `{"month":"2026-12","year":2026}`, "year"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := callErr(t, r, c.tool, c.args)
			if e.Code != "invalid_input" || e.Field != c.field || e.Message == "" {
				t.Fatalf("Describe = %+v, want invalid_input on %q", e, c.field)
			}
		})
	}
	// Nothing invalid was stored: only the bill recorded at the start exists.
	if cop := obj(t, callJSON(t, r, "commitments_summary", `{"month":"2026-12"}`), "currencies", "COP"); cop["outflow_count"] != float64(1) || cop["inflow_count"] != float64(0) {
		t.Errorf("a rejected call wrote an obligation: %v", cop)
	}
}

// R31.8 and the failure matrix: states other than invalid input keep a code.
func TestBillErrorCodes(t *testing.T) {
	r := tools.New(newService(t), true)
	id := recordBill(t, r, "code-0", "")
	if e := callErr(t, r, "mark_obligation_paid", `{"obligation_id":"nope","due_date":"`+dueDec+`",`+billKey+`"c1"}`); e.Code != "not_found" && e.Field != "obligation_id" {
		t.Errorf("unknown obligation: %+v, want not_found or invalid_input on obligation_id", e)
	}
	callJSON(t, r, "mark_obligation_paid", `{"obligation_id":"`+id+`","due_date":"`+dueDec+`",`+billKey+`"c2"}`)
	if e := callErr(t, r, "mark_obligation_paid", `{"obligation_id":"`+id+`","due_date":"`+dueDec+`",`+billKey+`"c3"}`); e.Code != "precondition_failed" {
		t.Errorf("already paid: %+v, want precondition_failed", e)
	}
	if e := callErr(t, r, "record_obligation", `{"name":"other","amount":"5","frequency":"monthly","due_day":2,"currency":"COP",`+billKey+`"code-0"}`); e.Code != "idempotency_conflict" {
		t.Errorf("key reused with other input: %+v, want idempotency_conflict", e)
	}
}

// Idempotent retry returns the first result instead of writing twice.
func TestBillWriteReplay(t *testing.T) {
	r := tools.New(newService(t), true)
	args := `{"name":"internet","amount":"90000","frequency":"monthly","due_day":15,"currency":"COP",` + billKey + `"rep-1"}`
	a := callJSON(t, r, "record_obligation", args)
	b := callJSON(t, r, "record_obligation", args)
	if obj(t, a, "obligation")["id"] != obj(t, b, "obligation")["id"] || b["replayed"] != true {
		t.Fatalf("replay: first %v, second %v", a, b)
	}
}

func TestBillUpdateThroughTool(t *testing.T) {
	r := tools.New(newService(t), true)
	id := recordBill(t, r, "upd-0", `"payee":"Acme ISP",`)
	res := callJSON(t, r, "update_obligation", `{"id":"`+id+`","amount":"95000","payee":"","notes":"new plan",`+billKey+`"upd-1"}`)
	o := obj(t, res, "obligation")
	if o["amount"] != "95000.00" || o["notes"] != "new plan" || o["payee"] != nil {
		t.Fatalf("updated obligation = %v", o)
	}
	if o["name"] != "internet" || o["due_day"] != float64(15) {
		t.Fatalf("untouched fields changed: %v", o)
	}
}

// R31.6
func TestToolCountBudget30(t *testing.T) {
	if n := len(tools.New(newService(t), true).List()); n > 30 {
		t.Fatalf("%d tools, budget is 30", n)
	}
}

// Whole flow: record, ask, confirm, ask again, void, ask again (R30.10, R29.2, R29.8).
func TestBillToolsFlow(t *testing.T) {
	r := tools.New(newService(t), true)
	id := recordBill(t, r, "flow-0", `"amount_kind":"variable","amount_min":"70000","amount_max":"120000",`)
	// recordBill passes "amount":"90000" as the typical amount.
	pending := func() []any { return list(t, callJSON(t, r, "pending_confirmations", `{}`), "items") }
	balance := func() string {
		b := callJSON(t, r, "balances", `{}`)
		for _, a := range list(t, b, "accounts") {
			if m := a.(map[string]any); m["id"] == "nu" {
				return m["balance"].(string)
			}
		}
		t.Fatal("no nu account")
		return ""
	}

	items := pending()
	if len(items) != 1 || obj(t, items[0])["obligation_id"] != id || obj(t, items[0])["due"] != dueDec {
		t.Fatalf("pending = %v, want the December bill", items)
	}

	// A variable bill needs the actual amount: asking without one is an error naming it.
	if e := callErr(t, r, "mark_obligation_paid", `{"obligation_id":"`+id+`","due_date":"`+dueDec+`",`+billKey+`"flow-1"}`); e.Field != "amount" {
		t.Fatalf("variable without amount: %+v, want a field error on amount", e)
	}
	if len(pending()) != 1 || balance() != "200000.00" {
		t.Fatal("a rejected confirmation changed something")
	}

	paid := callJSON(t, r, "mark_obligation_paid", `{"obligation_id":"`+id+`","due_date":"`+dueDec+`","amount":"95000",`+billKey+`"flow-2"}`)
	if obj(t, paid, "payment")["status"] != "paid" {
		t.Fatalf("payment = %v", paid["payment"])
	}
	tx := obj(t, paid, "transaction")
	entries := list(t, tx, "entries")
	if tx["kind"] != "expense" || tx["amount"] != "95000.00" || tx["category"] != "food" || len(entries) != 1 || obj(t, entries[0])["account"] != "nu" {
		t.Fatalf("created transaction = %v", tx)
	}
	if got := balance(); got != "105000.00" {
		t.Fatalf("balance after payment = %s, want 105000.00", got)
	}
	if got := pending(); len(got) != 0 {
		t.Fatalf("pending after payment = %v, want none", got)
	}

	voided := callJSON(t, r, "void_obligation_payment", `{"obligation_id":"`+id+`","due_date":"`+dueDec+`","reason":"wrong bill",`+billKey+`"flow-3"}`)
	if obj(t, voided, "payment")["voided_at"] == nil || obj(t, voided, "transaction")["voided_at"] == nil {
		t.Fatalf("void result = %v", voided)
	}
	if got := balance(); got != "200000.00" {
		t.Fatalf("balance after void = %s, want 200000.00", got)
	}
	if got := pending(); len(got) != 1 || obj(t, got[0])["due"] != dueDec {
		t.Fatalf("pending after void = %v, want the bill back", got)
	}

	// Skipping settles it without a transaction.
	skipped := callJSON(t, r, "mark_obligation_paid", `{"obligation_id":"`+id+`","due_date":"`+dueDec+`","skip":true,`+billKey+`"flow-4"}`)
	if obj(t, skipped, "payment")["status"] != "skipped" || skipped["transaction"] != nil {
		t.Fatalf("skip = %v", skipped)
	}
	if len(pending()) != 0 || balance() != "200000.00" {
		t.Fatal("a skip must leave pending empty and the balance unchanged")
	}
}

// R30.10, R30.10c, R30.10d through the tool.
func TestPendingConfirmationsTool(t *testing.T) {
	r := tools.New(newService(t), true)
	id := recordBill(t, r, "pend-0", "")
	callJSON(t, r, "record_obligation", `{"name":"water","amount":"40000","amount_kind":"variable","amount_min":"30000","amount_max":"60000","frequency":"monthly","due_day":10,"starts_on":"2026-12-01","currency":"COP",`+billKey+`"pend-1"}`)
	callJSON(t, r, "record_obligation", `{"name":"salary","direction":"inflow","amount":"4500000","frequency":"monthly","due_day":20,"starts_on":"2026-12-01","currency":"COP",`+billKey+`"pend-2"}`)
	callJSON(t, r, "record_obligation", `{"name":"later","amount":"1000","frequency":"monthly","due_day":28,"starts_on":"2026-12-01","currency":"COP",`+billKey+`"pend-3"}`)

	res := callJSON(t, r, "pending_confirmations", `{}`)
	if res["today"] != "2026-12-22" {
		t.Errorf("today = %v", res["today"])
	}
	items := list(t, res, "items")
	if len(items) != 3 {
		t.Fatalf("items = %v, want water (12-10), internet (12-15), salary (12-20); the 28th is not due", items)
	}
	// Most overdue first.
	for i, want := range []string{"water", "internet", "salary"} {
		if obj(t, items[i])["name"] != want {
			t.Errorf("item %d = %v, want %s", i, obj(t, items[i])["name"], want)
		}
	}
	water, internet, salary := obj(t, items[0]), obj(t, items[1]), obj(t, items[2])
	if internet["question"] != "Your internet bill of 90000.00 COP was due on 2026-12-15: did you pay it?" {
		t.Errorf("question = %v", internet["question"])
	}
	if salary["question"] != "Your salary of 4500000.00 COP was due on 2026-12-20: did you get paid?" {
		t.Errorf("inflow question = %v", salary["question"])
	}
	for _, it := range []map[string]any{water, internet, salary} {
		if it["confirm_with"] != "mark_obligation_paid" {
			t.Errorf("%v: confirm_with = %v, want mark_obligation_paid", it["name"], it["confirm_with"])
		}
	}
	if internet["obligation_id"] != id || internet["item_id"] != id+":"+dueDec {
		t.Errorf("ids = %v / %v", internet["obligation_id"], internet["item_id"])
	}
	if water["amount_kind"] != "variable" || water["amount"] != "40000.00" || water["amount_min"] != "30000.00" || water["amount_max"] != "60000.00" {
		t.Errorf("variable hint = %v", water)
	}

	// overdue_days narrows the window: only the salary (2 days) is within 3.
	narrow := list(t, callJSON(t, r, "pending_confirmations", `{"overdue_days":3}`), "items")
	if len(narrow) != 1 || obj(t, narrow[0])["name"] != "salary" {
		t.Errorf("overdue_days 3 = %v, want only the salary", narrow)
	}
}

// R30.1-R30.4 through the tool: days and overdue_days.
func TestUpcomingPaymentsTool(t *testing.T) {
	r := tools.New(newService(t), true)
	recordBill(t, r, "up-0", "")
	res := callJSON(t, r, "upcoming_payments", `{"days":30}`)
	over, today, up := list(t, res, "overdue"), list(t, res, "due_today"), list(t, res, "upcoming")
	if len(over) != 1 || len(today) != 0 || len(up) != 1 {
		t.Fatalf("days 30: overdue %v, due_today %v, upcoming %v", over, today, up)
	}
	o := obj(t, over[0])
	if o["name"] != "internet" || o["due"] != dueDec || o["days_overdue"] != float64(7) || o["amount"] != "90000.00" || o["direction"] != "outflow" {
		t.Errorf("overdue item = %v", o)
	}
	if obj(t, up[0])["due"] != dueJan {
		t.Errorf("upcoming item = %v", up[0])
	}
	if cop := obj(t, res, "totals", "overdue", "COP"); cop["outflow"] != "90000.00" || cop["inflow"] != "0.00" {
		t.Errorf("overdue totals = %v", cop)
	}

	// days 5 leaves the January bill out; days 0 is allowed (urgent sections only).
	if got := list(t, callJSON(t, r, "upcoming_payments", `{"days":5}`), "upcoming"); len(got) != 0 {
		t.Errorf("days 5 upcoming = %v", got)
	}
	if got := list(t, callJSON(t, r, "upcoming_payments", `{"days":0}`), "overdue"); len(got) != 1 {
		t.Errorf("days 0 overdue = %v", got)
	}
	// overdue_days 3 cannot see the bill that was due seven days ago.
	if got := list(t, callJSON(t, r, "upcoming_payments", `{"days":30,"overdue_days":3}`), "overdue"); len(got) != 0 {
		t.Errorf("overdue_days 3 overdue = %v", got)
	}
}

// R30.7 through the tool: the month parameter.
func TestCommitmentsSummaryTool(t *testing.T) {
	r := tools.New(newService(t), true)
	recordBill(t, r, "cm-0", "")
	callJSON(t, r, "record_obligation", `{"name":"salary","direction":"inflow","amount":"4500000","frequency":"monthly","due_day":30,"starts_on":"2026-12-01","currency":"COP",`+billKey+`"cm-1"}`)

	dec := obj(t, callJSON(t, r, "commitments_summary", `{"month":"2026-12"}`), "currencies", "COP")
	if dec["fixed_commitments"] != "90000.00" || dec["fixed_income"] != "4500000.00" || dec["difference"] != "4410000.00" {
		t.Errorf("december = %v", dec)
	}
	res := callJSON(t, r, "commitments_summary", `{"month":"2027-01"}`)
	if res["month"] != "2027-01" {
		t.Errorf("month = %v", res["month"])
	}
	jan := obj(t, res, "currencies", "COP")
	if jan["fixed_commitments"] != "90000.00" || len(list(t, jan, "items")) != 2 {
		t.Errorf("january = %v", jan)
	}
}

// R31.9: payees and notes never reach the logs, whatever the tool.
func TestBillLogsOmitFreeText(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	log.SetOutput(&buf)
	t.Cleanup(func() { slog.SetDefault(prev); log.SetOutput(os.Stderr) })

	const payee, notes = "Zorblax Utilities SAS", "xyzzy-private-note-42"
	r := tools.New(newService(t), true)
	id := recordBill(t, r, "log-0", `"payee":"`+payee+`","notes":"`+notes+`",`)
	callJSON(t, r, "update_obligation", `{"id":"`+id+`","notes":"`+notes+` again",`+billKey+`"log-1"}`)
	callJSON(t, r, "pending_confirmations", `{}`)
	callJSON(t, r, "upcoming_payments", `{"days":30}`)
	callJSON(t, r, "commitments_summary", `{"month":"2026-12"}`)
	callJSON(t, r, "mark_obligation_paid", `{"obligation_id":"`+id+`","due_date":"`+dueDec+`",`+billKey+`"log-2"}`)
	callJSON(t, r, "void_obligation_payment", `{"obligation_id":"`+id+`","due_date":"`+dueDec+`","reason":"`+notes+`",`+billKey+`"log-3"}`)
	callErr(t, r, "mark_obligation_paid", `{"obligation_id":"`+id+`","due_date":"2026-12-16",`+billKey+`"log-4"}`)

	for _, secret := range []string{payee, notes, "Zorblax", "xyzzy"} {
		if strings.Contains(buf.String(), secret) {
			t.Errorf("logs contain %q:\n%s", secret, buf.String())
		}
	}
}
