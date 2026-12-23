# Overnight report, 2026-12-23

Session started from the orchestrator on 2026-12-22 night; this report is at the point where both external implementers ran out of quota (codex until about 13:30 local, agy/Gemini for about 4 hours; agy/Claude for 5 days).

## Merged

| PR | What | Auditor |
|---|---|---|
| [#16](https://github.com/rprecigapuentes/luka/pull/16) | Benchmark of finance APIs, data models and MCP servers; ADRs 0001–0004 | n/a (docs) |
| [#17](https://github.com/rprecigapuentes/luka/pull/17) | Spec `data-api` (phase 8): schema v4, splits, pending, reconciliation, change log, import, `/v1` API, MCP redesign | spec mode: FAIL ×6 (rounds 1–6, each fixed), **PASS** round 7 |
| [#18](https://github.com/rprecigapuentes/luka/pull/18) | D-T2: migration 0004 (schema version 4), category on entries, export format 2 with format-1 import | code mode: FAIL ×3 (importer validation regressions, each fixed with a test), **PASS** round 4 |

## Open

- **Debts spec (phase 9)** and benchmark §5 (debts and investments), ADR 0005 and 0006: branch `spec-debts-investments`, PR opened as a draft, **not approved**. Auditor spec mode, eight rounds: 18+13 findings on the combined debts+investments draft (so investments were split out), then 11, 9, 5, 5, 8, 7 findings on the debts-only spec, all fixed; round 8 could not run (quota). Last known verdict: FAIL with 0 blockers and 5 majors (round 7), all five addressed in the current text, not re-audited.
- Investments spec (phase 10): not started; the 13 investment findings are in the shared notes folder (`investments-audit-findings-round2.md`), the earlier combined draft is kept in the session scratchpad only.

## Decisions taken for the owner

- Debts and investments were split into two specs; debts first.
- Schedule kinds limited to `french` and `constant_principal` (no interest-only or bullet loans).
- Debt payments are recorded as an existing `transfer` (principal) plus one `expense` (interest, insurance, fees); informal debts move accounts as transfers to a shared `receivable` or `payable` account (owner decision 2026-12-23; net worth and allowance unchanged).
- Personal access tokens for `/v1` (OAuth tokens keep the `/mcp` audience).
- Tool budget raised from 20 to 30.
- Only the latest event of a debt can be voided (`void_record`).

## Open questions for the owner

See the lists at the end of `specs/data-api/requirements.md` (merge `record_*` tools, pending and net worth, pending and allowance, PAT for scripts) and `specs/debts/requirements.md` (card minimum payment, undo scope). Investments will add: net worth with market value, investment account balance meaning, CDT withholding source.

## Next card

1. When an auditor has quota (codex about 13:30 local; check `route.py audit`), run round 8 on `specs/debts/` with the saved brief `side-session-notes/.../brief-spec-audit-debts.json`:
   `python3 ~/github/automindai-co/65-ai-orchestrator/scripts/agent-run.py codex --repo <worktree> --brief-file <that file>` (agy with `--model gemini-4-carbon-high` needs the skill summary already in the brief).
2. On PASS: set `spec_status: approved` in `specs/debts/*.md`, merge the PR, then implement DB-T2 (pure `internal/debt`, vectors from an independent Python `decimal` script).
3. Then DB-T3 to DB-T7, then the investments spec, then resume data-api D-T3 onward.

## Notes on process

- Implementers: codex (gpt-6.1-sol) did D-T2 and most audits; agy/Claude was exhausted from the first call.
- Skills used or consulted: anthropic-skills deep-research was not invoked as a skill (research ran as four parallel sonnet subagents with official sources only); no skills were installed.
- Money in tests uses synthetic data only; `TestNetWorth` was not touched.

## Update 2026-12-23 evening

Debts spec approved: spec-mode auditor PASS in round 15 (0 blockers, 0 majors, 3 minors; two fixed, atomic-criterion splitting left). Scope cut to french loans, card plans, informal debts as transfers to shared receivable/payable accounts, and queries; prepayments, constant_principal and simulate_payoff are deferred to DB-T8 (`specs/debts/deferred.md`).

## Update 2026-12-23, late evening

Merged: PR 20 (debts DB-T2, code audit PASS pass 3), PR 21 (bills spec, approved), PR 22 (backup spec, approved). Auditors: codex and Gemini ran out of quota; from the afternoon the spec audits were run by `claude-sonnet-5-5` in fresh context (bills round 8 PASS, backup round 4 PASS). Stopped at 89 % of the 5-hour Claude window. Next: backup BK-T2 onward, then bills BL-T2, then debts DB-T3. Open questions are at the end of each requirements file; new ones: encryption of the backup copies (age), a PC off for weeks, the tool budget (31 of 30 once data-api's tools land), national holidays, other reminder channels.
