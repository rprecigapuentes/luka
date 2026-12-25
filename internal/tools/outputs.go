package tools

import "encoding/json"

// The output schemas below are written by hand from the result structs in
// internal/service. Every amount is a decimal string, every date YYYY-MM-DD.
// A field is "required" when its struct tag has no omitempty, so the schema
// says exactly which keys a client can rely on.

const (
	sAmount = `{"type":"string","description":"Decimal string with two decimals, e.g. \"35000.00\"; negative for a debt."}`
	sDate   = `{"type":"string","description":"Date, YYYY-MM-DD."}`
	sStr    = `{"type":"string"}`
	sBool   = `{"type":"boolean"}`
	sInt    = `{"type":"integer"}`
	sCur    = `{"type":"string","enum":["COP","USD","EUR"],"description":"Currency code."}`
	sWarn   = `{"type":"array","items":{"type":"string"},"description":"Names of the due sources that failed; the rest of the answer is still valid."}`
	sBals   = `{"type":"object","description":"Balance after the write, by account id.","additionalProperties":` + sAmount + `}`
)

const outAccountView = `{
  "type":"object",
  "properties":{
    "id":{"type":"string","description":"Account id."},
    "name":{"type":"string"},
    "kind":{"type":"string","enum":["savings","cash","credit_card","loan","receivable","payable"]},
    "currency":` + sCur + `,
    "opening":{"type":"string","description":"Signed opening balance, decimal string."},
    "opening_date":` + sDate + `
  },
  "required":["id","name","kind","currency","opening","opening_date"]
}`

const outCategoryView = `{
  "type":"object",
  "properties":{
    "id":{"type":"string","description":"Category id."},
    "name":{"type":"string"},
    "in_allowance":{"type":"boolean","description":"Whether expenses here count against the weekly allowance."}
  },
  "required":["id","name","in_allowance"]
}`

const outTransactionView = `{
  "type":"object",
  "properties":{
    "id":{"type":"string","description":"Transaction id."},
    "date":` + sDate + `,
    "kind":{"type":"string","enum":["expense","income","transfer"]},
    "amount":` + sAmount + `,
    "currency":` + sCur + `,
    "category":{"type":"string","description":"Category id; absent for income and transfers."},
    "description":{"type":"string"},
    "entries":{"type":"array","description":"The signed movement on each account.","items":{
      "type":"object",
      "properties":{"account":{"type":"string","description":"Account id."},"amount":` + sAmount + `},
      "required":["account","amount"]}},
    "source":{"type":"string","description":"Which interface wrote it, e.g. mcp."},
    "voided_at":{"type":"string","description":"RFC 3339 time it was voided; absent when it counts."},
    "void_reason":{"type":"string"}
  },
  "required":["id","date","kind","amount","currency","entries","source"]
}`

// outWriteResult is what record_expense, record_income, transfer and
// void_transaction return.
const outWriteResult = `{
  "type":"object",
  "properties":{
    "transaction":` + outTransactionView + `,
    "balances":` + sBals + `,
    "replayed":{"type":"boolean","description":"True when the idempotency key had been used and this is the first result again."},
    "allowance_left":{"type":"string","description":"What is left of this week's allowance, when one is set."}
  },
  "required":["transaction","balances"]
}`

const outAllowanceView = `{
  "type":"object",
  "properties":{
    "week_from":` + sDate + `,
    "week_to":` + sDate + `,
    "currency":` + sCur + `,
    "allowance":` + sAmount + `,
    "carried_over":{"type":"string","description":"Carried over from earlier weeks, decimal string; negative if overspent."},
    "spent":{"type":"string","description":"Spent in allowance categories this week, decimal string."},
    "left":{"type":"string","description":"What is left this week, decimal string."}
  },
  "required":["week_from","week_to","currency","allowance","carried_over","spent","left"]
}`

