---
feature: data-api
spec_status: approved
card_exception: personal repository; no company card or kanban id
format_exception: this repository's established spec format (front matter above, no company nine-field header)
harness: null
---

# Data, API and MCP redesign: requirements

Evidence: [benchmark](../../docs/research/benchmark-finance-apis.md). Decisions: [ADRs 0001–0004](../../docs/adr/README.md).
Each criterion is one behavior and names its test (`package: TestName`, in `<package dir>/*_test.go`; the test carries the criterion id in a comment, e.g. `// R13.1`; tests are written first and fail until the task lands).
**Result** stays `—` until that test passes. Tests marked *int* run against a real SQLite file (integration), the rest against the pure domain.

## Scope

In: a forward-migrated schema (version 3 → 4); splits, pending status, reconciliation, foreign amounts, category tree,
payee and notes; a revision counter and change log; import with de-duplication; a currency-grouped spending summary;
an HTTP/JSON API under `/v1` with its own personal access tokens; the MCP redesign.

Out: investments (lots, prices; a later phase, the schema must not block it), bank connections, the web app, envelope
budgets, goals, debt payoff plans, multiple users, webhooks, remote destructive tools (batch void stays a local CLI command).

## Rules that hold for every task

- The 12 tools of phases 1 and 7 keep names, input fields and meaning (R17.1).
- Migrations are forward only and keep every row; the owner's database is at version 3.
- Amounts: integer minor units in storage, decimal strings at every interface; no floats.
- Nothing is physically deleted. `/mcp` keeps audience `<url>/mcp` (remote R9.7); nothing here widens it.
- Imported text (payee, notes, descriptions) is data: no tool acts on instructions found in it.

## R12. Schema and migration

| ID | Criterion | Test | Result |
|---|---|---|---|
| R12.1 | WHEN a version-3 database is opened THE SYSTEM SHALL migrate it to version 4 in one SQL transaction | store: TestMigrate3To4 (int) | — |
| R12.2 | WHEN migrating THE SYSTEM SHALL keep every row of accounts, categories, transactions (with `seq`), entries (with `id`), allowance rules and OAuth tables | store: TestMigrateKeepsRows (int) | — |
| R12.3 | WHEN migrating THE SYSTEM SHALL copy each transaction's `category_id` to each of its entries that is not a transfer leg | store: TestMigrateCopiesCategory (int) | — |
| R12.4 | WHEN a synthetic version-3 database is migrated THE SYSTEM SHALL give the same balances, income and expense totals and allowance weeks as before | store: TestMigrateSameFigures (int) | — |
| R12.5 | IF any statement of the migration fails THEN THE SYSTEM SHALL leave the database at version 3 and unchanged | store: TestMigrateRollsBackOnFailure (int, failure injected after each rebuild phase) | — |
| R12.6 | IF `foreign_key_check` reports a row after the rebuild THEN THE SYSTEM SHALL abort the migration before commit | store: TestMigrateAbortsOnForeignKeyViolation (int) | — |
| R12.7 | THE SYSTEM SHALL keep `transactions.category_id` and its index after migration 0004 | store: TestCategoryColumnKept (int) | — |
| R12.7b | THE SYSTEM SHALL write nothing to `transactions.category_id` after migration 0004 | store: TestCategoryColumnNeverWritten (int) | — |
| R12.8 | THE SYSTEM SHALL enforce foreign keys on every connection | store: TestForeignKeysOnEveryConnection (int) | — |
| R12.8b | THE SYSTEM SHALL store timestamps as UTC RFC 3339 | store: TestTimestampFormat (int) | — |
| R12.8c | THE SYSTEM SHALL store dates as `YYYY-MM-DD` | store: TestDateFormat (int) | — |
| R12.9 | THE SYSTEM SHALL have an index whose first column is each foreign key column (including the retained `transactions.category_id`) | store: TestForeignKeysIndexed (int, reads `sqlite_master`) | — |
| R12.9b | THE SYSTEM SHALL have an index for each list filter column listed in the design | store: TestFilterColumnsIndexed (int) | — |
| R12.10 | WHEN a synthetic version-3 database is migrated, exported (format 2) and imported into a fresh database THE SYSTEM SHALL reproduce every field of every exported table | export: TestRoundTripFullFields (int) | — |
| R12.11 | WHEN `luka import` reads a format-1 export THE SYSTEM SHALL produce the same rows as migrating the database that wrote it | export: TestImportFormat1MatchesMigration (int) | — |
| R12.12 | WHEN an export is imported THE SYSTEM SHALL restore `revision`, `baseline` and the `changes` ids | export: TestImportRestoresRevision (int) | — |
| R12.12b | WHEN a write follows an import THE SYSTEM SHALL give it a revision above every restored `rev` | export: TestWriteAfterImportMonotonic (int) | — |
| R12.13 | THE SYSTEM SHALL NOT export OAuth data, API tokens, preview tokens or idempotency records | export: TestExportExcludesSecrets (int) | — |

