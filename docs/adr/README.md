# Architecture decision records

One file per decision that is costly to reverse. Format: context, decision, alternatives,
consequences. Status is `proposed` until the owner approves the spec that carries it.
Evidence for the data, API and MCP decisions: [benchmark](../research/benchmark-finance-apis.md).

| ADR | Decision | Status |
|---|---|---|
| [0001](0001-ledger-model.md) | Ledger model: category on the entry, status, reconciliation, foreign amounts | accepted (data-api spec) |
| [0002](0002-change-log-and-sync.md) | Revision counter and append-only change log | accepted (data-api spec) |
| [0003](0003-http-api.md) | REST/JSON API under `/v1` beside the MCP endpoint | accepted (data-api spec) |
| [0004](0004-mcp-tool-design.md) | MCP tool design: stable names, annotations, structured output, preview for bulk | accepted (data-api spec) |
| [0005](0005-debt-model.md) | Debt model: terms with rate convention, events, computed schedules | proposed |
| [0006](0006-investment-model.md) | Investment model: assets, lots, prices, activities, provenance | proposed |
| [0007](0007-bills-model.md) | Recurring obligations and bills: rules, derived occurrences, payment links | proposed |