const outObligationView = `{
  "type":"object",
  "properties":{
    "id":{"type":"string","description":"Obligation id."},
    "kind":{"type":"string","enum":["recurring","one_off"]},
    "direction":{"type":"string","enum":["outflow","inflow"]},
    "name":{"type":"string"},
    "payee":{"type":"string"},
    "amount_kind":{"type":"string","enum":["fixed","variable"]},
    "amount":` + sAmount + `,
    "amount_min":` + sAmount + `,
    "amount_max":` + sAmount + `,
    "currency":` + sCur + `,
    "account":{"type":"string","description":"Default account id."},
    "category":{"type":"string","description":"Category id."},
    "frequency":{"type":"string","enum":["weekly","monthly","yearly"]},
    "interval":{"type":"integer"},
    "due_day":{"type":"integer"},
    "due_month":{"type":"integer"},
    "due_weekday":{"type":"integer","description":"0 = Sunday to 6 = Saturday."},
    "weekend_rule":{"type":"string","enum":["none","previous","next"]},
    "due_on":{"type":"string","description":"Date of a one-off obligation, YYYY-MM-DD."},
    "starts_on":` + sDate + `,
    "ends_on":{"type":"string","description":"Last day it can fall due, YYYY-MM-DD."},
    "auto_debit":{"type":"boolean"},
    "late_fee":` + sAmount + `,
    "notes":{"type":"string"},
    "created_at":{"type":"string","description":"RFC 3339 time."},
    "source":{"type":"string"},
    "rev":{"type":"integer","description":"Revision, grows with each update."}
  },
  "required":["id","kind","direction","name","amount_kind","amount","currency","weekend_rule","starts_on","auto_debit","created_at","source","rev"]
}`

const outPaymentView = `{
  "type":"object",
  "properties":{
    "id":{"type":"string"},
    "obligation_id":{"type":"string"},
    "due_date":` + sDate + `,
    "status":{"type":"string","enum":["paid","skipped"]},
    "expected_amount":` + sAmount + `,
    "paid_on":{"type":"string","description":"Date paid, YYYY-MM-DD; absent for a skipped occurrence."},
    "transaction_id":{"type":"string","description":"The transaction that records it, when there is one."},
    "created_tx":{"type":"boolean","description":"True when marking it paid created the transaction."},
    "voided_at":{"type":"string","description":"RFC 3339 time; set once the payment is voided."},
    "void_reason":{"type":"string"},
    "voided_source":{"type":"string"},
    "created_at":{"type":"string","description":"RFC 3339 time."},
    "source":{"type":"string"},
    "rev":{"type":"integer"}
  },
  "required":["id","obligation_id","due_date","status","expected_amount","created_tx","created_at","source","rev"]
}`

const outObligationResult = `{
  "type":"object",
  "properties":{
    "obligation":` + outObligationView + `,
    "replayed":{"type":"boolean","description":"True when the idempotency key had been used and this is the first result again."}
  },
  "required":["obligation"]
}`

const outPaymentResult = `{
  "type":"object",
  "properties":{
    "payment":` + outPaymentView + `,
    "transaction":` + outTransactionView + `,
    "replayed":{"type":"boolean","description":"True when the idempotency key had been used and this is the first result again."}
  },
  "required":["payment"]
}`

const outDebtView = `{
  "type":"object",
  "properties":{
    "id":{"type":"string","description":"Debt id."},
    "kind":{"type":"string","enum":["loan","card_plan","informal"]},
    "name":{"type":"string"},
    "notes":{"type":"string"},
    "account":{"type":"string","description":"Account id."},
    "counterparty":{"type":"string","description":"informal only: the person's name."},
    "direction":{"type":"string","enum":["i_owe","owed_to_me"],"description":"informal only."},
    "purchase_transaction_id":{"type":"string","description":"card_plan only."},
    "origination_transaction_id":{"type":"string","description":"informal only: the transfer that moved the money."},
    "opened_on":{"type":"string","description":"informal only, YYYY-MM-DD."},
    "principal":{"type":"string","description":"Decimal string with two decimals, e.g. \"50000.00\"."},
    "currency":` + sCur + `,
    "rate":{"type":"string","description":"Percentage as given, e.g. \"28.5\"."},
    "rate_convention":{"type":"string","enum":["ea","nmv","em"]},
    "schedule_kind":{"type":"string","enum":["french","constant_principal"]},
    "installments":{"type":"integer"},
    "first_due_date":{"type":"string","description":"Loans and card plans, YYYY-MM-DD."},
    "due_day":{"type":"integer"},
    "insurance_kind":{"type":"string","enum":["none","fixed","per_mille_balance"]},
    "insurance_fixed":{"type":"string","description":"Per installment, decimal string."},
    "insurance_per_mille":{"type":"string"},
    "fee_per_installment":{"type":"string","description":"Decimal string with two decimals."},
    "created_at":{"type":"string","description":"RFC 3339 time."},
    "source":{"type":"string"}
  },
  "required":["id","kind","account","principal","currency","rate","rate_convention","schedule_kind","installments","insurance_kind","fee_per_installment","created_at","source"]
}`

