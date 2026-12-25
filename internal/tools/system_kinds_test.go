package tools_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/rprecigapuentes/luka/internal/ledger"
	"github.com/rprecigapuentes/luka/internal/money"
	"github.com/rprecigapuentes/luka/internal/tools"
)

// R19.11: receivable and payable are system-managed. The ledger accepts them
// (so debts can create them), but create_account rejects them naming `kind`
// and writes nothing; its input schema does not offer them either.
func TestCreateAccountRejectsSystemKinds(t *testing.T) {
	// Control: the rejection is a rule of the tool, not of the ledger.
	opening, err := money.Parse("0", money.COP)
	if err != nil {
		t.Fatal(err)
	}
	date, err := ledger.ParseDate("2026-12-01")
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []ledger.AccountKind{ledger.Receivable, ledger.Payable} {
		if _, err := ledger.NewAccount("sys", "System", kind, opening, date); err != nil {
			t.Fatalf("ledger.NewAccount rejects the system-managed kind %q: %v", kind, err)
		}
	}

	svc := newService(t)
	r := tools.New(svc, true)
	ctx := context.Background()
	before, err := svc.ListAccounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"receivable", "payable"} {
		t.Run(kind, func(t *testing.T) {
			args := json.RawMessage(`{"id":"sys-` + kind + `","name":"Sys","kind":"` + kind + `","currency":"COP","opening":"0","opening_date":"2026-12-01"}`)
			_, err := r.Call(ctx, "create_account", args, "mcp")
			if err == nil {
				t.Fatal("system-managed kind accepted")
			}
			e := tools.Describe(err)
			if e.Field != "kind" {
				t.Errorf("Describe = %+v, want the field `kind`", e)
			}
			if e.Code != "invalid_input" && e.Code != "invalid_argument" {
				t.Errorf("code = %q, want an invalid-input code", e.Code)
			}
			if !strings.Contains(strings.ToLower(e.Message), "system-managed") {
				t.Errorf("message %q does not say the kind is system-managed", e.Message)
			}
		})
	}
	after, err := svc.ListAccounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) {
		t.Fatalf("a rejected create_account left %d accounts, had %d", len(after), len(before))
	}

	// The four ordinary kinds still work, and the schema offers only them.
	for _, kind := range []string{"savings", "cash", "credit_card", "loan"} {
		args := json.RawMessage(`{"id":"ok-` + kind + `","name":"Ok","kind":"` + kind + `","currency":"COP","opening":"0","opening_date":"2026-12-01"}`)
		if _, err := r.Call(ctx, "create_account", args, "mcp"); err != nil {
			t.Errorf("kind %s rejected: %v", kind, err)
		}
	}
	for _, tool := range r.List() {
		if tool.Name != "create_account" {
			continue
		}
		if s := string(tool.Input); strings.Contains(s, "receivable") || strings.Contains(s, "payable") {
			t.Errorf("create_account schema offers a system-managed kind: %s", s)
		}
	}
}
