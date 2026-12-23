# 0002. Revision counter and change log

Status: accepted with the data-api spec (auditor PASS 2026-12-23); owner questions open.

## Context
There is no way to ask what changed. YNAB's `server_knowledge` and Plaid's sync cursor give clients
exact incremental sync; time filters lose same-second updates and depend on clocks. Luka also wants
an audit trail and undo for agent writes (Wealthfolio keeps an MCP audit log).

## Decision
A single-row `schema_meta`-style counter `revision`, incremented in the same SQL transaction as each
write. Every mutable row carries `rev` (the revision of its last change). An append-only `changes`
table records revision, entity, entity id, action, source, actor scope and a JSON before/after.
`since=<revision>` on `/changes` returns what changed. Nothing is deleted, so "removed" means voided or
archived.

## Alternatives
- `updated_at` filters only. Rejected for the reasons above.
- Event sourcing as the source of truth. Rejected: large rewrite; the log is derived data, not truth.
- Triggers writing the log. Considered; chosen only if the service layer cannot be the single writer.

## Consequences
One extra write per change; the log grows without bound but is small (single owner). It is part of
`luka export`. It enables delta sync (API), `changes_since` (MCP) and later undo.