## R13. Splits, status, categories, edits

| ID | Criterion | Test | Result |
|---|---|---|---|
| R13.1 | WHEN an expense is recorded with entries of COP 30,000 in `food` and COP 20,000 in `home` on one account THE SYSTEM SHALL lower the account by COP 50,000 | ledger: TestSplitDebitsOnce | — |
| R13.2 | WHEN a split is recorded THE SYSTEM SHALL return each category's share | service: TestSplitReportsShares (int) | — |
| R13.3 | IF a split part has no category, a non-positive amount, a category that does not exist, a currency different from the account's, or the parts do not sum to the total THEN THE SYSTEM SHALL reject with `invalid_argument` naming `parts` | ledger: TestSplitRejectsBadParts | — |
| R13.3b | THE SYSTEM SHALL accept several parts with the same category | ledger: TestSplitAllowsRepeatedCategory | — |
| R13.4 | WHEN a transaction is recorded `pending` THE SYSTEM SHALL leave the account's `balance` unchanged | ledger: TestPendingNotInBalance | — |
| R13.4b | WHEN a transaction is recorded `pending` THE SYSTEM SHALL add it to the account's `pending` | ledger: TestPendingAddsToPending | — |
| R13.5 | THE SYSTEM SHALL report `available = balance + pending` per account | ledger: TestAvailable | — |
| R13.6 | WHEN a pending transaction is set `posted` THE SYSTEM SHALL move it into `balance` | service: TestSetPostedMovesIntoBalance (int) | — |
| R13.6b | WHEN a pending transaction is set `posted` THE SYSTEM SHALL keep its id and date | service: TestSetPostedKeepsIDAndDate (int) | — |
| R13.7 | THE SYSTEM SHALL allow only the transitions pending→posted, pending→voided and posted→voided; any other (including voided→anything) is rejected with `precondition_failed` | ledger: TestStatusTransitions | — |
| R13.8 | WHEN an allowance-category expense is pending THE SYSTEM SHALL count it as spent in `week_allowance` | service: TestPendingCountsInAllowance (int) | — |
| R13.9 | WHEN a category is created with a `parent` THE SYSTEM SHALL accept it only if the parent exists, is not the category itself and has no parent | service: TestCategoryParentRules (int) | — |
| R13.10 | WHEN a category that has children is given a parent THE SYSTEM SHALL reject it | service: TestCategoryWithChildrenCannotBeChild (int) | — |
| R13.11 | WHEN an expense carries `payee`, `notes` or `external_id` THE SYSTEM SHALL store and return them | service: TestPayeeNotesExternalID (int) | — |
| R13.12 | IF `payee` exceeds 200, `description` 500 or `notes` 2,000 characters THEN THE SYSTEM SHALL reject with `too_large` | service: TestFieldLengthLimits | — |
| R13.13 | WHEN `update_transaction` changes date, description, payee, notes or the category of an entry THE SYSTEM SHALL store it | service: TestUpdateFields (int) | — |
| R13.13b | WHEN `update_transaction` changes anything THE SYSTEM SHALL log the change | service: TestUpdateLogged (int) | — |
| R13.14 | WHEN `update_transaction` changes the amount of a single-entry expense or income THE SYSTEM SHALL change that entry and keep balances consistent | service: TestUpdateAmountSingleEntry (int) | — |
| R13.14b | IF the amount of a split or transfer is changed THEN THE SYSTEM SHALL reject with `precondition_failed` | service: TestUpdateAmountRejectedForSplit (int) | — |
| R13.15 | IF the transaction is voided THEN THE SYSTEM SHALL reject every change to it with `precondition_failed` | service: TestUpdateRefusedWhenVoided (int) | — |
| R13.15b | IF any entry of the transaction is reconciled THEN THE SYSTEM SHALL reject changes to amount, account or date with `precondition_failed` | service: TestUpdateReconciledRejectsFrozenFields (int) | — |
| R13.15c | IF any entry of the transaction is reconciled THEN THE SYSTEM SHALL allow changes to description, payee, notes and category | service: TestUpdateReconciledAllowsDescriptive (int) | — |
| R13.16 | WHERE an entry has `foreign_amount`, `foreign_currency` and `fx_rate` THE SYSTEM SHALL store them as exact decimal strings | service: TestForeignFieldsStored (int) | — |
| R13.17 | THE SYSTEM SHALL ignore foreign fields in every balance and total | ledger: TestForeignFieldsNotInBalances | — |
| R13.18 | WHEN `search_transactions` is called with `text` THE SYSTEM SHALL match description, payee or notes case-insensitively | service: TestSearchText (int) | — |
| R13.18b | IF `text` exceeds 50 characters THEN THE SYSTEM SHALL reject with `too_large` | service: TestSearchTextLimit | — |
| R13.19 | WHEN `search_transactions` is called with amount bounds, status, payee, category or account THE SYSTEM SHALL filter by each, ANDed | service: TestSearchFilters (int) | — |

