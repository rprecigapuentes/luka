# 0007. Recurring obligations and bills

Status: accepted with the bills spec (2026-12-23)

## Context
The owner wants to stop paying late fees. The database knows payments after they happen but not what falls due: subscriptions, rent, utilities, phone, insurance and one-off invoices. Debts (ADR 0005) already know their installment dates and must appear in the same list.

## Decision
- An `obligations` row is a rule (frequency, interval, due day, weekend rule, expected amount fixed or variable, auto-debit flag, optional late fee, start and end dates); one-off invoices are obligations of kind `one_off`.
- Occurrences are generated on demand by a pure function and never stored, as debt schedules are; an `obligation_payments` row records the outcome (paid with a transaction, or skipped). Status is derived from it and today's date.
- Paying creates or links an expense transaction; voiding goes through a dedicated tool so the link and the ledger stay consistent. Schedule fields are locked once a payment exists.
- Debt installments join the view through a `DueSource` interface, not by copying rows.
- Nothing is deducted automatically, auto-debit included (owner decision): occurrences are pending, due or overdue until the owner confirms with `mark_obligation_paid`; the MCP lists what awaits confirmation and its instructions make the client ask.
- Reminders go out through the owner's self-hosted ntfy (owner decision): one daily message, last run stored in the database, errors logged and never fatal.

- The same entity carries expected income: `direction` is `outflow` (default) or `inflow`; an inflow becomes an `income` only on confirmation and never counts in balances or the allowance until then (owner decision 2026-12-23).

## Alternatives
- Store every future occurrence. Rejected: stale after any edit, many rows.
- Model bills as scheduled transactions (Firefly III recurring transactions, GnuCash scheduled transactions). Rejected: they create transactions ahead of time; the owner needs "due, not yet paid" and variable amounts.
- Copy debt installments into obligations. Rejected: two truths.
- Do nothing: late fees continue.

## Consequences
New package `internal/bills`, migration 0005, seven tools (19 now), a reminder job and migration 0005. Debts are renumbered to migration 0006. Holidays and channels other than ntfy remain open questions.
