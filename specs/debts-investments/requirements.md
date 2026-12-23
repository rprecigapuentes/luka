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

Out: bank or broker connections, automatic price feeds, tax filing (withholding and GMF are stored amounts), the REST API for these entities (follows the data-api phase), mortgages with variable rate schedules (rate changes are recorded as a new term row, no automatic indexation), average-cost basis (FIFO and specific lot only).

## Rules that hold for every task

- The 12 original tools and the data-api tools keep behavior; `TestNetWorth` is untouched; `balances.net_worth` keeps its meaning.
- **No floats for money.** Money is minor units; rates, quantities and prices are exact decimals (`math/big`). XIRR and TWR are rates computed in float64 and reported as 6-digit decimal strings; no money value derives from them.
- Rounding: half-even, to minor units for money, 12 decimals for periodic rates, 18 for quantities, 8 for prices.
- Every new write tool takes an `idempotency_key`; a repeat with the same key and input returns the stored result, with different input it is `conflict`.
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
| R19.6 | THE SYSTEM SHALL index the first column of every new foreign key | store: TestMigrate5ForeignKeysIndexed (int) | — |
| R19.7 | WHEN a synthetic version-4 database is migrated THE SYSTEM SHALL give the same balances, totals and allowance weeks as before | store: TestMigrate5SameFigures (int) | — |

## R20. Rates and schedules (pure code, `internal/debt`)

| ID | Criterion | Test | Result |
|---|---|---|---|
| R20.1 | WHEN a rate is parsed THE SYSTEM SHALL accept a decimal string with at most 10 fractional digits, a convention in `ea`, `nmv`, `em`, and reject others | debt: TestParseRate | — |
| R20.2 | WHEN a rate is converted to the effective monthly rate THE SYSTEM SHALL match the reference vectors in `testdata/rates.json` to 12 decimals | debt: TestMonthlyRateVectors | — |
| R20.3 | WHEN an `ea` rate is converted to `nmv` and back THE SYSTEM SHALL return the original to 10 decimals | debt: TestEANMVRoundTrip | — |
| R20.4 | WHEN the rate is zero THE SYSTEM SHALL produce a schedule of equal principal installments with no interest | debt: TestZeroRateSchedule | — |
| R20.5 | WHEN a French schedule is generated THE SYSTEM SHALL match the reference schedules in `testdata/french.json` in every installment | debt: TestFrenchVectors | — |
| R20.6 | WHEN a constant-principal schedule is generated THE SYSTEM SHALL match `testdata/constant_principal.json` | debt: TestConstantPrincipalVectors | — |
| R20.7 | THE SYSTEM SHALL end every schedule with a balance of exactly zero by putting the rounding residual on the last installment | debt: TestScheduleEndsAtZero | — |
| R20.8 | WHEN insurance is `per_mille_balance` THE SYSTEM SHALL charge it on the opening balance of each period and not reduce principal | debt: TestInsurancePerMille | — |
| R20.9 | WHEN insurance is `fixed` or a per-installment fee is set THE SYSTEM SHALL add it to each installment and not reduce principal | debt: TestFixedInsuranceAndFee | — |
| R20.10 | WHEN installment dates are generated THE SYSTEM SHALL use the due day, clamped to the last day of shorter months | debt: TestDueDatesClamped | — |
| R20.11 | IF terms are invalid (principal not positive, installments below 1 or above 600, rate above 500 percent) THEN THE SYSTEM SHALL reject with `invalid_argument` naming the field | debt: TestTermsValidation | — |
| R20.12 | WHEN `interest_only` or `bullet` is chosen THE SYSTEM SHALL pay interest per period (or at the end for `bullet`) and the principal on the last installment | debt: TestInterestOnlyAndBullet | — |

## R21. Debts, payments and prepayments

