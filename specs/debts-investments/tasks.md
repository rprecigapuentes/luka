---
feature: debts-investments
spec_status: draft
harness: null
---

# Debts and investments: tasks

Each task is one PR: tests first (red), implementation, green, `auditor` in code mode via `route.py audit`, CI green, squash merge by `scripts/merge-pr.sh`. **Common DoD:** `gofmt -l .` empty, `go vet ./...`, `go test -race ./...`, `golangci-lint` clean in CI, no personal data, `TestNetWorth` untouched, legacy tool schema test green, export round trip green. A task needs the previous ones merged. These tasks run before the rest of the data-api phase (owner decision 2026-12-23); data-api tasks D-T3 to D-T15 resume after DI-T9.

| Task | Work | Criteria | Specific DoD | Result |
|---|---|---|---|---|
| DI-T1 | This spec, ADRs 0005 and 0006, benchmark §5; auditor spec mode PASS | process | Verdict in the overnight report | in progress |
| DI-T2 | `internal/decimal` and `internal/debt` rates and schedules with the independent vector generator | R20.1–R20.12 | Vectors committed with `gen.py`; no Go-computed expectations | — |
| DI-T3 | Migration 0005 (all tables, accounts rebuild) and export format 3 for the new tables, with domain validation of imported rows | R19.1–R19.7, R29.1–R29.5 (round trip uses rows inserted by test helpers until the services land) | Failure injection per phase; full-field round trip | — |
| DI-T4 | Debts service and tools: `record_debt`, `record_debt_payment`, prepayments, card plans, informal debts, ledger interplay | R21.1–R21.15, R22.1–R22.7 | Idempotency and conflict tests | — |
| DI-T5 | `debts_summary`, `simulate_payoff`, strategies | R23.1–R23.7 | Reference vectors for payoff | — |
| DI-T6 | `internal/invest` lots, FIFO, specific lots, splits, valuation, CDT; assets, terms, documents metadata | R24.1–R24.9, R25.12, R25.13, R26.3, R26.4, R26.6 | | — |
| DI-T7 | Activities service and tool, cash transfers, transfers between accounts, void | R25.1–R25.11, R25.14, R25.15 | | — |
| DI-T8 | Prices and `set_price`; XIRR, TWR; `portfolio` tool with allocation and multi-currency | R26.1, R26.2, R26.5, R27.1–R27.11 | Vectors for XIRR and TWR | — |
| DI-T9 | MCP cross-cutting for these tools: read-only denial, schemas, errors, truncation, budget; docs; final gate with every criterion run and recorded, final auditor in code mode | R28.1–R28.8, all | Result column complete | — |

## Overnight state

Kept in `docs/research/overnight-report-2026-12-23.md`.
