---
feature: debts-investments
spec_status: draft
card_exception: personal repository; no company card or kanban id
format_exception: this repository's established spec format (front matter above, no company nine-field header)
harness: null
---

# Debts and investments: requirements

Owner decision 2026-12-23: debts and investments enter the data model now. Evidence: [benchmark §5](../../docs/research/benchmark-finance-apis.md#5-debts-and-investments-added-2026-12-23); decisions [ADR 0005](../../docs/adr/0005-debt-model.md) and [0006](../../docs/adr/0006-investment-model.md). Builds on schema version 4 ([data-api](../data-api/requirements.md), task D-T2 merged).
Each criterion is one behavior and names its test (`package: TestName`, in `<package dir>/*_test.go`, carrying the criterion id in a comment; tests are written first). **Result** stays `—` until the test passes. *int* = against a real SQLite file.

## Scope

In: debts (loans, deferred card purchases, informal debts) with rate conventions, computed schedules, payments split into principal, interest, insurance and fees, prepayments, payoff simulation; investments of every class (crypto, stock, etf, bond, cdt, savings, fund, private, loan to a third party) with lots, activities, manual and imported prices, instrument terms, provenance, documents metadata, returns (XIRR, TWR, realized, unrealized), allocation; MCP tools for both; export format 3; migration 0005.

Out: bank or broker connections, automatic price feeds, tax filing (withholding and GMF are stored amounts), the REST API for these entities (follows the data-api phase), mortgages with variable rate schedules (no automatic indexation), average-cost basis (FIFO and specific lot only), returns across currencies (returns are reported per currency; only current values and allocation can be summed across currencies with supplied rates), cash held inside the portfolio (cash stays in ledger accounts), undoing any activity or debt event other than the latest one of its asset or debt.

## Rules that hold for every task

- The 12 original tools and the data-api tools keep behavior; `TestNetWorth` is untouched; `balances.net_worth` keeps its meaning.
- **No floats for money.** Money is minor units; rates, quantities and prices are exact decimals (`math/big`). XIRR and TWR are rates computed in float64 and reported as 6-digit decimal strings; no money value derives from them.
- Rounding: half-even, to minor units for money, 12 decimals for periodic rates, 18 for quantities, 8 for prices.
- Every new write tool takes an `idempotency_key`. Keys, request hashes and the **original response** are stored in `idempotency_records` (created by migration 0004) in the same SQL transaction as the write; a repeat with the same key and input returns the stored response, whatever happened since; different input is `conflict`.
- Every row written by these tools stores its write origin in `source` (`mcp`, `cli`, `import`); `platform`, `recommended_by`, `url` and `notes` are the owner's provenance fields and are separate.
- Corrections never delete: lots, disposals, events and activities get `voided_at` and stay.
- Imported or free text (notes, names) is data; no tool acts on it. Limits: names 200, notes 2,000, urls 500 characters.
- New tracked tables carry a `rev` column (default 0). Revision stamping and the change log join them when data-api task D-T4 lands; until then `rev` stays 0.

## R19. Schema and migration 0005

| ID | Criterion | Test | Result |
|---|---|---|---|
| R19.1 | WHEN a version-4 database is opened THE SYSTEM SHALL migrate it to version 5 in one SQL transaction | store: TestMigrate4To5 (int) | — |
| R19.2 | WHEN migrating THE SYSTEM SHALL keep every existing row with identical values | store: TestMigrate5KeepsRows (int) | — |
| R19.3 | WHEN migrating THE SYSTEM SHALL widen `accounts.kind` to include `investment` without changing any account row | store: TestMigrate5AccountKindWidened (int) | — |
| R19.4 | IF any statement fails THEN THE SYSTEM SHALL leave the database at version 4, unchanged | store: TestMigrate5RollsBack (int, failure injected per phase) | — |
| R19.5 | IF `foreign_key_check` reports a row THEN THE SYSTEM SHALL abort before commit | store: TestMigrate5ForeignKeyAbort (int) | — |
| R19.6 | THE SYSTEM SHALL have, for every foreign key of every new table, an unconditional index whose first column is the key column (checked with `pragma foreign_key_list`) | store: TestMigrate5ForeignKeysIndexed (int) | — |
| R19.7 | WHEN a synthetic version-4 database is migrated THE SYSTEM SHALL give the same balances, totals and allowance weeks as before | store: TestMigrate5SameFigures (int) | — |

## R20. Rates and schedules (pure code, `internal/debt`)

| ID | Criterion | Test | Result |
|---|---|---|---|
| R20.1 | WHEN a rate is parsed THE SYSTEM SHALL accept a decimal string with at most 10 fractional digits and a convention in `ea`, `nmv`, `em` | debt: TestParseRateAccepts | — |
| R20.1b | IF a rate has more than 10 fractional digits, is negative, or has another convention THEN THE SYSTEM SHALL reject it | debt: TestParseRateRejects | — |
| R20.2 | WHEN a rate is converted to the effective monthly rate THE SYSTEM SHALL match the reference vectors in `testdata/rates.json` to 12 decimals | debt: TestMonthlyRateVectors | — |
| R20.3 | WHEN an `ea` rate is converted to `nmv` and back THE SYSTEM SHALL return the original to 10 decimals | debt: TestEANMVRoundTrip | — |
| R20.4 | WHEN the rate is zero and the schedule is `french` or `constant_principal` THE SYSTEM SHALL produce equal principal installments with no interest | debt: TestZeroRateAmortizing | — |
| R20.4b | WHEN the rate is zero and the schedule is `interest_only` or `bullet` THE SYSTEM SHALL produce zero interest and all principal on the last installment | debt: TestZeroRateInterestOnlyBullet | — |
| R20.5 | WHEN a French schedule is generated THE SYSTEM SHALL match the reference schedules in `testdata/french.json` in every installment | debt: TestFrenchVectors | — |
| R20.6 | WHEN a constant-principal schedule is generated THE SYSTEM SHALL match `testdata/constant_principal.json` | debt: TestConstantPrincipalVectors | — |
| R20.7 | THE SYSTEM SHALL end every schedule with a balance of exactly zero by putting the rounding residual on the last installment | debt: TestScheduleEndsAtZero | — |
| R20.8 | WHEN insurance is `per_mille_balance` THE SYSTEM SHALL charge it on the opening balance of each period | debt: TestInsurancePerMille | — |
| R20.8b | WHEN insurance is `fixed` or a per-installment fee is set THE SYSTEM SHALL add it to each installment | debt: TestFixedInsuranceAndFee | — |
| R20.8c | THE SYSTEM SHALL NOT let insurance or fees reduce principal | debt: TestInsuranceNeverReducesPrincipal | — |
| R20.9 | WHEN installment dates are generated THE SYSTEM SHALL use the due day, clamped to the last day of shorter months | debt: TestDueDatesClamped | — |
| R20.10 | IF principal is not positive THEN THE SYSTEM SHALL reject with `invalid_argument` naming `principal` | debt: TestPrincipalValidation | — |
| R20.10b | IF installments are below 1 or above 600 THEN THE SYSTEM SHALL reject naming `installments` | debt: TestInstallmentsValidation | — |
| R20.10c | IF a rate exceeds 500 percent THEN THE SYSTEM SHALL reject naming `rate` | debt: TestRateCeiling | — |
| R20.11 | WHEN `interest_only` is chosen THE SYSTEM SHALL charge interest every period and the principal on the last installment | debt: TestInterestOnly | — |
| R20.12 | WHEN `bullet` is chosen THE SYSTEM SHALL charge interest and principal on the last installment only | debt: TestBullet | — |

## R21. Debts, payments and prepayments

| ID | Criterion | Test | Result |
|---|---|---|---|
| R21.1 | WHEN `record_debt` is called with valid terms THE SYSTEM SHALL store the debt and return its schedule summary | service: TestRecordDebt (int) | — |
| R21.2 | WHEN `record_debt` is called twice with the same key and input THE SYSTEM SHALL store one debt and return the first response | service: TestRecordDebtIdempotent (int) | — |
| R21.3 | IF the key was used with different input THEN THE SYSTEM SHALL answer `conflict` | service: TestRecordDebtKeyConflict (int) | — |
| R21.3b | WHEN two calls with one new key run concurrently THE SYSTEM SHALL store one debt | service: TestRecordDebtConcurrentKey (int) | — |
| R21.4 | WHEN a debt is attached to an account THE SYSTEM SHALL require the account kind `loan` or `credit_card` | service: TestDebtAccountKind (int) | — |
| R21.4b | WHEN a debt is attached to an account THE SYSTEM SHALL require the debt currency to equal the account currency | service: TestDebtAccountCurrency (int) | — |
| R21.5 | WHEN `record_debt_payment` is called with principal, interest, insurance and fees THE SYSTEM SHALL store one `payment` event with the four amounts and its `source` | service: TestPaymentEventStored (int) | — |
| R21.6 | WHEN a payment names a paying account and has principal THE SYSTEM SHALL record the principal as a transfer from it to the debt's account | service: TestPaymentCreatesTransfer (int) | — |
| R21.6b | WHEN a payment names a paying account and has interest, insurance or fees THE SYSTEM SHALL record their sum as one expense in category `debt_costs`, in the same SQL transaction as the transfer | service: TestPaymentCreatesCostExpense (int) | — |
| R21.7 | WHEN a payment has zero interest, insurance and fees THE SYSTEM SHALL create no expense | service: TestPaymentWithoutCostCreatesNoExpense (int) | — |
| R21.8 | IF the principal paid exceeds the remaining principal THEN THE SYSTEM SHALL reject with `precondition_failed` | service: TestPaymentExceedsRemaining (int) | — |
| R21.9 | WHEN a prepayment has `effect` `reduce_term` THE SYSTEM SHALL keep the installment amount and shorten the schedule | debt: TestPrepaymentReduceTerm | — |
| R21.10 | WHEN a prepayment has `effect` `reduce_installment` THE SYSTEM SHALL keep the remaining count and lower the installment | debt: TestPrepaymentReduceInstallment | — |
| R21.11 | IF a prepayment has no `effect` THEN THE SYSTEM SHALL reject naming `effect` | service: TestPrepaymentRequiresEffect | — |
| R21.12 | WHEN a payment leaves principal zero THE SYSTEM SHALL close the debt with the date | service: TestDebtClosedAtZero (int) | — |
| R21.13 | WHEN `void_record` voids a debt event THE SYSTEM SHALL void the event and its linked transfer and expense atomically | service: TestVoidDebtEventVoidsLinkedRows (int) | — |
| R21.13b | IF `void_transaction` is called on a transaction linked to a debt event THEN THE SYSTEM SHALL reject with `precondition_failed` and a hint to use `void_record` | service: TestVoidLinkedTransactionRejected (int) | — |
| R21.13c | IF the event is not the latest non-voided event of its debt THEN THE SYSTEM SHALL reject voiding with `precondition_failed` | service: TestVoidOnlyLatestDebtEvent (int) | — |
| R21.13d | WHEN voiding reopens principal on a closed debt THE SYSTEM SHALL clear `closed_on` | service: TestVoidReopensDebt (int) | — |
| R21.14 | THE SYSTEM SHALL count an installment as paid when the cumulative principal paid reaches the cumulative scheduled principal through it, for `french` and `constant_principal` | debt: TestInstallmentsPaidByPrincipal | — |
| R21.14b | THE SYSTEM SHALL count an installment as paid for `interest_only` and `bullet` when the cumulative interest paid reaches the cumulative scheduled interest through it, and the last one when the principal is also paid | debt: TestInstallmentsPaidInterestOnly | — |
| R21.14c | WHEN two partial payments together cover one installment THE SYSTEM SHALL count one installment paid | debt: TestPartialPaymentsOneInstallment | — |
| R21.14d | THE SYSTEM SHALL derive next due date and installment amount from the first unpaid installment | debt: TestNextDue | — |
| R21.15 | WHEN payments have been recorded THE SYSTEM SHALL report interest paid to date and interest still to pay per debt | service: TestInterestPaidAndToPay (int) | — |

## R22. Card installment plans and informal debts

| ID | Criterion | Test | Result |
|---|---|---|---|
| R22.1 | WHEN `record_debt` has kind `card_plan` THE SYSTEM SHALL require a `purchase_transaction_id` of an existing, non-voided expense on a `credit_card` account | service: TestCardPlanRequiresPurchase (int) | — |
| R22.2 | WHEN a card plan is created THE SYSTEM SHALL take the principal from the purchase amount unless a smaller financed amount is given | service: TestCardPlanPrincipal (int) | — |
| R22.3 | WHEN two plans exist on one card THE SYSTEM SHALL track each with its own rate, count and remaining installments | service: TestTwoPlansOneCard (int) | — |
| R22.4 | WHEN a plan has rate zero THE SYSTEM SHALL schedule equal installments | service: TestCardPlanZeroRate (int) | — |
| R22.5 | WHEN `record_debt` has kind `informal` THE SYSTEM SHALL require a counterparty name and a `direction` of `i_owe` or `owed_to_me` | service: TestInformalDebt (int) | — |
| R22.5b | IF an informal debt names an account THEN THE SYSTEM SHALL reject with `invalid_argument` | service: TestInformalRejectsAccount | — |
| R22.6 | WHEN an informal debt receives a payment THE SYSTEM SHALL record a `settlement` event and create no ledger transaction | service: TestInformalSettlementNoLedger (int) | — |
| R22.7 | WHEN balances per counterparty are requested THE SYSTEM SHALL group by counterparty and currency and never add across currencies | service: TestCounterpartyBalancesPerCurrency (int) | — |
| R22.7b | THE SYSTEM SHALL net `i_owe` against `owed_to_me` only within one counterparty and one currency | service: TestCounterpartyNetting (int) | — |

## R23. Debt reports

| ID | Criterion | Test | Result |
|---|---|---|---|
| R23.1 | WHEN `debts_summary` is called THE SYSTEM SHALL return per currency the total owed, principal, interest to pay and the owed-to-me total | service: TestDebtsSummaryTotals (int) | — |
| R23.2 | THE SYSTEM SHALL return for each debt its remaining principal, next due date and amount, installments paid and remaining, and projected payoff date | service: TestDebtsSummaryPerDebt (int) | — |
| R23.3 | WHEN `simulate_payoff` is called with an extra monthly amount THE SYSTEM SHALL return the new payoff date and total interest, and the interest saved against the current plan | service: TestSimulatePayoffExtra (int) | — |
| R23.4 | WHEN `simulate_payoff` is called with a one-time prepayment and an effect THE SYSTEM SHALL return the same figures for it | service: TestSimulatePayoffPrepayment (int) | — |
| R23.5 | WHEN `simulate_payoff` runs THE SYSTEM SHALL write nothing | service: TestSimulateWritesNothing (int) | — |
| R23.6 | WHEN several debts are simulated together with a monthly budget THE SYSTEM SHALL support the strategies `avalanche` (highest rate first) and `snowball` (smallest balance first) | debt: TestPayoffStrategies | — |
| R23.7 | IF a simulation would exceed 600 months THEN THE SYSTEM SHALL stop and say the debt is not paid off within that horizon | debt: TestSimulationHorizon | — |

## R24. Assets, terms, provenance

| ID | Criterion | Test | Result |
|---|---|---|---|
| R24.1 | WHEN `record_asset` is called THE SYSTEM SHALL store an asset with class in `crypto`, `stock`, `etf`, `bond`, `cdt`, `savings`, `fund`, `private`, `loan_to_third`, `other` and a currency in COP, USD, EUR | service: TestRecordAsset (int) | — |
| R24.1b | THE SYSTEM SHALL set `valuation_mode` to `quantity` for `crypto`, `stock`, `etf`, `bond`, `fund` and to `amount` for the other classes | service: TestValuationModeByClass (int) | — |
| R24.2 | WHEN `record_asset` is called twice with the same key and input THE SYSTEM SHALL store one asset | service: TestRecordAssetIdempotent (int) | — |
| R24.3 | WHEN an asset carries `platform`, `recommended_by`, `url` or `notes` THE SYSTEM SHALL store and return them | service: TestAssetProvenance (int) | — |
| R24.4 | IF a text field exceeds its limit THEN THE SYSTEM SHALL reject with `too_large` | service: TestAssetFieldLimits | — |
| R24.5 | WHEN the class is `cdt`, `bond`, `savings` or `loan_to_third` THE SYSTEM SHALL accept instrument terms: rate, convention, term in days, open and maturity dates, payment frequency and withholding rate | service: TestInstrumentTerms (int) | — |
| R24.6 | THE SYSTEM SHALL store the withholding rate exactly as given and apply no default | service: TestWithholdingNoDefault (int) | — |
| R24.6b | WHEN interest is computed THE SYSTEM SHALL return gross, withholding and net as three separate amounts | invest: TestWithholdingSeparate | — |
| R24.7 | WHEN a CDT is recorded THE SYSTEM SHALL compute expected interest to maturity from the terms | invest: TestCDTExpectedInterest | — |
| R24.7b | WHEN a CDT is recorded THE SYSTEM SHALL return the maturity date from open date and term | invest: TestCDTMaturityDate | — |
| R24.8 | WHEN a document is attached THE SYSTEM SHALL store kind, path, SHA-256, date and note | service: TestAssetDocumentMetadata (int) | — |
| R24.8b | THE SYSTEM SHALL NOT open, read or copy the file at the stored path | service: TestAssetDocumentNeverReadsFile | — |
| R24.9 | THE SYSTEM SHALL exclude from `portfolio` an asset whose position is zero unless `include_closed` is true, and keep its history | service: TestZeroPositionHidden (int) | — |

## R25. Activities, lots, disposals

An *investment account* is a ledger account of kind `investment`; an activity names it, and its currency must equal the asset's and the account's (R25.11).

| ID | Criterion | Test | Result |
|---|---|---|---|
| R25.1 | WHEN `record_investment_activity` is called with kind `buy` on a `quantity` asset THE SYSTEM SHALL create a lot with quantity, total cost including the fee, and date | service: TestBuyCreatesLot (int) | — |
| R25.2 | WHEN kind is `sell` THE SYSTEM SHALL consume lots FIFO by `(opened_on, id)` and record one disposal per lot touched with proceeds, cost basis and realized gain | service: TestSellFIFODisposals (int) | — |
| R25.3 | WHEN `lot_ids` are given on a sell THE SYSTEM SHALL consume exactly those lots in that order | service: TestSellSpecificLots (int) | — |
| R25.4 | IF a sell exceeds the quantity held THEN THE SYSTEM SHALL reject with `precondition_failed` | service: TestSellMoreThanHeld (int) | — |
| R25.5 | WHEN kind is `split` with a ratio THE SYSTEM SHALL multiply lot quantities, divide unit cost and keep total cost | service: TestSplitKeepsTotalCost (int) | — |
| R25.6 | WHEN kind is `dividend`, `interest` or `coupon` THE SYSTEM SHALL record income with gross, withholding and net amounts | service: TestIncomeActivities (int) | — |
| R25.6b | WHEN an income activity names a cash account THE SYSTEM SHALL record an `income` of the net amount on it in category `investment_income`, and no transfer | service: TestIncomeActivityLedger (int) | — |
| R25.7 | WHEN kind is `transfer` with a destination account THE SYSTEM SHALL create in the destination lots with the same open date and the proportional cost, keeping the lineage in `parent_lot_id`, in one SQL transaction | service: TestTransferMovesLots (int) | — |
| R25.7b | WHEN lots are transferred THE SYSTEM SHALL record no realized gain and no ledger transaction | service: TestTransferNoGainNoLedger (int) | — |
| R25.7c | IF the destination account is not an investment account of the same currency THEN THE SYSTEM SHALL reject with `invalid_argument` | service: TestTransferDestinationRules | — |
| R25.8 | WHEN kind is `fee` or `tax` THE SYSTEM SHALL record it without changing lots | service: TestFeeAndTaxLots (int) | — |
| R25.8b | WHEN a `fee` or `tax` names a cash account THE SYSTEM SHALL record an `expense` on it in category `investment_costs` | service: TestFeeAndTaxLedger (int) | — |
| R25.9 | WHEN kind is `deposit` or `withdrawal` on an `amount` asset THE SYSTEM SHALL change its contributed cost by the amount | service: TestDepositWithdrawal (int) | — |
| R25.9b | IF `deposit` or `withdrawal` is used on a `quantity` asset, or `buy` on an `amount` asset THEN THE SYSTEM SHALL reject with `invalid_argument` | service: TestKindMatchesValuationMode | — |
| R25.9c | IF a withdrawal exceeds the contributed cost plus recorded gains THEN THE SYSTEM SHALL reject with `precondition_failed` | service: TestWithdrawalExceedsPosition (int) | — |
| R25.10 | WHEN a `buy`, `sell`, `deposit` or `withdrawal` names a cash account THE SYSTEM SHALL record one ledger transfer between it and the investment account, in the same SQL transaction | service: TestCapitalMovementTransfer (int) | — |
| R25.10b | THE SYSTEM SHALL move on a buy or deposit the amount plus fee, and on a sell or withdrawal the proceeds minus fee | service: TestTransferAmounts (int) | — |
| R25.11 | IF the activity currency differs from the asset's or the cash and investment accounts' currencies THEN THE SYSTEM SHALL reject with `invalid_argument` and a hint to use an account in the asset's currency | service: TestActivityCurrencyRules | — |
| R25.12 | THE SYSTEM SHALL accept quantities with up to 18 fractional digits | invest: TestQuantityScale | — |
| R25.12b | THE SYSTEM SHALL accept prices with up to 8 fractional digits and reject more | invest: TestPriceScale | — |
| R25.13 | WHEN lots are disposed in sequence THE SYSTEM SHALL compute each disposal's cost as the remaining cost before it times the quantity sold over the remaining quantity before it, rounded half-even, and the full remaining cost when the lot is emptied | invest: TestDisposalCostSequential (vector: cost 5, quantity 4, two sales of 1 then the rest) | — |
| R25.13b | THE SYSTEM SHALL allocate proceeds across disposals by quantity with the residual on the last | invest: TestProceedsAllocation | — |
| R25.14 | WHEN `void_record` voids an activity THE SYSTEM SHALL set `voided_at` on the activity, its lots and its disposals and restore the lots it consumed, deleting nothing | service: TestVoidActivityRestoresLots (int) | — |
| R25.14b | IF the activity is not the latest non-voided activity of its asset THEN THE SYSTEM SHALL reject voiding with `precondition_failed` | service: TestVoidOnlyLatestActivity (int) | — |
| R25.14c | WHEN an activity is voided THE SYSTEM SHALL void its linked ledger transactions in the same SQL transaction | service: TestVoidActivityVoidsLedgerRows (int) | — |
| R25.14d | IF `void_transaction` is called on a transaction linked to an activity THEN THE SYSTEM SHALL reject with `precondition_failed` and a hint to use `void_record` | service: TestVoidLinkedActivityTransactionRejected (int) | — |
| R25.15 | WHEN `record_investment_activity` is called twice with the same key and input THE SYSTEM SHALL record one activity and return the first response | service: TestActivityIdempotent (int) | — |
| R25.16 | THE SYSTEM SHALL store `source` on every activity, debt, debt event, asset and price it writes | service: TestWritesRecordSource (int) | — |

## R26. Prices and valuations

| ID | Criterion | Test | Result |
|---|---|---|---|
| R26.1 | WHEN `set_price` is called with an asset, date, price and optional note THE SYSTEM SHALL store a price with source `manual` | service: TestSetManualPrice (int) | — |
| R26.2 | WHEN a price exists for the same asset and date THE SYSTEM SHALL replace it and keep one row | service: TestPriceReplacesSameDay (int) | — |
| R26.2b | WHEN `set_price` is replayed with its key after a replacement THE SYSTEM SHALL return the first stored response and not change the price | service: TestSetPriceReplayAfterReplacement (int) | — |
| R26.3 | WHEN a value is needed on a date with no price THE SYSTEM SHALL use the latest earlier price and report its date | invest: TestCarryForwardPrice | — |
| R26.4 | WHEN no price exists at or before the date THE SYSTEM SHALL fall back to remaining cost and flag the value as `at_cost` | invest: TestFallbackToCost | — |
| R26.5 | WHEN a private asset is valued THE SYSTEM SHALL use its latest manual valuation and report its note and date | service: TestPrivateValuationReported (int) | — |
| R26.6 | WHEN a `quantity` position is valued THE SYSTEM SHALL use quantity times price rounded half-even to minor units | invest: TestPositionValueRounding | — |
| R26.7 | WHEN an `amount` position is valued THE SYSTEM SHALL use its latest price as the total value in the asset currency, or its contributed cost when none exists | invest: TestAmountPositionValue | — |
| R26.7b | WHEN an `amount` position's contributed cost is zero or less THE SYSTEM SHALL value it at zero whatever the latest price says | invest: TestAmountPositionClosedIsZero | — |

## R27. Returns and portfolio reports

Perimeter: the portfolio is every non-closed asset in investment accounts; cash stays outside it. Flows for returns, per asset: `buy` and `deposit` are outflows of amount plus fee, `sell` and `withdrawal` inflows of proceeds minus fee, `dividend`, `interest` and `coupon` inflows of the net amount, `fee` and `tax` outflows, `split` and `transfer` no flow; the closing value is a final inflow on the report date. Portfolio flows are the sum of asset flows by date.

| ID | Criterion | Test | Result |
|---|---|---|---|
| R27.1 | WHEN XIRR is computed for dated flows THE SYSTEM SHALL match `testdata/xirr.json` to 6 decimals | invest: TestXIRRVectors | — |
| R27.2 | IF XIRR has no sign change in its flows THEN THE SYSTEM SHALL return null with reason `no_sign_change` | invest: TestXIRRNoSignChange | — |
| R27.2b | IF the solver does not converge THEN THE SYSTEM SHALL return null with reason `not_converged` | invest: TestXIRRNotConverged | — |
| R27.3 | WHEN TWR is computed for one asset THE SYSTEM SHALL split periods at every external flow and match `testdata/twr.json` | invest: TestTWRVectors | — |
| R27.3b | WHEN TWR is computed for the portfolio THE SYSTEM SHALL split at every flow of any asset, value the portfolio just before each flow, and skip periods that start at zero value | invest: TestTWRPortfolioAndZeroStart | — |
| R27.4 | IF a flow date has no price THEN TWR SHALL carry the earlier price forward and flag `carried_forward` | invest: TestTWRCarryForward | — |
| R27.5 | WHEN `portfolio` is called THE SYSTEM SHALL return per currency value, cost, unrealized gain, realized gain, income and fees | service: TestPortfolioTotals (int) | — |
| R27.6 | WHEN `portfolio` is called THE SYSTEM SHALL return allocation by class and by currency as shares of value, per currency group | service: TestPortfolioAllocation (int) | — |
| R27.7 | WHEN `portfolio` is called THE SYSTEM SHALL return XIRR and TWR per asset and per currency group | service: TestPortfolioReturns (int) | — |
| R27.8 | WHEN assets are in different currencies THE SYSTEM SHALL return one group per currency and never add across currencies | service: TestPortfolioCurrenciesNeverMixed (int) | — |
| R27.8b | WHEN `base_currency` and `fx_rates` (units of the base per unit of each foreign currency, as of the report date) are given THE SYSTEM SHALL also return total value and allocation in the base currency | service: TestPortfolioBaseTotals (int) | — |
| R27.8c | IF a needed rate is missing THEN THE SYSTEM SHALL reject with `invalid_argument` naming the currency | service: TestPortfolioMissingRate | — |
| R27.10 | WHEN `include_lots` is true THE SYSTEM SHALL list the lots of the asset with remaining quantity and cost | service: TestPortfolioLots (int) | — |
| R27.11 | WHEN `portfolio` is called THE SYSTEM SHALL write nothing | service: TestPortfolioWritesNothing (int) | — |

## R28. MCP tools

| ID | Criterion | Test | Result |
|---|---|---|---|
| R28.1 | THE SYSTEM SHALL expose `record_debt`, `record_debt_payment`, `debts_summary`, `simulate_payoff`, `record_asset`, `record_investment_activity`, `set_price`, `portfolio` and `void_record` | tools: TestDebtInvestmentToolsRegistered | — |
| R28.2 | THE SYSTEM SHALL mark `debts_summary`, `simulate_payoff` and `portfolio` read-only and the other six writes | tools: TestDebtInvestmentRisk | — |
| R28.2b | THE SYSTEM SHALL set `readOnlyHint`, `destructiveHint` (false), `idempotentHint` and `openWorldHint` (false) on every tool of the registry | tools: TestAnnotationsAllTools | — |
| R28.3 | WHILE write tools are disabled THE SYSTEM SHALL not list the six write tools | mcpserver: TestReadOnlyHidesDebtInvestmentWrites | — |
| R28.4 | WHILE write tools are disabled THE SYSTEM SHALL reject a direct call to them | mcpserver: TestReadOnlyRejectsDebtInvestmentCalls | — |
| R28.5 | THE SYSTEM SHALL keep each tool description under 600 characters | tools: TestDebtInvestmentDescriptionLength | — |
| R28.5b | THE SYSTEM SHALL declare an input schema and an `outputSchema` for every tool | tools: TestSchemasAllTools | — |
| R28.5c | THE SYSTEM SHALL return `structuredContent` that validates against the tool's `outputSchema`, and the same JSON as text | mcpserver: TestStructuredContentAllTools | — |
| R28.6 | WHEN a tool fails THE SYSTEM SHALL return `isError` with `code`, `field` and `hint` | mcpserver: TestToolErrorShape | — |
| R28.7 | WHEN a list in these tools exceeds 100 rows THE SYSTEM SHALL cut it and return `remaining` and a hint | tools: TestDebtInvestmentTruncation (int) | — |
| R28.7b | WHEN a list is cut THE SYSTEM SHALL compute its totals over the whole filter | tools: TestTruncationTotalsFullFilter (int) | — |
| R28.7c | THE SYSTEM SHALL omit notes and provenance text in `concise` output, the default | tools: TestConciseOmitsFreeText | — |
| R28.8 | THE SYSTEM SHALL keep the whole tool list within 30 tools | tools: TestToolCountBudget30 | — |
| R28.9 | THE SYSTEM SHALL match `tools/list` against a committed golden file | mcpserver: TestToolsListGoldenDI | — |

## R29. Export format 3

| ID | Criterion | Test | Result |
|---|---|---|---|
| R29.1 | WHEN `luka export` runs THE SYSTEM SHALL write the new tables with format 3 | export: TestExportFormat3Tables (int) | — |
| R29.2 | WHEN a database with synthetic debts and investments is exported and imported THE SYSTEM SHALL reproduce every field of every table | export: TestRoundTripDebtsInvestments (int) | — |
| R29.3 | WHEN `luka import` reads format 1 or 2 THE SYSTEM SHALL import it with empty new tables | export: TestImportOlderFormats (int) | — |
| R29.4 | WHEN rows are imported THE SYSTEM SHALL apply the domain rules (rate convention, class, kinds, decimal scales, non-negative amounts) and reject invalid rows | export: TestImportValidatesDebtInvestmentRows (int) | — |
| R29.5 | THE SYSTEM SHALL NOT export file contents, only document metadata | export: TestExportNoDocumentContents (int) | — |

## Open questions for the owner (none blocks the work)

1. **Net worth with market value.** Default: `balances.net_worth` unchanged; `portfolio` reports market value and unrealized gain separately.
2. **Investment account balance.** Default: net money contributed (buys in, sells out), so it can go negative after gains.
5. **Undo scope.** Only the latest non-voided activity of an asset (or event of a debt) can be voided; older corrections need undoing the later ones first. Default kept for simplicity.
3. **CDT withholding rate.** No default is stored; the rate comes from the instrument terms. The 4% and 7% found in secondary sources are unverified against DIAN text.
4. **Card minimum payment.** Not modeled: each card payment is entered as principal, interest and fees as the statement shows them.
