---
feature: data-api
spec_status: approved
harness: null
---

# Data, API and MCP redesign: design

Requirements: [requirements.md](requirements.md). Decisions: [ADRs](../../docs/adr/README.md).

## Contract ownership (one source per layer)

- **Services** (`internal/service`) own validation, rules and the error type `Problem`. Both adapters call them; neither re-validates.
- **The tool registry** (`internal/tools`) defines the agent contract: names, descriptions, JSON Schemas, risk, annotations. MCP and the future built-in agent read it.
- **`internal/api`** is a thin hand-written REST adapter over the same services. Its contract is `internal/api/openapi.json`, embedded and served; contract tests (R18.22, R18.23) fail on drift. REST is **not** generated from the registry because tools are agent-shaped and resources are client-shaped. This amends the architecture document's "one registry for all adapters": the registry covers MCP and the agent; REST shares the services (ADR 0003).

## Schema, version 4 (migration `0004_data_api.sql`)

`STRICT` tables, `CHECK` on enums and signs, text ids, integer minor units. `rev INTEGER NOT NULL DEFAULT 0` on tracked tables.

| Table | Contract |
|---|---|
| `transactions` | existing columns plus `status TEXT NOT NULL DEFAULT 'posted' CHECK (status IN ('posted','pending'))`, `payee TEXT`, `notes TEXT`, `external_id TEXT`, `external_account_id TEXT REFERENCES accounts(id)`, `import_batch_id TEXT REFERENCES import_batches(id)`, `updated_at TEXT NOT NULL`, `rev`. `seq` and `idempotency_key UNIQUE` kept. `category_id` kept, unused and indexed (R12.7); dropping it is a later phase |
| `entries` | existing columns (`id`, `transaction_id`, `account_id`, `amount`, `currency`) plus `category_id TEXT REFERENCES categories(id)`, `reconciled_at TEXT`, `foreign_amount TEXT`, `foreign_currency TEXT`, `fx_rate TEXT`, `rev`. `CHECK ((foreign_amount IS NULL) = (foreign_currency IS NULL))` |
| `categories` | existing plus `parent_id TEXT REFERENCES categories(id) CHECK (parent_id <> id)`, `rev` |
| `accounts`, `allowance_rules` | `rev`, `updated_at` |
| `import_batches` | `id TEXT PRIMARY KEY`, `source TEXT NOT NULL`, `created_at TEXT NOT NULL`, `row_count INTEGER NOT NULL` (rows written, duplicates excluded), `voided_at TEXT`, `rev` |
| `balance_assertions` | `id INTEGER PRIMARY KEY`, `account_id TEXT NOT NULL REFERENCES accounts(id)`, `on_date TEXT NOT NULL`, `amount INTEGER NOT NULL`, `created_at TEXT NOT NULL`, `rev`; `UNIQUE (account_id, on_date)` (an assertion for the same account and date replaces the earlier one) |
| `changes` | `id INTEGER PRIMARY KEY AUTOINCREMENT`, `rev INTEGER NOT NULL`, `at TEXT NOT NULL`, `entity TEXT NOT NULL`, `entity_id TEXT NOT NULL`, `action TEXT NOT NULL CHECK (action IN ('create','update','void','archive'))`, `source TEXT NOT NULL`, `scope TEXT NOT NULL`, `before TEXT`, `after TEXT` (JSON) |
| `idempotency_records` | `key TEXT PRIMARY KEY`, `operation TEXT NOT NULL`, `request_hash TEXT NOT NULL`, `status INTEGER NOT NULL`, `response TEXT NOT NULL` (the original JSON body), `created_at TEXT NOT NULL`; REST-only; not exported |
| `preview_tokens` | `hash TEXT PRIMARY KEY`, `kind TEXT NOT NULL`, `input_hash TEXT NOT NULL`, `scope TEXT NOT NULL`, `expires_at TEXT NOT NULL`, `used_at TEXT` |
| `api_tokens` | `hash TEXT PRIMARY KEY`, `scope TEXT NOT NULL CHECK (scope IN ('read','write'))`, `created_at`, `expires_at`, `revoked_at` |
| `schema_meta` | add `revision INTEGER NOT NULL DEFAULT 1` and `baseline INTEGER NOT NULL DEFAULT 1` |

