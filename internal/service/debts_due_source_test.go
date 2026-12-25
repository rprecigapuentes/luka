package service_test

import (
	"strings"
	"testing"

	"github.com/rprecigapuentes/luka/internal/service"
)

// DB-T6: the due source of debts for bills. These criteria are NOT yet in
// specs/debts/requirements.md; the ids below are the proposal (a new block
// R23.8 in "R23. Debt reports"):
//
//	R23.8   THE SYSTEM SHALL register, inside service.New, a due source named `debts` that returns every installment due in the requested window of every non-voided loan and card plan, paid or not, closed debts included, computed from the debt's own schedule and events, as an outflow in the debt's currency whose amount is the installment total (principal, interest, insurance and fee), with `ConfirmWith` `record_debt_payment`.  service: TestDebtsDueSourceInstallments (int)
//	R23.8b  THE SYSTEM SHALL NOT return items of informal debts or of voided debts.  service: TestDebtsDueSourceExcludesVoidedAndInformal (int)
//	R23.8c  THE SYSTEM SHALL mark an installment paid when the principal of the non-voided events of its debt reaches the cumulative scheduled principal through it (R21.14), so upcoming_payments drops it once a payment is recorded and shows it again when that payment is voided.  service: TestDebtsDueSourceMergedInUpcomingPayments (int)
//	R23.8d  commitments_summary SHALL count every installment of the month, paid, unpaid and of closed debts, per currency.  service: TestDebtsDueSourceInCommitmentsSummary (int)
//	R23.8e  IF the debts source fails THEN the views SHALL return the obligation items and name `debts` in `warnings`.  service: TestDebtsDueSourceFailureWarning (int)
//
// Assumed item fields (the bills design lists the fields, not their values):
// ID is "<debt id>:<due date>" (the same shape as an obligation's item id, and
// it carries the debt id record_debt_payment needs), Name is the debt's name,
// Payee is empty, Source is "debts", AutoDebit is false, LateFee is nil, Amount
// is the installment total in minor units, Direction is "outflow".
//
// Dates: the fixture clock reads 2026-12-22 in Bogotá. The car loan (loanIn)
// has 12 installments of 4760.46 (the last 4760.39) due on the 15th from
// 2026-01-15; the fixed loan (fixedLoanIn) has six of 3590.52 (the last
// 3590.50) due on the 10th from 2026-01-10; the card plan (f.plan) has six of
// 100000.00 due from 2027-01-31 clamped to month ends; the USD loan
// (usdLoanIn) has twelve of 100.00 USD due from 2026-01-31, clamped. All
// amounts come from french.json.

func wantItem(t *testing.T, what string, it service.DueItemView, debtID, name, due, amount, currency, status string) {
	t.Helper()
	if it.ItemID != debtID+":"+due || it.Name != name || it.Due != due || it.Amount != amount || it.Currency != currency ||
		it.Direction != "outflow" || it.Source != "debts" || it.AutoDebit || it.AmountKind != "fixed" || it.Status != status ||
		it.ObligationID != "" {
		t.Fatalf("%s = %+v, want item %s:%s %q due %s amount %s %s outflow from debts, status %q",
			what, it, debtID, due, name, due, amount, currency, status)
	}
}