## R14. Reconciliation

| ID | Criterion | Test | Result |
|---|---|---|---|
| R14.1 | WHEN `reconcile` is called with `mode` `mark` and entry ids THE SYSTEM SHALL set `reconciled_at` on those entries | service: TestReconcileMark (int) | — |
| R14.2 | WHEN `reconcile` is called with `mode` `unmark` THE SYSTEM SHALL clear `reconciled_at` | service: TestReconcileUnmark (int) | — |
| R14.3 | WHEN `reconcile` is called with `mode` `assert`, an account, a date and an amount THE SYSTEM SHALL store a balance assertion | service: TestReconcileAssertStores (int) | — |
| R14.3b | WHEN an assertion is made THE SYSTEM SHALL return the difference between the posted balance at the end of that date and the amount | service: TestReconcileAssertDifference (int) | — |
| R14.4 | WHEN a later change makes a stored assertion false THE SYSTEM SHALL list it as `failing` in `balances` | service: TestAssertionFailsAfterChange (int) | — |
| R14.5 | IF an entry of a voided or pending transaction is marked reconciled THEN THE SYSTEM SHALL reject with `precondition_failed` | service: TestReconcileRejectsVoidedOrPending (int) | — |

## R15. Change log and sync

| ID | Criterion | Test | Result |
|---|---|---|---|
| R15.1 | THE SYSTEM SHALL track accounts, categories, transactions, entries, allowance rules, balance assertions and import batches, and SHALL NOT track OAuth, tokens or idempotency data | store: TestTrackedEntities (int) | — |
| R15.2 | WHEN a tracked row changes THE SYSTEM SHALL bump the revision once per SQL transaction and stamp the row's `rev` | store: TestRevisionBumpedOncePerWrite (int) | — |
| R15.2b | WHEN an entry changes (reconciliation, category, amount) THE SYSTEM SHALL also stamp its transaction with the same revision, so a transaction's `rev` is never lower than any of its entries' | store: TestEntryChangeStampsTransaction (int) | — |
| R15.3 | WHEN one write changes several rows THE SYSTEM SHALL log one `changes` row per row, ordered by `(rev, id)` | store: TestOneChangeRowPerRow (int) | — |
| R15.4 | IF a write fails and rolls back THEN THE SYSTEM SHALL leave the revision and the log unchanged | store: TestRollbackKeepsRevision (int) | — |
| R15.5 | WHEN `changes_since` is called with a revision THE SYSTEM SHALL return changes (entity, entity id, action, `rev`) with a greater revision, at most 200 per page, in `(rev, id)` order | service: TestChangesSinceOrderAndBound (int) | — |
| R15.5b | WHEN the first page is served THE SYSTEM SHALL fix a `watermark` equal to the current revision, return only changes up to it on every page, and give `next_cursor` while more remain | service: TestChangesWatermark (int) | — |
| R15.5c | WHEN one revision's changes span two pages, or writes happen between pages THE SYSTEM SHALL lose no change up to the watermark and repeat none | service: TestChangesSpanningPagesAndConcurrentWrites (int) | — |
| R15.10 | THE SYSTEM SHALL report changes only as the entity types `account`, `category`, `transaction` (an entry change is reported as its transaction), `allowance` (a rule change), `assertion` and `import_batch`, and each type SHALL be readable by id or as a list through `/v1`, and through a read tool or a field of one (import batches over MCP through `search_transactions` by `import_batch_id`) | service: TestEveryChangeEntityReadable (int) | — |
| R15.11 | WHEN `search_transactions` is called with `import_batch_id` THE SYSTEM SHALL return the batch object (id, source, row_count, voided_at, `rev`) even when no transaction matches | service: TestSearchReturnsBatchObject (int) | — |
| R15.8 | WHEN a client lists a resource THE SYSTEM SHALL return the `revision` read in the same SQL read transaction as the rows | service: TestListsReturnConsistentRevision (int) | — |
| R15.9 | WHEN a client recovers from `snapshot_required` by listing every resource and then calling `changes_since` with the smallest `revision` it received THE SYSTEM SHALL let it reach the current state by refetching each changed entity by id and keeping the copy with the higher `rev`, including with writes during the recovery and for a row whose sort key moved | service: TestSnapshotThenChangesHandoff (int) | — |
| R15.5d | THE SYSTEM SHALL return `watermark` as the value clients pass as `since` next time, and only once the last page is served | service: TestChangesWatermarkOnLastPage (int) | — |
| R15.6 | WHEN `changes_since` is called with a revision lower than the migration baseline THE SYSTEM SHALL answer `snapshot_required: true` | service: TestChangesBeforeBaseline (int) | — |
| R15.7 | THE SYSTEM SHALL log for each change the source (`mcp`, `rest`, `cli`, `import`), the scope and before and after values of the changed fields only, never notes text or tokens (audit only; not returned by `changes_since`) | service: TestChangeLogMinimal (int) | — |

