---
feature: debts
spec_status: draft
harness: null
---

# Debts: tasks

Each task is one PR: tests first (red), implementation, green, `auditor` in code mode via `route.py audit`, CI green, squash merge by `scripts/merge-pr.sh`. **Common DoD:** `gofmt -l .` empty, `go vet ./...`, `go test -race ./...`, lint clean in CI, no personal data, `TestNetWorth` untouched, legacy tool schema test green, export round trip green. A task needs the previous ones merged. These tasks run before the rest of the data-api phase (owner decision 2026-12-23); data-api D-T3 to D-T15 resume after DB-T7. Investments get their own spec after DB-T7.

| Task | Work | Criteria | Specific DoD | Result |
|---|---|---|---|---|
| DB-T1 | This spec, ADR 0005, benchmark §5; auditor spec mode PASS | process | Verdict in the overnight report | in progress |
| DB-T2 | `internal/decimal` and `internal/debt`: rates, schedules, state by replay, prepayment effects, with the independent vector generator | R20.1–R20.12, R21.9, R21.9b, R21.10, R21.14–R21.14d | Vectors committed with `gen.py`; no Go-computed expectations | — |
| DB-T3 | Migration 0005 and export format 3 with domain validation of imported rows | R19.1–R19.6, R25.1–R25.5 | Failure injection per phase; full-field round trip using rows inserted by test helpers | — |
| DB-T4 | MCP registry foundation: annotations, `outputSchema`, structured content plus text, error shape, truncation helper, applied to all tools | R24.3, R24.5b, R24.5c, R24.6, R24.7, R24.7b | Existing tool tests pass unchanged; legacy schema test green | — |
| DB-T5 | Debts service and tools: `record_debt`, `record_debt_payment`, prepayments, card plans, informal debts, ledger interplay, `void_record` | R21.1–R21.8, R21.11–R21.13d, R21.15–R21.18b, R22.1–R22.7b, R24.9, R24.10 | Idempotency, conflict and concurrent-key tests | — |
| DB-T6 | `debts_summary`, `simulate_payoff`, strategies | R23.1–R23.7, R24.7c | Reference vectors for payoff | — |
| DB-T7 | Cross-cutting MCP checks (read-only denial, descriptions, count), docs, final gate: every criterion run and recorded, final auditor in code mode | R24.1, R24.2, R24.4–R24.5, R24.8, all | Result column complete | — |

## Overnight state

Kept in `docs/research/overnight-report-2026-12-23.md`.