// R23.8: every installment due in the window, paid or not, from the debt's own schedule.
func TestDebtsDueSourceInstallments(t *testing.T) {
	f := debtSetup(t)
	car := f.record(t, loanIn(k("car"))).Debt.ID
	fixed := f.record(t, fixedLoanIn(k("fixed"))).Debt.ID
	plan := f.plan(t)
	usd := f.record(t, usdLoanIn(k("usd"))).Debt.ID
	before := f.dumpTables(t)
	defer func() {
		t.Helper()
		if n := f.rows(t, "obligations") + f.rows(t, "obligation_payments"); n != 0 {
			t.Errorf("%d obligation rows after the views, want 0: debt installments are not copied", n)
		}
	}()

	// March: installment 3 of the fixed loan (principal, interest, insurance and fee), the car loan and the USD loan.
	mar := f.commitments(t, "2026-03")
	cop, us := mar.Currencies["COP"], mar.Currencies["USD"]
	if len(mar.Currencies) != 2 || len(cop.Items) != 2 || len(us.Items) != 1 {
		t.Fatalf("March currencies = %+v, want two COP items and one USD item", mar.Currencies)
	}
	wantItem(t, "fixed loan, March", cop.Items[0], fixed, "fixed loan", "2026-03-10", "3590.52", "COP", "overdue")
	wantItem(t, "car loan, March", cop.Items[1], car, "car loan", "2026-03-15", "4760.46", "COP", "overdue")
	wantItem(t, "usd loan, March", us.Items[0], usd, "usd loan", "2026-03-31", "100.00", "USD", "overdue")
	if cop.FixedCommitments != "8350.98" || cop.OutflowCount != 2 || us.FixedCommitments != "100.00" || us.OutflowCount != 1 {
		t.Fatalf("March totals = %+v and %+v", cop, us)
	}
	// Last installments absorb the rounding residual.
	jun := f.commitments(t, "2026-06").Currencies["COP"]
	wantItem(t, "fixed loan, last", jun.Items[0], fixed, "fixed loan", "2026-06-10", "3590.50", "COP", "overdue")
	wantItem(t, "car loan, June", jun.Items[1], car, "car loan", "2026-06-15", "4760.46", "COP", "overdue")
	dec := f.commitments(t, "2026-12")
	wantItem(t, "car loan, last", dec.Currencies["COP"].Items[0], car, "car loan", "2026-12-15", "4760.39", "COP", "overdue")
	wantItem(t, "usd loan, December", dec.Currencies["USD"].Items[0], usd, "usd loan", "2026-12-31", "100.00", "USD", "pending")
	// The card plan: month ends clamp.
	feb := f.commitments(t, "2027-02").Currencies["COP"]
	if len(feb.Items) != 1 {
		t.Fatalf("February 2027 items = %+v, want the card plan only", feb.Items)
	}
	wantItem(t, "card plan", feb.Items[0], plan, "laptop", "2027-02-28", "100000.00", "COP", "pending")
	// Nothing before the first or after the last installment.
	for _, month := range []string{"2025-12", "2027-12"} {
		if got := f.commitments(t, month).Currencies; len(got) != 0 {
			t.Errorf("month %s has items %+v, want none", month, got)
		}
	}

	// Unpaid and due by today: pending_confirmations names the tool and carries a question.
	pending := f.pending(t, nil).Items
	var dues []string
	for _, it := range pending {
		dues = append(dues, it.Due+" "+it.Name)
		if it.Source != "debts" || it.ConfirmWith != "record_debt_payment" || it.Question == "" || !strings.Contains(it.Question, it.Name) {
			t.Errorf("pending item %+v, want source debts, confirm_with record_debt_payment and a question naming the debt", it)
		}
		if !strings.HasPrefix(it.ItemID, car+":") && !strings.HasPrefix(it.ItemID, usd+":") {
			t.Errorf("pending item id %q names neither the car loan nor the usd loan", it.ItemID)
		}
	}
	want := "2026-10-31 usd loan,2026-11-15 car loan,2026-11-30 usd loan,2026-12-15 car loan"
	if got := strings.Join(dues, ","); got != want {
		t.Fatalf("pending items = %s, want %s (the last 60 days up to today)", got, want)
	}

	// The views write nothing at all.
	if after := f.dumpTables(t); after != before {
		t.Fatal("the views changed the database")
	}

	// A closed debt keeps its installments: the fixed loan paid in full in one payment.
	f.payParts(t, fixed, "20000.00", "")
	closed := f.commitments(t, "2026-03").Currencies["COP"]
	if len(closed.Items) != 2 || closed.OutflowCount != 2 || closed.FixedCommitments != "8350.98" {
		t.Fatalf("March after closing the fixed loan = %+v, want both installments still counted", closed)
	}
	wantItem(t, "closed fixed loan, March", closed.Items[0], fixed, "fixed loan", "2026-03-10", "3590.52", "COP", "paid")
	wantItem(t, "car loan, March, still unpaid", closed.Items[1], car, "car loan", "2026-03-15", "4760.46", "COP", "overdue")
}

// R23.8b: informal and voided debts report nothing.
func TestDebtsDueSourceExcludesVoidedAndInformal(t *testing.T) {
	f := debtSetup(t)
	voidedLoan := f.record(t, loanIn(k("a"))).Debt.ID
	fixed := f.record(t, fixedLoanIn(k("b"))).Debt.ID
	voidedPlan := f.plan(t)
	f.record(t, informalWith(k("ana"), "Ana", "owed_to_me", "100000.00"))
	f.record(t, informalWith(k("bob"), "Bob", "i_owe", "30000.00"))
	f.voidRec(t, "debt", voidedLoan)
	f.voidRec(t, "debt", voidedPlan)

	// The voided car loan and card plan are gone; the fixed loan stays.
	mar := f.commitments(t, "2026-03").Currencies["COP"]
	if len(mar.Items) != 1 || mar.OutflowCount != 1 {
		t.Fatalf("March = %+v, want the fixed loan only", mar)
	}
	wantItem(t, "fixed loan", mar.Items[0], fixed, "fixed loan", "2026-03-10", "3590.52", "COP", "overdue")
	for _, month := range []string{"2026-12", "2027-02"} {
		if got := f.commitments(t, month).Currencies; len(got) != 0 {
			t.Errorf("month %s = %+v, want nothing: voided debts and informal debts have no installments", month, got)
		}
	}
	// Nor in the pending or upcoming lists: only the fixed loan's installments could appear, and it ended in June.
	if p := f.pending(t, nil); len(p.Items) != 0 || len(p.Warnings) != 0 {
		t.Fatalf("pending = %+v, want nothing", p)
	}
	if u := f.upcoming(t, 90, nil); len(u.Overdue)+len(u.DueToday)+len(u.Upcoming) != 0 || len(u.Warnings) != 0 {
		t.Fatalf("upcoming = %+v, want nothing", u)
	}

	// Voiding a payment (not the debt) leaves the debt's installments in place.
	pay := f.payParts(t, fixed, "3170.52", "400.00")
	f.voidRec(t, "debt_event", pay.Event.ID)
	if again := f.commitments(t, "2026-03").Currencies["COP"]; len(again.Items) != 1 {
		t.Fatalf("March after voiding a payment = %+v", again)
	}
}

