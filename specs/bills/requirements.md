---
feature: bills
spec_status: approved
card_exception: personal repository; no company card or kanban id
format_exception: this repository's established spec format (front matter above, no company nine-field header)
harness: null
---

# Bills and recurring obligations: requirements

Owner priority 2026-12-23: **stop paying late fees**, and know which expected income (salaries, regular client payments) has not arrived. Luka must know every payment that falls due (subscriptions, rent, utilities, phone, insurance, one-off invoices), say what is due today, what is overdue and what comes next, and link each occurrence to the transaction that paid it. Debt installments (phase 9) appear in the same view without copying their data. Builds on schema version 4 (data-api D-T2, merged). Evidence: [benchmark](../../docs/research/benchmark-finance-apis.md); [ADR 0007](../../docs/adr/0007-bills-model.md).

## Scope

In: recurring obligations and recurring expected income, the same entity with a `direction` of `outflow` or `inflow` (weekly, monthly, yearly, every N periods) and one-off payments with a due date; fixed or variable expected amounts; due-day rule for short months and weekends; auto-debit flag; optional late fee; start and end dates; occurrences computed on demand; `mark paid`, `skip` and undo; the views `upcoming_payments` (overdue, today, upcoming) and monthly commitments; a source interface through which debts add their installments; `pending_confirmations` and server instructions that make the client ask the owner; a daily ntfy reminder; MCP tools; migration 0005; export format 3.

Out: reminder channels other than ntfy, national holidays (open question 1), bank auto-detection of payments, paying from Luka, variable-rate or prorated bills, any automatic creation of transactions (owner decision 1), REST routes (follows data-api), investments.

## Rules that hold for every task

- The 12 original tools and the data-api tools keep behavior, except the guards on transactions linked to a payment (R29.9, R29.9b, R29.9c); `TestNetWorth` is untouched.
- **No floats for money.** Money is integer minor units, decimal strings in major units at interfaces (`"90000.00"`); an interface amount with more than two decimals is rejected with `invalid_argument`, for every currency including COP, as the existing money model does, and never rounded (R28.19); internal computations round half-even.
- Dates are `YYYY-MM-DD` in the service location (America/Bogota by default); "today" is the service clock's local date.
- Every new write tool takes an `idempotency_key`; keys, hashes and the original response live in `idempotency_records` (migration 0004) in the same SQL transaction as the write.
- Every row written by a tool stores its origin in `source` (the reminder-state singleton, written only by the job, is exempt). Corrections never delete: payments get `voided_at`.
- Free text is data; no tool acts on it. Limits: names, payees 200 characters, notes 2,000.
- `obligations` and `obligation_payments` carry `rev` (default 0) and are not tracked entities of the data-api change log.
- Each criterion is one verifiable behavior with a named test; `(int)` marks an integration test on a SQLite file.

## R26. Schema and migration 0005

