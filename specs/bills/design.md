---
feature: bills
spec_status: draft
harness: null
---

# Bills and recurring obligations: design

Requirements: [requirements.md](requirements.md). ADR: [0007](../../docs/adr/0007-bills-model.md).

## Idea

An **obligation** is a rule ("internet, 90,000, monthly on the 15th"); an **occurrence** is one due date generated from the rule. Occurrences are **never stored**: a pure function generates them for a window, like a debt schedule. What is stored is the outcome: an `obligation_payments` row says "occurrence (obligation, due date) was paid by transaction T" or "was skipped". Status is derived: paid or skipped if a non-voided payment exists, else overdue if the date is before today, else pending. Debts reach the same view through an interface, so their data is never copied.

## Packages

| Package | Responsibility |
|---|---|
| `internal/bills` | pure: `Occurrences(rule, from, to)`, weekend shift, short-month clamp; `DueSource` interface and `Item` type; no I/O |
| `internal/store` | migration 0005 |
| `internal/service` | obligations, payments, views; merges registered sources |
| `internal/tools` | six tools on the existing registry |
| `internal/export` | format 3 |

## Due-date rules

- `monthly`, interval n: months `starts_on.month + k·n`; day `due_day` clamped to the month's length (R27.1, R27.2).
- `yearly`, interval n: `due_month`, `due_day`, years `starts_on.year + k·n`; 29 February clamps to 28 in common years (R27.3).
- `weekly`, interval n: first `due_weekday` (0 = Sunday … 6 = Saturday, as Go's `time.Weekday`) on or after `starts_on`, then every n weeks (R27.4).
- `weekend_rule` `previous` moves Saturday and Sunday to the Friday before, `next` to the Monday after, `none` leaves it (R27.5, R27.6). The adjusted date is the occurrence's **due date** and its identity; `starts_on` and `ends_on` bound the adjusted date (R27.7).
- `one_off`: one occurrence on `due_on`, no shift (R27.8).
- A window is at most 3,660 days (R27.9). Generation is iterative from the first occurrence with month arithmetic on `(year, month)` integers, not by adding days, so clamping never drifts (R27.10).

## Schema (migration `0005_bills.sql`)

| Table | Columns |
|---|---|
| `obligations` | `id TEXT PRIMARY KEY`, `kind` (`recurring`,`one_off`), `name TEXT NOT NULL`, `payee`, `amount INTEGER NOT NULL CHECK (amount > 0)` (expected or typical, minor units), `amount_kind` (`fixed`,`variable`), `amount_min INTEGER`, `amount_max INTEGER`, `currency CHECK IN ('COP','USD','EUR')`, `account_id` FK accounts, `category_id` FK categories, `frequency` (`weekly`,`monthly`,`yearly`; null for `one_off`), `interval_n INTEGER CHECK (interval_n BETWEEN 1 AND 60)`, `due_day INTEGER CHECK (due_day BETWEEN 1 AND 31)`, `due_month INTEGER CHECK (due_month BETWEEN 1 AND 12)`, `due_weekday INTEGER CHECK (due_weekday BETWEEN 0 AND 6)`, `weekend_rule` (`none`,`previous`,`next`) `NOT NULL DEFAULT 'none'`, `due_on TEXT` (one-off), `starts_on TEXT NOT NULL`, `ends_on TEXT`, `auto_debit INTEGER NOT NULL DEFAULT 0`, `late_fee INTEGER CHECK (late_fee >= 0)`, `notes`, `created_at`, `source`, `rev` |
| `obligation_payments` | `id TEXT PRIMARY KEY`, `obligation_id` FK, `due_date TEXT NOT NULL`, `expected_amount INTEGER NOT NULL` (the obligation's amount when the payment was recorded, R28.12b), `status` (`paid`,`skipped`), `paid_on TEXT`, `transaction_id` FK transactions (null when skipped), `created_tx INTEGER NOT NULL DEFAULT 0`, `voided_at`, `void_reason`, `voided_source`, `created_at`, `source`, `rev` |

Constraints (R26.6, R26.8, R26.9): `recurring` has `frequency`, `interval_n` and the day field its frequency needs (`due_day` for monthly, `due_day` and `due_month` for yearly, `due_weekday` for weekly) and no `due_on`; `one_off` has `due_on` and none of them; `skipped` has no transaction and `paid` has one; `void_reason`, `voided_at`, `voided_source` all null or all set; `amount_kind = 'fixed'` has null `amount_min`/`amount_max`; every foreign key `ON DELETE RESTRICT`. Unique indexes: `(obligation_id, due_date) WHERE voided_at IS NULL` and `(transaction_id) WHERE transaction_id IS NOT NULL AND voided_at IS NULL`. Indexes on every foreign key column (R26.5).

### Migration procedure

No existing table is rebuilt, so foreign keys stay ON: create the two tables and indexes in one transaction; `PRAGMA foreign_key_check` must be empty or the migration aborts and rolls back; set `schema_meta.version = 5`; failure injection after each phase (R26.3); `PRAGMA foreign_keys` reads 1 afterwards. Because the debts phase is not implemented yet, bills takes 0005 and debts is renumbered to 0006 (version 6, export format 4) when its first card starts: a mechanical text change recorded in debts task DB-T3.

## Money and dates

Money is integer minor units in the database; tool inputs and outputs are decimal strings in major units, converted half-even with the currency's scale. Dates are text `YYYY-MM-DD`; "today" is the service clock's date in its location (`WithClock` in tests).

## Payments and the ledger

- `mark_obligation_paid(obligation_id, due_date, transaction_id?, account?, amount?, paid_on?, skip?, idempotency_key)`. `due_date` must be one of the generated occurrences (R29.4).
- With `transaction_id`: the transaction must be a non-voided expense in the obligation's currency not linked to another occurrence (R29.1b, R29.1c); the link is the whole write.
- Without it: in one SQL transaction create one expense (amount: given, else the fixed amount, required for variable; account: given, else the obligation's, else error; category: the obligation's; date `paid_on` default today; no allowance override: the category decides, R29.2d) and the payment with `created_tx = 1` (R29.2, R29.3).
- `skip` writes a `skipped` payment, no transaction (R29.6).
- `void_obligation_payment(obligation_id, due_date, reason, key)` voids the payment and, if `created_tx = 1`, the expense, atomically (R29.8). One shared policy protects a transaction linked to a non-voided payment: `void_transaction` is rejected with a hint (R29.9), a batch void containing it is rejected whole (R29.9b, implemented with data-api D-T8), and edits of amount, date, account or currency are rejected while descriptive edits stay allowed (R29.9c, implemented with D-T5). Guards that need unimplemented data-api tasks are recorded there, outside this phase's gate.
- Occurrence status: R29.10.

## Views

- `upcoming_payments(days, overdue_days?, response_format?)`: generates occurrences for `[today − overdue_days, today + days]` for every obligation active in that window (not past `ends_on`), subtracts those with a non-voided payment, asks every registered `DueSource` for its unpaid items in the same window, merges by `(due_date, name)` and splits into `overdue` (before today), `due_today` and `upcoming`; per-currency totals; cap 100 with `remaining` and a hint, totals over the full window (R30.1–R30.4). `days = 0` returns the two urgent sections. Late fee and `days_overdue` appear on overdue items.
- `DueSource`: `Due(ctx, from, to) ([]Item, error)` returns **every** item due in the window, each with `Paid bool`; `Item{ID, Name, Payee, Due, Amount, Currency, Kind, Source, LateFee, Paid}`. `upcoming_payments` keeps the unpaid ones, `commitments_summary` all of them (R30.6c, R30.6d). The debts phase registers one source reporting every installment due in the window of each open loan and card plan from its own schedule and events; it copies nothing (R30.5, R30.6). A failing source is reported in `warnings` (R30.6b).
- `commitments_summary(month)`: occurrences whose adjusted due date is in the month, any status, per currency, with paid or skipped ones taking the amount stored on their payment and the others the current terms: sum of fixed amounts, sum of variable typical amounts, count, plus registered source items (R30.7).

## Tools

`record_obligation`, `update_obligation`, `mark_obligation_paid`, `void_obligation_payment` (writes), `upcoming_payments`, `commitments_summary` (reads), registered in the existing registry with the same bearer and scope checks as the other tools. The registry foundation (annotations, output schemas, structured content) belongs to debts task DB-T4 and then covers these tools too; until then they follow the existing registry shape. The registry has 12 tools today; bills adds 6 (18), debts 4 (22) and data-api's remaining 8 (30): the budget is met exactly, and `TestToolCountBudget30` runs against the registry as built at each task (R31.6). Descriptions teach natural-language use (R31.4, R31.5): "my internet bill is 90,000 a month on the 15th" becomes `name` "internet", `amount` "90000", `frequency` "monthly", `due_day` 15.

## Threat model (STRIDE, short)

| Threat | Case | Control | Status |
|---|---|---|---|
| Spoofing | tools reached without scope | same middleware as `/mcp` | planned test R31.3 |
| Tampering | a paid occurrence silently re-marked or its transaction voided | unique indexes, `void_transaction` guard, void only through `void_obligation_payment` | planned tests R26.9, R29.5, R29.9 |
| Repudiation | who marked a payment | `source` on every row | planned test R31.7 |
| Information disclosure | payee and notes | lists return concise fields; logs omit payee and notes | planned tests R30.2, R31.9 |
| Denial of service | huge windows, many obligations | window ≤ 3,660 days, rows ≤ 100, text limits | planned tests R27.9, R30.3 |
| Elevation | read token calling writes | registry filter and call-time check | planned test R31.3 |
| Prompt injection | names or notes containing instructions | free text returned as data | partly verified: client behavior unverified |

## Failure matrix

| Situation | Result |
|---|---|
| Migration failure | database stays at version 4; process exits non-zero naming the step |
| Invalid terms | `invalid_argument` with field and hint, nothing written |
| Occurrence already paid | `precondition_failed` |
| Schedule edit after a payment | `precondition_failed` with a hint |
| Idempotency key reused with other input | `idempotency_conflict` |
| A due source fails | obligations still returned, `warnings` names the source |

## Export format 3

`manifest.format = 3`; `obligations` and `obligation_payments` with every field; `idempotency_records` and tokens never exported. Formats 1 and 2 import with empty tables; each imported row passes the same domain validation as the service.

## Testing

The pure package is table-driven against hand-checked dates (leap years, month ends, weekends) and against an independent generator script `internal/bills/testdata/gen.py` using Python's `calendar` for the occurrence vectors; Go tests compute no expectations. Service tests are integration tests on SQLite files with an injected clock. The migration test builds a version-4 database from the real scripts with synthetic rows. All data is synthetic.