| ID | Criterion | Test | Result |
|---|---|---|---|
| R21.1 | WHEN `record_debt` is called with valid terms THE SYSTEM SHALL store the debt and return its schedule summary | service: TestRecordDebt (int) | — |
| R21.2 | WHEN `record_debt` is called twice with the same key and input THE SYSTEM SHALL store one debt | service: TestRecordDebtIdempotent (int) | — |
| R21.3 | IF the key was used with different input THEN THE SYSTEM SHALL answer `conflict` | service: TestRecordDebtKeyConflict (int) | — |
| R21.4 | WHEN a debt is attached to an account THE SYSTEM SHALL require the account kind `loan` or `credit_card` and the debt currency to equal the account currency | service: TestDebtAccountRules (int) | — |
| R21.5 | WHEN `record_debt_payment` is called with principal, interest, insurance and fees THE SYSTEM SHALL store one `payment` event with the four amounts | service: TestPaymentEventStored (int) | — |
| R21.6 | WHEN a payment names a paying account THE SYSTEM SHALL record the principal as a transfer to the debt's account and the rest as one expense, in the same SQL transaction | service: TestPaymentCreatesLedgerTransactions (int) | — |
| R21.7 | WHEN a payment has zero interest, insurance and fees THE SYSTEM SHALL create no expense | service: TestPaymentWithoutCostCreatesNoExpense (int) | — |
| R21.8 | IF the principal paid exceeds the remaining principal THEN THE SYSTEM SHALL reject with `precondition_failed` | service: TestPaymentExceedsRemaining (int) | — |
| R21.9 | WHEN `record_debt_payment` is called with `prepayment` and `effect` `reduce_term` THE SYSTEM SHALL keep the installment and shorten the schedule | service: TestPrepaymentReduceTerm (int) | — |
| R21.10 | WHEN called with `effect` `reduce_installment` THE SYSTEM SHALL keep the remaining term and lower the installment | service: TestPrepaymentReduceInstallment (int) | — |
| R21.11 | IF a prepayment has no `effect` THEN THE SYSTEM SHALL reject naming `effect` | service: TestPrepaymentRequiresEffect | — |
| R21.12 | WHEN a payment leaves principal zero THE SYSTEM SHALL close the debt with the date | service: TestDebtClosedAtZero (int) | — |
| R21.13 | WHEN a payment's event is voided through `void_transaction` of its linked transactions THE SYSTEM SHALL exclude the event from remaining principal | service: TestVoidedPaymentExcluded (int) | — |
| R21.14 | THE SYSTEM SHALL compute installments paid and remaining from the events, never from stored counters | service: TestInstallmentsDerived (int) | — |
| R21.15 | WHEN payments have been recorded THE SYSTEM SHALL report interest paid to date and interest still to pay per debt | service: TestInterestPaidAndToPay (int) | — |

## R22. Card installment plans and informal debts

| ID | Criterion | Test | Result |
|---|---|---|---|
| R22.1 | WHEN `record_debt` has kind `card_plan` with a `purchase_transaction_id` THE SYSTEM SHALL require an existing, non-voided expense on a `credit_card` account | service: TestCardPlanRequiresPurchase (int) | — |
| R22.2 | WHEN a card plan is created THE SYSTEM SHALL take the principal from the purchase amount unless a smaller financed amount is given | service: TestCardPlanPrincipal (int) | — |
| R22.3 | WHEN two plans exist on one card THE SYSTEM SHALL track each with its own rate, count and remaining installments | service: TestTwoPlansOneCard (int) | — |
| R22.4 | WHEN a plan has rate zero THE SYSTEM SHALL schedule equal installments | service: TestCardPlanZeroRate (int) | — |
| R22.5 | WHEN `record_debt` has kind `informal` THE SYSTEM SHALL require a counterparty name and a `direction` of `i_owe` or `owed_to_me` and accept no account | service: TestInformalDebt (int) | — |
| R22.6 | WHEN an informal debt receives a payment THE SYSTEM SHALL record it as a settlement event without ledger transactions unless an account is named | service: TestInformalSettlement (int) | — |
| R22.7 | WHEN balances per counterparty are requested THE SYSTEM SHALL group by counterparty and currency and never add across currencies | service: TestCounterpartyBalancesPerCurrency (int) | — |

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
| R24.1 | WHEN `record_asset` is called THE SYSTEM SHALL store an asset with class in `crypto`, `stock`, `etf`, `bond`, `cdt`, `savings`, `fund`, `private`, `loan_to_third`, `other`, and a currency in COP, USD, EUR | service: TestRecordAsset (int) | — |
| R24.2 | WHEN `record_asset` is called twice with the same key and input THE SYSTEM SHALL store one asset | service: TestRecordAssetIdempotent (int) | — |
| R24.3 | WHEN an asset carries `source`, `recommended_by`, `url` or `notes` THE SYSTEM SHALL store and return them | service: TestAssetProvenance (int) | — |
| R24.4 | IF a text field exceeds its limit THEN THE SYSTEM SHALL reject with `too_large` | service: TestAssetFieldLimits | — |
| R24.5 | WHEN the class is `cdt`, `bond`, `savings` or `loan_to_third` THE SYSTEM SHALL accept instrument terms: rate, convention, term in days, open and maturity dates, payment frequency and withholding rate | service: TestInstrumentTerms (int) | — |
| R24.6 | THE SYSTEM SHALL store the withholding rate as data with no default, and compute gross interest, withholding and net separately | invest: TestWithholdingSeparate | — |
| R24.7 | WHEN a CDT is recorded THE SYSTEM SHALL compute expected interest to maturity and the maturity date from the terms | invest: TestCDTExpectedInterest | — |
| R24.8 | WHEN a document is attached THE SYSTEM SHALL store kind, path, SHA-256, date and note and SHALL NOT read or copy the file | service: TestAssetDocumentMetadataOnly (int) | — |
| R24.9 | WHEN an asset is archived THE SYSTEM SHALL keep its history and exclude it from the portfolio when its quantity is zero | service: TestArchiveAsset (int) | — |