// R23.8c: upcoming_payments merges the installments with the obligations and
// keeps the unpaid ones; recording a payment makes the installment paid.
func TestDebtsDueSourceMergedInUpcomingPayments(t *testing.T) {
	f := debtSetup(t)
	car := f.record(t, loanIn(k("car"))).Debt.ID
	plan := f.plan(t)
	f.oneOffBill(t, "rent", "2026-12-30", "100000", nil)

	res := f.upcoming(t, 60, nil)
	if len(res.Warnings) != 0 {
		t.Fatalf("warnings = %v", res.Warnings)
	}
	// Overdue within 60 days: installments 11 and 12 of the car loan; the plan is after the rent.
	if len(res.Overdue) != 2 || len(res.DueToday) != 0 || len(res.Upcoming) != 2 {
		t.Fatalf("sections = overdue %+v, today %+v, upcoming %+v", res.Overdue, res.DueToday, res.Upcoming)
	}
	wantItem(t, "overdue 1", withoutStatus(res.Overdue[0]), car, "car loan", "2026-11-15", "4760.46", "COP", "")
	wantItem(t, "overdue 2", withoutStatus(res.Overdue[1]), car, "car loan", "2026-12-15", "4760.39", "COP", "")
	if res.Overdue[0].DaysOverdue != 37 || res.Overdue[1].DaysOverdue != 7 {
		t.Fatalf("days overdue = %d and %d, want 37 and 7", res.Overdue[0].DaysOverdue, res.Overdue[1].DaysOverdue)
	}
	if rent := res.Upcoming[0]; rent.Name != "rent" || rent.Source != service.ObligationsSource || rent.Due != "2026-12-30" {
		t.Fatalf("first upcoming = %+v, want the rent obligation", rent)
	}
	wantItem(t, "upcoming plan", withoutStatus(res.Upcoming[1]), plan, "laptop", "2027-01-31", "100000.00", "COP", "")
	wantDirTotals(t, "overdue totals", res.Totals.Overdue, "COP", "9520.85", "0.00")
	wantDirTotals(t, "upcoming totals", res.Totals.Upcoming, "COP", "200000.00", "0.00")

	// Installments 1 to 11 are covered by 45338.05 of principal (50000.00 - 4661.95): they were due before, so only 12 stays.
	f.payParts(t, car, "45338.05", "")
	res = f.upcoming(t, 60, nil)
	if got := dueDates(res.Overdue); len(got) != 1 || got[0] != "2026-12-15" {
		t.Fatalf("overdue after paying 11 installments = %v, want only 2026-12-15", got)
	}
	wantDirTotals(t, "overdue totals after the payment", res.Totals.Overdue, "COP", "4760.39", "0.00")
	wantNames(t, "upcoming after the payment", res.Upcoming, "rent", "laptop")

	// Interest alone pays no installment (R21.14 counts principal).
	f.payParts(t, car, "", "100.00")
	if got := dueDates(f.upcoming(t, 60, nil).Overdue); len(got) != 1 {
		t.Fatalf("overdue after paying interest only = %v, want installment 12 still there", got)
	}

	// The rest of the principal closes the debt: nothing of it is listed.
	last := f.payParts(t, car, "4661.95", "")
	res = f.upcoming(t, 60, nil)
	if len(res.Overdue) != 0 {
		t.Fatalf("overdue after closing the loan = %+v", res.Overdue)
	}
	wantNames(t, "upcoming after closing", res.Upcoming, "rent", "laptop")
	// Voiding the closing payment reopens it: installment 12 is unpaid again.
	f.voidRec(t, "debt_event", last.Event.ID)
	if got := dueDates(f.upcoming(t, 60, nil).Overdue); len(got) != 1 || got[0] != "2026-12-15" {
		t.Fatalf("overdue after voiding the closing payment = %v, want installment 12 back", got)
	}
}

