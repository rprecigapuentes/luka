package mcpserver_test

import (
	"context"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func has(list []string, name string) bool {
	for _, n := range list {
		if n == name {
			return true
		}
	}
	return false
}

func instructions(t *testing.T, allowWrite bool) string {
	t.Helper()
	return connect(t, allowWrite).InitializeResult().Instructions
}

// R31.3: with writes disabled the four write tools are not listed; the reads are.
func TestReadOnlyHidesBillWrites(t *testing.T) {
	got := listNames(t, connect(t, false))
	for _, n := range billWrites {
		if has(got, n) {
			t.Errorf("%s listed while writes are disabled", n)
		}
	}
	for _, n := range billReads {
		if !has(got, n) {
			t.Errorf("%s missing from the read-only list", n)
		}
	}
	// With writes enabled all seven exist and the hints match the risk.
	cs := connect(t, true)
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, tool := range res.Tools {
		if !isBill(tool.Name) {
			continue
		}
		seen++
		if tool.Annotations == nil || tool.Annotations.ReadOnlyHint != has(billReads, tool.Name) {
			t.Errorf("%s: wrong readOnlyHint", tool.Name)
		}
		if tool.InputSchema == nil || tool.Description == "" {
			t.Errorf("%s lacks schema or description", tool.Name)
		}
	}
	if seen != 7 {
		t.Errorf("%d bill tools listed with writes enabled, want 7", seen)
	}
}

// R31.3b: a direct call to a write tool is rejected and writes nothing.
func TestReadOnlyRejectsBillCalls(t *testing.T) {
	cs := connect(t, false)
	calls := map[string]map[string]any{
		"record_obligation":       {"name": "internet", "amount": "90000", "currency": "COP", "frequency": "monthly", "due_day": 15, "idempotency_key": "k1"},
		"update_obligation":       {"id": "x", "notes": "n", "idempotency_key": "k2"},
		"mark_obligation_paid":    {"obligation_id": "x", "due_date": "2026-12-15", "idempotency_key": "k3"},
		"void_obligation_payment": {"obligation_id": "x", "due_date": "2026-12-15", "reason": "r", "idempotency_key": "k4"},
	}
	for _, name := range billWrites {
		if _, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: calls[name]}); err == nil {
			t.Errorf("%s accepted while writes are disabled", name)
		}
	}
	// The reads still work and show nothing was written.
	res := call(t, cs, "pending_confirmations", map[string]any{})
	if res.IsError || len(structured(t, res)["items"].([]any)) != 0 {
		t.Fatalf("pending_confirmations = %+v", res)
	}
}

// R31.10
func TestInstructionsAskPendingConfirmations(t *testing.T) {
	for _, allow := range []bool{true, false} {
		in := strings.ToLower(instructions(t, allow))
		for _, want := range []string{"pending_confirmations", "start of a conversation", "paid"} {
			if !strings.Contains(in, want) {
				t.Errorf("allowWrite=%v: instructions lack %q:\n%s", allow, want, in)
			}
		}
	}
}

// R31.11
func TestInstructionsExplainYesNo(t *testing.T) {
	in := strings.ToLower(instructions(t, true))
	anyOf := func(opts ...string) bool {
		for _, o := range opts {
			if strings.Contains(in, o) {
				return true
			}
		}
		return false
	}
	for _, want := range []string{"confirm_with", "mark_obligation_paid", "variable", "amount", "account", "pending"} {
		if !strings.Contains(in, want) {
			t.Errorf("instructions lack %q:\n%s", want, in)
		}
	}
	if !anyOf(`"yes"`, "a yes", "answers yes", "says yes", "if yes", "if the owner says yes") {
		t.Errorf("instructions do not say what a yes does:\n%s", in)
	}
	if !anyOf(`"no"`, "a no", "answers no", "says no", "if no", "if the owner says no") {
		t.Errorf("instructions do not say what a no does:\n%s", in)
	}
	// Items confirmed with another tool (a debt installment) use the tool named in confirm_with.
	if !anyOf("other tool", "tool named in confirm_with", "tool named by confirm_with", "tool in confirm_with", "other items") {
		t.Errorf("instructions do not say other items use the tool named in confirm_with:\n%s", in)
	}
}

// R31.12: the guidance that existed before BL-T7 stays word for word.
func TestInstructionsKeepExistingText(t *testing.T) {
	in := instructions(t, true)
	for _, want := range []string{
		"Luka keeps the owner's personal finances. Every figure comes from a tool: never add or estimate amounts yourself.",
		"Amounts are decimal strings. Writes need a unique idempotency_key; reuse it when retrying.",
	} {
		if !strings.Contains(in, want) {
			t.Errorf("instructions lost %q:\n%s", want, in)
		}
	}
}
