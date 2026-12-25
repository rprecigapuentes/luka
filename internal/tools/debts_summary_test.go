package tools_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"log/slog"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/rprecigapuentes/luka/internal/tools"
)

// DB-T6: the debts_summary tool and the four debt tools together. The legacy
// tests that list tool names skip debtToolNames, which now holds
// debts_summary too. Fixtures: debtRegistry (the account `loan`, plus `nu`
// with 200000.00 and the credit card `card`), loanArgs and informalArgs of
// debts_test.go. The clock reads 2026-12-22 in Bogotá.

// R24.1
func TestDebtToolsRegistered(t *testing.T) {
	r := tools.New(newService(t), true)
	for _, name := range []string{"record_debt", "record_debt_payment", "debts_summary", "void_record"} {
		tl := tool(t, r, name)
		if tl.Description == "" || len(tl.Input) == 0 || len(tl.Output) == 0 {
			t.Errorf("%s: description, input schema and output schema are required: %+v", name, tl)
		}
	}
	// 12 legacy, 7 bills and the 4 debt tools.
	if n := len(r.List()); n != 23 {
		t.Errorf("%d tools registered, want 23", n)
	}
}

// R24.2
func TestDebtToolsRisk(t *testing.T) {
	r := tools.New(newService(t), true)
	if got := tool(t, r, "debts_summary").Risk; got != tools.Read {
		t.Errorf("debts_summary risk = %s, want read", got)
	}
	for _, name := range []string{"record_debt", "record_debt_payment", "void_record"} {
		if got := tool(t, r, name).Risk; got != tools.Write {
			t.Errorf("%s risk = %s, want write", name, got)
		}
	}
	// With writes off only the summary exists, and it answers.
	ro := tools.New(newService(t), false)
	listed := map[string]bool{}
	for _, x := range ro.List() {
		listed[x.Name] = true
	}
	if !listed["debts_summary"] {
		t.Error("debts_summary is not listed while writes are disabled")
	}
	for _, name := range []string{"record_debt", "record_debt_payment", "void_record"} {
		if listed[name] {
			t.Errorf("%s listed while writes are disabled", name)
		}
	}
	res := callJSON(t, ro, "debts_summary", `{}`)
	if len(list(t, res, "debts")) != 0 || len(list(t, res, "counterparties")) != 0 || obj(t, res, "totals") == nil {
		t.Errorf("summary of an empty book = %v, want empty lists and totals", res)
	}
}

// The input schema is closed and has no `source`; the description is short and
// has an example (R24.5); the output schema names every key of the result,
// with nullable next due fields.
func TestDebtsSummaryToolRegistration(t *testing.T) {
	r := tools.New(newService(t), true)
	tl := tool(t, r, "debts_summary")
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
	if len(in.Required) != 0 {
		t.Errorf("input schema requires %v, want nothing: both arguments are optional", in.Required)
	}
	if len(in.Properties) != 2 {
		t.Errorf("input schema properties = %v, want debt_id and response_format only", in.Properties)
	}
	var id struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(in.Properties["debt_id"], &id); err != nil || id.Type != "string" {
		t.Errorf("debt_id = %s, want a string", in.Properties["debt_id"])
	}
	var format struct {
		Type string   `json:"type"`
		Enum []string `json:"enum"`
	}
	if err := json.Unmarshal(in.Properties["response_format"], &format); err != nil || format.Type != "string" ||
		!reflect.DeepEqual(format.Enum, []string{"concise", "detailed"}) {
		t.Errorf("response_format = %s, want a string enum of concise and detailed", in.Properties["response_format"])
	}

	var out struct {
		Required   []string                   `json:"required"`
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(tl.Output, &out); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"totals", "debts", "counterparties", "remaining", "hint"} {
		if _, ok := out.Properties[name]; !ok {
			t.Errorf("output schema has no property %s", name)
		}
	}
	for _, name := range []string{"totals", "debts", "counterparties", "remaining"} {
		if !contains(out.Required, name) {
			t.Errorf("output schema does not require %s: %v", name, out.Required)
		}
	}
	if contains(out.Required, "hint") {
		t.Error("output schema requires hint, which exists only when rows were cut")
	}
	var debts struct {
		Items struct {
			Required   []string                   `json:"required"`
			Properties map[string]json.RawMessage `json:"properties"`
		} `json:"items"`
	}
	if err := json.Unmarshal(out.Properties["debts"], &debts); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"next_due_date", "next_due_amount", "projected_payoff_date"} {
		var p struct {
			Type any `json:"type"`
		}
		if err := json.Unmarshal(debts.Items.Properties[name], &p); err != nil || !strings.Contains(fmt.Sprint(p.Type), "null") {
			t.Errorf("%s = %s, want a type that allows null (closed and informal debts)", name, debts.Items.Properties[name])
		}
		if !contains(debts.Items.Required, name) {
			t.Errorf("%s is not required in a debt row: it is present, null when it does not apply", name)
		}
	}
	for _, name := range []string{"notes", "events"} {
		if contains(debts.Items.Required, name) {
			t.Errorf("%s is required in a debt row, but only the detailed format has it", name)
		}
	}
}

