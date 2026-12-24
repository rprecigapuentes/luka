---
feature: bills
spec_status: approved
harness: null
---

# Bills: tasks

Each task is one PR: tests first (red), implementation, green, `auditor` in code mode via `route.py audit`, CI green, squash merge by `scripts/merge-pr.sh`. **Common DoD:** `gofmt -l .` empty, `go vet ./...` clean, `go test -race ./...` green, existing tests unchanged, no real personal data, results recorded in the Result column. Order: this phase before debts DB-T3.

| Task | Work | Criteria | Specific DoD | Result |
|---|---|---|---|---|
| BL-T1 | This spec, ADR 0007; auditor spec mode PASS | process | Verdict in the overnight report | done (round 8 PASS, claude-sonnet-5-5, 8 minors) |
| BL-T2 | `internal/bills`: occurrence generation, weekend shift, clamp, window limit, with the independent generator | R27.1–R27.14 | Vectors committed with `gen.py`; no Go-computed expectations | done (code audit PASS, claude-sonnet-5-5; open minors: add vectors with two steps for yearly n=12 and monthly n=60, return an error when `maxIterations` is hit, a sentinel window error for the service's `invalid_argument`, drop the dead de-duplication) |
| BL-T3 | Migration 0005 and export format 3 | R26.1–R26.9 (including R26.9c, R26.6b, R26.6c, R26.8b, R26.9b, R26.10), R32.1–R32.5 | Failure injection per phase; full-field round trip | done (code audit PASS, claude-sonnet-5-5) |
| BL-T4 | Service: obligations (record, update, idempotency, validation) | R28.1–R28.22 (including R28.20, R28.21, R28.22, R28.12b–R28.12e, R28.15b) | Idempotency, conflict and concurrent-key tests | done (code audit PASS, claude-sonnet-5-5; open minors for BL-T5: check the replay before validating so a later-day replay with default `starts_on` still returns the stored response; stale `amount_min`/`amount_max`/`category` after a kind switch; tests for R28.12c and R28.13 with payments) |
| BL-T5 | Service: `mark_obligation_paid`, skip, void payment, guards | R29.1–R29.14 (including R29.2e–R29.2i, R29.11b, R29.13, R29.14; R29.9b, R29.9c and R29.9d are recorded in data-api D-T8 and D-T5; including R29.8f–R29.8i) | Atomicity and double-mark tests | done (code audit PASS, claude-sonnet-5-5; R28.12e `TestPaidMonthCommitmentsStable` moves to BL-T6 with the views; minor: `Store.VoidTransaction` calls `rec.Void` twice) |
| BL-T6 | Views: `upcoming_payments`, `commitments_summary`, `DueSource` | R30.1–R30.9 (including R30.1f, R30.1g, R30.11, R30.4b, R30.7e, R30.2d, R30.3b, R30.3c, R30.5b, R30.6c–R30.6f) | Fake source in tests; clock injection | done (code audit PASS, claude-sonnet-5-5; minors: `ViewData` filters payments by due_date without an index on it alone, one bad stored rule fails the whole view) |
| BL-T7 | Seven MCP tools, `pending_confirmations`, server instructions, descriptions, read-only denial, count | R30.10–R30.10d, R31.1–R31.12 (including R31.3b, R31.5b) | Existing instructions text unchanged | done (code audit PASS, claude-sonnet-5-5; minor: in read-only mode the instructions still mention `mark_obligation_paid`, which is hidden there) |
| BL-T8 | `internal/reminder`: ntfy daily job, `reminder_state`, config, retry, fake-server tests; docs; final gate: every criterion run and recorded, final auditor in code mode | R33.1–R33.12 (including R33.2c, R33.4g, R33.4e, R33.4f, R33.2b, R33.4d, R33.7c–R33.7h, R33.8b, R33.8c), R26.10, R32.6, all except R29.9b, R29.9c, R29.9d | Result column complete; no test contacts a real ntfy | done: BL-T8 code audit PASS (claude-sonnet-5-5; minors: a URL with userinfo is accepted, a failed state save after a successful publish can resend). Bills phase complete: BL-T2 to BL-T8 merged; every R26-R33 criterion has a named passing test except R29.9b-R29.9d (data-api D-T8/D-T5) |

Required follow-ups in the debts spec, to be done as a mechanical text change at the start of DB-T3 (not yet made, and not reopening the debts audit): debts migration 0005 becomes 0006, schema version 5 becomes 6, export format 3 becomes 4; debts registers a `DueSource` returning every installment due in a window, paid or not, for non-voided loans and card plans open or closed (a task to add to debts DB-T6).

## State at 2026-12-23 evening

- BL-T1 done: spec approved (spec-mode auditor claude-sonnet-5-5, round 8 PASS; rounds 1-7 FAIL, addressed). Merged in PR 21. No code yet.
- Order decided by the owner: backup phase first (`specs/backup/`), then BL-T2 (occurrence generation with an independent `gen.py`, tests first), BL-T3 migration and so on; debts DB-T3 onward after bills. Debts DB-T2 is merged (PR 20).

## State at 2026-12-24 early (quota stop)

- Bills BL-T1 to BL-T8 done and merged (PRs 21, 24-29 and the BL-T8 PR). Open follow-ups: the minors listed in each Result cell; renumbering of the debts migration (0005 to 0006, version 6, export format 4) at the start of debts DB-T3; the `DueSource` for debts in DB-T6; R29.9b-R29.9d with data-api D-T8/D-T5; the backup phase's stale-copy line (BK-T8) now unblocked.
- Next: backup cards (BK-T2...), then debts DB-T3, then the investments spec. Implementers and auditors are Claude subagents (claude-sonnet-5-5), tests first.