const outScheduleSummary = `{
  "type":"object",
  "description":"The computed schedule: it is never stored.",
  "properties":{
    "installments":{"type":"integer"},
    "first_due_date":{"type":"string","description":"YYYY-MM-DD."},
    "last_due_date":{"type":"string","description":"YYYY-MM-DD."},
    "installment_amount":{"type":"string","description":"Total of the first installment: principal, interest, insurance and fee."},
    "last_installment_amount":{"type":"string","description":"Total of the last installment, which absorbs the rounding residual."},
    "total_principal":` + sAmount + `,
    "total_interest":` + sAmount + `,
    "total_insurance":` + sAmount + `,
    "total_fees":` + sAmount + `,
    "total_to_pay":{"type":"string","description":"Principal, interest, insurance and fees over the whole schedule."}
  },
  "required":["installments","first_due_date","last_due_date","installment_amount","last_installment_amount","total_principal","total_interest","total_insurance","total_fees","total_to_pay"]
}`

const outDebtResult = `{
  "type":"object",
  "properties":{
    "debt":` + outDebtView + `,
    "schedule":` + outScheduleSummary + `,
    "transaction":` + outTransactionView + `,
    "replayed":{"type":"boolean","description":"True when the idempotency key had been used and this is the first result again."}
  },
  "required":["debt"]
}`

const outDebtEventView = `{
  "type":"object",
  "properties":{
    "id":{"type":"string","description":"Event id."},
    "debt_id":{"type":"string"},
    "kind":{"type":"string","enum":["payment","settlement"],"description":"payment on a loan or card plan; settlement of an informal debt."},
    "seq":{"type":"integer","description":"Order in which events were written."},
    "date":` + sDate + `,
    "principal":{"type":"string","description":"Decimal string with two decimals."},
    "interest":{"type":"string","description":"Decimal string with two decimals."},
    "insurance":{"type":"string","description":"Decimal string with two decimals."},
    "fees":{"type":"string","description":"Decimal string with two decimals."},
    "principal_transaction_id":{"type":"string","description":"The transfer of the principal; absent without an account or principal."},
    "cost_transaction_id":{"type":"string","description":"The expense of interest, insurance and fees; absent when they are zero."},
    "notes":{"type":"string"},
    "created_at":{"type":"string","description":"RFC 3339 time."},
    "source":{"type":"string"}
  },
  "required":["id","debt_id","kind","seq","date","principal","interest","insurance","fees","created_at","source"]
}`

const outDebtProgress = `{
  "type":"object",
  "description":"The debt after this payment, replayed from its non-voided events.",
  "properties":{
    "remaining_principal":{"type":"string","description":"Decimal string with two decimals."},
    "installments_paid":{"type":"integer"},
    "installments_remaining":{"type":"integer"},
    "credit":{"type":"string","description":"Principal paid beyond the installments it completed; it does not change next_due_amount."},
    "interest_paid":{"type":"string","description":"Interest paid to date."},
    "interest_to_pay":{"type":"string","description":"Scheduled interest not yet paid; zero when the debt is closed."},
    "fees_to_pay":{"type":"string","description":"Scheduled insurance and fees not yet paid; zero when the debt is closed."},
    "next_due_date":{"type":"string","description":"First unpaid installment, YYYY-MM-DD; absent when closed or informal."},
    "next_due_amount":{"type":"string","description":"Total of the first unpaid installment; absent when closed or informal."},
    "closed_on":{"type":"string","description":"Date of the payment that took the principal to zero; absent while open."},
    "latest_event_id":{"type":"string","description":"The non-voided event with the highest seq."}
  },
  "required":["remaining_principal","installments_paid","installments_remaining","credit","interest_paid","interest_to_pay","fees_to_pay","latest_event_id"]
}`