`transactions.external_account_id` is the account of the imported line (set together with `external_id`, null otherwise; both set or both null by `CHECK`). Uniqueness: `CREATE UNIQUE INDEX transactions_external ON transactions (external_account_id, external_id) WHERE external_id IS NOT NULL`. The service inserts the transaction and its entries in one SQL transaction; a duplicate raises the unique error, which imports map to a skipped duplicate and other writes to `conflict`. Duplicates inside one input are detected before insertion.

Indexes (R12.9): `transactions(date) WHERE voided_at IS NULL`; `transactions(status) WHERE status='pending'`; `transactions(category_id)`; `transactions(payee)`;
`transactions(import_batch_id)`; `transactions(rev)`; `entries(transaction_id)`; `entries(account_id, transaction_id)`; `entries(category_id)`;
`entries(rev)`; `categories(parent_id)`; `balance_assertions(account_id)`; `changes(rev, id)`; `changes(entity, entity_id)`; the unique `transactions_external`.

### Migration procedure

1. `Open` already runs migrations in a transaction. For 0004 it executes `PRAGMA foreign_keys=OFF` **before** `BEGIN` on its dedicated connection (SQLite ignores the pragma inside a transaction), runs the script, then `PRAGMA foreign_key_check`; any row returned aborts with a rollback, then sets `foreign_keys=ON` again.
2. Script order: create `import_batches`; rebuild `categories` (`categories_new`, copy, drop, rename); rebuild `transactions`; rebuild `entries` preserving `id` and `seq` (explicit column lists, `INSERT ... SELECT`), and set each entry's `category_id` from its transaction when the transaction is an expense or income and the entry belongs to the expense or income side (for transfers it stays null); recreate indexes; create the other tables; set `schema_meta.version = 4` and `baseline = revision = 1`; every existing tracked row gets `rev = 1`; `updated_at` = migration time for rows without one.
3. Failure test (R12.5) injects an error after each phase through a hook (`store.migrateHook`) and asserts version 3 and byte-identical logical content.

### Revision and change log

`commit` (one SQL transaction): `UPDATE schema_meta SET revision = revision + 1`, read it, write rows with `rev = revision`, insert one `changes` row per changed row. Reads never write.
The log is derived data; it is exported but never read back to reconstruct state. For revisions below `baseline`, `changes_since` answers `snapshot_required`.
Recovery protocol (R15.8, R15.9): every list and `/balances` response carries `revision`, read in the same read transaction. A client below the baseline (or starting fresh) lists every resource, keeps the smallest `revision` it saw, then pages `changes_since` from it, and for each change **refetches the entity by id** (`GET /v1/<entity>/{id}` or the matching read tool), keeping the copy with the higher `rev`. The change stream is an index of what changed, not a payload: it returns entity, id, action and `rev`; the redacted before and after values stay in the table for audit only. This also recovers rows whose sort key moved during a list (R18.10b). `before` and `after` hold only the changed fields; `notes` and tokens are replaced by `"[redacted]"` (R15.7).

### Domain rules

- `balance` = opening + sum of posted, non-voided entries; `pending` = sum of pending, non-voided; `available` = balance + pending. Net worth keeps using `balance`.
- A split is one transaction with one or more entries on the paying account (summing to the total, one currency) and `parts` each carrying a category and a positive amount; stored as one account entry per part so every entry has one category. Sum of parts must equal the total (R13.3).
- Status transitions per R13.7; `set_status` accepts `posted` only (pending→posted); voiding uses `void_transaction`.
- Category depth: a category with `parent_id` must reference a root (no parent), and a category that has children cannot get a parent (R13.9, R13.10); the service checks in the same transaction, a trigger repeats the check (`parent_id <> id` is a `CHECK`). `in_allowance` is per category (child and parent independent); reports roll child totals into the parent; the allowance uses the entry's own category.
- Updates go through `Service.Update`. **Field policy:** a voided transaction accepts no change; if any entry is reconciled, `amount`, account and `date` are frozen while `description`, `payee`, `notes` and the entry `category` stay editable; amount edits only on single-entry expense or income (R13.13–R13.15b). Split parts: each part needs an existing category and a positive amount; several parts may share a category (R13.3, R13.3b).