func withoutStatus(it service.DueItemView) service.DueItemView {
	it.Status = ""
	it.DaysOverdue = 0
	return it
}

// R23.8d: commitments_summary counts every installment of the month, paid or not, closed debts included.
func TestDebtsDueSourceInCommitmentsSummary(t *testing.T) {
	f := debtSetup(t)
	car := f.record(t, loanIn(k("car"))).Debt.ID
	f.bill(t, nil) // internet, 90000.00 on the 15th from 2026-12-01
	f.salary(t)    // 4500000.00 on the 15th from 2026-12-01

	dec := f.commitments(t, "2026-12").Currencies["COP"]
	if dec.OutflowCount != 2 || dec.InflowCount != 1 || dec.FixedCommitments != "94760.39" || dec.FixedIncome != "4500000.00" || dec.Difference != "4405239.61" {
		t.Fatalf("December = %+v, want 90000.00 + 4760.39 of commitments", dec)
	}
	wantItem(t, "car loan in December", dec.Items[0], car, "car loan", "2026-12-15", "4760.39", "COP", "overdue")

	f.payParts(t, car, "45338.05", "") // installments 1 to 11
	nov := f.commitments(t, "2026-11").Currencies["COP"]
	if nov.OutflowCount != 1 || nov.FixedCommitments != "4760.46" || len(nov.Items) != 1 {
		t.Fatalf("November = %+v, want its paid installment counted", nov)
	}
	wantItem(t, "paid installment in November", nov.Items[0], car, "car loan", "2026-11-15", "4760.46", "COP", "paid")
	dec = f.commitments(t, "2026-12").Currencies["COP"]
	if dec.OutflowCount != 2 || dec.FixedCommitments != "94760.39" {
		t.Fatalf("December after the payment = %+v, want the unpaid installment counted", dec)
	}
	wantItem(t, "unpaid installment in December", dec.Items[0], car, "car loan", "2026-12-15", "4760.39", "COP", "overdue")

	// Closed: the last installment is paid and still counted.
	f.payParts(t, car, "4661.95", "")
	dec = f.commitments(t, "2026-12").Currencies["COP"]
	if dec.OutflowCount != 2 || dec.FixedCommitments != "94760.39" || dec.Difference != "4405239.61" {
		t.Fatalf("December after closing the loan = %+v, want the closed loan still counted", dec)
	}
	wantItem(t, "paid installment of a closed loan", dec.Items[0], car, "car loan", "2026-12-15", "4760.39", "COP", "paid")
	if jan := f.commitments(t, "2026-01").Currencies["COP"]; jan.OutflowCount != 1 || jan.Items[0].Status != "paid" || jan.FixedCommitments != "4760.46" {
		t.Fatalf("January = %+v, want the first installment of the closed loan, paid", jan)
	}
}

// R23.8e: a failing debts source does not fail the views; it is named in the warnings.
func TestDebtsDueSourceFailureWarning(t *testing.T) {
	f := debtSetup(t)
	car := f.record(t, loanIn(k("car"))).Debt.ID
	f.oneOffBill(t, "rent", "2026-12-26", "100000", nil)
	f.oneOffBill(t, "old rent", "2026-12-20", "100000", nil)
	// A stored rate the schedule cannot be computed from: the source fails.
	if _, err := f.raw(t).Exec(`UPDATE debts SET rate = 'broken' WHERE id = ?`, car); err != nil {
		t.Fatal(err)
	}

	res := f.upcoming(t, 10, nil)
	wantNames(t, "upcoming", res.Upcoming, "rent")
	wantNames(t, "overdue", res.Overdue, "old rent")
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "debts") {
		t.Fatalf("warnings = %v, want one naming the failed source debts", res.Warnings)
	}
	p := f.pending(t, nil)
	wantNames(t, "pending", p.Items, "old rent")
	if len(p.Warnings) != 1 || !strings.Contains(p.Warnings[0], "debts") {
		t.Fatalf("pending warnings = %v", p.Warnings)
	}
	c := f.commitments(t, "2026-12")
	if len(c.Warnings) != 1 || !strings.Contains(c.Warnings[0], "debts") || c.Currencies["COP"].OutflowCount != 2 {
		t.Fatalf("commitments warnings = %v, COP = %+v", c.Warnings, c.Currencies["COP"])
	}

	// Repaired, the source answers again without any memory of the failure.
	if _, err := f.raw(t).Exec(`UPDATE debts SET rate = '28.5' WHERE id = ?`, car); err != nil {
		t.Fatal(err)
	}
	res = f.upcoming(t, 10, nil)
	if len(res.Warnings) != 0 || len(res.Overdue) != 3 {
		t.Fatalf("after the repair: warnings %v, overdue %+v, want no warnings and the two late installments", res.Warnings, res.Overdue)
	}
}