const outDebtPaymentResult = `{
  "type":"object",
  "properties":{
    "event":` + outDebtEventView + `,
    "progress":` + outDebtProgress + `,
    "principal_transaction":` + outTransactionView + `,
    "cost_transaction":` + outTransactionView + `,
    "replayed":{"type":"boolean","description":"True when the idempotency key had been used and this is the first result again."}
  },
  "required":["event","progress"]
}`

const outVoidRecordResult = `{
  "type":"object",
  "properties":{
    "kind":{"type":"string","enum":["debt_event","debt"]},
    "id":{"type":"string","description":"Id of the voided event or debt."},
    "debt_id":{"type":"string","description":"The debt the record belongs to."},
    "voided_at":{"type":"string","description":"RFC 3339 time it was voided."},
    "void_reason":{"type":"string"},
    "voided_source":{"type":"string","description":"Which interface voided it, e.g. mcp."},
    "principal_transaction":` + outTransactionView + `,
    "cost_transaction":` + outTransactionView + `,
    "origination_transaction":` + outTransactionView + `,
    "progress":` + outDebtProgress + `,
    "replayed":{"type":"boolean","description":"True when the idempotency key had been used and this is the first result again."}
  },
  "required":["kind","id","debt_id","voided_at","void_reason","voided_source"]
}`

const outDebtSummaryRow = `{
  "type":"object",
  "properties":{
    "id":{"type":"string","description":"Debt id."},
    "kind":{"type":"string","enum":["loan","card_plan","informal"]},
    "name":{"type":"string"},
    "currency":` + sCur + `,
    "counterparty":{"type":"string","description":"informal only: the person's name."},
    "direction":{"type":"string","enum":["i_owe","owed_to_me"],"description":"informal only."},
    "principal":{"type":"string","description":"Original principal, decimal string with two decimals."},
    "remaining_principal":{"type":"string","description":"Principal not yet paid, decimal string with two decimals."},
    "interest_to_pay":{"type":"string","description":"Scheduled interest not yet paid; zero when closed or informal."},
    "fees_to_pay":{"type":"string","description":"Scheduled insurance and fees not yet paid; zero when closed."},
    "next_due_date":{"type":["string","null"],"description":"First unpaid installment, YYYY-MM-DD; null when closed or informal."},
    "next_due_amount":{"type":["string","null"],"description":"Total of the first unpaid installment; null when closed or informal."},
    "installments_paid":{"type":"integer"},
    "installments_remaining":{"type":"integer"},
    "projected_payoff_date":{"type":["string","null"],"description":"Due date of the last installment, YYYY-MM-DD; null when closed or informal."},
    "closed_on":{"type":"string","description":"Date the principal reached zero; absent while open."},
    "notes":{"type":"string","description":"detailed only."},
    "events":{"type":"array","description":"detailed only: the payments and settlements that count, oldest first.","items":` + outDebtEventView + `}
  },
  "required":["id","kind","currency","principal","remaining_principal","interest_to_pay","fees_to_pay","next_due_date","next_due_amount","installments_paid","installments_remaining","projected_payoff_date"]
}`

