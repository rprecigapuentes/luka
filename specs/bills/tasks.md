---
feature: bills
spec_status: draft
harness: null
---

# Bills: tasks

Each task is one PR: tests first (red), implementation, green, `auditor` in code mode via `route.py audit`, CI green, squash merge by `scripts/merge-pr.sh`. **Common DoD:** `gofmt -l .` empty, `go vet ./...` clean, `go test -race ./...` green, existing tests unchanged, no real personal data, results recorded in the Result column. Order: this phase before debts DB-T3.

| Task | Work | Criteria | Specific DoD | Result |
|---|---|---|---|---|
| BL-T1 | This spec, ADR 0007; auditor spec mode PASS | process | Verdict in the overnight report | in progress |
| BL-T2 | `internal/bills`: occurrence generation, weekend shift, clamp, window limit, with the independent generator | R27.1–R27.10 | Vectors committed with `gen.py`; no Go-computed expectations | — |
| BL-T3 | Migration 0005 and export format 3 | R26.1–R26.9 (including R26.6b, R26.6c), R32.1–R32.5 | Failure injection per phase; full-field round trip | — |
| BL-T4 | Service: obligations (record, update, idempotency, validation) | R28.1–R28.18 (including R28.12b, R28.12c, R28.15b) | Idempotency, conflict and concurrent-key tests | — |
| BL-T5 | Service: `mark_obligation_paid`, skip, void payment, guards | R29.1–R29.10 (R29.9b and R29.9c are recorded in data-api D-T8 and D-T5; including R29.8f–R29.8h) | Atomicity and double-mark tests | — |
| BL-T6 | Views: `upcoming_payments`, `commitments_summary`, `DueSource` | R30.1–R30.9 (including R30.3b, R30.3c, R30.6c, R30.6d) | Fake source in tests; clock injection | — |
| BL-T7 | Six MCP tools, descriptions, read-only denial, count, docs; final gate: every criterion run and recorded, final auditor in code mode | R31.1–R31.9 (including R31.3b), all except R29.9b and R29.9c | Result column complete | — |

Known follow-up in the debts spec (done at the start of DB-T3, mechanical text change): debts migration 0005 becomes 0006, schema version 5 becomes 6, export format 3 becomes 4; debts registers a `DueSource` for its unpaid installments (a task added to debts DB-T6).
