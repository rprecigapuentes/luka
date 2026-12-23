---
feature: bills
spec_status: draft
card_exception: personal repository; no company card or kanban id
format_exception: this repository's established spec format (front matter above, no company nine-field header)
harness: null
---

# Bills and recurring obligations: requirements

Owner priority 2026-12-23: **stop paying late fees**. Luka must know every payment that falls due (subscriptions, rent, utilities, phone, insurance, one-off invoices), say what is due today, what is overdue and what comes next, and link each occurrence to the transaction that paid it. Debt installments (phase 9) appear in the same view without copying their data. Builds on schema version 4 (data-api D-T2, merged). Evidence: [benchmark](../../docs/research/benchmark-finance-apis.md); [ADR 0007](../../docs/adr/0007-bills-model.md).

## Scope

In: recurring obligations (weekly, monthly, yearly, every N periods) and one-off payments with a due date; fixed or variable expected amounts; due-day rule for short months and weekends; auto-debit flag; optional late fee; start and end dates; occurrences computed on demand; `mark paid`, `skip` and undo; the views `upcoming_payments` (overdue, today, upcoming) and monthly commitments; a source interface through which debts add their installments; MCP tools; migration 0005; export format 3.

Out: sending reminders (open question 1), national holidays (open question 2), bank auto-detection of payments, paying from Luka, variable-rate or prorated bills, automatic creation of expenses on due dates, REST routes (follows data-api), investments.

## Rules that hold for every task

- The 12 original tools and the data-api tools keep behavior, except the guards on transactions linked to a payment (R29.9, R29.9b, R29.9c); `TestNetWorth` is untouched.
- **No floats for money.** Money is integer minor units, decimal strings in major units at interfaces (`"90000.00"`); every amount is rounded half-even to the currency's minor unit.
- Dates are `YYYY-MM-DD` in the service location (America/Bogota by default); "today" is the service clock's local date.
- Every new write tool takes an `idempotency_key`; keys, hashes and the original response live in `idempotency_records` (migration 0004) in the same SQL transaction as the write.
- Every row written stores its origin in `source`. Corrections never delete: payments get `voided_at`.
- Free text is data; no tool acts on it. Limits: names, payees 200 characters, notes 2,000.
- The new tables carry `rev` (default 0) and are not tracked entities of the data-api change log.
- Each criterion is one verifiable behavior with a named test; `(int)` marks an integration test on a SQLite file.

## R26. Schema and migration 0005

| ID | Criterion | Test | Result |
|---|---|---|---|
| R26.1 | WHEN a version-4 database is opened THE SYSTEM SHALL migrate it to version 5 in one SQL transaction | store: TestMigrate4To5Bills (int) | — |
| R26.2 | WHEN migrating THE SYSTEM SHALL keep every existing row with identical values | store: TestMigrate5BillsKeepsRows (int) | — |
| R26.3 | IF any statement fails THEN THE SYSTEM SHALL leave the database at version 4, unchanged | store: TestMigrate5BillsRollsBack (int, failure injected per phase) | — |
| R26.4 | IF `foreign_key_check` reports a row THEN THE SYSTEM SHALL abort before commit | store: TestMigrate5BillsForeignKeyAbort (int) | — |
| R26.5 | THE SYSTEM SHALL have, for every foreign key of every new table, an index whose first column is the key column | store: TestMigrate5BillsForeignKeysIndexed (int) | — |
| R26.6 | THE SYSTEM SHALL declare a primary key on every new table | store: TestBillsPrimaryKeys (int) | — |
| R26.6b | THE SYSTEM SHALL declare NOT NULL on every required column of the new tables | store: TestBillsNotNull (int) | — |
| R26.6c | THE SYSTEM SHALL declare `ON DELETE RESTRICT` on every foreign key of the new tables | store: TestBillsRestrict (int) | — |
| R26.7 | WHEN a synthetic version-4 database is migrated THE SYSTEM SHALL give the same balances, totals and allowance weeks as before | store: TestMigrate5BillsSameFigures (int) | — |
| R26.8 | THE SYSTEM SHALL reject at the database, by CHECK, an obligation whose kind, frequency, amount kind or weekend rule is outside its allowed values | store: TestObligationChecks (int) | — |
| R26.9 | THE SYSTEM SHALL allow at most one non-voided payment per obligation and due date, and at most one payment per transaction, by unique indexes | store: TestPaymentUniqueness (int) | — |

