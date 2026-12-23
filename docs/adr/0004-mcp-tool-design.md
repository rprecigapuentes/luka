# 0004. MCP tool design

Status: accepted with the data-api spec (auditor PASS 2026-12-23); owner questions open.

## Context
The 12 tools work and are used daily. They lack annotations (clients assume worst-case), structured
output, search, edits, splits, reconciliation, paging and a safe way to import in bulk. The largest
finance MCP servers mirror REST with 65 to 76 tools; the tidiest are task-oriented with read-only
defaults and row caps.

## Decision
Keep every current tool name and input. Add annotations, `outputSchema` with `structuredContent`,
`response_format` (`concise` default), row caps with full-set totals and a truncation notice, and
actionable `isError` results. Add about eight task-oriented tools (stay at 20 or fewer; amended 2026-12-23 to 30 for the debts and investments tools, specs/debts R24.8). Bulk and
import writes use preview then commit with a single-use token that expires in minutes; single writes
stay one call because a void undoes them. Add one guide resource and two prompts as optional extras.

## Alternatives
- One tool per endpoint. Rejected (tool selection, no safety story).
- Meta-tools (list, schema, execute). Rejected: hides schemas from the client.
- Rename to a smaller set (`record_transaction`). Deferred: product decision for the owner.

## Consequences
Tool descriptions and schemas become a tested artifact (golden file). Clients that ignore
`structuredContent` still get the text copy.
