package mcpserver_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rprecigapuentes/luka/internal/mcpserver"
	"github.com/rprecigapuentes/luka/internal/service"
	"github.com/rprecigapuentes/luka/internal/store"
	"github.com/rprecigapuentes/luka/internal/tools"
)

func connect(t *testing.T, allowWrite bool) *mcp.ClientSession {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	db, err := store.Open(filepath.Join(t.TempDir(), "luka.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	svc := service.New(db, service.WithClock(func() time.Time { return time.Date(2026, 12, 22, 15, 0, 0, 0, time.UTC) }))
	if _, err := svc.CreateAccount(ctx, service.AccountInput{ID: "nu", Name: "Nu", Kind: "savings", Currency: "COP", Opening: "200000", OpeningDate: "2026-12-01"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.CreateCategory(ctx, service.CategoryInput{ID: "food", Name: "Food", InAllowance: true}); err != nil {
		t.Fatal(err)
	}
	srv := mcpserver.New(tools.New(svc, allowWrite), "test")
	ct, st := mcp.NewInMemoryTransports()
	go func() { _ = srv.Run(ctx, st) }()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func listNames(t *testing.T, cs *mcp.ClientSession) []string {
	t.Helper()
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, tool := range res.Tools {
		out = append(out, tool.Name)
	}
	sort.Strings(out)
	return out
}

var billWrites = []string{"record_obligation", "update_obligation", "mark_obligation_paid", "void_obligation_payment"}
var billReads = []string{"upcoming_payments", "commitments_summary", "pending_confirmations"}

func isBill(name string) bool {
	for _, n := range append(append([]string{}, billWrites...), billReads...) {
		if n == name {
			return true
		}
	}
	return false
}

// legacyNames is the tool list without the bill tools and the debt tools: the original twelve
// tests look only at it, so they pass before and after BL-T7.
func legacyNames(t *testing.T, cs *mcp.ClientSession) []string {
	t.Helper()
	var out []string
	for _, n := range listNames(t, cs) {
		if !isBill(n) && n != "record_debt" && n != "record_debt_payment" && n != "void_record" && n != "debts_summary" {
			out = append(out, n)
		}
	}
	return out
}

var readTools = map[string]bool{"balances": true, "list_transactions": true, "week_allowance": true, "list_accounts": true, "list_categories": true}

// R4.1, R4.6-R4.10
func TestServerExposesTheSevenTools(t *testing.T) {
	cs := connect(t, true)
	got := legacyNames(t, cs)
	want := []string{"balances", "create_account", "create_category", "list_accounts", "list_categories", "list_transactions", "record_expense", "record_income", "set_allowance", "transfer", "void_transaction", "week_allowance"}
	if len(got) != 12 {
		t.Fatalf("tools = %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("tools = %v, want %v", got, want)
		}
	}
	res, _ := cs.ListTools(context.Background(), nil)
	for _, tool := range res.Tools {
		if isBill(tool.Name) || tool.Name == "debts_summary" {
			continue
		}
		if tool.InputSchema == nil || tool.Description == "" || tool.Annotations == nil {
			t.Errorf("%s lacks schema, description or annotations", tool.Name)
		}
		if tool.Annotations.ReadOnlyHint != readTools[tool.Name] {
			t.Errorf("%s: wrong readOnlyHint", tool.Name)
		}
	}
}

// R4.2
func TestReadOnlyServerHidesAndRejectsWriteTools(t *testing.T) {
	cs := connect(t, false)
	if got := legacyNames(t, cs); len(got) != 5 {
		t.Fatalf("read-only tools = %v", got)
	}
	_, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "record_expense",
		Arguments: map[string]any{"amount": "1", "account": "nu", "category": "food", "idempotency_key": "k"}})
	if err == nil {
		t.Fatal("write tool accepted while disabled")
	}
}

func call(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return res
}

func structured(t *testing.T, res *mcp.CallToolResult) map[string]any {
	t.Helper()
	b, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("structured content %s: %v", b, err)
	}
	return m
}

// R4.3 over the wire, and the money rule: amounts are strings.
func TestWriteThenBalancesOverMCP(t *testing.T) {
	cs := connect(t, true)
	res := call(t, cs, "record_expense", map[string]any{"amount": "50000", "account": "nu", "category": "food", "description": "lunch", "idempotency_key": "k1"})
	if res.IsError {
		t.Fatalf("error result: %+v", res.Content)
	}
	m := structured(t, res)
	if m["balances"].(map[string]any)["nu"] != "150000.00" {
		t.Fatalf("result = %v", m)
	}
	if len(res.Content) == 0 {
		t.Fatal("no text content for clients that ignore structured output")
	}
	b := structured(t, call(t, cs, "balances", nil))
	if b["totals"].(map[string]any)["COP"].(map[string]any)["net_worth"] != "150000.00" {
		t.Fatalf("balances = %v", b)
	}
}

// R4.4 over the wire.
func TestInvalidInputComesBackAsStructuredToolError(t *testing.T) {
	cs := connect(t, true)
	res := call(t, cs, "record_expense", map[string]any{"amount": "10.001", "account": "nu", "category": "food", "idempotency_key": "k1"})
	if !res.IsError {
		t.Fatal("IsError = false for invalid input")
	}
	m := structured(t, res)["error"].(map[string]any)
	if m["code"] != "invalid_input" || m["field"] != "amount" || m["message"] == "" {
		t.Fatalf("error = %v", m)
	}
	list := structured(t, call(t, cs, "list_transactions", nil))
	if len(list["transactions"].([]any)) != 0 {
		t.Fatalf("invalid call wrote: %v", list)
	}
}

// R4.5: the session negotiates the 2026-07-28 revision.
func TestNegotiatesProtocolRevision(t *testing.T) {
	cs := connect(t, false)
	if v := cs.InitializeResult().ProtocolVersion; v != "2026-07-28" {
		t.Fatalf("protocol version = %q, want 2026-07-28", v)
	}
}

// R4.6-R4.10 over the wire: set a fresh database up from nothing.
func TestSetupToolsOverMCP(t *testing.T) {
	cs := connect(t, true)
	acc := call(t, cs, "create_account", map[string]any{"id": "card", "name": "Card", "kind": "credit_card", "currency": "COP", "opening": "-80000", "opening_date": "2026-12-01"})
	if acc.IsError || structured(t, acc)["id"] != "card" {
		t.Fatalf("create_account: %+v", acc)
	}
	if res := call(t, cs, "create_account", map[string]any{"id": "card", "name": "Again", "kind": "cash", "currency": "COP", "opening": "0"}); !res.IsError ||
		structured(t, res)["error"].(map[string]any)["code"] != "conflict" {
		t.Fatalf("duplicate account: %+v", res)
	}
	cat := call(t, cs, "create_category", map[string]any{"id": "rent", "name": "Rent", "in_allowance": false})
	if cat.IsError || structured(t, cat)["in_allowance"] != false {
		t.Fatalf("create_category: %+v", cat)
	}
	al := call(t, cs, "set_allowance", map[string]any{"amount": "250000", "currency": "COP", "week_start_day": "tuesday", "starts_on": "2026-12-22"})
	if al.IsError || structured(t, al)["allowance"] != "250000.00" {
		t.Fatalf("set_allowance: %+v", al)
	}
	accs := structured(t, call(t, cs, "list_accounts", nil))["accounts"].([]any)
	if len(accs) != 2 {
		t.Fatalf("list_accounts = %v", accs)
	}
	first := accs[1].(map[string]any)
	if first["id"] != "card" || first["opening"] != "-80000.00" {
		t.Fatalf("account row = %v", first)
	}
	cats := structured(t, call(t, cs, "list_categories", nil))["categories"].([]any)
	if len(cats) != 2 {
		t.Fatalf("list_categories = %v", cats)
	}
}

func TestSetupToolsRejectBadInputByField(t *testing.T) {
	cs := connect(t, true)
	res := call(t, cs, "create_account", map[string]any{"id": "x", "name": "X", "kind": "piggy", "currency": "COP", "opening": "0"})
	if !res.IsError || structured(t, res)["error"].(map[string]any)["field"] != "kind" {
		t.Fatalf("bad kind: %+v", structured(t, res))
	}
	res = call(t, cs, "set_allowance", map[string]any{"amount": "1", "currency": "COP", "week_start_day": "someday"})
	if !res.IsError || structured(t, res)["error"].(map[string]any)["field"] != "week_start_day" {
		t.Fatalf("bad weekday: %+v", structured(t, res))
	}
}

// Regression: the tools/list a client receives must carry no null where the
// MCP schema wants an array or object (Claude Code rejected "required": null).
func TestListedSchemasHaveNoNulls(t *testing.T) {
	cs := connect(t, true)
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range res.Tools {
		b, _ := json.Marshal(tool.InputSchema)
		var s map[string]any
		if err := json.Unmarshal(b, &s); err != nil {
			t.Fatal(err)
		}
		for k, v := range s {
			if v == nil {
				t.Errorf("%s: inputSchema.%s is null", tool.Name, k)
			}
		}
		if req, ok := s["required"]; ok {
			if _, isArr := req.([]any); !isArr {
				t.Errorf("%s: required = %v", tool.Name, req)
			}
		}
	}
}
