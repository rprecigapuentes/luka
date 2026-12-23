# 0003. HTTP API

Status: proposed.

## Context
The architecture lists REST next to MCP, and the web app needs it, but only MCP exists. Every
benchmarked app offers a documented HTTP API. Luka already has an OAuth 2.1 server and bearer tokens
with `luka:read` and `luka:write` scopes.

## Decision
`luka serve` adds `/v1` resources (accounts, categories, transactions, balances, allowance,
changes) on the same service layer, authenticated by the same tokens and scopes. Rules: opaque
cursor pagination; `changed_since`; `Idempotency-Key` header and `external_id`; problem-style error
bodies with a stable `code` and the offending `field`; money as `{amount, currency}` strings;
entry amounts signed from the account's point of view; additive changes only within `/v1`; an
OpenAPI 3.1 document served and used in contract tests.

## Alternatives
- MCP only. Rejected: the web app and scripts would need an MCP client.
- GraphQL. Rejected: one owner, simple resources, tooling cost.
- Generate REST from the tool registry (RPC style). Rejected as the public contract; tools are
  agent-shaped, resources are client-shaped. Both call the same services.

## Consequences
A second adapter to test. Tokens issued for `/mcp` have audience `<url>/mcp`; the API needs its own
audience or a documented shared one (decided in the design).