## R25. Activities, lots, disposals

| ID | Criterion | Test | Result |
|---|---|---|---|
| R25.1 | WHEN `record_investment_activity` is called with kind `buy` THE SYSTEM SHALL create a lot with quantity, total cost including fee, date and FX rate | service: TestBuyCreatesLot (int) | — |
| R25.2 | WHEN kind is `sell` THE SYSTEM SHALL consume lots FIFO and record one disposal per lot touched with proceeds, cost basis and realized gain | service: TestSellFIFODisposals (int) | — |
| R25.3 | WHEN `lot_ids` are given on a sell THE SYSTEM SHALL consume exactly those lots in that order | service: TestSellSpecificLots (int) | — |
| R25.4 | IF a sell exceeds the quantity held THEN THE SYSTEM SHALL reject with `precondition_failed` | service: TestSellMoreThanHeld (int) | — |
| R25.5 | WHEN kind is `split` with a ratio THE SYSTEM SHALL multiply lot quantities and divide unit cost, keeping total cost | service: TestSplitKeepsTotalCost (int) | — |
| R25.6 | WHEN kind is `dividend`, `interest` or `coupon` THE SYSTEM SHALL record income with gross, withholding and net amounts | service: TestIncomeActivities (int) | — |
| R25.7 | WHEN kind is `transfer_out` and `transfer_in` pair between two accounts THE SYSTEM SHALL move lots keeping cost and open date and record no disposal | service: TestTransferKeepsCostBasis (int) | — |
| R25.8 | WHEN kind is `fee` or `tax` THE SYSTEM SHALL record it as an expense of the asset without changing lots | service: TestFeeAndTax (int) | — |
| R25.9 | WHEN kind is `deposit` or `withdrawal` THE SYSTEM SHALL change the cash contributed without touching lots (for savings and fund-like assets valued by amount) | service: TestDepositWithdrawal (int) | — |
| R25.10 | WHEN an activity names a cash account THE SYSTEM SHALL record the cash movement as one ledger transfer between that account and the investment account in the same SQL transaction | service: TestActivityCashTransfer (int) | — |
| R25.11 | WHEN an activity is currency other than the asset's THE SYSTEM SHALL require an `fx_rate` and store it on the row | service: TestActivityFXRequired (int) | — |
| R25.12 | THE SYSTEM SHALL store quantities with up to 18 and prices with up to 8 fractional digits and reject more | invest: TestDecimalScales | — |
| R25.13 | THE SYSTEM SHALL compute a lot's remaining cost as cost times remaining quantity over original quantity, rounded half-even, with the residual on the last disposal | invest: TestLotCostResidual | — |
| R25.14 | WHEN an activity is voided THE SYSTEM SHALL restore consumed lots and remove created lots, refusing if later activities depend on them | service: TestVoidActivityRestoresLots (int) | — |
| R25.15 | WHEN `record_investment_activity` is called twice with the same key and input THE SYSTEM SHALL record one activity | service: TestActivityIdempotent (int) | — |

## R26. Prices and valuations

| ID | Criterion | Test | Result |
|---|---|---|---|
| R26.1 | WHEN `set_price` is called with an asset, date, price and optional note THE SYSTEM SHALL store a price with source `manual` | service: TestSetManualPrice (int) | — |
| R26.2 | WHEN a price exists for the same asset and date THE SYSTEM SHALL replace it and keep one row | service: TestPriceReplacesSameDay (int) | — |
| R26.3 | WHEN a value is needed on a date with no price THE SYSTEM SHALL use the latest earlier price and report its date | invest: TestCarryForwardPrice | — |
| R26.4 | WHEN no price exists at or before the date THE SYSTEM SHALL fall back to remaining cost and flag the value as `at_cost` | invest: TestFallbackToCost | — |
| R26.5 | WHEN a private asset is valued THE SYSTEM SHALL use its latest manual valuation, with the valuation's note and date in the report | service: TestPrivateValuationReported (int) | — |
| R26.6 | THE SYSTEM SHALL value a position as quantity times price rounded half-even to minor units | invest: TestPositionValueRounding | — |

## R27. Returns and portfolio reports

