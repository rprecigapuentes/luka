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

// R4.1
func TestServerExposesTheSevenTools(t *testing.T) {
	cs := connect(t, true)
	got := listNames(t, cs)
	want := []string{"balances", "list_transactions", "record_expense", "record_income", "transfer", "void_transaction", "week_allowance"}
	if len(got) != 7 {
		t.Fatalf("tools = %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("tools = %v, want %v", got, want)
		}
	}
	res, _ := cs.ListTools(context.Background(), nil)
	for _, tool := range res.Tools {
		if tool.InputSchema == nil || tool.Description == "" || tool.Annotations == nil {
			t.Errorf("%s lacks schema, description or annotations", tool.Name)
		}
		if tool.Annotations.ReadOnlyHint != (tool.Name == "balances" || tool.Name == "list_transactions" || tool.Name == "week_allowance") {
			t.Errorf("%s: wrong readOnlyHint", tool.Name)
		}
	}
}

// R4.2
func TestReadOnlyServerHidesAndRejectsWriteTools(t *testing.T) {
	cs := connect(t, false)
	if got := listNames(t, cs); len(got) != 3 {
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