// Bad arguments are structured invalid_input errors naming the field.
func TestDebtsSummaryToolInputs(t *testing.T) {
	r := debtRegistry(t)
	callJSON(t, r, "record_debt", loanArgs+debtKey+`"d1"}`)
	for name, c := range map[string]struct{ args, field string }{
		"unknown format":   {`{"response_format":"verbose"}`, "response_format"},
		"unknown debt":     {`{"debt_id":"ghost"}`, "debt_id"},
		"debt as number":   {`{"debt_id":5}`, "debt_id"},
		"unknown field":    {`{"colour":"red"}`, "colour"},
		"source from user": {`{"source":"cli"}`, "source"},
	} {
		e := callErr(t, r, "debts_summary", c.args)
		if e.Code != "invalid_input" || e.Field != c.field || e.Message == "" || e.Hint == "" {
			t.Errorf("%s: error = %+v, want invalid_input naming %s, with a message and a hint", name, e, c.field)
		}
	}
}

const (
	loanNote     = "contract ZK-7731 signed at the branch"
	payNote      = "paid over the counter QX-22"
	informalNote = "lent for the repairs RT-518"
	borrower     = "Ximena Duarte"
)

// notedBook is a loan with notes and a payment with notes, and an informal debt
// with a counterparty and notes. It returns the registry, the loan id, the
// informal id and the payment event id.
func notedBook(t *testing.T) (r *tools.Registry, loan, informal, event string) {
	t.Helper()
	r = debtRegistry(t)
	loan = obj(t, callJSON(t, r, "record_debt", loanArgs+`"notes":"`+loanNote+`",`+debtKey+`"d1"}`), "debt")["id"].(string)
	informal = obj(t, callJSON(t, r, "record_debt",
		strings.Replace(informalArgs, `"counterparty":"Ana"`, `"counterparty":"`+borrower+`","notes":"`+informalNote+`"`, 1)+debtKey+`"d2"}`), "debt")["id"].(string)
	pay := callJSON(t, r, "record_debt_payment", `{"debt_id":"`+loan+`","date":"2026-12-20","principal":"3704.64","interest":"1055.82","notes":"`+payNote+`",`+debtKey+`"p1"}`)
	event = obj(t, pay, "event")["id"].(string)
	return r, loan, informal, event
}

func rowsByID(t *testing.T, res map[string]any) map[string]map[string]any {
	t.Helper()
	out := map[string]map[string]any{}
	for _, v := range list(t, res, "debts") {
		row := v.(map[string]any)
		out[row["id"].(string)] = row
	}
	return out
}

// R24.7c: concise, the default, leaves out notes (and the payments list).
func TestConciseOmitsNotes(t *testing.T) {
	r, loan, informal, _ := notedBook(t)
	def := callJSON(t, r, "debts_summary", `{}`)
	concise := callJSON(t, r, "debts_summary", `{"response_format":"concise"}`)
	if !reflect.DeepEqual(def, concise) {
		t.Fatalf("the default differs from concise:\n%v\n%v", def, concise)
	}
	b, _ := json.Marshal(concise)
	for _, note := range []string{loanNote, payNote, informalNote, "ZK-7731", "QX-22", "RT-518"} {
		if strings.Contains(string(b), note) {
			t.Errorf("concise output carries the note %q: %s", note, b)
		}
	}
	rows := rowsByID(t, concise)
	if len(rows) != 2 {
		t.Fatalf("%d rows, want 2: %s", len(rows), b)
	}
	for id, row := range rows {
		for _, key := range []string{"notes", "events"} {
			if _, has := row[key]; has {
				t.Errorf("concise row %s has %s: %v", id, key, row)
			}
		}
	}
	// What the owner needs is there: the figures and the person.
	if rows[loan]["remaining_principal"] != "46295.36" || rows[informal]["counterparty"] != borrower {
		t.Errorf("concise rows = %v", rows)
	}
}

