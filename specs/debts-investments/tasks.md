---
feature: debts-investments
spec_status: draft
harness: null
---

# Debts and investments: tasks

Each task is one PR: tests first (red), implementation, green, `auditor` in code mode via `route.py audit`, CI green, squash merge by `scripts/merge-pr.sh`. **Common DoD:** `gofmt -l .` empty, `go vet ./...`, `go test -race ./...`, `golangci-lint` clean in CI, no personal data, `TestNetWorth` untouched, legacy tool schema test green, export round trip green. A task needs the previous ones merged. These tasks run before the rest of the data-api phase (owner decision 2026-12-23); data-api tasks D-T3 to D-T15 resume after DI-T10.

| Task | Work | Criteria | Specific DoD | Result |
|---|---|---|---|---|
| DI-T1 | This spec, ADRs 0005 and 0006, benchmark §5; auditor spec mode PASS | process | Verdict in the overnight report | in progress |
| DI-T2 | `internal/decimal` and `internal/debt`: rates, schedules, installments paid, prepayment effects, with the independent vector generator | R20.1–R20.12, R21.9, R21.10, R21.14–R21.14d | Vectors committed with `gen.py`; no Go-computed expectations | — |
| DI-T3 | Migration 0005 (new tables, accounts rebuild), export format 3 for the new tables with domain validation of imported rows | R19.1–R19.7, R29.1–R29.5 | Failure injection per phase; full-field round trip using rows inserted by test helpers | — |
| DI-T4 | MCP registry foundation: annotations, `outputSchema`, structured content plus text, error shape, truncation helper, applied to all tools | R28.2b, R28.5b, R28.5c, R28.6, R28.7, R28.7b | Existing tool tests pass unchanged; legacy schema test green | — |
| DI-T5 | Debts service and tools: `record_debt`, `record_debt_payment`, prepayments, card plans, informal debts, ledger interplay, `void_record` for debt events | R21.1–R21.8, R21.11–R21.13d, R21.15, R22.1–R22.7b | Idempotency, conflict and concurrent-key tests | — |
| DI-T6 | `debts_summary`, `simulate_payoff`, strategies | R23.1–R23.7 | Reference vectors for payoff | — |
| DI-T7 | `internal/invest` lots, FIFO, specific lots, splits, valuation, CDT; assets, terms, documents metadata | R24.1–R24.9, R25.12–R25.13b, R26.3, R26.4, R26.6, R26.7, R26.7b | | — |
| DI-T8 | Activities service and tool: buys, sells, income, fees, deposits, transfers, cash movements, `void_record` for activities | R25.1–R25.11, R25.14–R25.16 | | — |
| DI-T9 | Prices and `set_price`; XIRR, TWR; `portfolio` tool with allocation and base totals | R26.1, R26.2, R26.2b, R26.5, R27.1–R27.11 | Vectors for XIRR and TWR | — |
| DI-T10 | Cross-cutting MCP checks for these tools (read-only denial, descriptions, count, golden file), docs, final gate: every criterion run and recorded, final auditor in code mode | R28.1–R28.4, R28.5, R28.7c, R28.8, R28.9, all | Result column complete | — |

## Overnight state

Kept in `docs/research/overnight-report-2026-12-23.md`.
