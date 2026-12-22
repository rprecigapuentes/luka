# MVP tasks

`spec_status: approved` (owner, 2026-12-22). Write each task's tests first; a task ends when its tests pass.

| Task | Work | Criteria |
|---|---|---|
| T0 | Approve this spec (done 2026-12-22) | — |
| T1 | `internal/money` (done 2026-12-22; account-currency check of R1.7 moves to T2) | R1.6, R1.7, R1.9 |
| T2 | `internal/ledger`: balances, transfers, card payments, voids (done 2026-12-22) | R1.1–R1.5, R1.8, R2.2, R2.3 |
| T3 | `internal/store` (SQLite, migrations) and `internal/service` (validation, idempotency, source) (done 2026-12-22) | R2.1, R2.4, R5.3 |
| T4 | Weekly allowance (done 2026-12-22) | R1.10, R3.1–R3.4 |
| T5 | Tool registry and MCP server over stdio (done 2026-12-22; R4.5 pending the external conformance suite) | R4.1–R4.5 |
| T5b | Setup tools over MCP: `create_account`, `create_category`, `set_allowance` (write), `list_accounts`, `list_categories` (read). No schema change (done 2026-12-22) | R4.6–R4.10 |
| T6 | `luka export` and `luka import` (done 2026-12-22) | R5.1, R5.2 |
| T7 | Use it daily for two weeks from Claude; record what is missing | — |