const outDebtsSummary = `{
  "type":"object",
  "properties":{
    "totals":{
      "type":"object",
      "description":"By currency over every debt in the filter, also when the rows are cut. Currencies are never added together; owed_to_me informal debts are not in total_owed or principal.",
      "additionalProperties":{
        "type":"object",
        "properties":{
          "total_owed":{"type":"string","description":"Remaining principal plus interest to pay."},
          "principal":{"type":"string","description":"Remaining principal."},
          "interest_to_pay":` + sAmount + `,
          "fees_to_pay":{"type":"string","description":"Insurance and fees still to pay; not in total_owed."},
          "owed_to_me":{"type":"string","description":"Remaining principal of informal debts owed to you."}
        },
        "required":["total_owed","principal","interest_to_pay","fees_to_pay","owed_to_me"]
      }
    },
    "debts":{"type":"array","items":` + outDebtSummaryRow + `},
    "counterparties":{"type":"array","description":"Net informal balance per person and currency; zero nets are left out.","items":{
      "type":"object",
      "properties":{
        "counterparty":{"type":"string"},
        "currency":` + sCur + `,
        "direction":{"type":"string","enum":["owed_to_me","i_owe"],"description":"owed_to_me when the person owes you the net, i_owe when you owe them."},
        "amount":{"type":"string","description":"Net amount, decimal string, never negative."}
      },
      "required":["counterparty","currency","direction","amount"]}},
    "remaining":{"type":"integer","description":"Debts left out because the list is cut at 100; 0 when nothing was cut."},
    "hint":{"type":"string","description":"How to narrow the query; present only when rows were cut."}
  },
  "required":["totals","debts","counterparties","remaining"]
}`

const outDueItem = `{
  "type":"object",
  "properties":{
    "obligation_id":{"type":"string","description":"Absent for an item of a due source."},
    "item_id":{"type":"string","description":"<obligation id>:<due date>, or the source's item id."},
    "name":{"type":"string"},
    "payee":{"type":"string"},
    "due":{"type":"string","description":"Due date, YYYY-MM-DD."},
    "amount":{"type":"string","description":"Expected amount, decimal string; the typical one for a variable obligation."},
    "amount_kind":{"type":"string","enum":["fixed","variable"]},
    "amount_min":` + sAmount + `,
    "amount_max":` + sAmount + `,
    "currency":` + sCur + `,
    "direction":{"type":"string","enum":["outflow","inflow"]},
    "source":{"type":"string","description":"Where the item comes from: obligations or the name a due source gave it."},
    "auto_debit":{"type":"boolean"},
    "late_fee":` + sAmount + `,
    "days_overdue":{"type":"integer","description":"Today minus the due date for an overdue item, else 0."},
    "status":{"type":"string","enum":["paid","skipped","overdue","pending"],"description":"Set by commitments_summary only."},
    "question":{"type":"string","description":"Plain question to ask the owner; set by pending_confirmations only."},
    "confirm_with":{"type":"string","description":"Tool that records the answer; set by pending_confirmations only."}
  },
  "required":["item_id","name","due","amount","amount_kind","currency","direction","source","auto_debit","days_overdue"]
}`

const outDueItems = `{"type":"array","items":` + outDueItem + `}`

const outSectionTotals = `{
  "type":"object",
  "description":"Totals by currency; a currency with no item in the section is absent. Currencies are never added together.",
  "additionalProperties":{
    "type":"object",
    "properties":{"outflow":` + sAmount + `,"inflow":` + sAmount + `},
    "required":["outflow","inflow"]
  }
}`

const outCurrencyCommitments = `{
  "type":"object",
  "properties":{
    "fixed_commitments":` + sAmount + `,
    "fixed_income":` + sAmount + `,
    "difference":{"type":"string","description":"fixed_income minus fixed_commitments; negative when commitments exceed income."},
    "variable_commitments":{"type":"string","description":"Typical amounts of variable outflows, decimal string; not in the fixed figures."},
    "variable_income":{"type":"string","description":"Typical amounts of variable inflows, decimal string; not in the fixed figures."},
    "outflow_count":{"type":"integer"},
    "inflow_count":{"type":"integer"},
    "items":` + outDueItems + `
  },
  "required":["fixed_commitments","fixed_income","difference","variable_commitments","variable_income","outflow_count","inflow_count","items"]
}`

func obj(s string) json.RawMessage { return json.RawMessage(s) }