| ID | Criterion | Test | Result |
|---|---|---|---|
| R26.1 | WHEN a version-4 database is opened THE SYSTEM SHALL migrate it to version 5 in one SQL transaction | store: TestMigrate4To5Bills (int) | — |
| R26.2 | WHEN migrating THE SYSTEM SHALL keep every existing row with identical values | store: TestMigrate5BillsKeepsRows (int) | — |
| R26.3 | IF any statement fails THEN THE SYSTEM SHALL leave the database at version 4, unchanged | store: TestMigrate5BillsRollsBack (int, failure injected per phase) | — |
| R26.4 | IF `foreign_key_check` reports a row THEN THE SYSTEM SHALL abort before commit | store: TestMigrate5BillsForeignKeyAbort (int) | — |
| R26.5 | THE SYSTEM SHALL have, for every foreign key of every new table, an index whose first column is the key column | store: TestMigrate5BillsForeignKeysIndexed (int) | — |
| R26.6 | THE SYSTEM SHALL declare a primary key on every new table and create every new table `STRICT` | store: TestBillsPrimaryKeys (int) | — |
| R26.6b | THE SYSTEM SHALL declare NOT NULL on every required column of the new tables | store: TestBillsNotNull (int) | — |
| R26.6c | THE SYSTEM SHALL declare `ON DELETE RESTRICT` on every foreign key of the new tables | store: TestBillsRestrict (int) | — |
| R26.7 | WHEN a synthetic version-4 database is migrated THE SYSTEM SHALL give the same balances, totals and allowance weeks as before | store: TestMigrate5BillsSameFigures (int) | — |
| R26.8 | THE SYSTEM SHALL reject at the database, by CHECK, an obligation whose kind, direction, frequency, amount kind or weekend rule is outside its allowed values | store: TestObligationChecks (int) | — |
| R26.8b | THE SYSTEM SHALL reject at the database, by CHECK, an `inflow` obligation with a late fee or `auto_debit` set | store: TestInflowChecks (int) | — |
| R26.9 | THE SYSTEM SHALL allow at most one non-voided payment per obligation and due date, by a unique index | store: TestPaymentUniquePerOccurrence | — |
| R26.9b | THE SYSTEM SHALL allow at most one non-voided payment per transaction, by a unique index, so a transaction freed by a void can be linked again | store: TestPaymentUniquePerTransaction | — |
| R26.9c | THE SYSTEM SHALL reject at the database, by CHECK, `amount_min` or `amount_max` on a fixed obligation, `amount_min` above `amount`, `amount` above `amount_max`, and a non-positive `expected_amount` | store: TestAmountChecks (int) | — |
| R26.10 | THE SYSTEM SHALL have a table `reminder_state` with at most one row holding `last_run_on`, `attempt_day`, `attempts` and `next_attempt_at` | store: TestReminderStateTable (int) | — |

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
| R27.8 | WHEN an obligation is one-off THE SYSTEM SHALL produce exactly one occurrence on its `due_on` date, with the weekend rule not applied; its `starts_on` is `due_on` and its `ends_on` is empty | bills: TestOneOffOccurrence | — |
| R27.9 | IF a window spans more than 3,660 days THEN THE SYSTEM SHALL reject it with `invalid_argument` naming the window | bills: TestWindowLimit | — |
| R27.10 | THE SYSTEM SHALL return occurrences in ascending due date, each exactly once, for a window that starts or ends on a month boundary | bills: TestOccurrencesSortedNoDuplicates | — |
| R27.11 | WHEN the window is `[today − overdue_days, today + days]` THE SYSTEM SHALL include an occurrence due exactly on either end (vectors: today 2026-12-23, `days` 3 includes 2026-12-26 and excludes 2026-12-27; `overdue_days` 60 includes 2026-10-24 and excludes 2026-10-23) | bills: TestWindowBoundsInclusive | — |
| R27.12 | WHEN a weekend shift moves an occurrence across a month boundary THE SYSTEM SHALL count it in the month of the shifted date (vector: due 2027-05-01, a Saturday, `next` gives Monday 2027-05-03; due 2027-05-01 `previous` gives Friday 2027-04-30, which belongs to April) | bills: TestWeekendShiftAcrossMonth | — |
| R27.13 | WHEN a monthly obligation has interval n above 1 and `due_day` before `starts_on`'s day THE SYSTEM SHALL produce the first occurrence in the month of `starts_on` if its date is on or after `starts_on`, else n months later (vector: `starts_on` 2026-01-20, `due_day` 15, n 3 gives 2026-04-15) | bills: TestIntervalFirstOccurrence | — |
| R27.14 | WHEN a yearly obligation's day does not exist in the target year's month THE SYSTEM SHALL use that month's last day (29 February in a common year gives 28) | bills: TestYearlyClamp | — |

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
| R28.7 | WHEN a `category` is given on an `outflow` THE SYSTEM SHALL require it to exist, and IF an `inflow` gives a category THEN reject with `invalid_argument` naming `category` | service: TestObligationCategoryRules | — |
| R28.8 | THE SYSTEM SHALL store `late_fee` as optional non-negative minor units in the obligation's currency | service: TestLateFeeStored | — |
| R28.9 | IF `ends_on` is before `starts_on`, or `due_day` is outside 1–31, or `due_weekday` outside 0–6, or interval outside 1–60, or a recurring obligation lacks the field its frequency needs THEN THE SYSTEM SHALL reject with `invalid_argument` naming the field | service: TestObligationValidation | — |
| R28.20 | WHEN `record_obligation` omits `direction` THE SYSTEM SHALL store `outflow`, and WHEN it gives a value other than `outflow` or `inflow` THE SYSTEM SHALL reject with `invalid_argument` naming `direction` | service: TestDirectionDefaultsToOutflow | — |
| R28.21 | IF an `inflow` obligation sets `late_fee` or `auto_debit` THEN THE SYSTEM SHALL reject with `invalid_argument` naming the field | service: TestInflowRejectsLateFeeAndAutoDebit | — |
| R28.22 | WHEN `record_obligation` receives an income example (name "salary", amount `"4500000"`, `direction` `inflow`, monthly, `due_day` 30, COP) THE SYSTEM SHALL store a fixed monthly inflow due on the 30th | service: TestRecordInflowExample (int) | — |
| R28.10 | IF a one-off obligation has frequency fields, or a recurring one has `due_on`, THEN THE SYSTEM SHALL reject with `invalid_argument` naming the field | service: TestObligationKindFields | — |
| R28.11 | IF the currency is not COP, USD or EUR THEN THE SYSTEM SHALL reject with `invalid_argument` naming `currency` | service: TestObligationCurrency | — |
| R28.12 | WHEN `update_obligation` changes name, payee, amount fields, account, category, `auto_debit`, `late_fee`, notes or `ends_on` THE SYSTEM SHALL apply the change to every unpaid occurrence | service: TestUpdateObligation (int) | — |
| R28.12b | WHEN a payment is recorded THE SYSTEM SHALL store the obligation's expected amount at that moment on the payment | service: TestPaymentStoresExpectedAmount (int) | — |
| R28.12d | WHEN the obligation's amount is later updated THE SYSTEM SHALL leave the amount stored on existing payments unchanged | service: TestPaidAmountUnchangedByUpdate (int) | — |
| R28.12e | WHEN the obligation's amount is later updated THE SYSTEM SHALL leave the commitments of a month already paid unchanged (vector: paid in January at 100, amount updated to 200, January commitments stay 100) | service: TestPaidMonthCommitmentsStable (int) | — |
| R28.12c | IF `ends_on` is set before the due date of a non-voided payment THEN THE SYSTEM SHALL reject with `precondition_failed` naming `ends_on` | service: TestEndsOnCannotErasePaidHistory (int) | — |
| R28.13 | IF `update_obligation` changes `frequency`, interval, `due_day`, `due_month`, `due_weekday`, `weekend_rule`, `starts_on`, `due_on`, `currency` or `direction` and the obligation has a non-voided payment THEN THE SYSTEM SHALL reject with `precondition_failed` and a hint to end it with `ends_on` and record a new one | service: TestScheduleFieldsLockedAfterPayment | — |
| R28.14 | WHEN an obligation has no payment THE SYSTEM SHALL allow changing its schedule fields | service: TestScheduleFieldsEditableBeforePayment | — |
| R28.15 | WHEN `update_obligation` is called with the same input twice THE SYSTEM SHALL leave the same state | service: TestUpdateObligationIdempotent | — |
| R28.15b | WHEN `update_obligation` is replayed with its key THE SYSTEM SHALL return the first response | service: TestUpdateObligationReplayResponse (int) | — |
| R28.16 | WHEN `update_obligation` is called with a key used for different input THE SYSTEM SHALL answer `idempotency_conflict` | service: TestUpdateObligationKeyConflict (int) | — |
| R28.17 | WHEN an obligation is recorded THE SYSTEM SHALL store `source` and `created_at` | service: TestObligationSourceStored | — |
| R28.18 | IF a name or payee exceeds 200 characters or notes exceed 2,000 THEN THE SYSTEM SHALL reject with `invalid_argument` naming the field | service: TestObligationTextLimits | — |
| R28.19 | IF an amount has more than two decimals THEN THE SYSTEM SHALL reject with `invalid_argument` naming the field, and accept up to two (vectors: `"90000.555"` COP rejected, `"90000.50"` COP accepted, `"90000"` accepted, `"12.345"` USD rejected, `"12.34"` USD accepted) | service: TestAmountPrecisionRejected | — |