## Tools

Each feature task adds its service method **and** its tool; D-T13 adds cross-cutting behavior. `reconcile` takes `mode` (`mark`, `unmark`, `assert`), `entry_ids` or `account`+`date`+`amount`.
Writes: `record_split`, `import_transactions`, `update_transaction`, `set_status`, `reconcile` (all idempotent by key or by being set-state operations; `record_split` and `import_transactions` require `idempotency_key`).
Reads: `search_transactions`, `spending_summary`, `changes_since`. For recovery (R15.10) the read tools also cover every change entity: `list_accounts`, `list_categories`, `search_transactions` (and a `transaction_id` lookup), `week_allowance` (adds `rules`), and `balances` (adds `assertions`); `import_batches` appear in `search_transactions` results by `import_batch_id`; the batch row is read over REST at `/v1/imports`, and over MCP `search_transactions` with `import_batch_id` returns the batch object (id, source, row_count, voided_at, `rev`) beside the rows, even when none match (R15.11). A transaction's `rev` is stamped on every entry change (R15.2b), so refetching a transaction and keeping the higher `rev` is sound. No destructive tool exists over MCP. `list_*` and `balances` outputs add fields only (R17.2); `search_transactions` is the paged, `concise`-by-default list. `response_format` applies to new list tools; the legacy `list_transactions` keeps its current behavior.
Row cap 100 (`remaining` and `hint` when cut). Guide resource `luka://guide`; prompts `weekly_check`, `month_close`.
Read-only enforcement stays in the shared registry filter: not listed **and** not callable (R17.13), for local `--write` and for `luka:read` tokens.

## HTTP API

- Mount `/v1` in `httpserver`; PAT middleware (R18.1–R18.6): `Authorization: Bearer luka_pat_<43 base64url>`; stored as SHA-256; `luka token create|revoke|list` (hashes never printed).
- **Status mapping:** `invalid_argument` 400; `missing_idempotency_key` 400; `invalid_cursor` 400; `unauthenticated` 401; `insufficient_scope` 403; `not_found` 404; `conflict` 409; `idempotency_conflict` 409; `precondition_failed` 412; `too_large` 413; `rate_limited` 429; `internal` 500; `timeout` 503.
- Every handler: body limit 1 MiB (`http.MaxBytesReader`), context deadline 10 s propagated to SQL (`ExecContext`), `Cache-Control: no-store`, no compression middleware, request id header `X-Request-Id`, token bucket per PAT hash (600/min, isolated per token), and a global bound of 60 failed or missing-token requests per minute: the token lookup (one indexed primary-key read, bounded by the 1 MiB body limit and the 10 s deadline) runs first; a request whose lookup fails is answered 429 once the bound is spent, while valid PATs are never blocked by it. Writes are one SQL transaction so a deadline leaves no partial write.
- **Idempotency (all creating POSTs):** the `Idempotency-Key` header is claimed by inserting an `idempotency_records` row in the **same SQL transaction** as the write (operation name, SHA-256 of the canonical body, final status and response JSON). Same key, operation and body → the stored response with 200 and no write, whatever happened to the resource since; same key with another operation or body → `idempotency_conflict`; a concurrent loser hits the primary-key violation, rolls back, re-reads the winner's row and returns it. For transaction POSTs the key is also written to `transactions.idempotency_key` (global per installation, shared with the tools). An import commit under a key that already succeeded returns the stored response without touching the consumed token. Retention: forever.
- **Cursors:** `base64url(json{k: last key, f: filter hash, w: watermark, m: HMAC})` signed with the session key. Lists order by a unique tuple (`(date, id)`, `(rev, id)`, `id`). A keyset read is not a snapshot: a row whose sort key changes between pages may repeat or be skipped (R18.10b, documented); clients needing exactness use `/changes`. **Change stream:** the first page fixes `watermark` = current revision; every page returns only changes with `rev <= watermark`, ordered `(rev, id)`, the cursor carries the last `(rev, id)` and the watermark, and `watermark` is returned as the value to pass as `since` next time (valid only once `next_cursor` is null). A revision's changes spanning pages are safe because the cursor orders by `(rev, id)` and the watermark does not move.
- **Routes:** `GET /v1/accounts`, `/accounts/{id}`, `/categories`, `/categories/{id}`, `/assertions`, `/assertions/{id}`, `/imports`, `/imports/{id}`, `/transactions?from&to&account&category&status&q&limit&cursor`, `/transactions/{id}`, `/balances`, `/allowance?date` (also lists the rule history under `rules`), `/changes?since&cursor`, `/summary?from&to`; `POST /v1/accounts` (201), `/categories` (201), `/transactions` (201; `kind` `expense|income|transfer|split`), `/transactions/{id}/void` (200), `/reconciliations` (201 for a new assertion, 200 for replace, mark, unmark and replay), `/imports` (preview 200 or commit 201 by `confirm_token`); `PATCH /v1/transactions/{id}` (200). Schemas are in `openapi.json`.
- Money: `{"amount":"35000.00","currency":"COP"}`; entry amounts are signed from the account's side.