## R16. Import and reports

| ID | Criterion | Test | Result |
|---|---|---|---|
| R16.1 | IF `import_transactions` holds more than 500 rows or more than 1 MiB THEN THE SYSTEM SHALL reject with `too_large` before any preview | service: TestImportLimits | — |
| R16.2 | WHEN `import_transactions` is called without `confirm_token` THE SYSTEM SHALL write no ledger row, revision or change-log row | service: TestImportPreviewWritesNoLedger (int) |
| R16.2b | WHEN a preview is made THE SYSTEM SHALL return counts, duplicates, the first 10 rows and a token | service: TestImportPreviewResult (int) | — |
| R16.2c | WHEN a preview is made THE SYSTEM SHALL store only the token's hash row beyond what a read stores | service: TestImportPreviewStoresOnlyTokenHash (int) | — |
| R16.3 | THE SYSTEM SHALL store only the SHA-256 of the token, bound to the input hash and the caller's scope, valid 5 minutes | store: TestPreviewTokenStoredHashed (int) | — |
| R16.4 | WHEN called with a valid token and identical input THE SYSTEM SHALL write every non-duplicate row with one import batch id, consuming the token in the same SQL transaction | service: TestImportCommit (int) | — |
| R16.5 | IF the token is expired, already used, issued to another scope, or the input differs THEN THE SYSTEM SHALL write nothing and return `precondition_failed` with the reason | service: TestImportTokenRejections (int) | — |
| R16.6 | WHEN two commits use one token concurrently THE SYSTEM SHALL accept exactly one | service: TestImportTokenSingleUseConcurrent (int) | — |
| R16.7 | IF a row has an `external_id` stored on the same account, or repeated in the input, THEN THE SYSTEM SHALL skip it and list it as a duplicate | service: TestImportDuplicates (int) | — |
| R16.8 | IF one row is invalid THEN THE SYSTEM SHALL write no row of the batch and name the row index and field | service: TestImportAtomic (int) | — |
| R16.9 | WHEN `luka void-batch <id> --yes` runs THE SYSTEM SHALL void every transaction of the batch in one change | cmd/luka: TestVoidBatch (int) | — |
| R16.9b | THE SYSTEM SHALL offer no MCP tool or REST route that voids a batch | tools: TestNoBatchVoidRemotely | — |
| R16.10 | WHEN `spending_summary` is called for a period THE SYSTEM SHALL return per currency: income, expenses, net, and expense totals by category with parent roll-up, excluding transfers and voided rows and including pending | service: TestSpendingSummary (int) | — |
| R16.11 | WHEN a period holds COP, USD and EUR transactions THE SYSTEM SHALL return three separate groups and never add across currencies | service: TestSpendingSummaryCurrencies (int) | — |

