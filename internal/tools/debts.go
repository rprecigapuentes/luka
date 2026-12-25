package tools

import (
	"context"
	"strings"

	"github.com/rprecigapuentes/luka/internal/service"
)

const (
	debtMoneyDoc = "Decimal string with at most two decimals, e.g. \"50000.00\". Never a JSON number."
	debtDateDoc  = "YYYY-MM-DD."
)

func debtTools(svc *service.Service) []Tool {
	return []Tool{
		{
			Name:        "record_debt",
			Description: "Record a debt: a loan, a credit card purchase deferred into installments (card_plan), or money lent to or borrowed from a person (informal). For example: a 50,000 loan at 28.5 percent E.A. over 12 months, first due 2026-01-15, is kind loan, principal \"50000.00\", rate \"28.5\", rate_convention ea, installments 12. Returns the debt and its schedule summary; an informal debt also moves the money between your account and a system account, so net worth does not change.",
			Risk:        Write,
			Input: schema([]string{"kind", "idempotency_key"}, strings.Join([]string{
				enumProp("kind", "loan (a bank loan on a loan account), card_plan (one credit card purchase deferred into installments) or informal (money lent to or borrowed from a person).", "loan", "card_plan", "informal"),
				prop("name", "Short name, e.g. \"car loan\". At most 200 characters."),
				prop("notes", "Free text note. At most 2,000 characters."),
				prop("account", "Account id: the loan or credit card account of a loan or card plan; for an informal debt, your own account the money moved through (not a loan, credit card or system account)."),
				prop("principal", debtMoneyDoc+" Amount borrowed or lent. For a card_plan it defaults to the purchase amount; send a smaller financed amount if only part is deferred."),
				enumProp("currency", "Currency of the debt; it must match the account's. A card_plan takes it from the purchase.", "COP", "USD", "EUR"),
				prop("rate", "Interest rate as a percentage string, at most 8 decimals: \"28.5\" is 28.5 percent (per year for ea and nmv, per month for em); \"0\" for no interest. Not for informal debts."),
				enumProp("rate_convention", "ea (effective annual), nmv (nominal annual, compounded monthly) or em (effective monthly).", "ea", "nmv", "em"),
				enumProp("schedule_kind", "french (equal installments, the default and the only one supported now).", "french"),
				intProp("installments", "Number of monthly installments, 1 to 600. Not for informal debts.", 1, 600),
				prop("first_due_date", "Due date of the first installment, "+debtDateDoc),
				intProp("due_day", "Day of the month installments fall due, 1 to 31; short months use their last day.", 1, 31),
				enumProp("insurance_kind", "none (default), fixed (insurance_fixed per installment) or per_mille_balance (insurance_per_mille of the opening balance each month).", "none", "fixed", "per_mille_balance"),
				prop("insurance_fixed", debtMoneyDoc+" Per installment; only with insurance_kind fixed."),
				prop("insurance_per_mille", "Per mille of the opening balance, at most 4 decimals, e.g. \"1.25\"; only with insurance_kind per_mille_balance."),
				prop("fee_per_installment", debtMoneyDoc+" Fee added to every installment; default 0."),
				prop("purchase_transaction_id", "card_plan only: id of the posted credit card expense being deferred."),
				prop("counterparty", "informal only: the person's name, at most 200 characters."),
				enumProp("direction", "informal only: i_owe (you borrowed) or owed_to_me (you lent).", "i_owe", "owed_to_me"),
				prop("opened_on", "informal only: date the money moved, "+debtDateDoc),
				prop("idempotency_key", billKeyDoc)}, ",")),
			handler: handleWrite(func(in *service.DebtInput, s string) { in.Source = s },
				func(ctx context.Context, in service.DebtInput) (any, error) {
					return svc.RecordDebt(ctx, in)
				}),
		},
		{
			Name:        "record_debt_payment",
			Description: "Record a payment on a loan or card plan, or a settlement of an informal debt, split into principal, interest, insurance and fees. For example: paying the first installment of a loan from account nu is debt_id the loan's id, principal \"3704.64\", interest \"1055.82\", account \"nu\". With an account the principal moves to the debt's account and the costs are recorded as one expense. Returns the event and the debt's progress.",
			Risk:        Write,
			Input: schema([]string{"debt_id", "idempotency_key"}, strings.Join([]string{
				prop("debt_id", "Id of the debt, from record_debt."),
				prop("date", "Payment date, "+debtDateDoc+" Defaults to today."),
				prop("principal", debtMoneyDoc+" Part that reduces the debt; at most the remaining principal. An informal settlement needs a principal above zero."),
				prop("interest", debtMoneyDoc+" Interest paid; not for informal debts."),
				prop("insurance", debtMoneyDoc+" Insurance paid; not for informal debts."),
				prop("fees", debtMoneyDoc+" Fees paid; not for informal debts."),
				prop("account", "Account id that pays. Optional for a loan or card plan (without it only the payment is recorded and no money moves); for an informal debt, your account that pays or receives the money (not a loan, credit card or system account)."),
				prop("notes", "Free text note. At most 2,000 characters."),
				prop("idempotency_key", billKeyDoc)}, ",")),
			handler: handleWrite(func(in *service.DebtPaymentInput, s string) { in.Source = s },
				func(ctx context.Context, in service.DebtPaymentInput) (any, error) {
					return svc.RecordDebtPayment(ctx, in)
				}),
		},
		{
			Name:        "void_record",
			Description: "Correct a debt record. Kind debt_event voids the latest payment or settlement of a debt together with the transfer and expense it created, and reopens the debt if it was closed; kind debt voids a debt that has no payments (an informal debt also voids its transfer). Nothing is deleted. For example: to undo the last payment of the car loan, kind debt_event, id the event's id, reason \"wrong amount\". Returns what was voided and the debt's progress.",
			Risk:        Write,
			Input: schema([]string{"kind", "id", "reason", "idempotency_key"}, strings.Join([]string{
				enumProp("kind", "debt_event (a payment or settlement; only the latest one of its debt that is not voided) or debt (only a debt with no payments that are not voided).", "debt_event", "debt"),
				prop("id", "Id of the event (from record_debt_payment) or of the debt (from record_debt)."),
				prop("reason", "Why it is being voided."),
				prop("idempotency_key", billKeyDoc)}, ",")),
			handler: handleWrite(func(in *service.VoidRecordInput, s string) { in.Source = s },
				func(ctx context.Context, in service.VoidRecordInput) (any, error) {
					return svc.VoidRecord(ctx, in)
				}),
		},
		{
			Name:        "debts_summary",
			Description: "What you owe and what is owed to you. Per currency: total_owed (remaining principal plus interest still to pay), principal, interest_to_pay, fees_to_pay (insurance and fees, kept apart) and owed_to_me (money you lent). Per debt: remaining principal, next due date and amount, installments paid and left, projected payoff date. Per person: the net of informal debts. For example: debt_id of the car loan, response_format detailed adds notes and payments.",
			Risk:        Read,
			Input: schema(nil, strings.Join([]string{
				prop("debt_id", "Only this debt, from record_debt. Omit for every debt that is not voided."),
				enumProp("response_format", "concise (default) leaves out notes and payments; detailed includes each debt's notes and its payments.", "concise", "detailed")}, ",")),
			handler: handle(func(ctx context.Context, in service.DebtsSummaryInput, _ string) (any, error) {
				res, err := svc.DebtsSummary(ctx, in)
				if err != nil {
					return nil, err
				}
				res.Debts, res.Remaining, res.Hint = Truncate(res.Debts, "debt_id")
				return res, nil
			}),
		},
	}
}