## Failure matrix

| Situation | Result | Log (no values of notes, tokens or amounts) |
|---|---|---|
| Database busy (`SQLITE_BUSY` after 5 s) | 503 `timeout` / tool error `timeout`, retry hint | request id, op |
| Migration failure | process exits non-zero, database stays at version 3 | step name |
| Expired or used preview token | `precondition_failed` with reason | request id |
| Invalid import row | whole batch rejected, row index and field | request id, count |
| Unexpected error | 500 `internal` + request id | cause, request id |
| Panic | recovered, same as unexpected | stack, request id |

## Threat model (STRIDE; trust boundaries: client↔`/mcp`, client↔`/v1`, import text↔database, proxy↔process)

| Threat | Case | Control | Status |
|---|---|---|---|
| Spoofing | Stolen PAT or OAuth token | hashes at rest, expiry, revoke, separate audiences, never logged | planned tests R18.2, R18.3, R18.5, R18.5b, R18.6 |
| Tampering | Edit or void history through a bug or injected text | no deletes, change log, reconciled rows immutable, imports are data, bulk void not remote | planned tests R13.15, R15.*, R16.9, R16.9b |
| Repudiation | "I never recorded that" | `changes` with source and scope | planned test R15.7 |
| Information disclosure | Financial JSON cached or compressed over TLS; notes in logs; over-broad token | `no-store`, no compression, redacted log fields, read scope | planned tests R18.21, R18.21b, R15.7 |
| Denial of service | Large body, expensive search, token flood, long query | 1 MiB, 50-char search over bounded rows, 600/min, 10 s deadline, 500-row imports | planned tests R16.1, R18.18–R18.20b, R18.19c; behind a proxy the limiter keys on the PAT, not the IP |
| Elevation | Read token writes; MCP token used on REST | scope checks in one shared place; audience separation | planned tests R17.13, R17.13b, R18.4 |
| Prompt injection | Imported payee or notes tell the agent to act | text returned marked as data in tool descriptions; no tool executes text; writes still need the key and scope | partly verified: depends on client behavior, unverified |

## Testing

Tests are written first. Migration tests build a version-3 database by running the real `0001`–`0003` scripts and inserting synthetic rows,
migrate, and compare balances, totals and allowance weeks; a round trip export→migrate→import compares **every field of every exported table** (R12.10), the export of format 1 (R12.11) and the next write's revision (R12.12).
MCP protocol tests use the SDK client; the golden file lives in `internal/mcpserver/testdata`. API tests run against `httptest` with a real SQLite file.
The lint command is `golangci-lint run` as in CI.

## Export format 2

`manifest.json` gains `format: 2` (independent of `schema_version`), `revision` and `baseline` (restored on import so the next write is monotonic, R12.12), and the tables `import_batches`, `balance_assertions`, `changes` (ids preserved); OAuth, API tokens, preview tokens and idempotency records are never exported (R12.13). `luka import` reads format 1 (no `format` key) by treating missing new fields as defaults and
copying each transaction's category to its entries, as the migration does.