| ID | Criterion | Test | Result |
|---|---|---|---|
| R27.1 | WHEN XIRR is computed for dated flows THE SYSTEM SHALL match `testdata/xirr.json` to 6 decimals | invest: TestXIRRVectors | — |
| R27.2 | IF XIRR has no sign change in its flows or fails to converge THEN THE SYSTEM SHALL return null with a reason | invest: TestXIRRUndefined | — |
| R27.3 | WHEN TWR is computed THE SYSTEM SHALL split periods at every external flow and match `testdata/twr.json` | invest: TestTWRVectors | — |
| R27.4 | IF a flow date has no price THEN TWR SHALL carry the earlier price forward and flag `carried_forward` | invest: TestTWRCarryForward | — |
| R27.5 | WHEN `portfolio` is called THE SYSTEM SHALL return per currency value, cost, unrealized gain, realized gain, income and fees | service: TestPortfolioTotals (int) | — |
| R27.6 | WHEN `portfolio` is called THE SYSTEM SHALL return allocation by class and by currency as shares of value | service: TestPortfolioAllocation (int) | — |
| R27.7 | WHEN `portfolio` is called THE SYSTEM SHALL return XIRR and TWR per asset and for the whole portfolio | service: TestPortfolioReturns (int) | — |
| R27.8 | WHEN assets are in different currencies THE SYSTEM SHALL report one group per currency and add across currencies only when `base_currency` and per-pair `fx_rates` are supplied | service: TestPortfolioCurrenciesNeverMixed (int) | — |
| R27.9 | WHEN `base_currency` is given THE SYSTEM SHALL report the return in the base currency and the FX effect separately | invest: TestFXEffectSeparated | — |
| R27.10 | THE SYSTEM SHALL list the lots of an asset on request with remaining quantity and cost | service: TestPortfolioLots (int) | — |
| R27.11 | WHEN `portfolio` is called THE SYSTEM SHALL write nothing | service: TestPortfolioWritesNothing (int) | — |

## R28. MCP tools

| ID | Criterion | Test | Result |
|---|---|---|---|
| R28.1 | THE SYSTEM SHALL expose `record_debt`, `record_debt_payment`, `debts_summary`, `simulate_payoff`, `record_asset`, `record_investment_activity`, `set_price`, `portfolio` | tools: TestDebtInvestmentToolsRegistered | — |
| R28.2 | THE SYSTEM SHALL mark `debts_summary`, `simulate_payoff` and `portfolio` read-only and the other five writes | tools: TestDebtInvestmentRisk | — |
| R28.3 | WHILE write tools are disabled THE SYSTEM SHALL not list the five write tools | mcpserver: TestReadOnlyHidesDebtInvestmentWrites | — |
| R28.4 | WHILE write tools are disabled THE SYSTEM SHALL reject a direct call to them | mcpserver: TestReadOnlyRejectsDebtInvestmentCalls | — |
| R28.5 | THE SYSTEM SHALL describe each tool in under 600 characters and declare input and output schemas | tools: TestDebtInvestmentSchemas | — |
| R28.6 | WHEN a tool fails THE SYSTEM SHALL return `isError` with `code`, `field` and `hint` | mcpserver: TestDebtInvestmentErrorShape | — |
| R28.7 | WHEN a list in these tools exceeds 100 rows THE SYSTEM SHALL cut it and return `remaining` and a hint | tools: TestDebtInvestmentTruncation (int) | — |
| R28.8 | THE SYSTEM SHALL keep the whole tool list within 30 tools | tools: TestToolCountBudget30 | — |

## R29. Export format 3

| ID | Criterion | Test | Result |
|---|---|---|---|
| R29.1 | WHEN `luka export` runs THE SYSTEM SHALL write the new tables with format 3 | export: TestExportFormat3Tables (int) | — |
| R29.2 | WHEN a database with synthetic debts and investments is exported and imported THE SYSTEM SHALL reproduce every field of every table | export: TestRoundTripDebtsInvestments (int) | — |
| R29.3 | WHEN `luka import` reads format 1 or 2 THE SYSTEM SHALL import it with empty new tables | export: TestImportOlderFormats (int) | — |
| R29.4 | WHEN rows are imported THE SYSTEM SHALL apply the domain rules (rate convention, class, kinds, amounts) and reject invalid rows | export: TestImportValidatesDebtInvestmentRows (int) | — |
| R29.5 | THE SYSTEM SHALL NOT export file contents, only document metadata | export: TestExportNoDocumentContents (int) | — |

## Open questions for the owner (none blocks the work)

1. **Net worth with market value.** Default: `balances.net_worth` unchanged; `portfolio` reports market value and unrealized gain separately.
2. **Investment account balance.** Default: net money contributed (buys in, sells out), so it can go negative after gains.
3. **CDT withholding rate.** No default is stored; the rate comes from the instrument terms. The 4% and 7% found in secondary sources are unverified against DIAN text.
4. **Card minimum payment.** Not modeled: each card payment is entered as principal, interest and fees as the statement shows them.
