package tools_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/rprecigapuentes/luka/internal/service"
	"github.com/rprecigapuentes/luka/internal/store"
	"github.com/rprecigapuentes/luka/internal/tools"
)

func newService(t *testing.T) *service.Service {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(filepath.Join(t.TempDir(), "luka.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	clock := func() time.Time { return time.Date(2026, 12, 22, 15, 0, 0, 0, time.UTC) }
	svc := service.New(db, service.WithClock(clock))
	for _, a := range []service.AccountInput{
		{ID: "nu", Name: "Nu", Kind: "savings", Currency: "COP", Opening: "200000", OpeningDate: "2026-12-01"},
		{ID: "card", Name: "Card", Kind: "credit_card", Currency: "COP", Opening: "0", OpeningDate: "2026-12-01"},
	} {
		if _, err := svc.CreateAccount(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	if err := svc.CreateCategory(ctx, service.CategoryInput{ID: "food", Name: "Food", InAllowance: true}); err != nil {
		t.Fatal(err)
	}
	return svc
}

// billTools are the seven tools of the bills phase (BL-T7). The legacy tests
// below look only at the original twelve, so they pass before and after.
var billTools = []string{"record_obligation", "update_obligation", "mark_obligation_paid", "void_obligation_payment", "upcoming_payments", "commitments_summary", "pending_confirmations"}

func names(ts []tools.Tool) []string {
	var out []string
	for _, t := range ts {
		if contains(billTools, t.Name) || contains(debtToolNames, t.Name) {
			continue
		}
		out = append(out, t.Name)
	}
	sort.Strings(out)
	return out
}

// R4.1, R4.6-R4.10
func TestRegistryHasTheSevenMVPTools(t *testing.T) {
	r := tools.New(newService(t), true)
	want := []string{"balances", "create_account", "create_category", "list_accounts", "list_categories", "list_transactions", "record_expense", "record_income", "set_allowance", "transfer", "void_transaction", "week_allowance"}
	if got := names(r.List()); !reflect.DeepEqual(got, want) {
		t.Fatalf("tools = %v, want %v", got, want)
	}
	for _, tool := range r.List() {
		if tool.Description == "" || tool.Risk == "" {
			t.Errorf("%s: description and risk are required", tool.Name)
		}
		var schema map[string]any
		if err := json.Unmarshal(tool.Input, &schema); err != nil || schema["type"] != "object" {
			t.Errorf("%s: input schema must be a JSON object schema: %v", tool.Name, err)
		}
	}
}

// R4.2
func TestWritesDisabledListsAndAcceptsOnlyReadTools(t *testing.T) {
	r := tools.New(newService(t), false)
	want := []string{"balances", "list_accounts", "list_categories", "list_transactions", "week_allowance"}
	if got := names(r.List()); !reflect.DeepEqual(got, want) {
		t.Fatalf("read-only tools = %v, want %v", got, want)
	}
	args := json.RawMessage(`{"amount":"1000","account":"nu","category":"food","idempotency_key":"k"}`)
	if _, err := r.Call(context.Background(), "record_expense", args, "mcp"); !errors.Is(err, tools.ErrUnknownTool) {
		t.Fatalf("write tool while disabled: %v, want ErrUnknownTool", err)
	}
	res, err := r.Call(context.Background(), "balances", nil, "mcp")
	if err != nil || res == nil {
		t.Fatalf("read tool: %v", err)
	}
	list := tools.New(newService(t), true).List()
	for _, tool := range list {
		if contains(billTools, tool.Name) || contains(debtToolNames, tool.Name) {
			continue
		}
		if (tool.Risk == tools.Read) != contains(want, tool.Name) {
			t.Errorf("%s has risk %s", tool.Name, tool.Risk)
		}
	}
}

func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

// R4.3
func TestBalancesReturnsEverythingComputed(t *testing.T) {
	r := tools.New(newService(t), true)
	ctx := context.Background()
	if _, err := r.Call(ctx, "record_expense", json.RawMessage(`{"amount":"50000","account":"card","category":"food","idempotency_key":"k1"}`), "mcp"); err != nil {
		t.Fatal(err)
	}
	res, err := r.Call(ctx, "balances", json.RawMessage(`{}`), "mcp")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(res)
	var got struct {
		Accounts []struct{ ID, Balance string }
		Totals   map[string]struct {
			Assets   string
			Debt     string
			NetWorth string `json:"net_worth"`
		}
	}
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	cop := got.Totals["COP"]
	if len(got.Accounts) != 2 || cop.Assets != "200000.00" || cop.Debt != "50000.00" || cop.NetWorth != "150000.00" {
		t.Fatalf("balances = %s", b)
	}
}

// R4.4
func TestInvalidInputIsAStructuredErrorAndWritesNothing(t *testing.T) {
	r := tools.New(newService(t), true)
	ctx := context.Background()
	cases := []struct{ name, args, field string }{
		{"number instead of string", `{"amount":50000,"account":"nu","category":"food","idempotency_key":"k"}`, "amount"},
		{"unknown field", `{"amount":"1","account":"nu","category":"food","idempotency_key":"k","colour":"red"}`, "colour"},
		{"three decimals", `{"amount":"1.234","account":"nu","category":"food","idempotency_key":"k"}`, "amount"},
		{"missing account", `{"amount":"1","category":"food","idempotency_key":"k"}`, "account"},
		{"unknown category", `{"amount":"1","account":"nu","category":"nope","idempotency_key":"k"}`, "category"},
		{"not json", `[1,2]`, "arguments"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := r.Call(ctx, "record_expense", json.RawMessage(c.args), "mcp")
			if err == nil {
				t.Fatal("invalid input accepted")
			}
			e := tools.Describe(err)
			if e.Code != "invalid_input" || e.Field != c.field || e.Message == "" {
				t.Fatalf("Describe = %+v, want invalid_input on %q", e, c.field)
			}
		})
	}
	res, err := r.Call(ctx, "list_transactions", nil, "mcp")
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(res); string(b) != `{"transactions":[],"totals":{}}` {
		t.Fatalf("something was written: %s", b)
	}
}

func TestToolsDelegateToServiceWithSource(t *testing.T) {
	r := tools.New(newService(t), true)
	ctx := context.Background()
	call := func(name, args string) map[string]any {
		t.Helper()
		res, err := r.Call(ctx, name, json.RawMessage(args), "mcp")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		b, _ := json.Marshal(res)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		return m
	}
	inc := call("record_income", `{"amount":"1000000","account":"nu","description":"salary","idempotency_key":"i1"}`)
	if inc["transaction"].(map[string]any)["source"] != "mcp" {
		t.Fatalf("source not recorded: %v", inc)
	}
	x := call("transfer", `{"amount":"300000","from":"nu","to":"card","idempotency_key":"x1"}`)
	if x["balances"].(map[string]any)["nu"] != "900000.00" {
		t.Fatalf("transfer: %v", x)
	}
	if _, err := r.Call(ctx, "week_allowance", nil, "mcp"); !errors.Is(err, service.ErrNoAllowance) {
		t.Fatalf("week_allowance without a rule: %v", err)
	}
	if e := tools.Describe(service.ErrNoAllowance); e.Code != "not_configured" {
		t.Fatalf("Describe(ErrNoAllowance) = %+v", e)
	}
	id := inc["transaction"].(map[string]any)["id"].(string)
	v := call("void_transaction", `{"id":"`+id+`","reason":"typo"}`)
	if v["transaction"].(map[string]any)["void_reason"] != "typo" {
		t.Fatalf("void: %v", v)
	}
}

func TestWriteSetupToolsAreDisabledInReadOnlyMode(t *testing.T) {
	r := tools.New(newService(t), false)
	for _, name := range []string{"create_account", "create_category", "set_allowance"} {
		if _, err := r.Call(context.Background(), name, json.RawMessage(`{}`), "mcp"); !errors.Is(err, tools.ErrUnknownTool) {
			t.Errorf("%s while disabled: %v", name, err)
		}
	}
	for _, tool := range tools.New(newService(t), true).List() {
		if contains(billTools, tool.Name) || contains(debtToolNames, tool.Name) {
			continue
		}
		wantWrite := contains([]string{"create_account", "create_category", "set_allowance", "record_expense", "record_income", "transfer", "void_transaction"}, tool.Name)
		if wantWrite != (tool.Risk == tools.Write) {
			t.Errorf("%s has risk %s", tool.Name, tool.Risk)
		}
	}
}

// Regression: Claude Code rejected tools/list because tools without required
// fields emitted "required": null. Every schema must be well formed.
func TestEveryInputSchemaIsWellFormed(t *testing.T) {
	for _, tool := range tools.New(newService(t), true).List() {
		var s map[string]json.RawMessage
		if err := json.Unmarshal(tool.Input, &s); err != nil {
			t.Fatalf("%s: %v", tool.Name, err)
		}
		if string(s["type"]) != `"object"` {
			t.Errorf("%s: type = %s", tool.Name, s["type"])
		}
		var props map[string]json.RawMessage
		if err := json.Unmarshal(s["properties"], &props); err != nil {
			t.Errorf("%s: properties must be an object, got %s", tool.Name, s["properties"])
		}
		if raw, ok := s["required"]; ok {
			var req []string
			if err := json.Unmarshal(raw, &req); err != nil || req == nil {
				t.Errorf("%s: required must be an array, got %s", tool.Name, raw)
			}
			for _, name := range req {
				if _, ok := props[name]; !ok {
					t.Errorf("%s: required field %q is not a property", tool.Name, name)
				}
			}
		}
	}
}

// R17.1: additive tools are allowed; existing names and inputs stay compatible.
func TestLegacyToolSchemas(t *testing.T) {
	b, err := os.ReadFile("testdata/tools-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var want []struct {
		Name  string          `json:"name"`
		Input json.RawMessage `json:"inputSchema"`
	}
	if err := json.Unmarshal(b, &want); err != nil {
		t.Fatal(err)
	}
	got := map[string]json.RawMessage{}
	for _, tool := range tools.New(newService(t), true).List() {
		got[tool.Name] = tool.Input
	}
	if len(want) != 12 {
		t.Fatalf("fixture has %d tools", len(want))
	}
	for _, tool := range want {
		var a, b any
		if err := json.Unmarshal(tool.Input, &a); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(got[tool.Name], &b); err != nil {
			t.Fatalf("missing %s: %v", tool.Name, err)
		}
		if !reflect.DeepEqual(a, b) {
			t.Errorf("legacy schema changed: %s", tool.Name)
		}
	}
}
