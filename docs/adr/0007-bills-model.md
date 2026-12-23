# 0007. Recurring obligations and bills

Status: proposed (2026-12-23)

## Context
The owner wants to stop paying late fees. The database knows payments after they happen but not what falls due: subscriptions, rent, utilities, phone, insurance and one-off invoices. Debts (ADR 0005) already know their installment dates and must appear in the same list.

## Decision
- An `obligations` row is a rule (frequency, interval, due day, weekend rule, expected amount fixed or variable, auto-debit flag, optional late fee, start and end dates); one-off invoices are obligations of kind `one_off`.
- Occurrences are generated on demand by a pure function and never stored, as debt schedules are; an `obligation_payments` row records the outcome (paid with a transaction, or skipped). Status is derived from it and today's date.
- Paying creates or links an expense transaction; voiding goes through a dedicated tool so the link and the ledger stay consistent. Schedule fields are locked once a payment exists.
- Debt installments join the view through a `DueSource` interface, not by copying rows.
- Reminders are out of scope: the data and the overdue/due-today query are ready; the channel is the owner's decision.

## Alternatives
- Store every future occurrence. Rejected: stale after any edit, many rows.
- Model bills as scheduled transactions (Firefly III recurring transactions, GnuCash scheduled transactions). Rejected: they create transactions ahead of time; the owner needs "due, not yet paid" and variable amounts.
- Copy debt installments into obligations. Rejected: two truths.
- Do nothing: late fees continue.

## Consequences
New package `internal/bills`, migration 0005, six tools (18 now; 30 once debts and the remaining data-api tools land). Debts are renumbered to migration 0006. Holidays and reminders remain open questions.
