# Specs

Every module is specified before it is built: requirements as EARS criteria (each one a test),
a design, and tasks. A spec moves from `draft` to `approved` before its code starts.

| Phase | Spec | Status |
|---|---|---|
| 1. MVP: daily money through MCP | [mvp/](mvp/requirements.md) | approved |
| 2. Built-in agent (`luka chat`) | — | not started |
| 3. Debts with rates and payoff plans | — | not started |
| 4. Statement import (Colombian banks, PDF) | — | not started |
| 5. Web app with chat | — | not started |
| 6. Investments and portfolios | — | not started |
| 7. Remote MCP with OAuth | [remote/](remote/requirements.md) | approved |
| 9. Debts: french loans, card plans, informal debts, queries (before the rest of phase 8; prepayments, constant_principal and simulation deferred to 9b) | [debts/](debts/requirements.md) | implemented, gate recorded 2026-12-25, final code audit PASS (deploy: PASS with conditions, see the report `audit-debts-final-sonnet.md`) |
| 10. Bills and recurring obligations (owner priority 2026-12-23: stop paying late fees; before the rest of debts) | [bills/](bills/requirements.md) | approved |
| 12. Personal backup of the database onto the owner's PCs (before bills BL-T2) | [backup/](backup/requirements.md) | approved |
| 11. Investments (after debts; ADR 0006 and benchmark §5 drafted, spec not started) | — | not started |
| 8. Data model, HTTP API and MCP redesign | [data-api/](data-api/requirements.md) | approved (auditor spec mode PASS, 2026-12-23; owner questions open, defaults in force) |

The order can change; each phase starts only when the previous one is in daily use.
