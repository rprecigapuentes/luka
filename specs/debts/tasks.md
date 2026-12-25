---
feature: debts
spec_status: approved
harness: null
---

# Debts: tasks

Each task is one PR: tests first (red), implementation, green, `auditor` in code mode via `route.py audit`, CI green, squash merge by `scripts/merge-pr.sh`. **Common DoD:** `gofmt -l .` empty, `go vet ./...`, `go test -race ./...`, lint clean in CI, no personal data, `TestNetWorth` untouched, legacy tool schema test green, export round trip green. A task needs the previous ones merged. These tasks run before the rest of the data-api phase (owner decision 2026-12-23); data-api D-T3 to D-T15 resume after DB-T7. Investments get their own spec after DB-T7.

| Task | Work | Criteria | Specific DoD | Result |
|---|---|---|---|---|
| DB-T1 | This spec, ADR 0005, benchmark §5; auditor spec mode PASS | process | Verdict in the overnight report | done (round 15 PASS, 3 minors) |
| DB-T2 | `internal/decimal` and `internal/debt`: rates, French schedules, state by replay of payments, with the independent vector generator | R20.1–R20.15b (including R20.1b, R20.8b, R20.8c, R20.8d, R20.10b, R20.10c), R21.14–R21.14d, R21.15b, R21.15c | Vectors `rates.json`, `french.json` committed with `gen.py`; no Go-computed expectations | done (code audit PASS pass 3) |
| DB-T3 | Migration 0008 and export format 4 with domain validation of imported rows | R19.1–R19.11, R25.1–R25.5 | Failure injection per phase; account kinds widened with rows kept, foreign keys restored on every exit; full-field round trip using rows inserted by test helpers | Done 2026-12-24 (PR #42): audit PASS (3 minors fixed: empty-string dates on import, stale comment, spec renumbering leftovers). Open: R19.11 says `invalid_argument` while the tool layer returns `invalid_input` (DB-T4's error shape maps it); import does not check service rules outside R25.4 (informal rate/installments, zero-amount events, seq 0, empty source or name, card-plan currency vs account); bills' `TestImportRejectsInvalidBills` is vacuous because `editTable` leaves `checksums.json` stale |
| DB-T4 | MCP registry foundation: annotations, `outputSchema`, structured content plus text, error shape, truncation helper, applied to all tools | R24.3, R24.5b, R24.5c, R24.5d, R24.6 and a unit test of the `Truncate` helper | Existing tool tests pass unchanged; legacy schema test green | Done 2026-12-24 (PR #43): audit PASS. Open: error results carry `structuredContent {error}` that does not validate against the tool's outputSchema (MCP clients that validate even `isError` results could object; R24.6 requires this shape; options: add an error branch to each schema or verify with a real client); `invalid_input` (tool layer) vs `invalid_argument` (HTTP, R19.11) must be stated in the spec; a not-found FieldError gets the generic invalid_input hint; `Truncate` returns nil for nil input and says "1 more rows"; amount description says "negative for a debt" on never-negative fields; annotations are hard-coded by tool name in `mcpserver.New`; `void_record` annotation untested until DB-T5; the R24.3 row cites `TestAnnotationsAllTools`, the test is `TestToolAnnotations` |
| DB-T5a | Debts service and tools, part 1: `record_debt` for loans, card plans and informal debts, schedule summary, idempotency | R21.1–R21.4b, R22.1–R22.5c (including R22.2b, R22.2c, R22.5b, R22.6b, R22.6c, R22.6e, R22.6f, R22.6h, R22.6i), R24.11 | Idempotency, conflict and concurrent-key tests | — |
| DB-T5b | `record_debt_payment`: payments, ledger interplay, installments paid | R21.5–R21.8, R21.8b, R21.11c, R21.12, R21.15, R21.15d, R21.15e, R21.16–R21.16d, R21.21–R21.21d, R21.22, R21.22b, R21.23, R20.16, R22.5d, R22.6, R22.6d, R22.6g, R22.6j, R22.6k | Atomicity test | — |
| DB-T5c | `void_record` for debt events and debts; purchase-void guard | R21.13–R21.13d, R21.17–R21.17c, R21.17e–R21.17h, R21.18, R21.18b, R21.19, R21.19b, R24.9, R24.10 | | — |
| DB-T6 | `debts_summary` | R23.1, R23.1b, R23.1d, R23.2, R23.2b, R23.2c (including R21.17d, R22.7, R22.7b), R24.7, R24.7b, R24.7c, R24.7d, R24.7e | Summary vectors from `french.json` | — |
| DB-T7 | Cross-cutting MCP checks (read-only denial, descriptions, count), docs, final gate: every criterion run and recorded, final auditor in code mode | R24.1, R24.2, R24.4–R24.5, R24.8, all except the deferred criteria in `deferred.md` and R22.2d, which waits for data-api D-T8 | Result column complete | — |
| DB-T8 | Deferred card (phase 9b): prepayments, `constant_principal`, `simulate_payoff` | criteria in [deferred.md](deferred.md), returned to `requirements.md` first; needs its own spec audit | No migration: the columns exist | not started |

## Overnight state

Kept in `docs/research/overnight-report-2026-12-23.md`. State: DB-T1 in progress; the spec is **draft**, last audit round 7 (0 blockers, 5 majors, all addressed in this text), round 8 pending until an auditor has quota.

- Renumbered 2026-12-24: bills (0005), the export token (0006) and backup acknowledgements (0007) landed first, so debts is migration `0008_debts.sql`, schema version 8, export format 4 (the store's migration procedure, FK-off for the accounts rebuild, must be generalized from version 4 to this version in DB-T3).