## R27. Due-date rules (pure code, `internal/bills`)

| ID | Criterion | Test | Result |
|---|---|---|---|
| R27.1 | WHEN a monthly obligation has `due_day` d and interval n THE SYSTEM SHALL produce one occurrence every n months starting at the month of `starts_on`, on day d | bills: TestMonthlyOccurrences | — |
| R27.2 | WHEN d is above the days of a month THE SYSTEM SHALL use that month's last day (31 gives Feb 28 or 29, Apr 30) | bills: TestShortMonthClamp | — |
| R27.3 | WHEN a yearly obligation has `due_month` and `due_day` THE SYSTEM SHALL produce one occurrence per n years, clamping 29 February to 28 in common years | bills: TestYearlyOccurrences | — |
| R27.4 | WHEN a weekly obligation has `due_weekday` and interval n THE SYSTEM SHALL produce one occurrence every n weeks from the first such weekday on or after `starts_on` | bills: TestWeeklyOccurrences | — |
| R27.5 | WHERE `weekend_rule` is `previous` or `next` THE SYSTEM SHALL move an occurrence that falls on Saturday or Sunday to the previous Friday or the next Monday | bills: TestWeekendRule | — |
| R27.6 | WHERE `weekend_rule` is `none` THE SYSTEM SHALL leave the date unchanged | bills: TestWeekendRuleNone | — |
| R27.7 | THE SYSTEM SHALL produce no occurrence before `starts_on` or after `ends_on` (after the weekend shift) | bills: TestOccurrenceBounds | — |
| R27.8 | WHEN an obligation is one-off THE SYSTEM SHALL produce exactly one occurrence on its `due_on` date, with the weekend rule not applied | bills: TestOneOffOccurrence | — |
| R27.9 | IF a window spans more than 3,660 days THEN THE SYSTEM SHALL reject it with `invalid_argument` naming the window | bills: TestWindowLimit | — |
| R27.10 | THE SYSTEM SHALL return occurrences in ascending due date, each exactly once, for a window that starts or ends on a month boundary | bills: TestOccurrencesSortedNoDuplicates | — |

## R28. Obligations

