---
feature: debts
spec_status: approved
card_exception: personal repository; no company card or kanban id
format_exception: this repository's established spec format (front matter above, no company nine-field header)
harness: null
---

# Debts: requirements

Owner decision 2026-12-23: debts and investments enter the data model now. This phase is **debts** (loans, deferred card purchases, informal debts); investments follow as their own spec once debts are implemented (the first audit of the combined draft found 18 findings, 13 of them investment-specific; they are kept in the shared notes folder and carried into that spec). Evidence: [benchmark §5](../../docs/research/benchmark-finance-apis.md#5-debts-and-investments-added-2026-12-23); [ADR 0005](../../docs/adr/0005-debt-model.md). Builds on schema version 4 ([data-api](../data-api/requirements.md) task D-T2, merged).
Each criterion is one behavior and names its test (`package: TestName`, in `<package dir>/*_test.go`, carrying the criterion id in a comment; tests are written first). **Result** stays `—` until the test passes. *int* = against a real SQLite file.

## Scope

In: debts with rate conventions (E.A., N.M.V., effective monthly), computed schedules, payments split into principal, interest, insurance and fees, card purchases deferred into installments, informal debts with a counterparty, the MCP tools to record and query them, correction by `void_record`, Export format 4, migration 0008, and the MCP registry foundation (annotations, output schemas, structured content, error shape) these tools need.

Out: schedule kinds other than `french` (interest-only, bullet and `constant_principal` loans), prepayments and payoff simulation (deferred, see Known limits), investments (next spec), bank connections, the REST API for debts (follows data-api), variable-rate indexation, tax logic, undoing any debt event other than the latest one of its debt.

## Rules that hold for every task

- The 12 original tools and the data-api tools keep behavior; `TestNetWorth` is untouched; `balances.net_worth` keeps its meaning.
- **No floats for money.** Money is minor units; rates are exact decimals (`math/big`); a rate is a percentage string (`"28.5"` = 28.5 percent; per year for `ea` and `nmv`, per month for `em`). Rounding: half-even, to minor units for money, 12 decimals for periodic rates.
- Every new write tool takes an `idempotency_key`. Keys, request hashes and the **original response** are stored in `idempotency_records` (migration 0004) in the same SQL transaction as the write; the same key and input returns the stored response, whatever happened since; different input is `idempotency_conflict`.
- Every row written by these tools stores its write origin in `source` (`mcp`, `cli`, `import`).
- Corrections never delete: events and debts get `voided_at` and stay.
- Free text (names, notes) is data; no tool acts on it. Limits: names 200, notes 2,000 characters.
- The new tables carry `rev` (default 0) but are **not tracked entities** of the data-api change log: `changes_since` does not report them and data-api R15.1 and R15.10 are unchanged until a later phase gives debts REST routes.

## R19. Schema and migration 0008

| ID | Criterion | Test | Result |
|---|---|---|---|
| R19.1 | WHEN a version-7 database is opened THE SYSTEM SHALL migrate it to version 8 in one SQL transaction | store: TestMigrate7To8 (int) | ok 2026-12-25 |
| R19.2 | WHEN migrating THE SYSTEM SHALL keep every existing row with identical values | store: TestMigrate5KeepsRows (int) | ok 2026-12-25 |
| R19.3 | IF any statement fails THEN THE SYSTEM SHALL leave the database at version 7, unchanged | store: TestMigrate5RollsBack (int, failure injected per phase) | ok 2026-12-25 |
| R19.4 | IF `foreign_key_check` reports a row THEN THE SYSTEM SHALL abort before commit | store: TestMigrate5ForeignKeyAbort (int) | ok 2026-12-25 |
| R19.5 | THE SYSTEM SHALL have, for every foreign key of every new table, an unconditional index whose first column is the key column (checked with `pragma foreign_key_list`) | store: TestMigrate5ForeignKeysIndexed (int) | ok 2026-12-25 |
| R19.7 | THE SYSTEM SHALL declare primary keys, NOT NULL on required columns and `ON DELETE RESTRICT` on every foreign key of the new tables | store: TestMigrate5ConstraintsDeclared (int) | ok 2026-12-25 |
| R19.8 | WHEN migration 0008 finishes, by success or injected failure, THE SYSTEM SHALL have `PRAGMA foreign_keys` equal to 1 on the same store (migration 0008 rebuilds `accounts`, so it runs with foreign keys off inside the migration and restores them on every exit) | store: TestMigrate5ForeignKeysRestored (int) | ok 2026-12-25 |
| R19.9 | WHEN migration 0008 runs THE SYSTEM SHALL widen the `accounts.kind` check to `savings`, `cash`, `credit_card`, `loan`, `receivable` and `payable`, keeping every account row, id and balance identical | store: TestMigrate5AccountKinds (int) | ok 2026-12-25 |
| R19.10 | THE SYSTEM SHALL treat `receivable` as an asset kind and `payable` as a liability kind in net worth, by the sign of their balance as for every account | ledger: TestNetWorthReceivablePayable | ok 2026-12-25 |
| R19.11 | IF `create_account` is called with kind `receivable` or `payable` THEN THE SYSTEM SHALL reject with `invalid_argument` naming `kind` (system-managed kinds) | tools: TestCreateAccountRejectsSystemKinds | ok 2026-12-25 |
| R19.6 | WHEN a synthetic version-7 database is migrated THE SYSTEM SHALL give the same balances, totals and allowance weeks as before | store: TestMigrate7SameFigures (int) | ok 2026-12-25 |

## R20. Rates and schedules (pure code, `internal/debt`)

| ID | Criterion | Test | Result |
|---|---|---|---|
| R20.1 | WHEN a rate is parsed THE SYSTEM SHALL accept a percentage as a decimal string (`"28.5"` means 28.5 percent: per year for `ea` and `nmv`, per month for `em`) with at most 8 fractional digits and a convention in `ea`, `nmv`, `em` | debt: TestParseRateAccepts | ok 2026-12-25 |
| R20.1b | IF a rate has more than 8 fractional digits, is negative, or has another convention THEN THE SYSTEM SHALL reject it | debt: TestParseRateRejects | ok 2026-12-25 |
| R20.2 | WHEN a rate is converted to the effective monthly rate THE SYSTEM SHALL match the reference vectors in `testdata/rates.json` to 12 decimals | debt: TestMonthlyRateVectors | ok 2026-12-25 |
| R20.3 | WHEN an `ea` rate is converted to `nmv` and back THE SYSTEM SHALL return the original within 1e-9 as a fraction | debt: TestEANMVRoundTrip | ok 2026-12-25 |
| R20.4 | WHEN the rate is zero THE SYSTEM SHALL produce no interest and principal `floor(P/n)` on each installment before the last, the last taking the remainder | debt: TestZeroRateAmortizing (vector: 100 over 3 gives 33, 33, 34) | ok 2026-12-25 |
| R20.5 | WHEN a French schedule is generated THE SYSTEM SHALL match the reference schedules in `testdata/french.json` in every installment | debt: TestFrenchVectors | ok 2026-12-25 |
| R20.7 | THE SYSTEM SHALL end every schedule with a balance of exactly zero by putting the rounding residual on the last installment | debt: TestScheduleEndsAtZero | ok 2026-12-25 |
| R20.8 | WHEN insurance is `per_mille_balance` THE SYSTEM SHALL charge it on the opening balance of each period | debt: TestInsurancePerMille | ok 2026-12-25 |
| R20.8b | WHEN insurance is `fixed` or a per-installment fee is set THE SYSTEM SHALL add it to each installment | debt: TestFixedInsuranceAndFee | ok 2026-12-25 |
| R20.8c | THE SYSTEM SHALL NOT let insurance or fees reduce principal | debt: TestInsuranceNeverReducesPrincipal | ok 2026-12-25 |
| R20.13 | THE SYSTEM SHALL accept the schedule kind `french` only in this phase and reject others, including `constant_principal`, with `invalid_argument` naming `schedule_kind` | debt: TestScheduleKindsSupported | ok 2026-12-25 |
| R20.14 | THE SYSTEM SHALL set the last installment's principal to the remaining balance (French) or the remainder of `P − (n−1)·floor(P/n)` (zero rate), and it SHALL be positive | debt: TestLastInstallmentResidual (vectors: 100 over 3 gives 33, 33, 34; French vector in `french.json`) | ok 2026-12-25 |
| R20.15 | IF any installment before the last would carry principal at or below zero, or above the remaining balance, or `floor(P/n)` is zero THEN THE SYSTEM SHALL reject with `invalid_argument` naming `installments` instead of storing the debt (vectors: principal 2 over 3, principal 3 over 5) | debt: TestNonAmortizingRejected | ok 2026-12-25 |
| R20.15b | THE SYSTEM SHALL stop every schedule generation and replay at 600 periods, and a regeneration that cannot amortize SHALL fail with `precondition_failed` | debt: TestNoInfiniteSchedule | ok 2026-12-25 |
| R20.16 | IF a payment amount (principal, interest, insurance or fees) or the per-installment fee is negative THEN THE SYSTEM SHALL reject with `invalid_argument` naming the field | service: TestNegativeAmountsRejected | ok 2026-12-25 |
| R20.8d | IF `insurance_per_mille` is negative or has more than 4 fractional digits, or `insurance_fixed` is negative or has more than 2 fractional digits as a money string, or a value is present that does not match `insurance_kind` (including any value with `none`) THEN THE SYSTEM SHALL reject naming the field | debt: TestInsuranceValueValidation | ok 2026-12-25 |
| R20.9 | WHEN installment dates are generated THE SYSTEM SHALL use the due day, clamped to the last day of shorter months | debt: TestDueDatesClamped | ok 2026-12-25 |
| R20.10 | IF principal is not positive THEN THE SYSTEM SHALL reject with `invalid_argument` naming `principal` | debt: TestPrincipalValidation | ok 2026-12-25 |
| R20.10b | IF installments are below 1 or above 600 THEN THE SYSTEM SHALL reject naming `installments` | debt: TestInstallmentsValidation | ok 2026-12-25 |
| R20.10c | IF a rate exceeds 500 (percent) THEN THE SYSTEM SHALL reject naming `rate` | debt: TestRateCeiling | ok 2026-12-25 |

## R21. Debts and payments

| ID | Criterion | Test | Result |
|---|---|---|---|
| R21.1 | WHEN `record_debt` is called with valid terms THE SYSTEM SHALL store the debt | service: TestRecordDebtStores (int) | ok 2026-12-25 |
| R21.1b | WHEN a debt is recorded THE SYSTEM SHALL return its schedule summary | service: TestRecordDebtReturnsSummary (int) | ok 2026-12-25 |
| R21.2 | WHEN `record_debt` is called twice with the same key and input THE SYSTEM SHALL store one debt | service: TestRecordDebtStoresOnce (int) | ok 2026-12-25 |
| R21.2b | WHEN `record_debt` is replayed with its key THE SYSTEM SHALL return the first response | service: TestRecordDebtReplayResponse (int) | ok 2026-12-25 |
| R21.3 | IF the key was used with different input THEN THE SYSTEM SHALL answer `idempotency_conflict` | service: TestRecordDebtKeyConflict (int) | ok 2026-12-25 |
| R21.3b | WHEN two calls with one new key run concurrently THE SYSTEM SHALL store one debt | service: TestRecordDebtConcurrentKey (int) | ok 2026-12-25 |
| R21.4 | WHEN a `loan` or `card_plan` debt is attached to an account THE SYSTEM SHALL require the account kind `loan` or `credit_card` | service: TestDebtAccountKind (int) | ok 2026-12-25 |
| R21.4b | WHEN a debt is attached to an account THE SYSTEM SHALL require the debt currency to equal the account currency | service: TestDebtAccountCurrency (int) | ok 2026-12-25 |
| R21.5 | WHEN `record_debt_payment` is called with principal, interest, insurance and fees THE SYSTEM SHALL store one `payment` event with the four amounts and its `source` | service: TestPaymentEventStored (int) | ok 2026-12-25 |
| R21.6 | WHEN a payment names a paying account and has principal THE SYSTEM SHALL record the principal as a transfer from it to the debt's account | service: TestPaymentCreatesTransfer (int) | ok 2026-12-25 |
| R21.6b | WHEN a payment names a paying account and has interest, insurance or fees THE SYSTEM SHALL record their sum as one expense in category `debt_costs`, in the same SQL transaction as the transfer | service: TestPaymentCreatesCostExpense (int) | ok 2026-12-25 |
| R21.7 | WHEN a payment has zero interest, insurance and fees THE SYSTEM SHALL create no expense | service: TestPaymentWithoutCostCreatesNoExpense (int) | ok 2026-12-25 |
| R21.8 | IF the principal paid exceeds the remaining principal THEN THE SYSTEM SHALL reject with `precondition_failed` | service: TestPaymentExceedsRemaining (int) | ok 2026-12-25 |
| R21.8b | IF a payment targets a debt that is closed (remaining principal zero) THEN THE SYSTEM SHALL reject with `precondition_failed` | service: TestPaymentOnClosedDebtRejected (int) | ok 2026-12-25 |

| R21.12 | WHEN a payment leaves principal zero THE SYSTEM SHALL close the debt with the date | service: TestDebtClosedAtZero (int) | ok 2026-12-25 |
| R21.13 | WHEN `void_record` voids a debt event THE SYSTEM SHALL void the event and its linked transfer and expense atomically | service: TestVoidDebtEventVoidsLinkedRows (int) | ok 2026-12-25 |
| R21.13b | IF `void_transaction` is called on a transaction linked to a debt event, or on the origination transaction of an informal debt, THEN THE SYSTEM SHALL reject with `precondition_failed` and a hint to use `void_record` | service: TestVoidLinkedDebtTransactionRejected (int) | ok 2026-12-25 |
| R21.13c | IF the event is not the latest non-voided event of its debt THEN THE SYSTEM SHALL reject voiding with `precondition_failed` | service: TestVoidOnlyLatestDebtEvent (int) | ok 2026-12-25 |
| R21.13d | WHEN voiding reopens principal on a closed debt THE SYSTEM SHALL clear `closed_on` | service: TestVoidReopensDebt (int) | ok 2026-12-25 |
| R21.14 | THE SYSTEM SHALL count an installment as paid when the cumulative principal paid reaches the cumulative scheduled principal through it, for `french` | debt: TestInstallmentsPaidByPrincipal | ok 2026-12-25 |
| R21.11c | IF `record_debt_payment` is called with `prepayment` or `effect` THEN THE SYSTEM SHALL reject with `invalid_argument` naming the field (prepayments are deferred, see Known limits) | service: TestPrepaymentFieldsRejected | ok 2026-12-25 |
| R21.14c | WHEN two partial payments together cover one installment THE SYSTEM SHALL count one installment paid | debt: TestPartialPaymentsOneInstallment | ok 2026-12-25 |
| R21.14d | THE SYSTEM SHALL derive next due date and installment amount from the first unpaid installment | debt: TestNextDue | ok 2026-12-25 |
| R21.21 | THE SYSTEM SHALL assign each event a monotonic `seq` in the writing SQL transaction | service: TestEventSeqAssigned (int) | ok 2026-12-25 |
| R21.21c | THE SYSTEM SHALL replay events ordered by `(on_date, seq)` | debt: TestReplayOrder | ok 2026-12-25 |
| R21.21d | THE SYSTEM SHALL treat the non-voided event with the highest `seq` as the latest | service: TestLatestEventBySeq (int) | ok 2026-12-25 |
| R21.22 | IF `record_debt_payment` targets an informal debt THEN THE SYSTEM SHALL accept only a `settlement` with principal above zero, a paying or receiving `account`, no costs and no prepayment, and reject others with `invalid_argument` naming the field | service: TestInformalPaymentRules | ok 2026-12-25 |
| R21.22b | IF the `account` of an informal settlement is of kind `loan`, `credit_card`, `receivable` or `payable`, or its currency differs from the debt's, THEN THE SYSTEM SHALL reject with `invalid_argument` naming `account` | service: TestInformalSettlementAccountRules | ok 2026-12-25 |
| R21.23 | IF all four amounts of a payment are zero THEN THE SYSTEM SHALL reject with `invalid_argument` | service: TestZeroPaymentRejected | ok 2026-12-25 |
| R21.15 | WHEN payments have been recorded THE SYSTEM SHALL report interest paid to date and interest still to pay per debt | service: TestInterestPaidAndToPay (int) | ok 2026-12-25 |
| R21.15b | THE SYSTEM SHALL compute interest to pay as the total scheduled interest of the debt minus the interest paid by non-voided events, floored at zero, so a cost paid with zero principal is not counted again (vector: one installment of 100.00 at 10% `em`, interest 10.00 paid with principal 0.00: remaining principal 100.00, interest to pay 0.00, `total_owed` 100.00) | debt: TestInterestToPayNetsPaid | ok 2026-12-25 |
| R21.15c | THE SYSTEM SHALL compute `fees_to_pay` as the total scheduled insurance and fees minus the insurance and fees paid by non-voided events, floored at zero | debt: TestFeesToPayNetsPaid | ok 2026-12-25 |
| R21.15d | WHEN an event is voided THE SYSTEM SHALL recompute interest and fees to pay from the remaining non-voided events | service: TestCostsToPayAfterVoid (int) | ok 2026-12-25 |
| R21.15e | WHEN the remaining principal reaches zero THE SYSTEM SHALL close the debt and report zero interest and fees to pay even if scheduled costs exceed the costs paid (a documented limit) | service: TestClosedDebtIgnoresUnpaidCosts (int) | ok 2026-12-25 |
| R21.16 | WHEN `record_debt_payment` is called twice with the same key and input THE SYSTEM SHALL record one event | service: TestPaymentIdempotent (int) | ok 2026-12-25 |
| R21.16d | WHEN `record_debt_payment` is called twice with the same key and input THE SYSTEM SHALL return the first response | service: TestPaymentReplayReturnsFirstResponse (int) | ok 2026-12-25 |
| R21.16b | IF the key was used with different input THEN THE SYSTEM SHALL answer `idempotency_conflict` | service: TestPaymentKeyConflict (int) | ok 2026-12-25 |
| R21.16c | WHEN two payments with one new key run concurrently THE SYSTEM SHALL record one event | service: TestPaymentConcurrentKey (int) | ok 2026-12-25 |
| R21.17 | WHEN `void_record` voids a debt that has no non-voided events THE SYSTEM SHALL set its `voided_at`, `void_reason` and `voided_source` | service: TestVoidDebtTombstone (int) | ok 2026-12-25 |
| R21.17h | WHEN `void_record` voids an informal debt that has no non-voided events THE SYSTEM SHALL void its origination transaction in the same SQL transaction | service: TestVoidInformalDebtVoidsOrigination (int) | ok 2026-12-25 |
| R21.17g | IF `void_record` targets an already voided debt or event THEN THE SYSTEM SHALL reject with `precondition_failed` and keep its reason | service: TestVoidAlreadyVoidedRejected (int) | ok 2026-12-25 |

| R21.17d | WHEN a debt is voided THE SYSTEM SHALL exclude it from summaries | service: TestVoidedDebtExcluded (int) | ok 2026-12-25 |
| R21.17e | WHEN an event is voided THE SYSTEM SHALL store its `void_reason` and `voided_source` | service: TestVoidEventStoresReason (int) | ok 2026-12-25 |
| R21.17f | IF `void_record` is called with a key used for different input THEN THE SYSTEM SHALL answer `idempotency_conflict` | service: TestVoidRecordKeyConflict (int) | ok 2026-12-25 |
| R21.19 | IF `record_debt_payment` targets a voided debt with a new key THEN THE SYSTEM SHALL reject with `precondition_failed` before writing anything | service: TestPaymentOnVoidedDebtRejected (int) | ok 2026-12-25 |
| R21.19b | WHEN `record_debt_payment` is replayed with a key stored before its debt was voided THE SYSTEM SHALL return the stored response | service: TestReplayAfterDebtVoided (int) | ok 2026-12-25 |
| R21.17b | IF the debt has non-voided events THEN THE SYSTEM SHALL reject voiding it with `precondition_failed` | service: TestVoidDebtWithEventsRejected (int) | ok 2026-12-25 |
| R21.17c | WHEN `void_record` is replayed with its key THE SYSTEM SHALL return the first response | service: TestVoidRecordIdempotent (int) | ok 2026-12-25 |
| R21.18 | IF `void_transaction` is called on the purchase of a non-voided card plan (open or closed) THEN THE SYSTEM SHALL reject with `precondition_failed` and a hint to void the plan first | service: TestVoidPlanPurchaseRejected (int) | ok 2026-12-25 |
| R21.18b | WHEN a card plan is voided THE SYSTEM SHALL leave its purchase transaction unchanged | service: TestVoidPlanKeepsPurchase (int) | ok 2026-12-25 |

## R22. Card installment plans and informal debts

| ID | Criterion | Test | Result |
|---|---|---|---|
| R22.1 | WHEN `record_debt` has kind `card_plan` THE SYSTEM SHALL require a `purchase_transaction_id` of an existing, non-voided, posted expense on a `credit_card` account; a pending purchase is rejected with `invalid_argument` naming `purchase_transaction_id` | service: TestCardPlanRequiresPurchase (int) | ok 2026-12-25 |
| R22.1b | IF the plan's account differs from the purchase's account THEN THE SYSTEM SHALL reject with `invalid_argument` naming `account` | service: TestCardPlanAccountMustMatchPurchase (int) | ok 2026-12-25 |
| R22.1c | THE SYSTEM SHALL take the plan's currency from the purchase | service: TestCardPlanCurrencyFromPurchase (int) | ok 2026-12-25 |
| R22.2 | WHEN a card plan is created THE SYSTEM SHALL take the principal from the purchase amount unless a smaller financed amount is given | service: TestCardPlanPrincipal (int) | ok 2026-12-25 |
| R22.2b | IF a financed amount exceeds the purchase amount THEN THE SYSTEM SHALL reject with `invalid_argument` naming `principal` | service: TestCardPlanPrincipalCeiling (int) | ok 2026-12-25 |
| R22.2c | IF the principals of the non-voided plans on one purchase would exceed its amount THEN THE SYSTEM SHALL reject with `precondition_failed` | service: TestPlansOnOnePurchaseCeiling (int) | ok 2026-12-25 |
| R22.2d | IF a batch void (data-api R16.9) contains a transaction that is the purchase of a non-voided card plan THEN THE SYSTEM SHALL reject the whole batch with `precondition_failed` and void nothing | service: TestVoidBatchRejectsActiveCardPlanPurchase (int); implemented and recorded in data-api D-T8, outside the debts final gate | deferred: waits for data-api D-T8 (spec table in `tasks.md`) |
| R22.3 | WHEN two plans exist on one card THE SYSTEM SHALL track each with its own rate, count and remaining installments | service: TestTwoPlansOneCard (int) | ok 2026-12-25 |
| R22.4 | WHEN a plan has rate zero THE SYSTEM SHALL schedule installments equal except for the residual on the last | service: TestCardPlanZeroRate (int) | ok 2026-12-25 |
| R22.5 | WHEN `record_debt` has kind `informal` THE SYSTEM SHALL require a counterparty name, a `direction` of `i_owe` or `owed_to_me`, an `account` and an `opened_on` date | service: TestInformalDebt (int) | ok 2026-12-25 |
| R22.5c | WHEN an informal debt is recorded THE SYSTEM SHALL store rate 0, convention `em`, schedule `french` and one installment | service: TestInformalTerms (int) | ok 2026-12-25 |
| R22.5d | WHEN an informal debt receives a settlement THE SYSTEM SHALL reduce its remaining principal | service: TestInformalSettlementReducesPrincipal (int) | ok 2026-12-25 |
| R22.5b | IF an informal debt names no account, no `opened_on` date, or an account of kind `loan`, `credit_card`, `receivable` or `payable`, or of another currency, THEN THE SYSTEM SHALL reject with `invalid_argument` naming the field | service: TestInformalRequiresAccountAndDate | ok 2026-12-25 |
| R22.6 | WHEN an informal debt receives a settlement THE SYSTEM SHALL record a `settlement` event and one `transfer` in the same SQL transaction, for exactly the principal in minor units, through the settlement `account` given to `record_debt_payment`: from the shared `receivable` account to it when `owed_to_me`, from it to the shared `payable` account when `i_owe` | service: TestInformalSettlementTransfers (int) | ok 2026-12-25 |
| R22.6b | WHEN an informal debt is recorded THE SYSTEM SHALL create in the same SQL transaction one `transfer` dated `opened_on` for exactly the principal in minor units, stored as `origination_tx_id`: from the debt's account to the shared `receivable` account when `owed_to_me`, from the shared `payable` account to the debt's account when `i_owe` | service: TestInformalOriginationTransfers (int) | ok 2026-12-25 |
| R22.6c | WHEN an informal debt is recorded and the ledger write fails THE SYSTEM SHALL write neither the debt nor the transaction | service: TestInformalOriginationAtomic (int) | ok 2026-12-25 |
| R22.6j | WHEN an informal settlement is recorded and the ledger write fails THE SYSTEM SHALL write neither the event nor the transaction | service: TestInformalSettlementAtomic (int) | ok 2026-12-25 |
| R22.6d | WHEN an informal debt is recorded and then settled in full through the same account THE SYSTEM SHALL leave that account's balance equal to what it was before, in exact minor units | service: TestInformalRoundTripBalance (int) | ok 2026-12-25 |
| R22.6e | WHEN no shared `receivable` or `payable` account exists for the debt's currency THE SYSTEM SHALL create it on first use, named per currency (for example `Receivable COP`); system-managed accounts are identified by kind and currency | service: TestSharedDebtAccountCreated (int) | ok 2026-12-25 |
| R22.6i | IF `record_expense`, `record_income`, `transfer` or a loan or card payment names an account of kind `receivable` or `payable` THEN THE SYSTEM SHALL reject with `invalid_argument` naming `account` | service: TestSystemAccountsRejectDirectWrites (int) | ok 2026-12-25 |
| R22.6f | WHEN an informal debt is recorded THE SYSTEM SHALL leave net worth unchanged | service: TestInformalRecordKeepsNetWorth (int) | ok 2026-12-25 |
| R22.6g | WHEN an informal debt is settled THE SYSTEM SHALL leave net worth unchanged | service: TestInformalSettleKeepsNetWorth (int) | ok 2026-12-25 |
| R22.6h | THE SYSTEM SHALL not count an informal origination transfer in `week_allowance` or in income and expense totals | service: TestInformalOriginationNotInAllowance (int) | ok 2026-12-25 |
| R22.6k | THE SYSTEM SHALL not count an informal settlement transfer in `week_allowance` or in income and expense totals | service: TestInformalSettlementNotInAllowance (int) | ok 2026-12-25 |
| R22.7 | WHEN balances per counterparty are requested THE SYSTEM SHALL group by counterparty and currency and never add across currencies | service: TestCounterpartyBalancesPerCurrency (int) | ok 2026-12-25 |
| R22.7b | THE SYSTEM SHALL net `i_owe` against `owed_to_me` only within one counterparty and one currency | service: TestCounterpartyNetting (int) | ok 2026-12-25 |

## R23. Debt reports

| ID | Criterion | Test | Result |
|---|---|---|---|
| R23.1 | WHEN `debts_summary` is called THE SYSTEM SHALL return per currency the total owed, principal, interest to pay and the owed-to-me total | service: TestDebtsSummaryTotals (int) | ok 2026-12-25 |
| R23.2 | THE SYSTEM SHALL return for each debt its remaining principal, next due date and amount, installments paid and remaining, and projected payoff date | service: TestDebtsSummaryPerDebt (int) | ok 2026-12-25 |
| R23.2b | WHEN a debt is closed or informal THE SYSTEM SHALL return null for next due date, next due amount and projected payoff date, and zero interest to pay | service: TestClosedAndInformalSummary (int) | ok 2026-12-25 |
| R23.2c | THE SYSTEM SHALL report `total_owed` as remaining principal plus interest to pay, and remaining insurance and fees separately as `fees_to_pay` | service: TestTotalOwedDefinition (int) | ok 2026-12-25 |
| R23.1b | WHEN `debts_summary` is called THE SYSTEM SHALL list per counterparty and currency the net informal principal, with direction `owed_to_me` when the net is positive and `i_owe` when negative, and omit counterparties whose net is zero | service: TestCounterpartyBalancesInSummary (int) | ok 2026-12-25 |
| R23.1d | THE SYSTEM SHALL exclude `owed_to_me` informal debts from the owed totals of `debts_summary` | service: TestOwedToMeExcludedFromOwedTotals (int) | ok 2026-12-25 |
| R23.8 | WHEN `service.New` builds the service THE SYSTEM SHALL register a due source named `debts` returning, for a window, every installment due in it of every non-voided loan and card plan, paid or not, closed debts included, from the debt's own schedule and events; each item is an outflow in the debt's currency with the installment total as amount, `ConfirmWith` `record_debt_payment` and a non-empty question | service: TestDebtsDueSourceInstallments (int) | ok 2026-12-25 |
| R23.8b | THE SYSTEM SHALL return no items of informal or voided debts from that source | service: TestDebtsDueSourceExcludesVoidedAndInformal (int) | ok 2026-12-25 |
| R23.8c | THE SYSTEM SHALL mark an installment paid when the principal of non-voided events reaches the cumulative scheduled principal through it (R21.14), and `upcoming_payments` SHALL drop paid ones | service: TestDebtsDueSourceMergedInUpcomingPayments (int) | ok 2026-12-25 |
| R23.8d | THE SYSTEM SHALL count every installment of the month, paid or not, in `commitments_summary` | service: TestDebtsDueSourceInCommitmentsSummary (int) | ok 2026-12-25 |
| R23.8e | IF the debts source fails THEN THE SYSTEM SHALL still return the obligation items and name `debts` in `warnings` | service: TestDebtsDueSourceFailureWarning (int) | ok 2026-12-25 |

## R24. MCP tools

| ID | Criterion | Test | Result |
|---|---|---|---|
| R24.1 | THE SYSTEM SHALL expose `record_debt`, `record_debt_payment`, `debts_summary` and `void_record` | tools: TestDebtToolsRegistered | ok 2026-12-25 |
| R24.2 | THE SYSTEM SHALL mark `debts_summary` read-only and the other three writes | tools: TestDebtToolsRisk | ok 2026-12-25 |
| R24.3 | THE SYSTEM SHALL set on every tool `readOnlyHint` true for reads and false for writes, `destructiveHint` false, `openWorldHint` false, and `idempotentHint` true for reads and for set-state writes (`void_record` and the existing `void_transaction`), false for the other writes | mcpserver: TestToolAnnotations | ok 2026-12-25 |
| R24.4 | WHILE write tools are disabled THE SYSTEM SHALL not list the three write tools | mcpserver: TestReadOnlyHidesDebtWrites | ok 2026-12-25 |
| R24.4b | WHILE write tools are disabled THE SYSTEM SHALL reject a direct call to them | mcpserver: TestReadOnlyRejectsDebtCalls | ok 2026-12-25 |
| R24.5 | THE SYSTEM SHALL keep each tool description under 600 characters | tools: TestDebtDescriptionLength | ok 2026-12-25 |
| R24.5b | THE SYSTEM SHALL declare an input schema and an `outputSchema` for every tool | tools: TestSchemasAllTools | ok 2026-12-25 |
| R24.5c | THE SYSTEM SHALL return `structuredContent` that validates against the tool's `outputSchema` | mcpserver: TestStructuredContentValidates | ok 2026-12-25 |
| R24.5d | THE SYSTEM SHALL return the same JSON as a text block | mcpserver: TestTextBlockMatches | ok 2026-12-25 |
| R24.6 | WHEN a tool fails THE SYSTEM SHALL return `isError` with `code`, `field` and `hint` added to the existing error content, keeping the existing text and field names that current tests assert | mcpserver: TestToolErrorShape | ok 2026-12-25 |
| R24.7 | WHEN a list in these tools exceeds 100 rows THE SYSTEM SHALL cut it and return `remaining` and a hint | tools: TestDebtTruncation (int) | ok 2026-12-25 |
| R24.7b | WHEN a list is cut THE SYSTEM SHALL compute its totals over the whole filter | tools: TestTruncationTotalsFullFilter (int) | ok 2026-12-25 |
| R24.7d | WHEN `response_format` is `detailed` THE SYSTEM SHALL include notes and events | tools: TestDebtDetailedFormat (int) | ok 2026-12-25 |
| R24.7c | THE SYSTEM SHALL omit notes in `concise` output, the default | tools: TestConciseOmitsNotes (int) | ok 2026-12-25 |
| R24.7e | THE SYSTEM SHALL NOT write counterparty names or notes of debts to logs | tools: TestDebtLogsOmitFreeText (int) | ok 2026-12-25 |
| R24.8 | THE SYSTEM SHALL keep the whole tool list within 30 tools | tools: TestToolCountBudget30 (ceiling), TestToolCountPinned23 (exactly 23) | ok 2026-12-25 |
| R24.11 | IF a name exceeds 200 or a note 2,000 characters THEN THE SYSTEM SHALL reject with `too_large` | service: TestDebtFieldLimits | ok 2026-12-25 |
| R24.9 | THE SYSTEM SHALL record `source` on every debt, event and counterparty row it writes | service: TestDebtWritesRecordSource (int) | ok 2026-12-25 |
| R24.10 | WHEN `void_record` or `record_debt_payment` or `record_debt` fails after partly writing THE SYSTEM SHALL roll back every row | service: TestDebtWritesAtomic (int) | ok 2026-12-25 |

## R25. Export format 4

| ID | Criterion | Test | Result |
|---|---|---|---|
| R25.1 | WHEN `luka export` runs THE SYSTEM SHALL write `counterparties`, `debts` and `debt_events` with `format` 4 | export: TestExportFormat4Tables (int) | ok 2026-12-25 |
| R25.2 | WHEN a database with synthetic debts is exported and imported THE SYSTEM SHALL reproduce every field of every exported table | export: TestRoundTripDebts (int) | ok 2026-12-25 |
| R25.3 | WHEN `luka import` reads format 1, 2 or 3 THE SYSTEM SHALL import it with empty debt tables | export: TestImportOlderFormatsDebts (int) | ok 2026-12-25 |
| R25.4 | WHEN rows are imported THE SYSTEM SHALL apply the domain rules (rate convention, kinds, decimal scales, non-negative amounts, kind-specific columns) and reject invalid rows | export: TestImportValidatesDebtRows (int) | ok 2026-12-25 |
| R25.5 | THE SYSTEM SHALL NOT export `idempotency_records` or any token or OAuth table | export: TestExportExcludesIdempotencyAndSecrets (int) | ok 2026-12-25 |

## Open questions for the owner (none blocks the work)

1. **Card minimum payment** is not modeled: each card payment is entered as principal, interest and fees as the statement shows them.
2. **CDT and other withholding** belong to the investments spec.
3. **Undo scope.** Only the latest non-voided event of a debt can be voided; older corrections need undoing the later ones first. Default kept for simplicity.

## Owner decisions

1. **2026-12-23. Informal debts move the accounts, as transfers.** Lending to a friend, or borrowing from one, moves real money between the owner's account and a system-managed account: a shared `receivable` account (asset) when lent, a shared `payable` account (liability) when borrowed, one per currency. Recording is a transfer, settling is the reverse transfer, so net worth, income, expenses and `week_allowance` do not change, and the owner's account returns to its starting balance when the debt is settled in full. Amounts stay in exact integer minor units. This replaces the earlier default that informal debts never touch the ledger, and a first version of this change that modelled them as expense and income (rejected by the orchestrator because lending is not spending). Per-counterparty balances come from the debts, not from the accounts; per-counterparty accounts are the alternative.

## Known limits (deferred to card DB-T8, phase 9b)

This phase ships `french` loans, card plans, informal debts as transfers and the queries (what is owed, how much of it is interest, when each debt ends). Three features are deferred so the spec converges; their criteria, already written, are kept verbatim in [deferred.md](deferred.md) and move back into this file when DB-T8 starts:

- prepayments (`reduce_term`, `reduce_installment`) and the replay rebase they need;
- the `constant_principal` schedule;
- `simulate_payoff` (extra monthly, one-time prepayment, budget, `avalanche` and `snowball`).

Until then the schema already has the columns (`schedule_kind` allows `constant_principal`, `debt_events.kind` allows `prepayment`, `effect`) so DB-T8 needs no migration, and the service rejects those inputs (R20.13, R21.11c). `debts_summary` keeps interest to pay and payoff date from the current schedule.