// outputs maps each tool name to its output schema.
var outputs = map[string]json.RawMessage{
	"create_account":  obj(outAccountView),
	"create_category": obj(outCategoryView),
	"set_allowance":   obj(outAllowanceView),
	"week_allowance":  obj(outAllowanceView),
	"list_accounts": obj(`{
  "type":"object",
  "properties":{"accounts":{"type":"array","items":` + outAccountView + `}},
  "required":["accounts"]
}`),
	"list_categories": obj(`{
  "type":"object",
  "properties":{"categories":{"type":"array","items":` + outCategoryView + `}},
  "required":["categories"]
}`),
	"record_expense":   obj(outWriteResult),
	"record_income":    obj(outWriteResult),
	"transfer":         obj(outWriteResult),
	"void_transaction": obj(outWriteResult),
	"list_transactions": obj(`{
  "type":"object",
  "properties":{
    "transactions":{"type":"array","description":"Oldest first; voided ones are marked by voided_at.","items":` + outTransactionView + `},
    "totals":{
      "type":"object",
      "description":"Income and expense by currency over the whole filter; transfers and voided rows are not counted.",
      "additionalProperties":{
        "type":"object",
        "properties":{"income":` + sAmount + `,"expense":` + sAmount + `},
        "required":["income","expense"]
      }
    }
  },
  "required":["transactions","totals"]
}`),
	"balances": obj(`{
  "type":"object",
  "properties":{
    "accounts":{"type":"array","items":{
      "type":"object",
      "properties":{
        "id":{"type":"string"},
        "name":{"type":"string"},
        "kind":{"type":"string","enum":["savings","cash","credit_card","loan","receivable","payable"]},
        "currency":` + sCur + `,
        "balance":{"type":"string","description":"Current balance, signed decimal string."}
      },
      "required":["id","name","kind","currency","balance"]
    }},
    "totals":{
      "type":"object",
      "description":"Per currency: total assets, total debt (positive) and net worth.",
      "additionalProperties":{
        "type":"object",
        "properties":{"assets":` + sAmount + `,"debt":` + sAmount + `,"net_worth":` + sAmount + `},
        "required":["assets","debt","net_worth"]
      }
    }
  },
  "required":["accounts","totals"]
}`),
	"record_debt":             obj(outDebtResult),
	"record_debt_payment":     obj(outDebtPaymentResult),
	"void_record":             obj(outVoidRecordResult),
	"debts_summary":           obj(outDebtsSummary),
	"record_obligation":       obj(outObligationResult),
	"update_obligation":       obj(outObligationResult),
	"mark_obligation_paid":    obj(outPaymentResult),
	"void_obligation_payment": obj(outPaymentResult),
	"upcoming_payments": obj(`{
  "type":"object",
  "properties":{
    "today":{"type":"string","description":"Today in America/Bogota, YYYY-MM-DD."},
    "overdue":{"type":"array","description":"Most overdue first.","items":` + outDueItem + `},
    "due_today":` + outDueItems + `,
    "upcoming":{"type":"array","description":"Ascending by due date.","items":` + outDueItem + `},
    "totals":{
      "type":"object",
      "description":"Totals of each section over the whole window, also when the lists are cut.",
      "properties":{"overdue":` + outSectionTotals + `,"due_today":` + outSectionTotals + `,"upcoming":` + outSectionTotals + `},
      "required":["overdue","due_today","upcoming"]
    },
    "remaining":{"type":"integer","description":"Items left out because the lists are cut at 100; 0 when nothing was cut."},
    "hint":{"type":"string","description":"How to narrow the window; present only when items were cut."},
    "warnings":` + sWarn + `
  },
  "required":["today","overdue","due_today","upcoming","totals","remaining"]
}`),
	"pending_confirmations": obj(`{
  "type":"object",
  "properties":{
    "today":{"type":"string","description":"Today in America/Bogota, YYYY-MM-DD."},
    "items":{"type":"array","description":"Most overdue first; each carries a question and confirm_with.","items":` + outDueItem + `},
    "warnings":` + sWarn + `
  },
  "required":["today","items"]
}`),
	"commitments_summary": obj(`{
  "type":"object",
  "properties":{
    "month":{"type":"string","description":"The requested month, YYYY-MM."},
    "currencies":{
      "type":"object",
      "description":"Figures by currency; a currency with no item in the month is absent.",
      "additionalProperties":` + outCurrencyCommitments + `
    },
    "warnings":` + sWarn + `
  },
  "required":["month","currencies"]
}`),
}
