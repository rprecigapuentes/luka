# Benchmark: finance APIs, data models and MCP servers

Researched 2026-12-23 (sections 1 to 4) and the same day (section 5, debts and investments) from public, official documentation only (no accounts, no API keys, no paid
calls). Facts are paraphrased; each one links to where it was read. **unverified** marks a claim I
could not confirm on a primary page (blocked docs, search snippets, or an absent page). Where a
vendor's own docs were not readable, the source column says so.

Purpose: decide what Luka should adopt for its **database**, its **HTTP API** and its **MCP
tools**. The decisions are at the end ([What Luka adopts](#what-luka-adopts-and-why)) and are
recorded as ADRs in [docs/adr/](../adr/).

## 1. Data model

### 1.1 Comparison

| | Ledger style | Splits | Transfers | Multi-currency | Pending / reviewed / reconciled | Category tree |
|---|---|---|---|---|---|---|
| [YNAB](https://api.ynab.com/) | Not double-entry; envelope | `subtransactions` | Special payee tied to the other account | One currency per plan; no per-transaction rate seen | cleared and uncleared balances per account; reserved reconciliation-adjustment payee | Groups then categories |
| [Actual Budget](https://actualbudget.org/docs/api/reference) | Not double-entry; envelope | Parent flag plus children with `parent_id` | Created automatically when the payee is a transfer payee | unverified | `cleared` boolean; reconciled and pending unverified | Groups, with an income flag |
| [Firefly III](https://github.com/ms32035/firefly-iii-client/blob/master/docs/TransactionSplitStore.md) | **Double-entry**: each journal has a source and a destination | A transaction group holds several journals; types cannot be mixed | Asset or liability to asset or liability | Foreign amount and foreign currency per split; an exchange-rate endpoint | `reconciled` flag per split (locks the amount) | Flat categories plus budgets, bills, piggy banks |
| [Lunch Money v2](https://developers.lunchmoney.app/v2/migration-guide) | Not double-entry | Parent hidden by default, children point to it; separate "group" concept | unverified | Amount string with up to 4 decimals plus a read-only converted `to_base` | `is_pending`; `reviewed` or `unreviewed` | One level of grouping |
| [Plaid](https://plaid.com/docs/api/products/transactions/) | Feed, not a ledger | none | none | ISO code per transaction | `pending` flag; the posted row points to the pending one it replaces | Two-level taxonomy (`primary`, `detailed`) with a confidence level |
| [Belvo](https://developers.belvo.com/apis/belvoopenapispec/transactions/listtransactions.md) | Feed | none | none | ISO code | `PENDING` or `PROCESSED`; separate value date and accounting date | Optional category and subcategory |
| [FDX via Akoya](https://docs.akoya.com/reference/transactions-akoya-v3-0-0) (vendor profile, not the normative spec) | Feed | none | none | none seen | `AUTHORIZATION`, `MEMO`, `PENDING`, `POSTED`; same id expected before and after posting | none |
| [UK Open Banking v4](https://openbankinguk.github.io/read-write-api-site3/v4.0/resources-and-data-models/aisp/Transactions.html) | Feed | none | none | ISO code | `PDNG` is mutable, `BOOK` is immutable by default | none |
| [Beancount](https://beancount.github.io/docs/beancount_language_syntax/) | **Double-entry** with balance assertions | Any number of postings | Postings between accounts | No base currency; a posting's weight is units times cost or price | Flag `*` or `!`; `balance` assertions; `pad` | Colon-separated account names |
| [hledger](https://hledger.org/hledger.html) | Double-entry | Any number of postings | Postings | Prices and costs | Status marks; assertions with several strictness levels | Account names |
| [GnuCash SQL](https://wiki.gnucash.org/wiki/SQL) | **Double-entry**: `splits` carry both a `value` (transaction currency) and a `quantity` (account commodity) | Native | Native | Rate is implied by the two numbers in a split | Reconcile state and date per split | `parent_guid` tree |

### 1.2 What stands out

- **Three families.** Envelope budgeters (YNAB, Actual, Lunch Money) keep one row per
  transaction and treat budgeting as the core. Real ledgers (Firefly, Beancount, hledger, GnuCash)
  balance every transaction by construction. Bank feeds (Plaid, Belvo, FDX, UK OB) only describe
  a transaction and know nothing about categories the user cares about. Luka's present model sits
  between the first two: signed `entries` per transaction, balanced by implicit income and
  expense accounts.
- **Splits belong to the entry, not the transaction.** In Firefly, GnuCash and Beancount the
  category (or the account) is on the line that carries the amount. Luka stores the category on
  the transaction, so one purchase cannot be half "food" and half "household".
- **Pending is a status, and it is mutable.** Every feed distinguishes pending from posted, UK
  Open Banking states that a pending row may change or vanish, and Plaid links the posted row back
  to the pending one. Luka has no pending state, so a card charge not yet settled cannot be
  recorded honestly.
- **Reconciliation is per line.** GnuCash keeps the reconcile state on each split; Firefly on each
  split; YNAB per account balance. Beancount asserts a balance on a date instead of marking lines.
  Either way the user's question is "does Luka's balance equal the bank's on this date".
- **Two multi-currency patterns work.** GnuCash stores two numbers per split (the value in the
  transaction currency, the quantity in the account's); Firefly stores an optional foreign amount
  and currency. [Wealthfolio](https://raw.githubusercontent.com/afadil/wealthfolio/main/docs/activities/activity-types.md)
  puts an optional `fx_rate` on each activity. All three keep the rate **on the row**, none relies
  on a rate looked up later, so history does not change when a rate table is edited.
- **Amount representation differs and the sign convention is the biggest trap.** YNAB: signed
  integers in thousandths. Actual: integers in hundredths. Lunch Money: strings with up to four
  decimals, positive meaning money out for transactions ([amounts](https://developers.lunchmoney.app/amounts-and-balances)).
  Plaid: a number, positive meaning money out. Belvo: always positive with a separate direction.
  UK Open Banking: a string up to five decimals with a separate credit/debit indicator. FDX: the
  sign depends on whether the account is an asset or a liability. The ISO 4217 table lists COP with
  two minor-unit digits ([Mastercard](https://developer.mastercard.com/mastercom-extended/documentation/code-and-formats/isocountryandcurrencycodes/)).
- **Debts are accounts.** YNAB models loans, mortgages and cards as account types with per-account
  interest and minimum-payment maps ([spec](https://api.ynab.com/papi/open_api_spec.yaml)); Firefly
  has "liabilities"; Luka already has `credit_card` and `loan` accounts with negative balances.
- **Goals and budgets.** YNAB goals have types (target balance, monthly funding, needed for spending,
  debt) with target and percent fields; Actual has per-month budget amounts with carry-over and
  goal templates. Neither has a weekly allowance, which is Luka's own concept and stays.

### 1.3 Investments

| | Position model | Lots and cost basis | Prices | Splits and dividends | Currency |
|---|---|---|---|---|---|
| [Beancount](https://beancount.github.io/docs/how_inventories_work/) | Inventory per account | Lot = commodity, cost, acquisition date, label; booking method STRICT, FIFO, LIFO or NONE per account | `price` directive, one per day | Ordinary transactions (no special directive) | Cost currency per lot |
| hledger | Lot-tracking notation and a `holdings` command | Lots by default; can be ignored | `P` directive; prices can be inferred from trades | Ordinary postings | Costs with `@` and `@@` |
| GnuCash | Splits with a `lot_guid`; `lots` table | Lots | `prices` table: commodity, currency, date, rational value | Ordinary transactions | Value vs quantity |
| [Wealthfolio](https://raw.githubusercontent.com/afadil/wealthfolio/main/crates/storage-sqlite/src/schema.rs) (SQLite) | `holdings_snapshots` and `snapshot_positions` | `lots` (original and remaining quantity, unit cost, closed flag) and `lot_disposals` (proceeds, cost, realized gain) | `quotes` per asset and day with source | 14 activity types including SPLIT, DIVIDEND (DRIP, in kind, return of capital), FEE, TAX, TRANSFER_IN/OUT | `fx_rate` on the activity |
| [Ghostfolio](https://raw.githubusercontent.com/ghostfolio/ghostfolio/main/prisma/schema.prisma) | Activities (BUY, SELL, DIVIDEND, FEE, INTEREST, LIABILITY) | None; performance uses an average-invested-capital method | `MarketData` unique per data source, symbol and date | No split type | Currency per activity and per symbol |
| [Alpaca](https://docs.alpaca.markets/reference/getallopenpositions) | One aggregated row per symbol | None exposed | Separate market-data API | Account activities include DIV variants, SPLIT, SPIN, MA | USD |
| IBKR, Sharesight | Official pages not readable or in closed beta | unverified | unverified | unverified | unverified |

Takeaway: a SQLite app that wants real gain figures needs **lots plus disposals** (Wealthfolio's
shape), a **price table keyed by asset and day**, and **activity types** for the non-trade events.
Ghostfolio's lot-less approach is simpler but cannot answer "what did I pay for the shares I sold".

## 2. API design

| | Resources and style | Pagination | Incremental sync | Idempotency | Errors | Versioning | Auth |
|---|---|---|---|---|---|---|---|
| [YNAB](https://api.ynab.com/) | REST under `/v1`; success wrapped in `data` | none documented for most lists | **`server_knowledge`**: send it back as `last_knowledge_of_server`, receive only changes; deletions appear only in delta responses | `import_id` (max 36 chars); a repeat on create answers 409 | `{error:{id,name,detail}}` | Path; "budgets" renamed "plans" while old paths kept | Token or OAuth (optional read-only scope); 200 requests per hour |
| [Lunch Money v2](https://developers.lunchmoney.app/pagination) | REST; ids instead of nested objects | offset and limit (default 1000, max 2000) with `has_more` | `created_since`, `updated_since` | Bulk create returns the duplicates it skipped | Proper 4xx codes, uniform `errors` list | Path; v2 is alpha | Bearer; 100 requests per minute per IP, `Retry-After` |
| [Firefly III](https://docs.firefly-iii.org/api/listtransaction/) (snippets; docs blocked) | REST | `page` and `limit` with first/prev/next/last links | unverified | `external_id`; duplicate-hash option unverified | unverified | unverified | OAuth or personal access token |
| [Actual](https://raw.githubusercontent.com/actualbudget/docs/master/docs/api/index.md) | Not HTTP: a Node client over a local copy of the data | none (data is local) | Built into the local-first sync | `imported_id` never added twice; fuzzy match otherwise | Result has added, updated, errors | npm version | Server password |
| [Plaid](https://plaid.com/docs/api/products/transactions/) | RPC-style POSTs | Page size 1 to 500 | **Cursor**: response lists `added`, `modified`, `removed` and `has_more`; restart the loop on a mid-loop mutation error | unverified | `error_type`, `error_code` (safe to branch on), `request_id`, `suggested_action`; the display message is not for code ([errors](https://plaid.com/docs/errors/)) | Header | Client id and secret; webhook retries for 24 h, so consumers must tolerate duplicates ([webhooks](https://plaid.com/docs/api/webhooks/)) |
| [Teller](https://teller.io/docs/api) | REST, form in, JSON out | unverified | unverified | unverified | `error.code`, `error.message`; disconnected enrollments are 404 with a specific code | Dated versions in a header with a 72 h rollback | Basic auth plus mutual TLS for live data |
| [Belvo](https://developers.belvo.com/developer_resources/resources-pagination-and-filtering.md) | REST; "links" per institution | Page number, `page_size` up to 1000, `count/next/previous` | unverified | unverified | `code`, `message`, `request_id` | unverified | Basic |
| [UK Open Banking](https://openbankinguk.github.io/read-write-api-site3/v4.0/resources-and-data-models/aisp/Balances.html) | REST resources: accounts, balances, transactions | Links and meta fields | `fromBookingDateTime` filters | n/a | unverified | Path (v4.0) | OAuth with consent |

Patterns worth taking:

1. **A monotonic change marker** (YNAB's `server_knowledge`, Plaid's cursor) lets a client ask
   "what changed since I last looked" without re-reading everything. Time filters
   (`updated_since`) are weaker: clocks skew and updates in the same second are lost.
2. **A client-chosen dedupe key per imported line** (YNAB `import_id`, Actual `imported_id`,
   Firefly `external_id`) is separate from an idempotency key per request. Luka has only the second.
3. **Machine-readable error codes** that the caller can branch on, with a human message that is
   explicitly not for code (Plaid).
4. **Rate limits are a per-vendor cost control**; for a single-owner instance the real threat is a
   runaway agent, so a bulk-size limit matters more than requests per hour.
5. **Webhooks need retries, duplicates and ordering rules** (Plaid). A single-owner app can skip
   them: the owner's agent pulls.

### 2.1 Open banking in Colombia

Decreto 0368 of 7 April 2026 makes open finance mandatory for institutions supervised by the
Superfinanciera and tells it to publish technical standards and a participant directory
([Superfinanciera](https://www.superfinanciera.gov.co/publicaciones/10116081/finanzas-abiertas-obligatorias-impulsaran-el-desarrollo-del-sistema-y-la-inclusion-financiera-en-el-pais/)).
I found **no published API specification yet**, and a later decree reportedly moves deadlines
(unverified; the page was not readable). Belvo covers Latin America through "links", but its
Colombian institution list and its price were not verified, and it is a paid service. Conclusion:
there is nothing to implement against today. Luka should keep its import path **source-agnostic**
(external id, status, original description) so a bank feed can be attached later.

## 3. MCP design

### 3.1 Existing finance servers (all community unless noted)

| Server | Tools | Safety | Output control |
|---|---|---|---|
| [YNAB (calebl)](https://github.com/calebl/ynab-mcp-server) | about 29: 8 reads, 6 reports, 15 writes | Writes absent from the tool list until enabled; per-tool read-only, destructive and idempotent hints; dry run and undo manifest for bulk categorisation | Newest 100 rows by default with totals over the full set; plain currency instead of thousandths; fuzzy names that fail on ambiguity |
| [YNAB (oliverames)](https://github.com/oliverames/ynab-mcp-server) | about 67 | Writes off by default; **preview tool returns the current state and a single-use token valid 5 minutes**, execution needs the token, identical input and a confirm flag, and fails if the data changed in between | Offset paging, summary and compact modes that kick in above 400 rows, a response-size cap |
| [Actual (s-stefanov)](https://github.com/s-stefanov/actual-mcp) and its [fork](https://github.com/baruchiro/actual-mcp) | 22 to 40 depending on version | Write flag at start | Report tools return integer cents with a field documenting the sign convention; 2 prompts, 3 resources |
| [Lunch Money (akutishevsky)](https://github.com/akutishevsky/lunchmoney-mcp) | 65, one per endpoint | None documented | Output encoded in a compact format to save tokens |
| [Firefly III (horsfallnathan)](https://github.com/horsfallnathan/firefly-iii-mcp-server) | about 76, or **3 meta-tools** in a consolidated mode | None documented | The README warns that about 40 tools is where clients struggle (a client limit, not an official number) |
| [Alpaca (official)](https://github.com/alpacahq/alpaca-mcp-server) | about 73 | Paper trading by default; selectable toolsets; no confirmation step | none |
| [Monarch (community)](https://github.com/jamiew/monarch-mcp) | 42 | Warns that bulk rule application is hard to undo | Compact output by default with a `verbose` switch, `limit/offset/next_offset/total_count`, bulk updates capped at 100 with per-item results |
| Monarch and Copilot official connectors | unverified | OAuth; reported read-only (unverified) | unverified |

Observations: tool counts run from 14 to 85, and the largest sets simply mirror the vendor's REST
API. The only servers with a real write-safety story hide the write tools by default, and one adds
a preview-then-confirm token. Most output control is ad hoc. Only a few use prompts and resources.
Remote auth is almost always a static token in an environment variable; Luka already has OAuth.

### 3.2 Official guidance

- [MCP tools spec (2025-11-25)](https://modelcontextprotocol.io/specification/2025-11-25/server/tools):
  tools are model-controlled and clients should offer a way to deny sensitive calls. `outputSchema`
  is optional, but if present the server must return matching `structuredContent` and should also
  include it as text for older clients. Business errors belong in the result with `isError: true`
  and an actionable message so the model can retry; protocol errors are for malformed requests.
  Results can carry `resource_link` items instead of inlining large data.
- [Tool annotations](https://blog.modelcontextprotocol.io/posts/2026-03-16-tool-annotations/):
  `readOnlyHint`, `destructiveHint`, `idempotentHint` and `openWorldHint`. When a hint is missing,
  clients assume the worst (not read-only, destructive, not idempotent, open world), so a server
  that omits them makes its safe tools look dangerous. They are hints, not enforcement.
- [Elicitation](https://modelcontextprotocol.io/specification/2025-11-25/client/elicitation):
  a server can ask the user a flat form question mid-call, but only if the client declares support,
  so it cannot be the only confirmation path.
- [Resources](https://modelcontextprotocol.io/specification/2025-11-25/server/resources) and
  [prompts](https://modelcontextprotocol.io/specification/2025-11-25/server/prompts) are
  application- and user-controlled; many clients show them only to the human. My inference: the
  model's core path must not depend on them.
- [Anthropic, writing tools for agents](https://www.anthropic.com/engineering/writing-tools-for-agents):
  few purpose-built tools beat one per endpoint; consolidate multi-step flows; namespace names; a
  concise versus detailed response switch; paginate, filter and truncate with sensible defaults and
  steer the agent toward narrower queries in the truncation message; errors say how to fix the
  call; write descriptions like onboarding a new colleague; test with realistic multi-step tasks.
  Claude Code caps a tool response at 25,000 tokens by default.

## 4. Import, export and ownership

- YNAB has no documented full-data export; its `import_id` pattern is import-only. Actual
  exports and imports whole budgets from its client. Firefly uses a separate importer application.
  Beancount, hledger and GnuCash **are** their file or database, so ownership is complete by design.
- Luka already exports one JSON file per table with a manifest and imports it back
  (`luka export`, `luka import`). That is closer to the plain-text tools than to the SaaS apps, and
  it must survive every schema change: the export format needs its own version number and an
  upgrade path from older exports.
- Ghostfolio's import rejects duplicates with a 400 and Wealthfolio keeps `import_runs` and
  `import_templates`; Luka should record where each imported row came from (`source`, `external_id`,
  an import batch id) so a bad import can be undone as one unit.

## What Luka adopts, and why

Everything below is a decision for the spec in `specs/data-api/` (next PR); the large ones have an ADR.

### Database ([ADR 0001](../adr/0001-ledger-model.md), [ADR 0002](../adr/0002-change-log-and-sync.md))

| Adopt | From | Why |
|---|---|---|
| **Category on the entry, not on the transaction**, so one transaction can split across categories; a transaction with several entries is a split | Firefly, GnuCash, Beancount | The only way to record a mixed purchase without inventing fake transactions |
| **Transaction `status`: `pending` or `posted`**, with pending excluded from the settled balance and shown as "reserved" | Plaid, Belvo, UK OB, FDX | A card swipe is real before it settles; pending rows may change |
| **Reconciliation per entry** (`reconciled_at`) plus a **balance assertion** on an account and date | GnuCash, Beancount | Lets the owner say "the bank says this on that day" and have Luka prove or refute it |
| **Optional foreign amount, foreign currency and the rate on the entry**; no rate table for history | GnuCash, Firefly, Wealthfolio | Rates on the row do not change when someone edits a table |
| **Category tree one level deep** (`parent_id`), **payee** as free text, **tags** later | YNAB, Lunch Money, Actual | Reports by group; the owner's allowance flag stays on the category |
| **A global revision counter** on every row and an **append-only `changes` log** (who, when, source, before and after) | YNAB `server_knowledge`, Plaid cursor, Wealthfolio `mcp_audit_log` | One mechanism gives delta sync, audit and undo |
| **`external_id` (unique per account) and an import batch id** besides the idempotency key | YNAB, Actual, Firefly, Wealthfolio | Re-importing a statement must not duplicate rows; a batch can be voided whole |
| **Lots and disposals, a price table by asset and day, activity types** (later phase, not this one) | Wealthfolio, Beancount | Real gain and cost-basis answers; scoped out now but the schema must not block it |
| **Keep:** integer minor units, text ids, nothing deleted, void instead, the weekly allowance, account kinds | Luka today | They are already ahead of or equal to the field; the owner uses them daily |
| **SQLite hygiene** adapted from Postgres practice: `STRICT` tables, `CHECK` constraints, foreign keys on, WAL, an index for every foreign key and every hot filter, partial indexes on `voided_at IS NULL`, dates as ISO text, UTC timestamps | PostgreSQL table-design and Supabase guidance | Cheap correctness and speed on one file |

### HTTP API ([ADR 0003](../adr/0003-http-api.md))

Add a REST/JSON API under `/v1` in `luka serve`, next to `/mcp`, with its own **personal access tokens** (OAuth tokens for `/mcp` keep their audience), built on the same service layer so the two cannot drift.

| Adopt | From | Why |
|---|---|---|
| Resource-oriented endpoints for accounts, categories, transactions, balances, allowance | Every REST competitor | The web app, scripts and the owner's own tooling need it; the benchmark shows no serious app lacks one |
| Opaque cursor pagination plus `since=<revision>` on `/changes` returning created, updated and `removed` (voided) ids | Plaid, YNAB | Exact, clock-free sync |
| `Idempotency-Key` header and `external_id` on writes | YNAB, Actual | Safe retries and safe re-imports |
| Problem-style error body with a stable `code`, the offending `field`, a human `detail` and a `hint` | Plaid, RFC 9457 | Callers (and agents) branch on `code`, never on prose |
| Money as `{amount:"35000.00", currency:"COP"}` strings, **entry amounts signed from the account's point of view** (money in is positive, a debt is negative), documented once | UK OB, Luka today | Avoids the sign confusion every other API suffers from |
| OpenAPI 3.1 document, hand-written, embedded and drift-tested | Architecture doc | Contract tests |
| Versioning by path, additive changes only inside `/v1` | YNAB | Simple |

### MCP ([ADR 0004](../adr/0004-mcp-tool-design.md))

| Adopt | From | Why |
|---|---|---|
| **Keep the 12 existing tool names and inputs** (the owner uses them daily); add, never rename | Owner's use | A rename breaks habits and prompts already working |
| **Annotations on every tool** (`readOnlyHint`, `destructiveHint`, `idempotentHint`, `openWorldHint: false`) | MCP blog | Clients can skip confirmation prompts for reads and ask for the right writes |
| **`outputSchema` and `structuredContent`**, with the JSON also as text | MCP spec | Typed results for agents and the web app |
| **Task-oriented additions, about 8 more** (target 20 or fewer): `search_transactions`, `update_transaction`, `record_split`, `set_status`, `reconcile`, `spending_summary`, `changes_since`, `import_transactions` with preview | calebl, Monarch, Anthropic guidance | Fewer round trips than CRUD; totals computed by code |
| **`response_format`: `concise` (default) or `detailed`**, row caps that keep full-set totals, and a truncation notice that says how to narrow the query | calebl, Monarch, Anthropic | Token cost |
| **Two-step preview then commit with a single-use expiring token only for bulk and imports**; single writes stay one call because a void undoes them | oliverames | Safety where a mistake is expensive, no friction where it is cheap |
| **Actionable `isError` results** naming the field and the valid values | MCP spec, Anthropic | The agent can self-correct |
| A **guide resource** (conventions: signs, minor units, ids, weeks) and two **prompts** (weekly check, month close), both optional | oliverames, Actual | Helpful for humans and clients that support them, never required |

### What Luka does not adopt

| Rejected | Why |
|---|---|
| Full chart-of-accounts double entry (Beancount, Firefly style) with income and expense as real accounts | Heavier for the owner; the implicit-account entries already balance every transaction |
| One MCP tool per REST endpoint (Lunch Money 65, Firefly 76) | Larger tool lists hurt selection; the benchmark's biggest servers have no safety story either |
| A dynamic "3 meta-tools" mode (Firefly) | Hides the schema from the model and from the client's confirmation UI |
| GnuCash rational numbers; floats; YNAB thousandths | Integer minor units already exact; thousandths add nothing for COP, USD, EUR |
| Plaid, Teller or Belvo integration now | Paid services and no accounts allowed; Colombian coverage unverified; the import path stays source-agnostic |
| Colombian open-finance client | No published API standard yet (see 2.1) |
| Webhooks, GraphQL, WebSockets | One owner who pulls; REST plus `since` (change stream) is enough |
| Envelope budgeting replacing the weekly allowance | The owner relies on the allowance; envelopes may arrive later as an addition |
| Broker connectors (Alpaca, IBKR, Sharesight) | Trading and keys are out of scope; manual or file import of activities in the investments phase |
| Compact token encodings such as TOON (Lunch Money MCP) | Client and model support unverified; JSON with `concise` mode first |
| Renaming `record_expense`, `record_income`, `transfer` into one `record_transaction` | Breaks the owner's daily use; listed as an open question in the spec |

## Gaps in this benchmark

IBKR and Sharesight docs were unreadable; Firefly's docs returned 403 so its facts come from
search snippets and a generated client; Teller's transaction schema, Belvo's Colombian coverage,
the normative FDX and Berlin Group texts, and the official Monarch and Copilot MCP tool lists were
not read. None of these changes a decision above.

## 5. Debts and investments (added 2026-12-23)

The owner decided on 2026-12-23 that debts and investments enter the data model now. This section
extends the benchmark; the decisions are ADRs [0005](../adr/0005-debt-model.md) and
[0006](../adr/0006-investment-model.md). Same rules as above: paraphrased, sourced, **unverified**
where I could not read the primary text. Formulas marked *(math)* are standard finance mathematics
I derived, not quoted from a page.

### 5.1 Debts: how other tools model them

| Tool | Loan fields | Interest and payments | Gap for Luka |
|---|---|---|---|
| [YNAB loan accounts](https://support.ynab.com/en_us/loan-accounts-a-guide-HkNSkPHJi.md) | balance owed, rate, the lender's required payment, optional escrow flag | interest computed as balance times rate over 12; interest and escrow assumed paid before principal; editable per month ([handling interest](https://support.ynab.com/en_us/handling-interest-in-loan-accounts-a-guide-r1Y17LAkj.md)) | one rate with no convention; no schedule; no installments remaining |
| [Firefly III liabilities](https://docs.firefly-iii.org/references/firefly-iii/account-types/) | type (loan, debt, mortgage), start date, initial amount, rate, interest period | does not compute interest; the user records it as a transaction ([tutorial](https://docs.firefly-iii.org/tutorials/finances/mortgage/)) | no schedule; meaning of the period field unverified |
| [GnuCash loan assistant](https://code.gnucash.org/docs/C/gnucash-manual/trans-sched-loans.html) | principal, rate, type, start, term, months remaining, rate-change schedule | creates a scheduled transaction splitting principal and interest; escrow as separate schedules; no zero-rate loans | closest to what Luka needs; rates are nominal only |
| [Actual](https://actualbudget.org/docs/budgeting/credit-cards/carrying-debt) | none; a card is an account with a negative balance | rollover category for carried debt | no interest model |
| [Lunch Money accounts](https://support.lunchmoney.app/setup/accounts) | account type decides net-worth sign | a card payment is a transfer | no interest model |
| Beancount and hledger | liability accounts; community generators write a static schedule of interest and principal postings ([hledger-tools](https://pypi.org/project/hledger_tools/0.1.1/)) | schedule becomes ordinary transactions | schedule is data, not recomputable after a prepayment |
| [Splitwise](https://splitwise.readthedocs.io/en/latest/_modules/splitwise/expense.html) (informal debts) | each expense lists participants with `paid_share`, `owed_share` and a net balance, plus derived repayments | a settlement is a payment between two people (details unverified) | a group model; Luka needs a pairwise ledger per counterparty |

**What none of them do, and Colombia needs:**

1. **Rate convention.** Certified rates are effective annual (E.A.) ([Superfinanciera](https://www.superfinanciera.gov.co/publicaciones/10115014/superfinanciera-certifica-el-interes-bancario-corriente/)),
   and the usury ceiling is 1.5 times the certified current bank rate ([FAQ](https://www.superfinanciera.gov.co/preguntas-frecuentes/12/12-tasas-de-interes/)).
   Banks and cards also show monthly figures, and one bank's table even labels an effective monthly
   rate as nominal ([example](https://bancofinandina.com/hubfs/Backup%20Sitefinity/Files/historial%20tasas%20y%20tarifas/tasas/85-tasas-vigentes-agosto-2024.pdf?hsLang=es)).
   So a rate must be stored **as quoted, with its convention**, and converted exactly *(math)*:
   monthly effective `i = (1+EA)^(1/12) − 1`; nominal monthly `NMV = 12·i`; `EA = (1+NMV/12)^12 − 1`.
2. **Constant-installment (French) and constant-principal schedules** *(math)*: installment
   `A = P·i / (1 − (1+i)^−n)`, interest `balance·i`, principal `A − interest`, the rounding residual
   on the last payment so the balance ends at exactly zero. Insurance and fees ride along each
   payment but never reduce principal (general practice; no primary source found, unverified).
3. **Prepayment that reduces the installment or the term.** Colombian law lets the debtor prepay
   without penalty and choose which effect applies, with a cap on large balances (Ley 1555 de 2012;
   details from snippets, **unverified**, mortgages possibly excluded: [DIAN](https://normograma.dian.gov.co/dian/compilacion/docs/ley_1555_2012.htm)).
   The schedule must therefore be **recomputed from the remaining balance** after each prepayment.
4. **Cards with deferred purchases.** A purchase is split into the number of installments the
   holder picks, financed at the card's rate; the number of installments cannot be fixed
   unilaterally for domestic purchases (Circular Básica Jurídica, [old copy](https://cib.bnpparibas/app/uploads/sites/2/2023/05/circular-externa-048-de-2016-noviembre-25.pdf)).
   I found no issuer page explaining Nu's or Rappi's minimum payment formula; both sell promotional
   zero-interest installments at partner merchants ([Nu terms](https://cdn.nubank.com.br/colombia/credito/tc-msi-avianca.pdf)).
   A card is therefore not one loan: it has a statement balance, a **list of deferred purchases each with its own installments, rate and remaining term**, and a revolving balance.
5. **Informal debts.** A pairwise ledger per counterparty, signed entries, a settlement as an
   opposite entry, never netting USD against COP without an explicit rate.

### 5.2 Investments: how other tools model them

| Tool | Positions and lots | Prices and valuation | Income and events | Provenance |
|---|---|---|---|---|
| [Wealthfolio](https://raw.githubusercontent.com/afadil/wealthfolio/main/crates/storage-sqlite/src/schema.rs) | `lots` (open date, original and remaining quantity and cost, cost-basis method, split ratio, closed flag) and `lot_disposals` (proceeds, cost, realized gain) | `assets.quote_mode` including manual, `quotes` per asset and day with `source` and `notes` | 14 activity types; per-row `fx_rate`; internal transfers keep cost basis ([release notes](https://newreleases.io/project/github/afadil/wealthfolio/release/v3.0.5)) | `source_type`, `source_system`, `source_record_id`, `notes`, `needs_review` |
| [Ghostfolio](https://raw.githubusercontent.com/ghostfolio/ghostfolio/main/prisma/schema.prisma) | no lots; average-cost style performance | `MarketData` keyed by data source, symbol, date; a MANUAL data source | BUY, SELL, DIVIDEND, FEE, INTEREST, LIABILITY | free-text `comment` on orders, profiles and accounts, `url` on the symbol profile |
| [Beancount](https://beancount.github.io/docs/how_inventories_work/) | lots with cost, date, label; booking method per account (strict, FIFO, LIFO, none) | `price` directive | income and splits are ordinary transactions | metadata keys |
| [GnuCash](https://wiki.gnucash.org/wiki/SQL) | lots table; splits carry value and quantity | `prices` table | transactions | `slots` key/value |
| [YNAB tracking accounts](https://support.ynab.com/en_us/tracking-investment-accounts-a-guide-r1Bzjxd05.md) | none: a balance updated by hand | none | none | none |
| Firefly III, Lunch Money | balance-only investment accounts (details unverified) | none | none | none |

No app found has a structured *recommended by* field or attached documents for an investment
(only two schemas were read in full; absence elsewhere is unverified).

**Colombian specifics found:**

- **CDT interest withholding.** Retención en la fuente on financial yields comes from ET art. 395;
  a secondary source gives 4% for fixed-income securities such as a CDT, 7% as the residual rate
  (for example savings yields) and 2.5% for credit operations of supervised entities, citing Decreto
  1625 de 2016 ([Gerencie](https://www.gerencie.com/retencion-en-la-fuente-en-el-pago-de-intereses.html)).
  **Unverified against DIAN text**: the rate must be a stored, editable field per instrument, never a constant.
  Gross interest, withholding and net are three separate amounts.
- **GMF (4×1000).** Since 13 December 2024 natural persons get the 350 UVT monthly exemption without
  marking an account, according to two DIAN rulings ([10715 of 2025](https://normograma.dian.gov.co/dian/compilacion/docs/oficio_dian_10715_2025.htm));
  a 2026 Consejo de Estado suspension request has no outcome I could read. GMF is stored as its own fee line, never derived.
- **Collective investment funds (FIC).** Holdings are units times a unit value that moves with returns
  ([Superfinanciera](https://www.superfinanciera.gov.co/publicaciones/13136/guia-del-inversionista-13136/)),
  so a fund fits the same shape as a stock: units plus a periodic unit-value quote.
- **TES and bonds.** Dirty price includes accrued interest, clean price does not
  ([normograma](https://normograma.com/keralty/compilacion/docs/resolucion_superfinanciera_0083_2008.htm));
  the day-count convention for COP TES was not found (unverified).

**Return mathematics** *(math, definitions cross-checked on [Tamarac](https://help.tamaracinc.com/help/content/tamarac_reporting/data_setup___calculations/calculations/understanding_performance_in_tamarac_reporting.htm) and [Portfolio Performance](https://help.portfolio-performance.info/en/concepts/performance/time-weighted))*:

- **XIRR** is the rate `r` with `Σ CF_i / (1+r)^((d_i−d_0)/365) = 0` over dated flows, closing value as a final inflow; it answers "how did my money do".
- **TWR** chains sub-period returns split at every external flow; it answers "how did the asset do".
- **Realized** = proceeds − cost of the lots consumed (+ income); **unrealized** = market value − remaining cost.
- **Multi-currency:** return in base currency = (1 + local return)·(1 + FX change) − 1, which needs the FX rate **stored on every flow**, not only on valuations (Wealthfolio keeps it per lot and per disposal).

### 5.3 What Luka adopts for debts and investments

| Adopt | From | Why |
|---|---|---|
| A **loan terms** record on a `loan` or `credit_card` account: principal, quoted rate and its **convention** (`ea`, `nmv`, `em`), term, installment count, schedule kind, first due date, insurance and fees; schedule and "remaining installments" **computed by pure functions**, never stored | GnuCash assistant for the shape, Colombian rules for the convention | Exact conversion, recomputation after prepayments, no stored schedule to go stale |
| **Payment split** on every debt payment: principal, interest, insurance, fees | YNAB, Firefly, GnuCash | "How much of what I paid is interest" |
| **Prepayment events** with an `effect` (`reduce_term`, `reduce_installment`) | Ley 1555 de 2012 | Matches how the owner can actually prepay |
| **Installment plans on a card purchase**: each with its own rate, count, start and remaining | Colombian card practice | Nu and Rappi purchases are deferred one by one |
| **Counterparties and informal debts**: pairwise signed ledger, settlements as opposite entries, per-currency | Splitwise (simplified) | Debts with friends |
| **Assets** (class, currency, symbol, quote source), **lots** and **disposals**, **activities** (buy, sell, deposit, withdrawal, dividend, interest, coupon, fee, tax, split, transfer in and out), FX rate on every row | Wealthfolio | Real gains and cost basis; transfers keep cost |
| **Prices table** by asset and day with `source` and `note`; **manual valuations** are prices with source `manual` | Wealthfolio, Ghostfolio, Beancount | Private investments have no market price |
| **Instrument terms** for CDT, bonds, savings and private loans: rate and convention, term, maturity, payment frequency, withholding rate as data | Colombian rules | Expected interest and maturity alerts |
| **Provenance**: `platform`, `recommended_by`, `notes`, `url` on each asset, `notes` on each activity; a documents table with path and hash | Wealthfolio, Ghostfolio (extended; nobody has `recommended_by`) | The owner's explicit requirement |
| **Reports by code**: owed and interest share, payoff date, payoff simulation, portfolio value, allocation by class and currency, XIRR, TWR, realized and unrealized | Portfolio Performance definitions | "Money is computed by tested code" |

**Not adopted:** a stored amortization schedule (Beancount generators), automatic price feeds or
broker connections (paid or keyed services), tax filing logic beyond storing withholding and GMF
amounts, Ghostfolio's lot-less cost average (the owner wants lots), a single global rate field with no convention.

**Open verification items** (do not block the spec, but must be checked before the numbers are trusted): current text of Ley 1555 de 2012 and the mortgage exclusion; how card issuers compute the minimum payment; CDT and savings withholding rates against Decreto 1625 de 2016; COP TES day-count; the Consejo de Estado outcome on GMF.
