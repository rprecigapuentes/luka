---
feature: data-api
spec_status: approved
harness: null
---

# Data, API and MCP redesign: tasks

Each task is one PR: tests first (red), implementation, green, `auditor` in code mode via `route.py audit`, CI green, squash merge by
`scripts/merge-pr.sh`. **Common DoD:** `gofmt -l .` empty, `go vet ./...`, `go test -race ./...`, `golangci-lint run`, `gitleaks` clean; no personal data;
`TestNetWorth` untouched; legacy tool schema test (R17.1) green; migration test from the synthetic version-3 fixture green; results recorded
in the criteria table. Order is the dependency order; a task needs the previous ones merged.

| Task | Work | Criteria | Specific DoD | Result |
|---|---|---|---|---|
| D-T1 | Benchmark, ADRs, this spec; auditor spec mode PASS without blocker or major | process | Verdict recorded in `docs/research/overnight-report-2026-12-23.md` | done 2026-12-23 (PASS on the 7th round) |
| D-T2 | Migration 0004 with the rebuild procedure, version-3 fixture, failure injection, **export format 2** reading format 1 | R12.1–R12.13 | Full-field round trip (R12.10); the legacy tool schema file `tools-v1.json` and `legacy-calls.json` committed from the unchanged build | — |
| D-T3 | Domain and service: category on entry, `record_split` tool, status, `pending` and `available`, allowance counts pending, transitions | R13.1–R13.8, R17.15 | Existing service tests pass unchanged | — |
| D-T4 | Revision counter, change log, `changes_since` service and tool | R15.1–R15.11 | Rollback test | — |
| D-T5 | `update_transaction`, `set_status`, payee, notes, field limits, foreign fields | R13.11–R13.17 | Edits to transactions linked to a debt event, an informal debt origination, a non-voided card plan or a non-voided bill payment (bills R29.9c) are rejected with `precondition_failed` (debts R21.13b, R21.18) | — |
| D-T6 | Category tree; `search_transactions` | R13.9, R13.10, R13.18, R13.19 | Search bounded by index (query plan test) | — |
| D-T7 | Reconciliation: `reconcile` tool, assertions in `balances` | R14.1–R14.5 | | — |
| D-T8 | `import_transactions` preview and commit, token storage, duplicates, `luka void-batch` | R16.1–R16.9 | Concurrent token test with `-race`; void-batch applies the same linked-purchase guard as `void_transaction` (debts R22.2d, bills R29.9b) | — |
| D-T9 | `spending_summary` | R16.10, R16.11 | | — |
| D-T10 | MCP cross-cutting: annotations, `outputSchema`, structured content, concise and detailed, truncation notice, error shape, tool budget, golden file, resource and prompts, read-only denial | R17.1–R17.14 | `tools-golden.json` committed | — |
| D-T11 | PATs (`luka token`), `/v1` middleware, limits, headers, problem errors, scopes | R18.1–R18.6, R18.15–R18.21b, R18.19b, R18.19c | | — |
| D-T12 | `/v1` reads, cursors, pagination stability | R18.7, R18.9–R18.11, R18.10b | | — |
| D-T13 | `/v1` writes, idempotency, imports over REST | R18.8, R18.12–R18.14, R18.12b | | — |
| D-T14 | OpenAPI document, contract tests, REST≡MCP equivalence | R18.22–R18.24, R18.23b | | — |
| D-T15 | Docs (README, architecture); final gate: every criterion's test run and recorded, final auditor in code mode over the whole phase, owner answers recorded. Dropping `transactions.category_id` is deferred to a later phase | all | Result column complete | — |

## Overnight state

Kept in `docs/research/overnight-report-2026-12-23.md`. State: D-T1 and D-T2 done (PR #17, #18). D-T3 onward paused by the owner's decision to do debts first (specs/debts).