// R24.7d: detailed adds the notes and the events.
func TestDebtDetailedFormat(t *testing.T) {
	r, loan, informal, event := notedBook(t)
	res := callJSON(t, r, "debts_summary", `{"response_format":"detailed"}`)
	rows := rowsByID(t, res)
	if rows[loan]["notes"] != loanNote || rows[informal]["notes"] != informalNote {
		t.Fatalf("detailed notes = %v and %v, want the notes of the debts", rows[loan]["notes"], rows[informal]["notes"])
	}
	events := list(t, rows[loan], "events")
	if len(events) != 1 {
		t.Fatalf("loan events = %v, want its one payment", events)
	}
	ev := events[0].(map[string]any)
	if ev["id"] != event || ev["kind"] != "payment" || ev["date"] != "2026-12-20" || ev["principal"] != "3704.64" ||
		ev["interest"] != "1055.82" || ev["notes"] != payNote {
		t.Fatalf("event = %v", ev)
	}
	if got, has := rows[informal]["events"]; has && len(got.([]any)) != 0 {
		t.Errorf("informal debt events = %v, want none", got)
	}
	// The figures are the concise ones.
	concise := rowsByID(t, callJSON(t, r, "debts_summary", `{}`))
	for _, key := range []string{"remaining_principal", "interest_to_pay", "next_due_date", "next_due_amount", "installments_paid"} {
		if rows[loan][key] != concise[loan][key] {
			t.Errorf("detailed %s = %v, concise %v", key, rows[loan][key], concise[loan][key])
		}
	}
	// A filter narrows the detailed answer to one debt.
	one := callJSON(t, r, "debts_summary", `{"debt_id":"`+loan+`","response_format":"detailed"}`)
	if got := rowsByID(t, one); len(got) != 1 || got[loan] == nil {
		t.Fatalf("filtered rows = %v", got)
	}
}

// loans records n loans of one installment and zero rate: 100 of 1000.00 and,
// when odd, one of 5000.00 last.
func bulkLoans(t *testing.T, r *tools.Registry, from, to int, principal string) {
	t.Helper()
	for i := from; i < to; i++ {
		callJSON(t, r, "record_debt", fmt.Sprintf(`{"kind":"loan","name":"loan %d","account":"loan","principal":%q,"currency":"COP","rate":"0","rate_convention":"em","installments":1,"first_due_date":"2027-01-31","due_day":31,%s"k%d"}`,
			i, principal, debtKey, i))
	}
}

// R24.7: a list over 100 rows is cut and says how many are left and how to narrow.
func TestDebtTruncation(t *testing.T) {
	r := debtRegistry(t)
	bulkLoans(t, r, 0, 100, "1000.00")
	res := callJSON(t, r, "debts_summary", `{}`)
	if n := len(list(t, res, "debts")); n != 100 || res["remaining"] != float64(0) || res["hint"] != nil && res["hint"] != "" {
		t.Fatalf("100 debts: %d rows, remaining %v, hint %v; want 100 rows, nothing cut", n, res["remaining"], res["hint"])
	}
	bulkLoans(t, r, 100, 101, "1000.00")
	res = callJSON(t, r, "debts_summary", `{}`)
	if n := len(list(t, res, "debts")); n != 100 || res["remaining"] != float64(1) {
		t.Fatalf("101 debts: %d rows, remaining %v; want 100 rows and 1 left out", n, res["remaining"])
	}
	hint, _ := res["hint"].(string)
	if hint == "" || !strings.Contains(hint, "debt_id") {
		t.Fatalf("hint = %q, want how to narrow the query with debt_id", hint)
	}
	if len(list(t, res, "counterparties")) != 0 {
		t.Errorf("counterparties = %v, want none", res["counterparties"])
	}
	// Narrowed to one debt there is nothing to cut.
	one := rowsByID(t, res)
	for id := range one {
		got := callJSON(t, r, "debts_summary", `{"debt_id":"`+id+`"}`)
		if len(list(t, got, "debts")) != 1 || got["remaining"] != float64(0) {
			t.Fatalf("filtered summary = %v", got)
		}
		break
	}
}