| ID | Criterion | Test | Result |
|---|---|---|---|
| R28.1 | WHEN `record_obligation` is called with valid terms THE SYSTEM SHALL store the obligation and return its id | service: TestRecordObligation (int) | — |
| R28.2 | WHEN the same key and input are replayed THE SYSTEM SHALL store one obligation | service: TestRecordObligationOnce (int) | — |
| R28.2b | WHEN the key is replayed THE SYSTEM SHALL return the first response | service: TestRecordObligationReplayResponse (int) | — |
| R28.3 | IF the key was used with different input THEN THE SYSTEM SHALL answer `idempotency_conflict` | service: TestRecordObligationKeyConflict (int) | — |
| R28.3b | WHEN two calls with one new key run concurrently THE SYSTEM SHALL store one obligation | service: TestRecordObligationConcurrentKey (int) | — |
| R28.4 | WHEN `amount_kind` is `fixed` THE SYSTEM SHALL require `amount` above zero | service: TestFixedAmountRequired | — |
| R28.5 | WHEN `amount_kind` is `variable` THE SYSTEM SHALL require a typical `amount` and accept optional `amount_min` and `amount_max` with `amount_min` ≤ `amount` ≤ `amount_max` | service: TestVariableAmountRange | — |
| R28.5b | IF the range is inconsistent THEN THE SYSTEM SHALL reject with `invalid_argument` naming the field | service: TestVariableAmountRangeRejected | — |
| R28.6 | WHEN an `account` is given THE SYSTEM SHALL require it to exist, not be archived and have the obligation's currency | service: TestObligationAccountRules | — |
| R28.7 | WHEN a `category` is given THE SYSTEM SHALL require it to exist | service: TestObligationCategoryExists | — |
| R28.8 | THE SYSTEM SHALL store `late_fee` as optional non-negative minor units in the obligation's currency | service: TestLateFeeStored | — |
| R28.9 | IF `ends_on` is before `starts_on`, or `due_day` is outside 1–31, or `due_weekday` outside 0–6, or interval outside 1–60, or a recurring obligation lacks the field its frequency needs THEN THE SYSTEM SHALL reject with `invalid_argument` naming the field | service: TestObligationValidation | — |
| R28.10 | IF a one-off obligation has frequency fields, or a recurring one has `due_on`, THEN THE SYSTEM SHALL reject with `invalid_argument` naming the field | service: TestObligationKindFields | — |
| R28.11 | IF the currency is not COP, USD or EUR THEN THE SYSTEM SHALL reject with `invalid_argument` naming `currency` | service: TestObligationCurrency | — |
| R28.12 | WHEN `update_obligation` changes name, payee, amount fields, account, category, `auto_debit`, `late_fee`, notes or `ends_on` THE SYSTEM SHALL apply the change to every unpaid occurrence | service: TestUpdateObligation (int) | — |
| R28.12b | WHEN a payment is recorded THE SYSTEM SHALL store the obligation's expected amount at that moment on the payment, and later amount edits SHALL NOT change it or the commitments of a month already paid (vector: paid in January at 100, amount updated to 200, January commitments stay 100) | service: TestPaidHistoryKeepsAmount (int) | — |
| R28.12c | IF `ends_on` is set before the due date of a non-voided payment THEN THE SYSTEM SHALL reject with `precondition_failed` naming `ends_on` | service: TestEndsOnCannotErasePaidHistory (int) | — |
| R28.13 | IF `update_obligation` changes `frequency`, interval, `due_day`, `due_month`, `due_weekday`, `weekend_rule`, `starts_on`, `due_on` or `currency` and the obligation has a non-voided payment THEN THE SYSTEM SHALL reject with `precondition_failed` and a hint to end it with `ends_on` and record a new one | service: TestScheduleFieldsLockedAfterPayment | — |
| R28.14 | WHEN an obligation has no payment THE SYSTEM SHALL allow changing its schedule fields | service: TestScheduleFieldsEditableBeforePayment | — |
| R28.15 | WHEN `update_obligation` is called with the same input twice THE SYSTEM SHALL leave the same state | service: TestUpdateObligationIdempotent | — |
| R28.15b | WHEN `update_obligation` is replayed with its key THE SYSTEM SHALL return the first response | service: TestUpdateObligationReplayResponse (int) | — |
| R28.16 | WHEN `update_obligation` is called with a key used for different input THE SYSTEM SHALL answer `idempotency_conflict` | service: TestUpdateObligationKeyConflict (int) | — |
| R28.17 | WHEN an obligation is recorded THE SYSTEM SHALL store `source` and `created_at` | service: TestObligationSourceStored | — |
| R28.18 | IF a name or payee exceeds 200 characters or notes exceed 2,000 THEN THE SYSTEM SHALL reject with `invalid_argument` naming the field | service: TestObligationTextLimits | — |

## R29. Occurrences, payments and skips

