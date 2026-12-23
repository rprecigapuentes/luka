# 0005. Debt model

Status: accepted with the debts spec (auditor PASS pending); evidence: benchmark section 5.1.

## Context
The database has no field for a debt's rate, principal, interest or remaining installments. Loans
and cards in Colombia quote rates as effective annual (E.A.) or nominal monthly; cards defer each
purchase into its own installments; prepayment can reduce the term or the installment; the owner
also owes and is owed money by friends.

## Decision
- A `debts` record holds the terms: principal, quoted rate as decimal text **plus its convention**
  (`ea`, `nmv`, `em`), schedule kind (`french` or `constant_principal`), installment count, first due date, insurance, per-installment
  fee. A debt is a `loan`, a `card_plan` (one deferred card purchase) or `informal` (a counterparty). Informal debts move real money: recording one is a transfer between a real account and a shared system-managed `receivable` (lent) or `payable` (borrowed) account, and settling is the reverse transfer, so net worth and spending do not change (owner decision 2026-12-23; ADR 0001).
- Payments and prepayments are `debt_events` with the amount split into principal, interest, insurance
  and fees; a prepayment carries `effect` (`reduce_term` or `reduce_installment`). Each event may link
  the ledger transactions that moved the money (a transfer for principal, an expense for the rest).
- **The schedule is never stored.** Pure functions compute the periodic rate, the schedule, the
  remaining installments, interest to come, the payoff date and payoff simulations from the terms
  and the events, so a prepayment recomputes everything.
- Rates are converted with arbitrary-precision arithmetic (`math/big`), rounded half-even to 12
  decimals; money to minor units half-even, the rounding residual on the last installment.

## Alternatives
- Store the generated schedule (Beancount generators). Rejected: stale after any change.
- One global rate field. Rejected: ambiguous in Colombia.
- Model a card as one loan. Rejected: each purchase has its own rate and term.
- Do nothing: the owner cannot see what he owes in interest.

## Consequences
New pure package `internal/debt` with reference-vector tests; new tables in migration 0005; informal
debts and card plans reuse the same record.
