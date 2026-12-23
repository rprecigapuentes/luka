# 0003. HTTP API

Status: accepted with the data-api spec (auditor PASS 2026-12-23); owner questions open.

## Context
The architecture lists REST next to MCP, and the web app needs it, but only MCP exists. Every
benchmarked app offers a documented HTTP API. Luka already has an OAuth 2.1 server and bearer tokens
with `luka:read` and `luka:write` scopes.

## Decision
`luka serve` adds `/v1` resources (accounts, categories, transactions, balances, allowance,
changes) on the same service layer, authenticated by **personal access tokens** (`luka token create`, hash stored, scope read or write, expiry, revocable). OAuth tokens for `/mcp` are not accepted on `/v1` and the reverse, which keeps the audience rule of the remote spec (R9.7) and the phone connector untouched. Rules: opaque
cursor pagination; `since` (change stream); `Idempotency-Key` header and `external_id`; problem-style error
bodies with a stable `code` and the offending `field`; money as `{amount, currency}` strings;
entry amounts signed from the account's point of view; additive changes only within `/v1`; an
OpenAPI 3.1 document served and used in contract tests.

## Alternatives
- MCP only. Rejected: the web app and scripts would need an MCP client.
- GraphQL. Rejected: one owner, simple resources, tooling cost.
- Generate REST from the tool registry (RPC style). Rejected as the public contract (also: the benchmark table originally said "generated"; the OpenAPI document is hand-written, embedded and drift-tested). Tools are
  agent-shaped, resources are client-shaped. Both call the same services.

## Consequences
A second adapter to test, plus a token store. The architecture's "one registry for all adapters" narrows to: the registry serves MCP and the agent; REST shares the services. Limits (body, deadline, rate), `no-store` and no compression are part of the contract.