## R29. Occurrences, payments and skips

| ID | Criterion | Test | Result |
|---|---|---|---|
| R29.1 | WHEN `mark_obligation_paid` names an existing expense transaction (outflow) or income transaction (inflow) THE SYSTEM SHALL link it to the occurrence and mark it paid, or received for an inflow | service: TestMarkPaidLinksTransaction (int) | — |
| R29.1b | IF the transaction is voided, is not an expense for an outflow or not an income for an inflow, or has another currency than the obligation THEN THE SYSTEM SHALL reject with `invalid_argument` naming `transaction_id` | service: TestMarkPaidTransactionRules | — |
| R29.1c | IF the transaction is already linked to another occurrence THEN THE SYSTEM SHALL reject with `precondition_failed` | service: TestMarkPaidTransactionAlreadyLinked (int) | — |
| R29.2 | WHEN `mark_obligation_paid` has no `transaction_id` THE SYSTEM SHALL create one expense (outflow, in the category of R29.2e) or one income (inflow) in the same SQL transaction, on the given or default account, dated `paid_on` (default today), and link it | service: TestMarkPaidCreatesExpense (int) | — |
| R29.2b | WHEN the created expense's amount is not given THE SYSTEM SHALL use the fixed amount, and for a variable obligation require the amount | service: TestMarkPaidAmountRules | — |
| R29.2c | IF no account is given and the obligation has none THEN THE SYSTEM SHALL reject with `invalid_argument` naming `account` | service: TestMarkPaidNeedsAccount | — |
| R29.2f | IF the account used to pay (given, or the obligation's) is archived or has another currency than the obligation THEN THE SYSTEM SHALL reject with `invalid_argument` naming `account` and write nothing | service: TestMarkPaidAccountCurrencyAndArchived (int) | — |
| R29.2g | THE SYSTEM SHALL run the linking checks (transaction not voided and not linked elsewhere, occurrence not already paid) inside the write transaction, so a concurrent `void_transaction` or a second mark cannot both succeed | service: TestMarkPaidRacesVoidAndMark (int, `-race`) | — |
| R29.2h | IF `paid_on` is given together with `transaction_id` THEN THE SYSTEM SHALL reject with `invalid_argument` naming `paid_on` (the transaction carries its own date) | service: TestPaidOnWithTransactionRejected | — |
| R29.2i | WHEN `mark_obligation_paid` creates a transaction THE SYSTEM SHALL derive its idempotency from the call's key so a replay creates no second transaction | service: TestMarkPaidReplayNoSecondTransaction (int) | — |
| R29.2e | WHEN `mark_obligation_paid` creates an expense (outflow) THE SYSTEM SHALL use the given `category`, else the obligation's, and IF neither exists THEN reject with `invalid_argument` naming `category`, writing nothing; an income (inflow) has no category, as in the existing ledger | service: TestMarkPaidCategoryRules (int) | — |
| R29.2d | WHEN the expense is created THE SYSTEM SHALL set no allowance override: whether it counts against the weekly allowance follows its category, as for every other expense | service: TestMarkPaidAllowanceFollowsCategory (int) | — |
| R29.3 | IF the ledger write fails THEN THE SYSTEM SHALL write neither the payment nor the expense | service: TestMarkPaidAtomic (int) | — |
| R29.4 | IF `due_date` is not an occurrence of the obligation THEN THE SYSTEM SHALL reject with `invalid_argument` naming `due_date` and hint the nearest occurrence | service: TestMarkPaidNotAnOccurrence | — |
| R29.5 | IF the occurrence already has a non-voided payment THEN THE SYSTEM SHALL reject with `precondition_failed` | service: TestMarkPaidTwiceRejected (int) | — |
| R29.6 | WHEN `mark_obligation_paid` is called with `skip` true THE SYSTEM SHALL record the occurrence as skipped with no transaction | service: TestSkipOccurrence (int) | — |
| R29.6b | IF `skip` is true and a transaction or amount is given THEN THE SYSTEM SHALL reject with `invalid_argument` | service: TestSkipRejectsTransaction | — |
| R29.7 | WHEN a call is replayed with its key THE SYSTEM SHALL return the first response and write nothing | service: TestMarkPaidReplay (int) | — |
| R29.7b | IF the key was used for different input THEN THE SYSTEM SHALL answer `idempotency_conflict` | service: TestMarkPaidKeyConflict (int) | — |
| R29.7c | WHEN two calls with one new key run concurrently THE SYSTEM SHALL record one payment | service: TestMarkPaidConcurrentKey (int) | — |
| R29.8 | WHEN `void_obligation_payment` voids a payment that created its transaction (expense or income) THE SYSTEM SHALL void the payment and that transaction atomically | service: TestVoidPaymentVoidsCreatedExpense (int) | — |
| R29.8b | WHEN it voids a payment that linked an existing transaction THE SYSTEM SHALL leave that transaction untouched | service: TestVoidPaymentKeepsLinkedTransaction (int) | — |
| R29.8c | WHEN a payment is voided THE SYSTEM SHALL return its occurrence to pending or overdue and allow marking it again | service: TestVoidPaymentReopens (int) | — |
| R29.8d | IF the payment is already voided and a new key is used THEN THE SYSTEM SHALL reject with `precondition_failed` | service: TestVoidPaymentTwice | — |
| R29.8f | WHEN `void_obligation_payment` is replayed with its key THE SYSTEM SHALL return the first response and write nothing | service: TestVoidPaymentReplay (int) | — |
| R29.8g | IF the key was used for different input THEN `void_obligation_payment` SHALL answer `idempotency_conflict` | service: TestVoidPaymentKeyConflict (int) | — |
| R29.8h | WHEN two voids with one new key run concurrently THE SYSTEM SHALL void once | service: TestVoidPaymentConcurrentKey (int) | — |
| R29.8i | WHEN a payment that linked an existing transaction is voided THE SYSTEM SHALL allow linking that transaction to an occurrence again | service: TestRelinkAfterVoid (int) | — |
| R29.8e | THE SYSTEM SHALL store `void_reason` and `voided_source` with the void | service: TestVoidPaymentStoresReason | — |
| R29.9 | IF `void_transaction` is called on a transaction linked to a non-voided payment THEN THE SYSTEM SHALL reject with `precondition_failed` and a hint to use `void_obligation_payment` | service: TestVoidLinkedTransactionRejected (int) | — |
| R29.9b | WHEN a batch void (data-api R16.9) contains a transaction linked to a non-voided payment THE SYSTEM SHALL reject the whole batch with `precondition_failed` and void nothing | service: TestVoidBatchRejectsLinkedTransaction (int); implemented and recorded in data-api D-T8, outside this phase's gate | — |
| R29.9c | WHEN a data-api edit changes the amount, date, account or currency of a transaction linked to a non-voided payment THE SYSTEM SHALL reject it with `precondition_failed` | service: TestEditLinkedTransactionRejected (int); implemented and recorded in data-api D-T5, outside this phase's gate | — |
| R29.9d | WHEN a data-api edit changes only the payee or notes of a transaction linked to a non-voided payment THE SYSTEM SHALL accept it | service: TestEditLinkedTransactionDescriptiveAllowed (int); implemented and recorded in data-api D-T5, outside this phase's gate | — |
| R29.10 | WHEN an occurrence has a non-voided payment THE SYSTEM SHALL report it `paid` (or `skipped`), and otherwise `overdue` if its due date is before today and `pending` if not | service: TestOccurrenceStatus | — |
| R29.11 | THE SYSTEM SHALL create no bill-related transaction, outflow or inflow, from any view, background job or reminder, and from a tool only as part of an explicit `mark_obligation_paid` call that does not skip, whatever the obligation's `auto_debit` flag; the existing finance tools keep writing the transactions their callers ask for | service: TestNoTransactionWithoutMarkPaid (int); the test also records an expense, an income and a transfer with the existing tools and sees them written | — |
| R29.11b | THE SYSTEM SHALL write no income for an `inflow` occurrence until `mark_obligation_paid` confirms it | service: TestNoIncomeWithoutConfirmation (int) | — |
| R29.13 | THE SYSTEM SHALL NOT count an unconfirmed `inflow` occurrence in any balance, net worth or `week_allowance` | service: TestUnconfirmedInflowNotCounted (int) | — |
| R29.14 | WHEN an inflow is confirmed THE SYSTEM SHALL write an ordinary income that follows the existing income and allowance rules | service: TestConfirmedInflowIsOrdinaryIncome (int) | — |
| R29.12 | WHEN an obligation is auto-debit and its occurrence is due or overdue THE SYSTEM SHALL keep it unpaid until confirmed | service: TestAutoDebitStaysPendingUntilConfirmed (int) | — |

## R30. Views

| ID | Criterion | Test | Result |
|---|---|---|---|
| R30.1 | WHEN `upcoming_payments` is called with `days` THE SYSTEM SHALL return the unpaid occurrences from today through today + `days`, ascending by due date | service: TestUpcomingWindow (int) | — |
| R30.1b | THE SYSTEM SHALL also return unpaid occurrences whose due date is before today and within `overdue_days` (default 60, at most 366) under `overdue`, most overdue first | service: TestOverdueSection (int) | — |
| R30.1c | THE SYSTEM SHALL return the occurrences due today under `due_today` | service: TestDueTodaySection (int) | — |
| R30.1d | WHEN `days` is 0 THE SYSTEM SHALL return only `overdue` and `due_today` | service: TestUpcomingDaysZero (int) | — |
| R30.1e | IF `days` is negative or above 366 THEN THE SYSTEM SHALL reject with `invalid_argument` naming `days` | service: TestUpcomingDaysRange | — |
| R30.1g | IF `overdue_days` of `pending_confirmations` is outside 0–366 THEN THE SYSTEM SHALL reject with `invalid_argument` naming `overdue_days` | service: TestPendingOverdueDaysRange | — |
| R30.1f | IF `overdue_days` is below 0 or above 366 THEN THE SYSTEM SHALL reject with `invalid_argument` naming `overdue_days` | service: TestOverdueDaysRange | — |
| R30.2 | THE SYSTEM SHALL return for each item the obligation id, name, payee, due date, expected amount, amount kind, currency, `auto_debit`, `late_fee`, `days_overdue`, `source` and `item_id` | service: TestUpcomingItemFields (int) | — |
| R30.2b | THE SYSTEM SHALL exclude paid and skipped occurrences from `upcoming_payments` | service: TestUpcomingExcludesSettled (int) | — |
| R30.2d | WHERE `ends_on` is before today THE SYSTEM SHALL still list unpaid occurrences due on or before `ends_on` within `overdue_days`, and generate none after it (vector: `ends_on` 2026-12-20, unpaid due 2026-12-15, today 2026-12-23, listed as overdue) | service: TestEndedObligationOverdueStillListed (int) | — |
| R30.2c | WHEN an auto-debit occurrence is unpaid THE SYSTEM SHALL still list it, flagged `auto_debit` | service: TestUpcomingAutoDebitListed (int) | — |
| R30.3 | WHEN items exceed 100 THE SYSTEM SHALL cut the list at 100 | service: TestUpcomingTruncation (int) | — |
| R30.3b | WHEN the list is cut THE SYSTEM SHALL return `remaining` and a hint | service: TestUpcomingRemainingHint (int) | — |
| R30.3c | WHEN the list is cut THE SYSTEM SHALL compute totals over the whole window | service: TestUpcomingTotalsFullWindow (int) | — |
| R30.4 | THE SYSTEM SHALL give totals per currency of expected amounts for `overdue`, `due_today` and `upcoming`, separately for `outflow` and `inflow`, never netting them and never adding across currencies | service: TestUpcomingTotalsPerCurrency (int) | — |
| R30.4b | THE SYSTEM SHALL show expected income in `upcoming_payments` marked with `direction` `inflow` | service: TestUpcomingShowsInflowMarked (int) | — |
| R30.5 | WHEN a registered due source (R30.6) returns items THE SYSTEM SHALL merge them with obligations in the same ordering, marked with their `source` and `auto_debit` (false unless the source says otherwise) | service: TestUpcomingMergesSources (int) | — |
| R30.5b | WHEN items tie on due date THE SYSTEM SHALL order them by name, then source, then id, so the order and the 100-item cut are deterministic | service: TestUpcomingTieBreakDeterministic (int) | — |
| R30.6 | THE SYSTEM SHALL define an interface through which a source returns every item due in a window, each marked paid or unpaid | bills: TestDueSourceInterface | — |
| R30.6e | THE SYSTEM SHALL NOT copy a source's data into the obligation tables | service: TestSourceDataNotCopied (int, fake source, both tables compared before and after every view call) | — |
| R30.6f | THE SYSTEM SHALL require a source to return every item whose due date is in the window, including paid items of closed, non-voided debts, so `commitments_summary` counts them (an item of a voided debt is not returned) | service: TestSourceClosedDebtInCommitments (int) | — |
| R30.6c | WHEN a source has two items due in one window THE SYSTEM SHALL list both | service: TestSourceMultipleItemsInWindow (int) | — |
| R30.6d | THE SYSTEM SHALL list only unpaid source items in `upcoming_payments` and all source items in `commitments_summary` | service: TestSourcePaidItemFiltering (int) | — |
| R30.6b | IF a source fails THEN THE SYSTEM SHALL return the obligation items and name the failed source in `warnings` | service: TestUpcomingSourceFailure | — |
| R30.7 | WHEN `commitments_summary` is called with a month THE SYSTEM SHALL list, per currency, the occurrences due in that month with the sum of fixed expected amounts and, separately, the sum of typical amounts of variable ones, for outflows (`fixed_commitments`) and inflows (`fixed_income`) | service: TestCommitmentsSummary (int) | — |
| R30.7e | THE SYSTEM SHALL return per currency `difference` = fixed income minus fixed commitments, exact in minor units and negative when commitments exceed income | service: TestCommitmentsDifference (int) | — |
| R30.7b | THE SYSTEM SHALL count each occurrence in the month of its (weekend-adjusted) due date, whatever its status, using the amount stored on its payment when it has one and the current terms otherwise | service: TestCommitmentsCountsAllStatuses (int) | — |
| R30.7c | THE SYSTEM SHALL include registered source items in `commitments_summary` under their `source` | service: TestCommitmentsIncludesSources (int) | — |
| R30.7d | IF the month is malformed THEN THE SYSTEM SHALL reject with `invalid_argument` naming `month` | service: TestCommitmentsMonthValidation | — |
| R30.8 | THE SYSTEM SHALL write nothing when answering `upcoming_payments` or `commitments_summary` | service: TestViewsWriteNothing (int) | — |
| R30.9 | THE SYSTEM SHALL give the same answer for the same data and the same clock date | service: TestViewsDeterministic (int) | — |
| R30.11 | THE SYSTEM SHALL sum amounts with checked arithmetic and reject a total that overflows int64 with `invalid_argument` | service: TestTotalsOverflowRejected | — |
| R30.10 | WHEN `pending_confirmations` is called THE SYSTEM SHALL return the unpaid occurrences due today or earlier, within `overdue_days` (default 60), from obligations and sources, most overdue first, each with a plain `question`: "Your internet bill of 90000.00 COP was due on 2026-12-15: did you pay it?" for an outflow and "Your salary of 4500000.00 COP was due on 2026-12-30: did you get paid?" for an inflow | service: TestPendingConfirmations (int) | — |
| R30.10b | THE SYSTEM SHALL list nothing under `pending_confirmations` that is paid, skipped or due after today | service: TestPendingConfirmationsExcludesSettled (int) | — |
| R30.10c | THE SYSTEM SHALL return for a variable obligation its typical amount and range so the client can ask for the actual amount | service: TestPendingVariableHint (int) | — |
| R30.10d | THE SYSTEM SHALL give each `pending_confirmations` item a `confirm_with` naming the tool that records its payment: `mark_obligation_paid` for obligations and the source's own tool (for example `record_debt_payment`) for source items | service: TestPendingConfirmWithField (int) | — |

## R31. MCP tools

| ID | Criterion | Test | Result |
|---|---|---|---|
| R31.1 | THE SYSTEM SHALL expose `record_obligation`, `update_obligation`, `mark_obligation_paid`, `void_obligation_payment`, `upcoming_payments`, `commitments_summary` and `pending_confirmations` | tools: TestBillToolsRegistered | — |
| R31.2 | THE SYSTEM SHALL mark `upcoming_payments`, `commitments_summary` and `pending_confirmations` read-only and the other four writes | tools: TestBillToolsRisk | — |
| R31.3 | WHILE write tools are disabled THE SYSTEM SHALL not list the four write tools | mcpserver: TestReadOnlyHidesBillWrites | — |
| R31.3b | WHILE write tools are disabled THE SYSTEM SHALL reject a direct call to them | mcpserver: TestReadOnlyRejectsBillCalls | — |
| R31.4 | THE SYSTEM SHALL describe each tool in plain words with an example, including "my internet bill is 90,000 a month on the 15th" for `record_obligation` | tools: TestBillToolDescriptions | — |
| R31.5 | WHEN `record_obligation` receives that example (name, amount `"90000"`, frequency `monthly`, `due_day` 15, currency COP) THE SYSTEM SHALL store a fixed monthly obligation due on the 15th | tools: TestRecordObligationNaturalExample (int) | — |
| R31.5b | THE SYSTEM SHALL describe `direction` in `record_obligation` with the income example "my salary is 4,500,000 on the 30th" | tools: TestRecordObligationDescribesIncome | — |
| R31.6 | THE SYSTEM SHALL keep the whole tool list within 30 tools | tools: TestToolCountBudget30 | — |
| R31.7 | THE SYSTEM SHALL record `source` `mcp` on rows written through these tools | tools: TestBillWritesRecordSource (int) | — |
| R31.8 | THE SYSTEM SHALL answer errors with the existing error text and field names | tools: TestBillErrorsNamed | — |
| R31.9 | THE SYSTEM SHALL NOT write payees or notes of obligations to logs | tools: TestBillLogsOmitFreeText (int) | — |
| R31.10 | THE SYSTEM SHALL put in the MCP server `instructions` (initialize) that the client checks `pending_confirmations` at the start of a conversation and asks the owner whether each item was paid | mcpserver: TestInstructionsAskPendingConfirmations | — |
| R31.11 | THE SYSTEM SHALL describe in the instructions that, for an item whose `confirm_with` is `mark_obligation_paid`, a "yes" is followed by that call (amount editable for variable bills, account from the obligation or given), that other items are confirmed with the tool named in `confirm_with`, and that a "no" leaves the occurrence pending | mcpserver: TestInstructionsExplainYesNo | — |
| R31.12 | THE SYSTEM SHALL keep the instructions' existing guidance unchanged | mcpserver: TestInstructionsKeepExistingText | — |

## R32. Export format 3

| ID | Criterion | Test | Result |
|---|---|---|---|
| R32.1 | WHEN `luka export` runs THE SYSTEM SHALL write `obligations` and `obligation_payments` with `format` 3 | export: TestExportFormat3Bills (int) | — |
| R32.2 | WHEN a format 1 or 2 export is imported THE SYSTEM SHALL create both tables empty | export: TestImportLegacyEmptyBills (int) | — |
| R32.3 | WHEN a format 3 export is imported THE SYSTEM SHALL restore every row with identical values | export: TestExportImportBillsRoundTrip (int) | — |
| R32.4 | IF an imported obligation or payment violates a CHECK, foreign key or the ledger rules THEN THE SYSTEM SHALL reject the whole import | export: TestImportRejectsInvalidBills (int) | — |
| R32.5 | THE SYSTEM SHALL NOT export `idempotency_records` | export: TestExportOmitsIdempotency | — |
| R32.6 | THE SYSTEM SHALL NOT export `reminder_state` (state of the reminder job, including attempts) | export: TestExportOmitsReminderState | — |

## R33. Reminders by ntfy (owner decision 2)

| ID | Criterion | Test | Result |
|---|---|---|---|
| R33.1 | WHEN both `LUKA_NTFY_URL` (the full topic URL) and `LUKA_NTFY_TOKEN` are set THE SYSTEM SHALL enable reminders | reminder: TestEnabledWithBothVars | — |
| R33.2 | IF either variable is unset THEN THE SYSTEM SHALL send nothing | reminder: TestDisabledSendsNothing | — |
| R33.2b | IF either variable is unset THEN THE SYSTEM SHALL log once at startup that reminders are off | reminder: TestDisabledLogsOnce | — |
| R33.2c | IF `LUKA_NTFY_URL` is not `https` (loopback hosts excepted) or does not parse THEN THE SYSTEM SHALL keep reminders off, log the reason once and keep serving | reminder: TestNonHTTPSURLRefused | — |
| R33.3 | THE SYSTEM SHALL read the send time from `LUKA_REMINDER_TIME` (`HH:MM`, default `07:00`) in the service location | reminder: TestSendTimeConfig | — |
| R33.3b | IF `LUKA_REMINDER_TIME` is malformed THEN THE SYSTEM SHALL log the error, keep reminders off and keep serving | reminder: TestMalformedTimeKeepsServing | — |
| R33.4 | WHEN the local time reaches the send time and the day has not been handled THE SYSTEM SHALL publish one message with the outflows due today, overdue and due in the next 3 days | reminder: TestPublishesDailyMessage | — |
| R33.4e | THE SYSTEM SHALL add to the message the inflows due today or overdue and not confirmed, in their own section phrased as a question ("did your salary come in?") | reminder: TestMessageIncludesUnconfirmedIncome | — |
| R33.4f | THE SYSTEM SHALL NOT list inflows due only in the next 3 days | reminder: TestMessageOmitsFutureIncome | — |
| R33.4g | THE SYSTEM SHALL list overdue items only within the 60-day default horizon of `upcoming_payments` | reminder: TestMessageOverdueHorizon | — |
| R33.4b | THE SYSTEM SHALL name each item and its amount and currency in the message, in the three sections | reminder: TestMessageNamesItemsAndAmounts | — |
| R33.4c | THE SYSTEM SHALL include items from registered due sources | reminder: TestMessageIncludesSources | — |
| R33.4d | THE SYSTEM SHALL build the message from the complete due-item collection, not from the 100-item capped view, so more than 100 short items all appear while the text stays under 4,000 bytes | reminder: TestMessageNotLimitedByViewCap | — |
| R33.5 | WHEN there is no outflow due today, overdue or in the next 3 days and no unconfirmed inflow due today or overdue, and no stale-backup line (backup R37.3) THE SYSTEM SHALL send nothing | reminder: TestNothingToReportSendsNothing | — |
| R33.6 | WHEN a day has been handled (message sent, or nothing to report) THE SYSTEM SHALL store `last_run_on` in the database | reminder: TestStoresLastRunOn (int) | — |
| R33.6b | WHEN the process restarts on a handled day THE SYSTEM SHALL NOT send again | reminder: TestNoResendAfterRestart (int) | — |
| R33.6c | WHEN the process starts after the send time on an unhandled day THE SYSTEM SHALL send once | reminder: TestCatchUpSendsOnce (int) | — |
| R33.7 | IF the publish fails or answers a non-2xx status THEN THE SYSTEM SHALL log it | reminder: TestFailureLogged | — |
| R33.7e | IF the publish fails THEN THE SYSTEM SHALL leave the day unhandled | reminder: TestFailureLeavesDayUnhandled (int) | — |
| R33.7f | IF the publish fails THEN THE SYSTEM SHALL store `attempt_day`, `attempts` and `next_attempt_at` = now + 15 minutes | reminder: TestFailureStoresAttemptState (int) | — |
| R33.7g | THE SYSTEM SHALL NOT retry before `next_attempt_at` | reminder: TestNoRetryBeforeNextAttempt (int) | — |
| R33.7h | THE SYSTEM SHALL NOT make more than 4 attempts in a day | reminder: TestAttemptCapPerDay (int) | — |
| R33.7c | WHEN the process restarts after failed attempts THE SYSTEM SHALL honor the stored `next_attempt_at` and attempt count, so a restart neither publishes within 15 minutes of a failure nor resets the daily limit | reminder: TestRetryBoundSurvivesRestart (int) | — |
| R33.7d | WHEN a new day starts THE SYSTEM SHALL reset the attempt count | reminder: TestAttemptsResetNextDay (int) | — |
| R33.7b | IF publishing fails or panics THEN `luka serve` SHALL keep running | reminder: TestFailureNeverStopsServe | — |
| R33.8 | THE SYSTEM SHALL send the token only as an `Authorization: Bearer` header | reminder: TestTokenOnlyInAuthorizationHeader | — |
| R33.8b | THE SYSTEM SHALL NOT write the token to any log | reminder: TestTokenNotLogged | — |
| R33.8c | THE SYSTEM SHALL log the topic URL's host only | reminder: TestLogsHostOnly | — |
| R33.9 | THE SYSTEM SHALL POST the message as UTF-8 text with an ASCII `Title` and priority 4 when anything is overdue, 3 otherwise, with a 10-second timeout | reminder: TestRequestShape | — |
| R33.10 | WHEN the message would exceed 4,000 bytes THE SYSTEM SHALL cut it at an item boundary and end with the count of items left out | reminder: TestMessageTruncation | — |
| R33.11 | THE SYSTEM SHALL create no transaction when sending reminders | reminder: TestReminderWritesNoTransactions (int) | — |
| R33.12 | THE SYSTEM SHALL run every reminder test against a fake HTTP server (`httptest`) and no test SHALL contact a real ntfy | reminder: TestFakeServerOnly | — |

## Owner decisions

1. **2026-12-23. Nothing is deducted automatically**, not even auto-debit obligations. Luka only creates occurrences (pending, due, overdue); a ledger transaction is written only when the owner confirms with `mark_obligation_paid` (R29.11, R29.12). The MCP surfaces the occurrences awaiting confirmation through `pending_confirmations` (R30.10) and its server instructions tell the client to check them at the start of a conversation and ask "did you pay it?" (R31.10, R31.11). On a yes, `mark_obligation_paid` writes the transaction (amount editable for variable bills, account from the obligation or given); on a no the occurrence stays pending or overdue.
2. **2026-12-23. The reminder channel is ntfy**, self-hosted (AutomindAI card ORG-126, built by another session; the contract is fixed: `LUKA_NTFY_URL`, `LUKA_NTFY_TOKEN` as Bearer). Luka implements the daily send in this phase (R33): once a day at a configurable time (default 07:00 America/Bogota), one message with due today, overdue and the next 3 days; nothing when empty; no resend after a restart; errors never stop `luka serve`; tested only against a fake HTTP server.

3. **2026-12-23. Recurring income is the same entity.** The obligation gets a `direction` (`outflow` default, `inflow`); salaries and regular client payments are inflows with the same fields, nothing automatic (an inflow becomes an `income` only when the owner confirms with `mark_obligation_paid`, amount editable for variable ones), no new tool, `upcoming_payments` shows expected income marked as such, `commitments_summary` gives fixed income, fixed commitments and the difference, `week_allowance` ignores unconfirmed income, and the ntfy message may ask "did your salary come in?" for income due today or overdue (R28.20–R28.22, R29.11b, R29.13, R29.14, R30.4b, R30.7, R30.7e, R33.4e).

## Open questions for the owner (none blocks the work)

1. **Other reminder channels.** Only ntfy is implemented; Telegram, email or a daily Claude routine are not.
2. **National holidays.** Only Saturdays and Sundays are shifted. Colombian holidays need a maintained calendar (a table of dates the owner edits, or a library); if wanted it is a later card.
3. **Reminder retries.** A failed send retries every 15 minutes up to four times a day; the owner may want another policy.
4. **Allowance.** Bills paid through `mark_obligation_paid` count against the weekly allowance only if their category does (existing rule); a per-obligation override is not provided.
5. **Ending an obligation by mistake.** An obligation cannot be deleted or voided in this phase; an erroneous one is ended with `ends_on` equal to its start date and its single occurrence skipped.
6. **Tool budget.** With bills (7) and debts (4) the registry reaches 23 of 30 tools, and data-api's remaining eight would make 31. Merging `record_expense`, `record_income` and `transfer` into one tool (an open question of the data-api spec) or dropping one data-api tool fixes it; nothing here depends on the answer.
