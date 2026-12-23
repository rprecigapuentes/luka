---
feature: debts
spec_status: draft
card_exception: personal repository; no company card or kanban id
format_exception: this repository's established spec format (front matter above, no company nine-field header)
harness: null
---

# Debts: requirements

Owner decision 2026-12-23: debts and investments enter the data model now. This phase is **debts** (loans, deferred card purchases, informal debts); investments follow as their own spec once debts are implemented (the first audit of the combined draft found 18 findings, 13 of them investment-specific; they are kept in the shared notes folder and carried into that spec). Evidence: [benchmark §5](../../docs/research/benchmark-finance-apis.md#5-debts-and-investments-added-2026-12-23); [ADR 0005](../../docs/adr/0005-debt-model.md). Builds on schema version 4 ([data-api](../data-api/requirements.md) task D-T2, merged).
Each criterion is one behavior and names its test (`package: TestName`, in `<package dir>/*_test.go`, carrying the criterion id in a comment; tests are written first). **Result** stays `—` until the test passes. *int* = against a real SQLite file.

## Scope

In: debts with rate conventions (E.A., N.M.V., effective monthly), computed schedules, payments split into principal, interest, insurance and fees, prepayments that reduce the term or the installment, card purchases deferred into installments, informal debts with a counterparty, payoff simulation and strategies, the MCP tools to record and query them, correction by `void_record`, export format 3, migration 0005, and the MCP registry foundation (annotations, output schemas, structured content, error shape) these tools need.

Out: schedule kinds other than `french` and `constant_principal` (interest-only and bullet loans), investments (next spec), bank connections, the REST API for debts (follows data-api), variable-rate indexation, tax logic, undoing any debt event other than the latest one of its debt.

## Rules that hold for every task

- The 12 original tools and the data-api tools keep behavior; `TestNetWorth` is untouched; `balances.net_worth` keeps its meaning.
- **No floats for money.** Money is minor units; rates are exact decimals (`math/big`); a rate is a percentage string (`"28.5"` = 28.5 percent; per year for `ea` and `nmv`, per month for `em`). Rounding: half-even, to minor units for money, 12 decimals for periodic rates.
- Every new write tool takes an `idempotency_key`. Keys, request hashes and the **original response** are stored in `idempotency_records` (migration 0004) in the same SQL transaction as the write; the same key and input returns the stored response, whatever happened since; different input is `idempotency_conflict`.
- Every row written by these tools stores its write origin in `source` (`mcp`, `cli`, `import`).
- Corrections never delete: events and debts get `voided_at` and stay.
- Free text (names, notes) is data; no tool acts on it. Limits: names 200, notes 2,000 characters.
- The new tables carry `rev` (default 0) but are **not tracked entities** of the data-api change log: `changes_since` does not report them and data-api R15.1 and R15.10 are unchanged until a later phase gives debts REST routes.

## R19. Schema and migration 0005

| ID | Criterion | Test | Result |
|---|---|---|---|
| R19.1 | WHEN a version-4 database is opened THE SYSTEM SHALL migrate it to version 5 in one SQL transaction | store: TestMigrate4To5 (int) | — |
| R19.2 | WHEN migrating THE SYSTEM SHALL keep every existing row with identical values | store: TestMigrate5KeepsRows (int) | — |
| R19.3 | IF any statement fails THEN THE SYSTEM SHALL leave the database at version 4, unchanged | store: TestMigrate5RollsBack (int, failure injected per phase) | — |
| R19.4 | IF `foreign_key_check` reports a row THEN THE SYSTEM SHALL abort before commit | store: TestMigrate5ForeignKeyAbort (int) | — |
| R19.5 | THE SYSTEM SHALL have, for every foreign key of every new table, an unconditional index whose first column is the key column (checked with `pragma foreign_key_list`) | store: TestMigrate5ForeignKeysIndexed (int) | — |
| R19.7 | THE SYSTEM SHALL declare primary keys, NOT NULL on required columns and `ON DELETE RESTRICT` on every foreign key of the new tables | store: TestMigrate5ConstraintsDeclared (int) | — |
| R19.8 | WHEN migration 0005 finishes, by success or injected failure, THE SYSTEM SHALL have `PRAGMA foreign_keys` equal to 1 on the same store (migration 0005 rebuilds `accounts`, so it runs with foreign keys off inside the migration and restores them on every exit) | store: TestMigrate5ForeignKeysRestored (int) | — |
| R19.9 | WHEN migration 0005 runs THE SYSTEM SHALL widen the `accounts.kind` check to `savings`, `cash`, `credit_card`, `loan`, `receivable` and `payable`, keeping every account row, id and balance identical | store: TestMigrate5AccountKinds (int) | — |
| R19.10 | THE SYSTEM SHALL treat `receivable` as an asset kind and `payable` as a liability kind in net worth, by the sign of their balance as for every account | ledger: TestNetWorthReceivablePayable | — |
| R19.11 | IF `create_account` is called with kind `receivable` or `payable` THEN THE SYSTEM SHALL reject with `invalid_argument` naming `kind` (system-managed kinds) | tools: TestCreateAccountRejectsSystemKinds | — |
| R19.6 | WHEN a synthetic version-4 database is migrated THE SYSTEM SHALL give the same balances, totals and allowance weeks as before | store: TestMigrate5SameFigures (int) | — |

## R20. Rates and schedules (pure code, `internal/debt`)

| ID | Criterion | Test | Result |
|---|---|---|---|
| R20.1 | WHEN a rate is parsed THE SYSTEM SHALL accept a percentage as a decimal string (`"28.5"` means 28.5 percent: per year for `ea` and `nmv`, per month for `em`) with at most 8 fractional digits and a convention in `ea`, `nmv`, `em` | debt: TestParseRateAccepts | — |
| R20.1b | IF a rate has more than 8 fractional digits, is negative, or has another convention THEN THE SYSTEM SHALL reject it | debt: TestParseRateRejects | — |
| R20.2 | WHEN a rate is converted to the effective monthly rate THE SYSTEM SHALL match the reference vectors in `testdata/rates.json` to 12 decimals | debt: TestMonthlyRateVectors | — |
| R20.3 | WHEN an `ea` rate is converted to `nmv` and back THE SYSTEM SHALL return the original within 1e-9 as a fraction | debt: TestEANMVRoundTrip | — |
| R20.4 | WHEN the rate is zero THE SYSTEM SHALL produce no interest and principal `floor(P/n)` on each installment before the last, the last taking the remainder | debt: TestZeroRateAmortizing (vector: 100 over 3 gives 33, 33, 34) | — |
| R20.5 | WHEN a French schedule is generated THE SYSTEM SHALL match the reference schedules in `testdata/french.json` in every installment | debt: TestFrenchVectors | — |
| R20.6 | WHEN a constant-principal schedule is generated THE SYSTEM SHALL match `testdata/constant_principal.json` | debt: TestConstantPrincipalVectors | — |
| R20.7 | THE SYSTEM SHALL end every schedule with a balance of exactly zero by putting the rounding residual on the last installment | debt: TestScheduleEndsAtZero | — |
| R20.8 | WHEN insurance is `per_mille_balance` THE SYSTEM SHALL charge it on the opening balance of each period | debt: TestInsurancePerMille | — |
| R20.8b | WHEN insurance is `fixed` or a per-installment fee is set THE SYSTEM SHALL add it to each installment | debt: TestFixedInsuranceAndFee | — |
| R20.8c | THE SYSTEM SHALL NOT let insurance or fees reduce principal | debt: TestInsuranceNeverReducesPrincipal | — |
| R20.13 | THE SYSTEM SHALL accept the schedule kinds `french` and `constant_principal` only and reject others with `invalid_argument` naming `schedule_kind` | debt: TestScheduleKindsSupported | — |
| R20.14 | THE SYSTEM SHALL set the last installment's principal to the remaining balance (French) or the remainder of `P − (n−1)·floor(P/n)` (constant principal and zero rate), and it SHALL be positive | debt: TestLastInstallmentResidual (vectors: 100 over 3 gives 33, 33, 34; French vector in `french.json`) | — |
| R20.15 | IF any installment before the last would carry principal at or below zero, or above the remaining balance, or `floor(P/n)` is zero THEN THE SYSTEM SHALL reject with `invalid_argument` naming `installments` instead of storing the debt (vectors: principal 2 over 3, principal 3 over 5) | debt: TestNonAmortizingRejected | — |
| R20.15b | THE SYSTEM SHALL stop every schedule generation and replay at 600 periods, and a regeneration that cannot amortize SHALL fail with `precondition_failed` | debt: TestNoInfiniteSchedule | — |
| R20.16 | IF a payment amount (principal, interest, insurance or fees) or the per-installment fee is negative THEN THE SYSTEM SHALL reject with `invalid_argument` naming the field | service: TestNegativeAmountsRejected | — |
| R20.8d | IF `insurance_per_mille` is negative or has more than 4 fractional digits, or `insurance_fixed` is negative or has more than 2 fractional digits as a money string, or a value is present that does not match `insurance_kind` (including any value with `none`) THEN THE SYSTEM SHALL reject naming the field | debt: TestInsuranceValueValidation | — |
| R20.9 | WHEN installment dates are generated THE SYSTEM SHALL use the due day, clamped to the last day of shorter months | debt: TestDueDatesClamped | — |
| R20.10 | IF principal is not positive THEN THE SYSTEM SHALL reject with `invalid_argument` naming `principal` | debt: TestPrincipalValidation | — |
| R20.10b | IF installments are below 1 or above 600 THEN THE SYSTEM SHALL reject naming `installments` | debt: TestInstallmentsValidation | — |
| R20.10c | IF a rate exceeds 500 (percent) THEN THE SYSTEM SHALL reject naming `rate` | debt: TestRateCeiling | — |

## R21. Debts, payments and prepayments

| ID | Criterion | Test | Result |
|---|---|---|---|
| R21.1 | WHEN `record_debt` is called with valid terms THE SYSTEM SHALL store the debt | service: TestRecordDebtStores (int) | — |
| R21.1b | WHEN a debt is recorded THE SYSTEM SHALL return its schedule summary | service: TestRecordDebtReturnsSummary (int) | — |
| R21.2 | WHEN `record_debt` is called twice with the same key and input THE SYSTEM SHALL store one debt | service: TestRecordDebtStoresOnce (int) | — |
| R21.2b | WHEN `record_debt` is replayed with its key THE SYSTEM SHALL return the first response | service: TestRecordDebtReplayResponse (int) | — |
| R21.3 | IF the key was used with different input THEN THE SYSTEM SHALL answer `idempotency_conflict` | service: TestRecordDebtKeyConflict (int) | — |
| R21.3b | WHEN two calls with one new key run concurrently THE SYSTEM SHALL store one debt | service: TestRecordDebtConcurrentKey (int) | — |
| R21.4 | WHEN a `loan` or `card_plan` debt is attached to an account THE SYSTEM SHALL require the account kind `loan` or `credit_card` | service: TestDebtAccountKind (int) | — |
| R21.4b | WHEN a debt is attached to an account THE SYSTEM SHALL require the debt currency to equal the account currency | service: TestDebtAccountCurrency (int) | — |
| R21.5 | WHEN `record_debt_payment` is called with principal, interest, insurance and fees THE SYSTEM SHALL store one `payment` event with the four amounts and its `source` | service: TestPaymentEventStored (int) | — |
| R21.6 | WHEN a payment names a paying account and has principal THE SYSTEM SHALL record the principal as a transfer from it to the debt's account | service: TestPaymentCreatesTransfer (int) | — |
| R21.6b | WHEN a payment names a paying account and has interest, insurance or fees THE SYSTEM SHALL record their sum as one expense in category `debt_costs`, in the same SQL transaction as the transfer | service: TestPaymentCreatesCostExpense (int) | — |
| R21.7 | WHEN a payment has zero interest, insurance and fees THE SYSTEM SHALL create no expense | service: TestPaymentWithoutCostCreatesNoExpense (int) | — |
| R21.8 | IF the principal paid exceeds the remaining principal THEN THE SYSTEM SHALL reject with `precondition_failed` | service: TestPaymentExceedsRemaining (int) | — |
| R21.8b | IF a payment or prepayment targets a debt that is closed (remaining principal zero) THEN THE SYSTEM SHALL reject with `precondition_failed` | service: TestPaymentOnClosedDebtRejected (int) | — |
| R21.9 | WHEN a prepayment has `effect` `reduce_term` THE SYSTEM SHALL keep the installment amount and not lengthen the schedule, shortening it when the prepayment covers at least one installment | debt: TestPrepaymentReduceTerm | — |
| R21.10 | WHEN a prepayment has `effect` `reduce_installment` THE SYSTEM SHALL keep the remaining count and not raise the installment, lowering it when the prepayment is large enough to change the rounded amount | debt: TestPrepaymentReduceInstallment | — |
| R21.11 | IF a prepayment has no `effect` THEN THE SYSTEM SHALL reject naming `effect` | service: TestPrepaymentRequiresEffect | — |
| R21.11b | IF a prepayment has principal zero THEN THE SYSTEM SHALL reject with `invalid_argument` naming `principal` | service: TestPrepaymentRequiresPrincipal | — |

| R21.12 | WHEN a payment leaves principal zero THE SYSTEM SHALL close the debt with the date | service: TestDebtClosedAtZero (int) | — |
| R21.13 | WHEN `void_record` voids a debt event THE SYSTEM SHALL void the event and its linked transfer and expense atomically | service: TestVoidDebtEventVoidsLinkedRows (int) | — |
| R21.13b | IF `void_transaction` is called on a transaction linked to a debt event, or on the origination transaction of an informal debt, THEN THE SYSTEM SHALL reject with `precondition_failed` and a hint to use `void_record` | service: TestVoidLinkedTransactionRejected (int) | — |
| R21.13c | IF the event is not the latest non-voided event of its debt THEN THE SYSTEM SHALL reject voiding with `precondition_failed` | service: TestVoidOnlyLatestDebtEvent (int) | — |
| R21.13d | WHEN voiding reopens principal on a closed debt THE SYSTEM SHALL clear `closed_on` | service: TestVoidReopensDebt (int) | — |
| R21.9e | WHEN a prepayment is too small to change the rounded count or amount THE SYSTEM SHALL keep them and place the whole benefit in the last installment (vectors: zero-rate 100000 over ten with prepayment 1 `reduce_term`; French 1% monthly 100000 over ten with prepayment 1 `reduce_installment`) | debt: TestPrepaymentRoundingBoundary | — |
| R21.9f | WHEN `reduce_term` regeneration would need more installments than remain THE SYSTEM SHALL keep the remaining count and let the last installment absorb the residual (vectors: `constant_principal` 101 over 3 = 33, 33, 35, prepayment 1; French 100000 at 1% monthly over 10, prepayment 1) | debt: TestReduceTermNeverLengthens | — |
| R21.10b | WHEN `reduce_installment` recomputation would give a regular installment above the previous one THE SYSTEM SHALL keep the previous regular installment and let the last absorb the residual (vectors: `constant_principal` 103 over 4 = 25, 25, 25, 28, two paid, prepayment 1; French 10000 at 2% monthly over 10, eight paid, prepayment 1) | debt: TestReduceInstallmentNeverRaises | — |
| R21.9b | WHEN a prepayment follows paid installments THE SYSTEM SHALL keep those installments paid and regenerate only the unpaid tail from the remaining balance (vector: principal 1,000, ten installments of 100, two paid, prepayment of 100 with `reduce_term` leaves 2 paid and 7 remaining) | debt: TestPrepaymentRebasesSchedule | — |
| R21.9c | WHEN a prepayment follows other events THE SYSTEM SHALL compute the rebase balance from the events replayed up to and including it, ignoring later events (vector: payment 200, prepayment 100 `reduce_term`, payment 100, prepayment 100 gives R = 700 then R = 500 with 5 remaining) | debt: TestPrepaymentRebaseUsesReplayPrefix | — |
| R21.9d | WHEN a prepayment equals the remaining principal THE SYSTEM SHALL close the debt with 0 remaining installments and null next due, for both effects and both schedule kinds, without regenerating the tail | debt: TestFullPrepaymentClosesDebt | — |
| R21.14 | THE SYSTEM SHALL count an installment as paid when the cumulative principal paid reaches the cumulative scheduled principal through it, for `french` and `constant_principal` | debt: TestInstallmentsPaidByPrincipal | — |
| R21.14c | WHEN two partial payments together cover one installment THE SYSTEM SHALL count one installment paid | debt: TestPartialPaymentsOneInstallment | — |
| R21.14d | THE SYSTEM SHALL derive next due date and installment amount from the first unpaid installment | debt: TestNextDue | — |
| R21.21 | THE SYSTEM SHALL assign each event a monotonic `seq` in the writing SQL transaction | service: TestEventSeqAssigned (int) | — |
| R21.21c | THE SYSTEM SHALL replay events ordered by `(on_date, seq)` | debt: TestReplayOrder | — |
| R21.21d | THE SYSTEM SHALL treat the non-voided event with the highest `seq` as the latest | service: TestLatestEventBySeq (int) | — |
| R21.21b | WHEN a payment and a prepayment share a date THE SYSTEM SHALL give the same state on every replay | debt: TestSameDayReplayDeterministic | — |
| R21.22 | IF `record_debt_payment` targets an informal debt THEN THE SYSTEM SHALL accept only a `settlement` with principal above zero, a paying or receiving `account`, no costs and no prepayment, and reject others with `invalid_argument` naming the field | service: TestInformalPaymentRules | — |
| R21.22b | IF the `account` of an informal settlement is of kind `loan`, `credit_card`, `receivable` or `payable`, or its currency differs from the debt's, THEN THE SYSTEM SHALL reject with `invalid_argument` naming `account` | service: TestInformalSettlementAccountRules | — |
| R21.23 | IF all four amounts of a payment are zero THEN THE SYSTEM SHALL reject with `invalid_argument` | service: TestZeroPaymentRejected | — |
| R21.15 | WHEN payments have been recorded THE SYSTEM SHALL report interest paid to date and interest still to pay per debt | service: TestInterestPaidAndToPay (int) | — |
| R21.16 | WHEN `record_debt_payment` is called twice with the same key and input THE SYSTEM SHALL record one event | service: TestPaymentIdempotent (int) | — |
| R21.16d | WHEN `record_debt_payment` is called twice with the same key and input THE SYSTEM SHALL return the first response | service: TestPaymentReplayReturnsFirstResponse (int) | — |
| R21.16b | IF the key was used with different input THEN THE SYSTEM SHALL answer `idempotency_conflict` | service: TestPaymentKeyConflict (int) | — |
| R21.16c | WHEN two payments with one new key run concurrently THE SYSTEM SHALL record one event | service: TestPaymentConcurrentKey (int) | — |
| R21.17 | WHEN `void_record` voids a debt that has no non-voided events THE SYSTEM SHALL set its `voided_at`, `void_reason` and `voided_source` | service: TestVoidDebtTombstone (int) | — |
| R21.17h | WHEN `void_record` voids an informal debt that has no non-voided events THE SYSTEM SHALL void its origination transaction in the same SQL transaction | service: TestVoidInformalDebtVoidsOrigination (int) | — |
| R21.17g | IF `void_record` targets an already voided debt or event THEN THE SYSTEM SHALL reject with `precondition_failed` and keep its reason | service: TestVoidAlreadyVoidedRejected (int) | — |

| R21.17d | WHEN a debt is voided THE SYSTEM SHALL exclude it from summaries and simulations | service: TestVoidedDebtExcluded (int) | — |
| R21.17e | WHEN an event is voided THE SYSTEM SHALL store its `void_reason` and `voided_source` | service: TestVoidEventStoresReason (int) | — |
| R21.17f | IF `void_record` is called with a key used for different input THEN THE SYSTEM SHALL answer `idempotency_conflict` | service: TestVoidRecordKeyConflict (int) | — |
| R21.19 | IF `record_debt_payment` targets a voided debt with a new key THEN THE SYSTEM SHALL reject with `precondition_failed` before writing anything | service: TestPaymentOnVoidedDebtRejected (int) | — |
| R21.19b | WHEN `record_debt_payment` is replayed with a key stored before its debt was voided THE SYSTEM SHALL return the stored response | service: TestReplayAfterDebtVoided (int) | — |
| R21.20b | WHERE a prepayment is on a `constant_principal` debt THE SYSTEM SHALL under `reduce_term` keep the principal per installment and under `reduce_installment` recompute it over the remaining count | debt: TestPrepaymentConstantPrincipal | — |
| R21.17b | IF the debt has non-voided events THEN THE SYSTEM SHALL reject voiding it with `precondition_failed` | service: TestVoidDebtWithEventsRejected (int) | — |
| R21.17c | WHEN `void_record` is replayed with its key THE SYSTEM SHALL return the first response | service: TestVoidRecordIdempotent (int) | — |
| R21.18 | IF `void_transaction` is called on the purchase of a non-voided card plan (open or closed) THEN THE SYSTEM SHALL reject with `precondition_failed` and a hint to void the plan first | service: TestVoidPlanPurchaseRejected (int) | — |
| R21.18b | WHEN a card plan is voided THE SYSTEM SHALL leave its purchase transaction unchanged | service: TestVoidPlanKeepsPurchase (int) | — |

## R22. Card installment plans and informal debts

| ID | Criterion | Test | Result |
|---|---|---|---|
| R22.1 | WHEN `record_debt` has kind `card_plan` THE SYSTEM SHALL require a `purchase_transaction_id` of an existing, non-voided, posted expense on a `credit_card` account; a pending purchase is rejected with `invalid_argument` naming `purchase_transaction_id` | service: TestCardPlanRequiresPurchase (int) | — |
| R22.1b | IF the plan's account differs from the purchase's account THEN THE SYSTEM SHALL reject with `invalid_argument` naming `account` | service: TestCardPlanAccountMustMatchPurchase (int) | — |
| R22.1c | THE SYSTEM SHALL take the plan's currency from the purchase | service: TestCardPlanCurrencyFromPurchase (int) | — |
| R22.2 | WHEN a card plan is created THE SYSTEM SHALL take the principal from the purchase amount unless a smaller financed amount is given | service: TestCardPlanPrincipal (int) | — |
| R22.2b | IF a financed amount exceeds the purchase amount THEN THE SYSTEM SHALL reject with `invalid_argument` naming `principal` | service: TestCardPlanPrincipalCeiling (int) | — |
| R22.2c | IF the principals of the non-voided plans on one purchase would exceed its amount THEN THE SYSTEM SHALL reject with `precondition_failed` | service: TestPlansOnOnePurchaseCeiling (int) | — |
| R22.2d | IF a batch void (data-api R16.9) contains a transaction that is the purchase of a non-voided card plan THEN THE SYSTEM SHALL reject the whole batch with `precondition_failed` and void nothing | service: TestVoidBatchRejectsActiveCardPlanPurchase (int); implemented and recorded in data-api D-T8, outside the debts final gate | — |
| R22.3 | WHEN two plans exist on one card THE SYSTEM SHALL track each with its own rate, count and remaining installments | service: TestTwoPlansOneCard (int) | — |
| R22.4 | WHEN a plan has rate zero THE SYSTEM SHALL schedule installments equal except for the residual on the last | service: TestCardPlanZeroRate (int) | — |
| R22.5 | WHEN `record_debt` has kind `informal` THE SYSTEM SHALL require a counterparty name, a `direction` of `i_owe` or `owed_to_me`, an `account` and an `opened_on` date | service: TestInformalDebt (int) | — |
| R22.5c | WHEN an informal debt is recorded THE SYSTEM SHALL store rate 0, convention `em`, schedule `french` and one installment | service: TestInformalTerms (int) | — |
| R22.5d | WHEN an informal debt receives a settlement THE SYSTEM SHALL reduce its remaining principal | service: TestInformalSettlementReducesPrincipal (int) | — |
| R22.5b | IF an informal debt names no account, no `opened_on` date, or an account of kind `loan`, `credit_card`, `receivable` or `payable`, or of another currency, THEN THE SYSTEM SHALL reject with `invalid_argument` naming the field | service: TestInformalRequiresAccountAndDate | — |
| R22.6 | WHEN an informal debt receives a settlement THE SYSTEM SHALL record a `settlement` event and one `transfer` in the same SQL transaction, for exactly the principal in minor units, through the settlement `account` given to `record_debt_payment`: from the shared `receivable` account to it when `owed_to_me`, from it to the shared `payable` account when `i_owe` | service: TestInformalSettlementTransfers (int) | — |
| R22.6b | WHEN an informal debt is recorded THE SYSTEM SHALL create in the same SQL transaction one `transfer` dated `opened_on` for exactly the principal in minor units, stored as `origination_tx_id`: from the debt's account to the shared `receivable` account when `owed_to_me`, from the shared `payable` account to the debt's account when `i_owe` | service: TestInformalOriginationTransfers (int) | — |
| R22.6c | WHEN an informal debt is recorded and the ledger write fails THE SYSTEM SHALL write neither the debt nor the transaction | service: TestInformalOriginationAtomic (int) | — |
| R22.6j | WHEN an informal settlement is recorded and the ledger write fails THE SYSTEM SHALL write neither the event nor the transaction | service: TestInformalSettlementAtomic (int) | — |
| R22.6d | WHEN an informal debt is recorded and then settled in full through the same account THE SYSTEM SHALL leave that account's balance equal to what it was before, in exact minor units | service: TestInformalRoundTripBalance (int) | — |
| R22.6e | WHEN no shared `receivable` or `payable` account exists for the debt's currency THE SYSTEM SHALL create it on first use, named per currency (for example `Receivable COP`); system-managed accounts are identified by kind and currency | service: TestSharedDebtAccountCreated (int) | — |
| R22.6i | IF `record_expense`, `record_income`, `transfer` or a loan or card payment names an account of kind `receivable` or `payable` THEN THE SYSTEM SHALL reject with `invalid_argument` naming `account` | service: TestSystemAccountsRejectDirectWrites (int) | — |
| R22.6f | WHEN an informal debt is recorded THE SYSTEM SHALL leave net worth unchanged | service: TestInformalRecordKeepsNetWorth (int) | — |
| R22.6g | WHEN an informal debt is settled THE SYSTEM SHALL leave net worth unchanged | service: TestInformalSettleKeepsNetWorth (int) | — |
| R22.6h | THE SYSTEM SHALL not count an informal origination transfer in `week_allowance` or in income and expense totals | service: TestInformalOriginationNotInAllowance (int) | — |
| R22.6k | THE SYSTEM SHALL not count an informal settlement transfer in `week_allowance` or in income and expense totals | service: TestInformalSettlementNotInAllowance (int) | — |
| R22.7 | WHEN balances per counterparty are requested THE SYSTEM SHALL group by counterparty and currency and never add across currencies | service: TestCounterpartyBalancesPerCurrency (int) | — |
| R22.7b | THE SYSTEM SHALL net `i_owe` against `owed_to_me` only within one counterparty and one currency | service: TestCounterpartyNetting (int) | — |

## R23. Debt reports

| ID | Criterion | Test | Result |
|---|---|---|---|
| R23.1 | WHEN `debts_summary` is called THE SYSTEM SHALL return per currency the total owed, principal, interest to pay and the owed-to-me total | service: TestDebtsSummaryTotals (int) | — |
| R23.2 | THE SYSTEM SHALL return for each debt its remaining principal, next due date and amount, installments paid and remaining, and projected payoff date | service: TestDebtsSummaryPerDebt (int) | — |
| R23.2b | WHEN a debt is closed or informal THE SYSTEM SHALL return null for next due date, next due amount and projected payoff date, and zero interest to pay | service: TestClosedAndInformalSummary (int) | — |
| R23.2c | THE SYSTEM SHALL report `total_owed` as remaining principal plus interest to pay, and remaining insurance and fees separately as `fees_to_pay` | service: TestTotalOwedDefinition (int) | — |
| R23.3 | WHEN `simulate_payoff` is called with `extra_monthly` THE SYSTEM SHALL pay each month the scheduled installment totals of that month plus the extra as extra principal, and return the new payoff date and total interest and the interest saved against the current plan | service: TestSimulatePayoffExtra (int) | — |
| R23.3c | WHEN `extra_monthly` is zero THE SYSTEM SHALL report zero interest saved, including for `constant_principal` and `per_mille_balance` debts | debt: TestZeroExtraSavesNothing | — |
| R23.1b | WHEN `debts_summary` is called THE SYSTEM SHALL list per counterparty and currency the net informal principal, with direction `owed_to_me` when the net is positive and `i_owe` when negative, and omit counterparties whose net is zero | service: TestCounterpartyBalancesInSummary (int) | — |
| R23.1c | THE SYSTEM SHALL exclude informal debts from `simulate_payoff` when `debt_ids` is omitted | service: TestInformalExcludedFromPayoff (int) | — |
| R23.1e | IF an informal debt id is in `debt_ids` THEN `simulate_payoff` SHALL reject with `invalid_argument` naming `debt_ids` | service: TestInformalIdRejectedInPayoff (int) | — |
| R23.1d | THE SYSTEM SHALL exclude `owed_to_me` informal debts from the owed totals of `debts_summary` | service: TestOwedToMeExcludedFromOwedTotals (int) | — |
| R23.3b | IF the selected debts have different currencies THEN `simulate_payoff` SHALL reject with `invalid_argument` naming `debt_ids` | service: TestSimulateMixedCurrenciesRejected | — |
| R23.4 | WHEN `simulate_payoff` is called with `prepayment` (a `debt_id`, an amount and an `effect`) THE SYSTEM SHALL apply it in the first month and return the new payoff date, total interest and interest saved | service: TestSimulatePayoffPrepayment (int) | — |
| R23.4b | IF `prepayment` omits `debt_id` or `effect`, or names a debt outside the simulation, THEN THE SYSTEM SHALL reject with `invalid_argument` naming the field | service: TestSimulatePrepaymentRejections | — |
| R23.5 | WHEN `simulate_payoff` runs THE SYSTEM SHALL write nothing | service: TestSimulateWritesNothing (int) | — |
| R23.6 | WHEN several debts are simulated with a monthly `budget` THE SYSTEM SHALL pay each month every debt's scheduled installment total (principal, interest, insurance, fees) and give the surplus as extra principal to the debt chosen by `avalanche` (highest effective monthly rate) or `snowball` (smallest remaining principal), rolling a paid-off debt's installment into the surplus | debt: TestPayoffStrategies (vectors in `payoff.json`) | — |
| R23.6b | IF `budget` is below the sum of the scheduled installment totals of month 1 (after partial credit and after a month-1 `prepayment`) THEN THE SYSTEM SHALL reject with `invalid_argument` naming `budget` | debt: TestBudgetBelowInstallments | — |
| R23.6h | WHEN a later month's scheduled totals exceed `budget` (for example a French final installment) THE SYSTEM SHALL pay the scheduled totals anyway, give no surplus that month and count the month in `over_budget_months` | debt: TestOverBudgetMonthCounted | — |
| R23.6c | WHEN the surplus exceeds the target debt's remaining principal THE SYSTEM SHALL cap the extra at that remaining principal and give the rest to the next debt in strategy order within the same month | debt: TestSurplusCapAndRedistribute | — |
| R23.6d | WHEN cash remains after every debt is cleared THE SYSTEM SHALL report it as `unused_cash` | debt: TestUnusedCashReported | — |
| R23.6e | IF both `budget` and `extra_monthly` are given THEN THE SYSTEM SHALL reject with `invalid_argument` naming `extra_monthly` | service: TestBudgetExtraExclusive | — |
| R23.6g | WHEN `strategy` is omitted THE SYSTEM SHALL use `avalanche` | debt: TestStrategyDefaultsToAvalanche | — |
| R23.6f | WHEN a debt has partial-payment credit THE SYSTEM SHALL start the simulation with the first scheduled principal reduced by that credit and cap every scheduled principal at the remaining principal, conserving principal and give the cash left after the scheduled payments to the surplus allocation (vector: zero-rate 100, two installments of 50, existing payment 25, budget 50: month 1 pays 25 scheduled plus 25 surplus, month 2 pays 25 with 25 unused cash) | debt: TestSimulatePartialPaymentCredit | — |
| R23.7 | IF a simulation would exceed 600 months THEN THE SYSTEM SHALL stop and say the debt is not paid off within that horizon | debt: TestSimulationHorizon | — |

## R24. MCP tools

| ID | Criterion | Test | Result |
|---|---|---|---|
| R24.1 | THE SYSTEM SHALL expose `record_debt`, `record_debt_payment`, `debts_summary`, `simulate_payoff` and `void_record` | tools: TestDebtToolsRegistered | — |
| R24.2 | THE SYSTEM SHALL mark `debts_summary` and `simulate_payoff` read-only and the other three writes | tools: TestDebtToolsRisk | — |
| R24.3 | THE SYSTEM SHALL set on every tool `readOnlyHint` true for reads and false for writes, `destructiveHint` false, `openWorldHint` false, and `idempotentHint` true for reads and for set-state writes (`void_record` and the existing `void_transaction`), false for the other writes | tools: TestAnnotationsAllTools | — |
| R24.4 | WHILE write tools are disabled THE SYSTEM SHALL not list the three write tools | mcpserver: TestReadOnlyHidesDebtWrites | — |
| R24.4b | WHILE write tools are disabled THE SYSTEM SHALL reject a direct call to them | mcpserver: TestReadOnlyRejectsDebtCalls | — |
| R24.5 | THE SYSTEM SHALL keep each tool description under 600 characters | tools: TestDebtDescriptionLength | — |
| R24.5b | THE SYSTEM SHALL declare an input schema and an `outputSchema` for every tool | tools: TestSchemasAllTools | — |
| R24.5c | THE SYSTEM SHALL return `structuredContent` that validates against the tool's `outputSchema` | mcpserver: TestStructuredContentValidates | — |
| R24.5d | THE SYSTEM SHALL return the same JSON as a text block | mcpserver: TestTextBlockMatches | — |
| R24.6 | WHEN a tool fails THE SYSTEM SHALL return `isError` with `code`, `field` and `hint` added to the existing error content, keeping the existing text and field names that current tests assert | mcpserver: TestToolErrorShape | — |
| R24.7 | WHEN a list in these tools exceeds 100 rows THE SYSTEM SHALL cut it and return `remaining` and a hint | tools: TestDebtTruncation (int) | — |
| R24.7b | WHEN a list is cut THE SYSTEM SHALL compute its totals over the whole filter | tools: TestTruncationTotalsFullFilter (int) | — |
| R24.7d | WHEN `response_format` is `detailed` THE SYSTEM SHALL include notes and events | tools: TestDebtDetailedFormat (int) | — |
| R24.7c | THE SYSTEM SHALL omit notes in `concise` output, the default | tools: TestConciseOmitsNotes (int) | — |
| R24.8 | THE SYSTEM SHALL keep the whole tool list within 30 tools | tools: TestToolCountBudget30 | — |
| R24.11 | IF a name exceeds 200 or a note 2,000 characters THEN THE SYSTEM SHALL reject with `too_large` | service: TestDebtFieldLimits | — |
| R24.9 | THE SYSTEM SHALL record `source` on every debt, event and counterparty row it writes | service: TestDebtWritesRecordSource (int) | — |
| R24.10 | WHEN `void_record` or `record_debt_payment` or `record_debt` fails after partly writing THE SYSTEM SHALL roll back every row | service: TestDebtWritesAtomic (int) | — |

## R25. Export format 3

| ID | Criterion | Test | Result |
|---|---|---|---|
| R25.1 | WHEN `luka export` runs THE SYSTEM SHALL write `counterparties`, `debts` and `debt_events` with `format` 3 | export: TestExportFormat3Tables (int) | — |
| R25.2 | WHEN a database with synthetic debts is exported and imported THE SYSTEM SHALL reproduce every field of every exported table | export: TestRoundTripDebts (int) | — |
| R25.3 | WHEN `luka import` reads format 1 or 2 THE SYSTEM SHALL import it with empty debt tables | export: TestImportOlderFormatsDebts (int) | — |
| R25.4 | WHEN rows are imported THE SYSTEM SHALL apply the domain rules (rate convention, kinds, decimal scales, non-negative amounts, kind-specific columns) and reject invalid rows | export: TestImportValidatesDebtRows (int) | — |
| R25.5 | THE SYSTEM SHALL NOT export `idempotency_records` or any token or OAuth table | export: TestExportExcludesIdempotencyAndSecrets (int) | — |

## Open questions for the owner (none blocks the work)

1. **Card minimum payment** is not modeled: each card payment is entered as principal, interest and fees as the statement shows them.
2. **CDT and other withholding** belong to the investments spec.
3. **Undo scope.** Only the latest non-voided event of a debt can be voided; older corrections need undoing the later ones first. Default kept for simplicity.

## Owner decisions

1. **2026-12-23. Informal debts move the accounts, as transfers.** Lending to a friend, or borrowing from one, moves real money between the owner's account and a system-managed account: a shared `receivable` account (asset) when lent, a shared `payable` account (liability) when borrowed, one per currency. Recording is a transfer, settling is the reverse transfer, so net worth, income, expenses and `week_allowance` do not change, and the owner's account returns to its starting balance when the debt is settled in full. Amounts stay in exact integer minor units. This replaces the earlier default that informal debts never touch the ledger, and a first version of this change that modelled them as expense and income (rejected by the orchestrator because lending is not spending). Per-counterparty balances come from the debts, not from the accounts; per-counterparty accounts are the alternative.