| ID | Criterion | Test | Result |
|---|---|---|---|
| R29.1 | WHEN `mark_obligation_paid` names an existing expense transaction THE SYSTEM SHALL link it to the occurrence and mark it paid | service: TestMarkPaidLinksTransaction (int) | — |
| R29.1b | IF the transaction is voided, is not an expense, or has another currency than the obligation THEN THE SYSTEM SHALL reject with `invalid_argument` naming `transaction_id` | service: TestMarkPaidTransactionRules | — |
| R29.1c | IF the transaction is already linked to another occurrence THEN THE SYSTEM SHALL reject with `precondition_failed` | service: TestMarkPaidTransactionAlreadyLinked (int) | — |
| R29.2 | WHEN `mark_obligation_paid` has no `transaction_id` THE SYSTEM SHALL create one expense in the same SQL transaction, on the given or default account, in the obligation's category, dated `paid_on` (default today), and link it | service: TestMarkPaidCreatesExpense (int) | — |
| R29.2b | WHEN the created expense's amount is not given THE SYSTEM SHALL use the fixed amount, and for a variable obligation require the amount | service: TestMarkPaidAmountRules | — |
| R29.2c | IF no account is given and the obligation has none THEN THE SYSTEM SHALL reject with `invalid_argument` naming `account` | service: TestMarkPaidNeedsAccount | — |
| R29.2d | WHEN the expense is created THE SYSTEM SHALL set no allowance override: whether it counts against the weekly allowance follows its category, as for every other expense | service: TestMarkPaidAllowanceFollowsCategory (int) | — |
| R29.3 | IF the ledger write fails THEN THE SYSTEM SHALL write neither the payment nor the expense | service: TestMarkPaidAtomic (int) | — |
| R29.4 | IF `due_date` is not an occurrence of the obligation THEN THE SYSTEM SHALL reject with `invalid_argument` naming `due_date` and hint the nearest occurrence | service: TestMarkPaidNotAnOccurrence | — |
| R29.5 | IF the occurrence already has a non-voided payment THEN THE SYSTEM SHALL reject with `precondition_failed` | service: TestMarkPaidTwiceRejected (int) | — |
| R29.6 | WHEN `mark_obligation_paid` is called with `skip` true THE SYSTEM SHALL record the occurrence as skipped with no transaction | service: TestSkipOccurrence (int) | — |
| R29.6b | IF `skip` is true and a transaction or amount is given THEN THE SYSTEM SHALL reject with `invalid_argument` | service: TestSkipRejectsTransaction | — |
| R29.7 | WHEN a call is replayed with its key THE SYSTEM SHALL return the first response and write nothing | service: TestMarkPaidReplay (int) | — |
| R29.7b | IF the key was used for different input THEN THE SYSTEM SHALL answer `idempotency_conflict` | service: TestMarkPaidKeyConflict (int) | — |
| R29.7c | WHEN two calls with one new key run concurrently THE SYSTEM SHALL record one payment | service: TestMarkPaidConcurrentKey (int) | — |
| R29.8 | WHEN `void_obligation_payment` voids a payment that created its expense THE SYSTEM SHALL void the payment and that expense atomically | service: TestVoidPaymentVoidsCreatedExpense (int) | — |
| R29.8b | WHEN it voids a payment that linked an existing transaction THE SYSTEM SHALL leave that transaction untouched | service: TestVoidPaymentKeepsLinkedTransaction (int) | — |
| R29.8c | WHEN a payment is voided THE SYSTEM SHALL return its occurrence to pending or overdue and allow marking it again | service: TestVoidPaymentReopens (int) | — |
| R29.8d | IF the payment is already voided and a new key is used THEN THE SYSTEM SHALL reject with `precondition_failed` | service: TestVoidPaymentTwice | — |
| R29.8f | WHEN `void_obligation_payment` is replayed with its key THE SYSTEM SHALL return the first response and write nothing | service: TestVoidPaymentReplay (int) | — |
| R29.8g | IF the key was used for different input THEN `void_obligation_payment` SHALL answer `idempotency_conflict` | service: TestVoidPaymentKeyConflict (int) | — |
| R29.8h | WHEN two voids with one new key run concurrently THE SYSTEM SHALL void once | service: TestVoidPaymentConcurrentKey (int) | — |
| R29.8e | THE SYSTEM SHALL store `void_reason` and `voided_source` with the void | service: TestVoidPaymentStoresReason | — |
| R29.9 | IF `void_transaction` is called on a transaction linked to a non-voided payment THEN THE SYSTEM SHALL reject with `precondition_failed` and a hint to use `void_obligation_payment` | service: TestVoidLinkedTransactionRejected (int) | — |
| R29.9b | WHEN a batch void (data-api R16.9) contains a transaction linked to a non-voided payment THE SYSTEM SHALL reject the whole batch with `precondition_failed` and void nothing | service: TestVoidBatchRejectsLinkedTransaction (int); implemented and recorded in data-api D-T8, outside this phase's gate | — |
| R29.9c | WHEN a data-api edit changes the amount, date, account or currency of a transaction linked to a non-voided payment THE SYSTEM SHALL reject it with `precondition_failed`, and descriptive edits (payee, notes) remain allowed | service: TestEditLinkedTransactionRules (int); implemented and recorded in data-api D-T5, outside this phase's gate | — |
| R29.10 | WHEN an occurrence has a non-voided payment THE SYSTEM SHALL report it `paid` (or `skipped`), and otherwise `overdue` if its due date is before today and `pending` if not | service: TestOccurrenceStatus | — |

