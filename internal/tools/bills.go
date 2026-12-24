package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/rprecigapuentes/luka/internal/service"
)

const (
	billDateDoc = "YYYY-MM-DD."
	billAmtDoc  = "Decimal string with at most two decimals, e.g. \"90000.00\". Never a JSON number."
	billKeyDoc  = "Unique key for this operation; retrying with the same key returns the first result instead of writing twice."
	clearDoc    = " Send an empty string to clear it."
)

func intProp(name, desc string, min, max int) string {
	return fmt.Sprintf(`%q:{"type":"integer","minimum":%d,"maximum":%d,"description":%s}`, name, min, max, jsonStr(desc))
}

func jsonStr(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func enumProp(name, desc string, values ...string) string {
	b, _ := json.Marshal(values)
	return fmt.Sprintf(`%q:{"type":"string","enum":%s,"description":%s}`, name, b, jsonStr(desc))
}

func boolProp(name, desc string) string {
	return fmt.Sprintf(`%q:{"type":"boolean","description":%s}`, name, jsonStr(desc))
}

// obligationProps are the properties record_obligation and update_obligation
// share; clear adds the "send an empty string to clear" hint of an update.
func obligationProps(update bool) []string {
	c := func(d string) string {
		if update {
			return d + clearDoc
		}
		return d
	}
	return []string{
		enumProp("direction", "Whether money leaves or arrives. outflow (default) is a bill or payment you make; inflow is recurring income, e.g. \"my salary is 4,500,000 on the 30th\" is name \"salary\", amount \"4500000\", direction inflow, monthly, due_day 30. Nothing is paid or received automatically.", "outflow", "inflow"),
		prop("name", "Short name, e.g. \"internet\"."),
		prop("payee", c("Who is paid or who pays, optional.")),
		enumProp("amount_kind", "fixed (default) when the amount is always the same, variable when it changes each time (amount is then the typical value).", "fixed", "variable"),
		prop("amount", billAmtDoc+" The expected amount, or the typical one for a variable obligation."),
		prop("amount_min", c("Lowest usual amount of a variable obligation. "+billAmtDoc)),
		prop("amount_max", c("Highest usual amount of a variable obligation. "+billAmtDoc)),
		enumProp("currency", "Currency of the amount; it must match the account's when an account is given.", "COP", "USD", "EUR"),
		prop("account", c("Account id that pays or receives it by default.")),
		prop("category", c("Category id for the expense; not allowed on an inflow.")),
		enumProp("frequency", "How often it repeats; leave out for a one-off.", "weekly", "monthly", "yearly"),
		intProp("interval", "Every N periods, 1 to 60; default 1.", 1, 60),
		intProp("due_day", "Day of the month, 1 to 31 (monthly and yearly).", 1, 31),
		intProp("due_month", "Month of the year, 1 to 12 (yearly).", 1, 12),
		intProp("due_weekday", "Day of the week, 0 = Sunday to 6 = Saturday (weekly).", 0, 6),
		enumProp("weekend_rule", "What to do when the due date falls on a weekend: none (default), previous (the Friday) or next (the Monday).", "none", "previous", "next"),
		prop("due_on", "Date of a one-off obligation, "+billDateDoc),
		prop("starts_on", "First day it can fall due, "+billDateDoc+" Defaults to today in America/Bogota."),
		prop("ends_on", c("Last day it can fall due, "+billDateDoc)),
		boolProp("auto_debit", "True when the bank charges it by itself. Luka still waits for your confirmation."),
		prop("late_fee", c("Fee for paying late. "+billAmtDoc)),
		prop("notes", c("Free text note.")),
		prop("idempotency_key", billKeyDoc),
	}
}

func billTools(svc *service.Service) []Tool {
	updateProps := append([]string{prop("id", "Obligation id, from record_obligation or upcoming_payments.")}, obligationProps(true)...)
	recordProps := append([]string{enumProp("kind", "recurring (default when a frequency is given) or one_off (a single payment on due_on).", "recurring", "one_off")}, obligationProps(false)...)

	return []Tool{
		{
			Name:        "record_obligation",
			Description: "Record a bill, debt payment or recurring income so Luka can remind you. Say it in plain words, for example: my internet bill is 90,000 a month on the 15th becomes name \"internet\", amount \"90000\", frequency \"monthly\", due_day 15, currency \"COP\". Nothing is deducted automatically; confirm each payment with mark_obligation_paid. Returns the obligation.",
			Risk:        Write,
			Input:       schema([]string{"name", "amount", "currency", "idempotency_key"}, strings.Join(recordProps, ",")),
			handler: handleWrite(func(in *service.ObligationInput, s string) { in.Source = s },
				func(ctx context.Context, in service.ObligationInput) (any, error) {
					return svc.RecordObligation(ctx, in)
				}),
		},
		{
			Name:        "update_obligation",
			Description: "Change an obligation: only the fields you send change, for example a new amount after a price rise. The kind cannot change, and the schedule cannot change once a payment exists. Returns the obligation.",
			Risk:        Write,
			Input:       schema([]string{"id", "idempotency_key"}, strings.Join(updateProps, ",")),
			handler: handleWrite(func(in *service.UpdateObligationInput, s string) { in.Source = s },
				func(ctx context.Context, in service.UpdateObligationInput) (any, error) {
					return svc.UpdateObligation(ctx, in)
				}),
		},
		{
			Name:        "mark_obligation_paid",
			Description: "Confirm that one occurrence was paid (or, for an inflow, received), for example after the owner says yes to did you pay your internet bill. It writes the expense (income for an inflow) unless transaction_id links an existing one, or skip records it as skipped. For a variable bill send the actual amount. Returns the payment and the transaction.",
			Risk:        Write,
			Input: schema([]string{"obligation_id", "due_date", "idempotency_key"}, strings.Join([]string{
				prop("obligation_id", "Obligation id."),
				prop("due_date", "Due date of the occurrence, "+billDateDoc+" As shown by pending_confirmations or upcoming_payments."),
				prop("transaction_id", "Link an existing transaction instead of creating one."),
				prop("account", "Account id; defaults to the obligation's account."),
				prop("amount", "Actual amount paid. "+billAmtDoc+" Required for a variable obligation; defaults to the fixed amount."),
				prop("category", "Category id for the created expense; defaults to the obligation's."),
				prop("paid_on", "Date it was paid, "+billDateDoc+" Defaults to today in America/Bogota."),
				boolProp("skip", "True to record the occurrence as skipped: no transaction is written."),
				prop("idempotency_key", billKeyDoc)}, ",")),
			handler: handleWrite(func(in *service.MarkPaidInput, s string) { in.Source = s },
				func(ctx context.Context, in service.MarkPaidInput) (any, error) {
					return svc.MarkObligationPaid(ctx, in)
				}),
		},
		{
			Name:        "void_obligation_payment",
			Description: "Undo the payment of one occurrence, for example one confirmed by mistake: the transaction it created is voided and the occurrence is pending again. Returns the payment.",
			Risk:        Write,
			Input: schema([]string{"obligation_id", "due_date", "reason", "idempotency_key"}, strings.Join([]string{
				prop("obligation_id", "Obligation id."), prop("due_date", "Due date of the occurrence, "+billDateDoc),
				prop("reason", "Why it is being voided."), prop("idempotency_key", billKeyDoc)}, ",")),
			handler: handleWrite(func(in *service.VoidPaymentInput, s string) { in.Source = s },
				func(ctx context.Context, in service.VoidPaymentInput) (any, error) {
					return svc.VoidObligationPayment(ctx, in)
				}),
		},
		{
			Name:        "upcoming_payments",
			Description: "What is due soon and what is overdue: bills and expected income in the next days, with totals per currency, outflows and inflows kept apart. For example days 30 shows everything due in the next 30 days.",
			Risk:        Read,
			Input: schema(nil, strings.Join([]string{
				intProp("days", "How many days ahead to look, 0 to 366; 0 means only today and overdue items.", 0, 366),
				intProp("overdue_days", "How many days back to include overdue items, 0 to 366; default 60.", 0, 366)}, ",")),
			handler: handle(func(ctx context.Context, in service.UpcomingInput, _ string) (any, error) {
				return svc.UpcomingPayments(ctx, in)
			}),
		},
		{
			Name:        "commitments_summary",
			Description: "The fixed commitments and fixed income of one month, per currency, with the difference. For example month \"2026-12\". Variable amounts are listed but not summed.",
			Risk:        Read,
			Input:       schema([]string{"month"}, prop("month", "Month, YYYY-MM.")),
			handler: handle(func(ctx context.Context, in struct {
				Month string `json:"month"`
			}, _ string) (any, error) {
				return svc.CommitmentsSummary(ctx, in.Month)
			}),
		},
		{
			Name:        "pending_confirmations",
			Description: "The occurrences due today or earlier that nobody has confirmed, most overdue first, each with a plain question to ask the owner (for example did you pay it, or did you get paid) and confirm_with, the tool that records the answer. Call it at the start of a conversation.",
			Risk:        Read,
			Input:       schema(nil, intProp("overdue_days", "How many days back to look, 0 to 366; default 60.", 0, 366)),
			handler: handle(func(ctx context.Context, in service.PendingInput, _ string) (any, error) {
				return svc.PendingConfirmations(ctx, in)
			}),
		},
	}
}