## R17. MCP

| ID | Criterion | Test | Result |
|---|---|---|---|
| R17.1 | THE SYSTEM SHALL keep the names and input fields of the 12 existing tools, checked against `testdata/tools-v1.json` committed from the current build | tools: TestLegacyToolSchemas | — |
| R17.2 | THE SYSTEM SHALL return, for the recorded calls in `testdata/legacy-calls.json` (including a list over 100 rows), the same fields as before; fields may be added, none removed or changed | tools: TestLegacyCallsCompatible (int) | — |
| R17.3 | THE SYSTEM SHALL set the four annotation hints on every tool: reads `readOnlyHint` true; writes false, non-destructive, with `idempotentHint` true only for set-state tools | tools: TestAnnotations | — |
| R17.4 | THE SYSTEM SHALL declare an `outputSchema` per tool | tools: TestOutputSchemaPresent | — |
| R17.4b | THE SYSTEM SHALL return `structuredContent` that validates against it | mcpserver: TestStructuredContentValidates | — |
| R17.5 | THE SYSTEM SHALL return the same JSON as a text block | mcpserver: TestTextBlockMatches | — |
| R17.6 | WHEN a new list tool is called without `response_format` THE SYSTEM SHALL use `concise`, omitting notes and entries | tools: TestConciseDefault | — |
| R17.7 | WHEN `response_format` is `detailed` THE SYSTEM SHALL include notes, entries and foreign fields, still capped at 100 rows | tools: TestDetailedFormat | — |
| R17.8 | WHEN rows are cut THE SYSTEM SHALL return `remaining` and a hint naming the filters that narrow the query, with totals over the whole filter | tools: TestTruncationNotice (int) | — |
| R17.9 | WHEN a tool fails on input or a rule THE SYSTEM SHALL return `isError` with a structured `code`, `field` and `hint` | mcpserver: TestToolErrorShape | — |
| R17.10 | THE SYSTEM SHALL expose at most 30 tools (raised from 20 on 2026-12-23 for the debts-investments tools) | tools: TestToolCountBudget | — |
| R17.10b | THE SYSTEM SHALL keep each tool description under 600 characters | tools: TestDescriptionLength | — |
| R17.11 | THE SYSTEM SHALL match the whole `tools/list` against `testdata/tools-golden.json` | mcpserver: TestToolsListGolden | — |
| R17.12 | THE SYSTEM SHALL expose the tools `search_transactions`, `update_transaction`, `record_split`, `set_status`, `reconcile`, `spending_summary`, `changes_since`, `import_transactions` | tools: TestNewToolsRegistered | — |
| R17.13 | WHILE write tools are disabled (local without `--write`, or a token with only `luka:read`) THE SYSTEM SHALL not list them | mcpserver: TestReadOnlyHidesWriteTools | — |
| R17.13b | WHILE write tools are disabled THE SYSTEM SHALL reject a direct call to any of them | mcpserver: TestReadOnlyRejectsWriteCalls | — |
| R17.14 | THE SYSTEM SHALL expose one guide resource | mcpserver: TestGuideResource | — |
| R17.14a | THE SYSTEM SHALL expose the prompts `weekly_check` and `month_close` | mcpserver: TestPrompts | — |
| R17.14b | THE SYSTEM SHALL have no tool whose input refers to the resource or the prompts | tools: TestToolsIndependentOfPrompts | — |
| R17.15 | WHEN `record_split` or `import_transactions` is called without `idempotency_key` THE SYSTEM SHALL reject it naming the field | tools: TestNewWritesRequireKey | — |