## R30. Views

| ID | Criterion | Test | Result |
|---|---|---|---|
| R30.1 | WHEN `upcoming_payments` is called with `days` THE SYSTEM SHALL return the unpaid occurrences from today through today + `days`, ascending by due date | service: TestUpcomingWindow (int) | — |
| R30.1b | THE SYSTEM SHALL also return unpaid occurrences whose due date is before today and within `overdue_days` (default 60, at most 366) under `overdue`, most overdue first | service: TestOverdueSection (int) | — |
| R30.1c | THE SYSTEM SHALL return the occurrences due today under `due_today` | service: TestDueTodaySection (int) | — |
| R30.1d | WHEN `days` is 0 THE SYSTEM SHALL return only `overdue` and `due_today` | service: TestUpcomingDaysZero (int) | — |
| R30.1e | IF `days` is negative or above 366 THEN THE SYSTEM SHALL reject with `invalid_argument` naming `days` | service: TestUpcomingDaysRange | — |
| R30.2 | THE SYSTEM SHALL return for each item the obligation id, name, payee, due date, expected amount, amount kind, currency, `auto_debit`, `late_fee`, `days_overdue` and `source` | service: TestUpcomingItemFields (int) | — |
| R30.2b | THE SYSTEM SHALL exclude paid and skipped occurrences and obligations past `ends_on` | service: TestUpcomingExcludesSettled (int) | — |
| R30.2c | WHEN an auto-debit occurrence is unpaid THE SYSTEM SHALL still list it, flagged `auto_debit` | service: TestUpcomingAutoDebitListed (int) | — |
| R30.3 | WHEN items exceed 100 THE SYSTEM SHALL cut the list at 100 | service: TestUpcomingTruncation (int) | — |
| R30.3b | WHEN the list is cut THE SYSTEM SHALL return `remaining` and a hint | service: TestUpcomingRemainingHint (int) | — |
| R30.3c | WHEN the list is cut THE SYSTEM SHALL compute totals over the whole window | service: TestUpcomingTotalsFullWindow (int) | — |
| R30.4 | THE SYSTEM SHALL give totals per currency of expected amounts for `overdue`, `due_today` and `upcoming` and never add across currencies | service: TestUpcomingTotalsPerCurrency (int) | — |
| R30.5 | WHEN a registered due source (R30.6) returns items THE SYSTEM SHALL merge them with obligations in the same ordering, marked with their `source` | service: TestUpcomingMergesSources (int) | — |
| R30.6 | THE SYSTEM SHALL define an interface through which a source returns every item due in a window, each marked paid or unpaid, and SHALL NOT copy a source's data into the obligation tables | bills: TestDueSourceNotDuplicated | — |
| R30.6c | WHEN a source has two items due in one window THE SYSTEM SHALL list both | service: TestSourceMultipleItemsInWindow (int) | — |
| R30.6d | THE SYSTEM SHALL list only unpaid source items in `upcoming_payments` and all source items in `commitments_summary` | service: TestSourcePaidItemFiltering (int) | — |
| R30.6b | IF a source fails THEN THE SYSTEM SHALL return the obligation items and name the failed source in `warnings` | service: TestUpcomingSourceFailure | — |
| R30.7 | WHEN `commitments_summary` is called with a month THE SYSTEM SHALL list, per currency, the occurrences due in that month with the sum of fixed expected amounts and, separately, the sum of typical amounts of variable ones | service: TestCommitmentsSummary (int) | — |
| R30.7b | THE SYSTEM SHALL count each occurrence in the month of its (weekend-adjusted) due date, whatever its status, using the amount stored on its payment when it has one and the current terms otherwise | service: TestCommitmentsCountsAllStatuses (int) | — |
| R30.7c | THE SYSTEM SHALL include registered source items in `commitments_summary` under their `source` | service: TestCommitmentsIncludesSources (int) | — |
| R30.7d | IF the month is malformed THEN THE SYSTEM SHALL reject with `invalid_argument` naming `month` | service: TestCommitmentsMonthValidation | — |
| R30.8 | THE SYSTEM SHALL write nothing when answering `upcoming_payments` or `commitments_summary` | service: TestViewsWriteNothing (int) | — |
| R30.9 | THE SYSTEM SHALL give the same answer for the same data and the same clock date | service: TestViewsDeterministic (int) | — |

