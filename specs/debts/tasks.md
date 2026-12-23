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
| DB-T2 | `internal/decimal` and `internal/debt`: rates, schedules, state by replay, prepayment effects, with the independent vector generator | R20.1–R20.15b (including R20.1b, R20.8b, R20.8c, R20.8d, R20.10b, R20.10c), R21.9, R21.9b, R21.9c, R21.9d, R21.9e, R21.9f, R21.10, R21.10b, R21.14–R21.14d | Vectors committed with `gen.py`; no Go-computed expectations | — |
| DB-T3 | Migration 0005 and export format 3 with domain validation of imported rows | R19.1–R19.11, R25.1–R25.5 | Failure injection per phase; account kinds widened with rows kept, foreign keys restored on every exit; full-field round trip using rows inserted by test helpers | — |
| DB-T4 | MCP registry foundation: annotations, `outputSchema`, structured content plus text, error shape, truncation helper, applied to all tools | R24.3, R24.5b, R24.5c, R24.5d, R24.6 and a unit test of the `Truncate` helper | Existing tool tests pass unchanged; legacy schema test green | — |
| DB-T5a | Debts service and tools, part 1: `record_debt` for loans, card plans and informal debts, schedule summary, idempotency | R21.1–R21.4b, R22.1–R22.5c (including R22.2b, R22.2c, R22.5b, R22.6b, R22.6c, R22.6e, R22.6f, R22.6h, R22.6i), R24.11 | Idempotency, conflict and concurrent-key tests | — |
| DB-T5b | `record_debt_payment`: payments, prepayments, ledger interplay, installments paid | R21.5–R21.12 (including R21.8b, R21.11b), R21.15, R21.16–R21.16d, R21.20b, R21.21–R21.21d, R21.22, R21.22b, R21.23, R20.16, R22.5d, R22.6, R22.6d, R22.6g, R22.6j, R22.6k | Atomicity test | — |
| DB-T5c | `void_record` for debt events and debts; purchase-void guard | R21.13–R21.13d, R21.17–R21.17c, R21.17e–R21.17h, R21.18, R21.18b, R21.19, R21.19b, R24.9, R24.10 | | — |
| DB-T6 | `debts_summary`, `simulate_payoff`, strategies | R23.1–R23.7, R23.3c (including R21.17d, R22.7, R22.7b, R23.1b–R23.1e, R23.2b, R23.2c, R23.3b, R23.4b, R23.6b–R23.6h), R24.7, R24.7b, R24.7c, R24.7d | Reference vectors for payoff | — |
| DB-T7 | Cross-cutting MCP checks (read-only denial, descriptions, count), docs, final gate: every criterion run and recorded, final auditor in code mode | R24.1, R24.2, R24.4–R24.5, R24.8, all except R22.2d, which waits for data-api D-T8 | Result column complete | — |

## Overnight state

Kept in `docs/research/overnight-report-2026-12-23.md`. State: DB-T1 in progress; the spec is **draft**, last audit round 7 (0 blockers, 5 majors, all addressed in this text), round 8 pending until an auditor has quota.