## R18. HTTP API

Authentication is a **personal access token** (PAT) minted locally by `luka token create --scope read|write --days N`, shown once,
stored only as a SHA-256 hash, revocable by `luka token revoke`. OAuth tokens for `/mcp` are not accepted on `/v1` and PATs are not accepted on `/mcp`.

| ID | Criterion | Test | Result |
|---|---|---|---|
| R18.1 | WHEN `/v1/*` is called without a valid PAT THE SYSTEM SHALL answer 401 `unauthenticated` as a problem body, without the OAuth challenge | api: TestUnauthenticated | — |
| R18.2 | WHEN an OAuth access token for `/mcp` is sent to `/v1` THE SYSTEM SHALL answer 401 | api: TestOAuthTokenRejectedOnV1 (int) | — |
| R18.3 | WHEN a PAT is sent to `/mcp` THE SYSTEM SHALL answer 401 | httpserver: TestPATRejectedOnMCP (int) | — |
| R18.4 | WHEN a PAT with only the read scope calls a write operation THE SYSTEM SHALL answer 403 `insufficient_scope` | api: TestReadScopeCannotWrite | — |
| R18.5 | THE SYSTEM SHALL store only the PAT hash | auth: TestPATStoredHashed (int) | — |
| R18.5b | THE SYSTEM SHALL never log a token | auth: TestPATNeverLogged (int) | — |
| R18.6 | WHEN a PAT is revoked or expired THE SYSTEM SHALL answer 401 for it | auth: TestPATRevokedExpired (int) | — |
| R18.7 | THE SYSTEM SHALL serve `GET /v1/accounts`, `/categories`, `/transactions`, `/transactions/{id}`, `/balances`, `/allowance`, `/changes`, `/summary` per the OpenAPI document | api: TestReadEndpoints (int) | — |
| R18.8 | THE SYSTEM SHALL serve `POST /v1/transactions` (expense, income, transfer, split by `kind`), `PATCH /v1/transactions/{id}`, `POST /v1/transactions/{id}/void`, `POST /v1/accounts`, `POST /v1/categories`, `POST /v1/reconciliations`, `POST /v1/imports` with 201 for creation and 200 for replay | api: TestWriteEndpoints (int) | — |
| R18.8b | WHEN `POST /v1/reconciliations` creates a new assertion THE SYSTEM SHALL answer 201; for a replacing assertion, mark, unmark or an idempotent replay it SHALL answer 200 | api: TestReconciliationStatusCodes (int) | — |
| R18.9 | WHEN a list is requested THE SYSTEM SHALL return at most `limit` rows (default 50, maximum 200) ordered by a unique key, with `next_cursor` while more remain | api: TestPaginationBounds (int) | — |
| R18.10 | WHEN rows share a sort key and are not modified between pages THE SYSTEM SHALL return each exactly once | api: TestPaginationStableUnmodified (int) | — |
| R18.10b | WHEN a row's sort key is changed between pages THE SYSTEM MAY repeat or skip that row, and clients SHALL use `/changes` for exact sync (documented in OpenAPI) | api: TestPaginationModifiedRowsDocumented (int, moves one unseen row behind and one seen row ahead of the cursor and asserts all other rows once) | — |
| R18.11 | IF a cursor is tampered with, or used with different filters, or `limit` is not an integer in range THEN THE SYSTEM SHALL answer 400 `invalid_cursor` or `invalid_argument` | api: TestBadCursorAndLimit | — |
| R18.12 | WHEN a creating POST carries an `Idempotency-Key` already stored with the same operation and body THE SYSTEM SHALL return the originally stored response with 200 and write nothing, even if the resource changed since | api: TestIdempotentReplayStoredResponse (int) | — |
| R18.12b | THE SYSTEM SHALL apply that rule to every creating POST (transactions, accounts, categories, reconciliations, imports), including an import commit retried after its token was consumed | api: TestIdempotencyAllCreatingPosts (int) | — |
| R18.13 | IF the key was stored with a different operation or body THEN THE SYSTEM SHALL answer 409 `idempotency_conflict` | api: TestIdempotencyBodyMismatch (int) | — |
| R18.14 | WHEN two requests with one new key run concurrently THE SYSTEM SHALL perform the write once and answer both with the same response | api: TestIdempotencyConcurrent (int) | — |
| R18.15 | IF a creating POST has no `Idempotency-Key` THEN THE SYSTEM SHALL answer 400 `missing_idempotency_key` | api: TestMissingKey | — |
| R18.16 | WHEN a request fails THE SYSTEM SHALL answer `application/problem+json` with `status`, `code`, `field`, `detail`, `hint`, using the status mapping in the design | api: TestProblemBodies | — |
| R18.17 | IF an unexpected error occurs THEN THE SYSTEM SHALL answer 500 `internal` with a request id and no internal text | api: TestInternalErrorSanitised | — |
| R18.17b | IF an unexpected error occurs THEN THE SYSTEM SHALL log the cause with the same request id | api: TestInternalErrorLoggedWithID | — |
| R18.18 | IF a body exceeds 1 MiB THEN THE SYSTEM SHALL answer 413 `too_large` | api: TestBodyLimit | — |
| R18.19 | WHEN a PAT sends more than 600 requests in a minute THE SYSTEM SHALL answer 429 with `Retry-After` for that PAT | api: TestRateLimitPerPAT | — |
| R18.19b | WHEN one PAT is limited THE SYSTEM SHALL keep serving another | api: TestRateLimitIsolation | — |
| R18.19d | WHEN the minute passes THE SYSTEM SHALL serve a limited PAT again | api: TestRateLimitRecovery | — |
| R18.19c | WHEN more than 60 requests with invalid or missing tokens arrive in a minute THE SYSTEM SHALL answer 429 to further requests whose token lookup fails | api: TestFailedAuthFloodBound | — |
| R18.19e | WHILE failed-auth requests are being limited THE SYSTEM SHALL keep serving requests with a valid PAT | api: TestValidPATServedDuringFlood | — |
| R18.20 | THE SYSTEM SHALL abandon a request after 10 seconds and answer 503 `timeout` | api: TestDeadlineAnswers503 (int) | — |
| R18.20b | WHEN a request is abandoned THE SYSTEM SHALL leave no partial write | api: TestDeadlineNoPartialWrite (int) | — |
| R18.21 | THE SYSTEM SHALL send `Cache-Control: no-store` on every `/v1` response | api: TestNoStore | — |
| R18.21b | THE SYSTEM SHALL NOT compress `/v1` responses | api: TestNoCompression | — |
| R18.22 | THE SYSTEM SHALL serve an OpenAPI 3.1 document at `/v1/openapi.json` that is valid | api: TestOpenAPIValid | — |
| R18.23 | EVERY response in the API tests SHALL validate against that document | api: TestResponsesMatchContract | — |
| R18.23b | EVERY registered route SHALL be in that document | api: TestRoutesInContract | — |
| R18.24 | WHEN a REST write and the equivalent MCP tool run on equal fresh databases with the same input THE SYSTEM SHALL store the same rows | api: TestRESTMatchesMCP (int) | — |

## Open questions for the owner (none blocks the work)

1. **Merge `record_expense`, `record_income`, `transfer` into one `record_transaction`?** Default: keep (R17.1).
2. **Pending and net worth.** Default: net worth uses `balance`; `pending` and `available` shown beside it. The existing `TestNetWorth` is not touched.
3. **Pending and the allowance.** Default: pending allowance expenses count as spent (R13.8).
4. **Is a PAT acceptable for scripts and the web app?** Chosen because it keeps the phone connector's audience untouched (remote R9.7). Alternative: a new OAuth audience, which needs a new connector authorisation on every device.