## R31. MCP tools

| ID | Criterion | Test | Result |
|---|---|---|---|
| R31.1 | THE SYSTEM SHALL expose `record_obligation`, `update_obligation`, `mark_obligation_paid`, `void_obligation_payment`, `upcoming_payments` and `commitments_summary` | tools: TestBillToolsRegistered | — |
| R31.2 | THE SYSTEM SHALL mark `upcoming_payments` and `commitments_summary` read-only and the other four writes | tools: TestBillToolsRisk | — |
| R31.3 | WHILE write tools are disabled THE SYSTEM SHALL not list the four write tools | mcpserver: TestReadOnlyHidesBillWrites | — |
| R31.3b | WHILE write tools are disabled THE SYSTEM SHALL reject a direct call to them | mcpserver: TestReadOnlyRejectsBillCalls | — |
| R31.4 | THE SYSTEM SHALL describe each tool in plain words with an example, including "my internet bill is 90,000 a month on the 15th" for `record_obligation` | tools: TestBillToolDescriptions | — |
| R31.5 | WHEN `record_obligation` receives that example (name, amount `"90000"`, frequency `monthly`, `due_day` 15, currency COP) THE SYSTEM SHALL store a fixed monthly obligation due on the 15th | tools: TestRecordObligationNaturalExample (int) | — |
| R31.6 | THE SYSTEM SHALL keep the whole tool list within 30 tools | tools: TestToolCountBudget30 | — |
| R31.7 | THE SYSTEM SHALL record `source` `mcp` on rows written through these tools | tools: TestBillWritesRecordSource (int) | — |
| R31.8 | THE SYSTEM SHALL answer errors with the existing error text and field names | tools: TestBillErrorsNamed | — |
| R31.9 | THE SYSTEM SHALL NOT write payees or notes of obligations to logs | tools: TestBillLogsOmitFreeText (int) | — |

## R32. Export format 3

| ID | Criterion | Test | Result |
|---|---|---|---|
| R32.1 | WHEN `luka export` runs THE SYSTEM SHALL write `obligations` and `obligation_payments` with `format` 3 | export: TestExportFormat3Bills (int) | — |
| R32.2 | WHEN a format 1 or 2 export is imported THE SYSTEM SHALL create both tables empty | export: TestImportLegacyEmptyBills (int) | — |
| R32.3 | WHEN a format 3 export is imported THE SYSTEM SHALL restore every row with identical values | export: TestExportImportBillsRoundTrip (int) | — |
| R32.4 | IF an imported obligation or payment violates a CHECK, foreign key or the ledger rules THEN THE SYSTEM SHALL reject the whole import | export: TestImportRejectsInvalidBills (int) | — |
| R32.5 | THE SYSTEM SHALL NOT export `idempotency_records` | export: TestExportOmitsIdempotency | — |

## Open questions for the owner (none blocks the work)

1. **Reminders.** This spec leaves the data and the "overdue / due today" query ready; the notification channel (ntfy, Telegram, email, or a daily Claude routine that calls `upcoming_payments`) is an owner decision and is not implemented here.
2. **National holidays.** Only Saturdays and Sundays are shifted. Colombian holidays need a maintained calendar (a table of dates the owner edits, or a library); if wanted it is a later card.
3. **Auto-debit.** An auto-debit occurrence stays unpaid until the owner or a tool marks it paid; automatic marking from the statement is not done.
4. **Allowance.** Bills paid through `mark_obligation_paid` count against the weekly allowance only if their category does (existing rule); a per-obligation override is not provided.
5. **Ending an obligation by mistake.** An obligation cannot be deleted or voided in this phase; an erroneous one is ended with `ends_on` equal to its start date and its single occurrence skipped.