// R24.7b: the totals cover the whole filter, not the rows that are shown.
func TestTruncationTotalsFullFilter(t *testing.T) {
	r := debtRegistry(t)
	bulkLoans(t, r, 0, 100, "1000.00")
	bulkLoans(t, r, 100, 101, "5000.00")
	res := callJSON(t, r, "debts_summary", `{}`)
	if n := len(list(t, res, "debts")); n != 100 || res["remaining"] != float64(1) {
		t.Fatalf("%d rows, remaining %v; want 100 and 1", n, res["remaining"])
	}
	cop := obj(t, res, "totals", "COP")
	// 100 loans of 1000.00 and one of 5000.00, whichever row is cut.
	if cop["total_owed"] != "105000.00" || cop["principal"] != "105000.00" || cop["interest_to_pay"] != "0.00" ||
		cop["fees_to_pay"] != "0.00" || cop["owed_to_me"] != "0.00" {
		t.Fatalf("COP totals = %v, want them over all 101 debts", cop)
	}
}

// R24.7e: counterparty names and notes are never written to the logs, whatever
// the tool does with them: record, pay, summarize, void, fail.
func TestDebtLogsOmitFreeText(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer func() {
		// slog.SetDefault points the log package at the buffer; put it back on stderr.
		slog.SetDefault(prev)
		log.SetOutput(os.Stderr)
		log.SetFlags(log.LstdFlags)
	}()
	slog.Info("probe")
	if !strings.Contains(buf.String(), "probe") {
		t.Fatal("the test cannot see the logs")
	}

	r, loan, informal, event := notedBook(t)
	for _, format := range []string{`{}`, `{"response_format":"detailed"}`, `{"debt_id":"` + informal + `","response_format":"detailed"}`} {
		res := callJSON(t, r, "debts_summary", format)
		if b, _ := json.Marshal(res); !strings.Contains(string(b), borrower) {
			t.Fatalf("debts_summary(%s) does not show the counterparty, so the test proves nothing: %s", format, b)
		}
	}
	callJSON(t, r, "void_record", `{"kind":"debt_event","id":"`+event+`","reason":"wrong amount ZK-9",`+debtKey+`"v1"}`)
	callJSON(t, r, "void_record", `{"kind":"debt","id":"`+informal+`","reason":"never lent",`+debtKey+`"v2"}`)
	// Failures carry the free text too.
	callErr(t, r, "record_debt", `{"kind":"informal","account":"nu","principal":"1.00","counterparty":"`+borrower+`","notes":"`+informalNote+`","direction":"owed_to_me","opened_on":"yesterday",`+debtKey+`"bad1"}`)
	callErr(t, r, "record_debt_payment", `{"debt_id":"`+loan+`","principal":"999999999.00","notes":"`+payNote+`",`+debtKey+`"bad2"}`)
	callErr(t, r, "record_debt", `{"kind":"informal","account":"nu","principal":"1.00","counterparty":"`+borrower+`","direction":"sideways","opened_on":"2026-12-22",`+debtKey+`"bad3"}`)

	logs := buf.String()
	for _, secret := range []string{borrower, "Duarte", "Ximena", loanNote, payNote, informalNote, "ZK-7731", "QX-22", "RT-518"} {
		if strings.Contains(logs, secret) {
			t.Errorf("the logs carry %q: %s", secret, logs)
		}
	}
}

// R24.5: every debt tool description stays under 600 characters.
func TestDebtDescriptionLength(t *testing.T) {
	r := tools.New(newService(t), true)
	for _, name := range debtToolNames {
		if n := len(tool(t, r, name).Description); n >= 600 {
			t.Errorf("%s: description has %d characters, want fewer than 600", name, n)
		}
	}
}

// R24.8: the list is pinned at 23 tools, so adding one is a conscious edit of
// this number; TestToolCountBudget30 (bills_test.go) holds the 30 ceiling.
func TestToolCountPinned23(t *testing.T) {
	if n := len(tools.New(newService(t), true).List()); n != 23 {
		t.Fatalf("%d tools, want exactly 23 (budget 30): update this test and the specs when adding one", n)
	}
	if n := len(tools.New(newService(t), false).List()); n > 30 {
		t.Fatalf("%d read-only tools, budget is 30", n)
	}
}
