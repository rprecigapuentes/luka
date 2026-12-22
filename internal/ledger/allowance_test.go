package ledger_test

import (
	"testing"
	"time"

	"github.com/rprecigapuentes/luka/internal/ledger"
)

func rule(t *testing.T, amount, startsOn string) ledger.AllowanceRule {
	t.Helper()
	r, err := ledger.NewAllowanceRule(cop(t, amount), time.Tuesday, day(t, startsOn))
	if err != nil {
		t.Fatalf("NewAllowanceRule: %v", err)
	}
	return r
}

func food(t *testing.T, id, date, amount string) ledger.Transaction {
	t.Helper()
	tx, err := ledger.NewExpense(id, day(t, date), account(t, "nu", ledger.Savings, "0"), cop(t, amount), "food", "")
	if err != nil {
		t.Fatal(err)
	}
	return tx
}

func spendCategories(cat string) bool { return cat == "food" }

// R3.1: weeks run Tuesday to Monday.
func TestWeekRangeTuesdayToMonday(t *testing.T) {
	cases := []struct{ date, from, to string }{
		{"2026-12-22", "2026-12-22", "2026-12-28"}, // Tuesday
		{"2026-12-25", "2026-12-22", "2026-12-28"},
		{"2026-12-28", "2026-12-22", "2026-12-28"}, // Monday closes the week
		{"2026-12-29", "2026-12-29", "2027-01-04"}, // next Tuesday opens a new one
	}
	for _, c := range cases {
		from, to := ledger.WeekRange(day(t, c.date), time.Tuesday)
		if from.String() != c.from || to.String() != c.to {
			t.Errorf("WeekRange(%s) = %s..%s, want %s..%s", c.date, from, to, c.from, c.to)
		}
	}
}

func TestRuleMustStartOnItsWeekday(t *testing.T) {
	if _, err := ledger.NewAllowanceRule(cop(t, "250000"), time.Tuesday, day(t, "2026-12-23")); err == nil {
		t.Fatal("a Wednesday start for a Tuesday rule was accepted")
	}
	if _, err := ledger.NewAllowanceRule(cop(t, "0"), time.Tuesday, day(t, "2026-12-22")); err == nil {
		t.Fatal("zero allowance accepted")
	}
}

// R3.2
func TestAllowanceLeftAfterSpending(t *testing.T) {
	r := rule(t, "250000", "2026-12-22")
	txs := []ledger.Transaction{food(t, "a", "2026-12-23", "30000"), food(t, "b", "2026-12-24", "40000")}
	rep, err := ledger.Allowance(r, txs, spendCategories, day(t, "2026-12-25"))
	if err != nil {
		t.Fatal(err)
	}
	if rep.Spent.String() != "70000.00" || rep.Left.String() != "180000.00" || rep.Carried.String() != "0.00" {
		t.Fatalf("report = %+v", rep)
	}
	if rep.From.String() != "2026-12-22" || rep.To.String() != "2026-12-28" {
		t.Fatalf("week = %s..%s", rep.From, rep.To)
	}
}

// R3.3
func TestCategoriesOutsideAllowanceDoNotCount(t *testing.T) {
	r := rule(t, "250000", "2026-12-22")
	rent, _ := ledger.NewExpense("r", day(t, "2026-12-23"), account(t, "nu", ledger.Savings, "0"), cop(t, "900000"), "rent", "")
	rep, err := ledger.Allowance(r, []ledger.Transaction{rent, food(t, "a", "2026-12-23", "10000")}, spendCategories, day(t, "2026-12-24"))
	if err != nil {
		t.Fatal(err)
	}
	if rep.Spent.String() != "10000.00" || rep.Left.String() != "240000.00" {
		t.Fatalf("report = %+v", rep)
	}
}

func TestVoidedTransfersAndIncomeDoNotCount(t *testing.T) {
	r := rule(t, "250000", "2026-12-22")
	voided, _ := food(t, "v", "2026-12-23", "50000").Void("typo", time.Now())
	nu, card := account(t, "nu", ledger.Savings, "0"), account(t, "card", ledger.CreditCard, "0")
	xfer, _ := ledger.NewTransfer("x", day(t, "2026-12-23"), nu, card, cop(t, "20000"), "")
	inc, _ := ledger.NewIncome("i", day(t, "2026-12-23"), nu, cop(t, "20000"), "")
	rep, err := ledger.Allowance(r, []ledger.Transaction{voided, xfer, inc}, spendCategories, day(t, "2026-12-24"))
	if err != nil {
		t.Fatal(err)
	}
	if rep.Spent.String() != "0.00" || rep.Left.String() != "250000.00" {
		t.Fatalf("report = %+v", rep)
	}
}

// R3.4
func TestUnspentCarriesOverAndOverspendingIsSubtracted(t *testing.T) {
	r := rule(t, "250000", "2026-12-22")
	// Week 1 (12-22..12-28): spent 220000 -> 30000 unspent.
	under := []ledger.Transaction{food(t, "a", "2026-12-23", "220000")}
	rep, err := ledger.Allowance(r, under, spendCategories, day(t, "2026-12-29"))
	if err != nil {
		t.Fatal(err)
	}
	if rep.Carried.String() != "30000.00" || rep.Left.String() != "280000.00" {
		t.Fatalf("unspent: %+v", rep)
	}
	// Week 1: spent 280000 -> 30000 over.
	over := []ledger.Transaction{food(t, "a", "2026-12-23", "280000")}
	rep, err = ledger.Allowance(r, over, spendCategories, day(t, "2026-12-29"))
	if err != nil {
		t.Fatal(err)
	}
	if rep.Carried.String() != "-30000.00" || rep.Left.String() != "220000.00" {
		t.Fatalf("overspent: %+v", rep)
	}
}

func TestCarryOverAccumulatesAcrossSeveralWeeks(t *testing.T) {
	r := rule(t, "250000", "2026-12-22")
	// Week 1 spends 200000 (+50000), week 2 spends nothing (+250000) -> week 3 starts with 300000.
	txs := []ledger.Transaction{food(t, "a", "2026-12-23", "200000")}
	rep, err := ledger.Allowance(r, txs, spendCategories, day(t, "2027-01-06"))
	if err != nil {
		t.Fatal(err)
	}
	if rep.Carried.String() != "300000.00" || rep.Left.String() != "550000.00" {
		t.Fatalf("report = %+v", rep)
	}
}

func TestDateBeforeRuleIsAnError(t *testing.T) {
	r := rule(t, "250000", "2026-12-22")
	if _, err := ledger.Allowance(r, nil, spendCategories, day(t, "2026-12-21")); err == nil {
		t.Fatal("date before the rule accepted")
	}
}
