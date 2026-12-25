# Luka

**Agent-first personal finance.** Track spending, income, debts and investments by talking to an
AI agent — through MCP from Claude or any MCP client, or through Luka's own built-in chat — while
your data stays in a single file you own.

> *Luka* comes from *lucas*, Colombian slang for thousands of pesos.

**Status:** in development, no release yet. Implemented: the ledger and allowance, bills and recurring obligations, personal backup, and debts (French loans, card installment plans, informal debts). 23 MCP tools. See [specs/](specs/README.md).

## Why

Existing open-source finance apps (Actual, Firefly III, Ghostfolio, Wealthfolio, Sure) were built
for people clicking screens; their MCP servers are community wrappers around APIs designed for
humans. None of them handles spending, debts and investments in one place, and none understands
how money works in Colombia: card purchases split into installments (*cuotas*), monthly and
effective annual rates, the 4×1000 tax, minimum versus total payment.

Luka is built the other way around:

1. **The agent is the primary user.** The API and MCP server are the product; screens come later.
2. **Your data is yours.** One SQLite file you control, exportable in full to JSON at any time.
3. **Money is computed by tested code, never by a model.** Balances, interest, installments and
   projections are pure functions with tests; the agent only asks and explains.
4. **Easy to self-host.** One Go binary or one Docker image.
5. **Grow in small steps.** Each module gets its own spec and tests before code.

## Interfaces

| Interface | Command | For |
|---|---|---|
| MCP over stdio | `luka mcp` | Claude Desktop, Claude Code, any local MCP client |
| MCP and REST over HTTP | `luka serve` | Remote agents, the future web app |
| Built-in agent | `luka chat`, and a chat in the web app | Talking to your finances without an external client |
| Export and import | `luka export`, `luka import` | One JSON file per table, ready for Git or your own analysis |
| Backup | `luka backup` | Pull dated copies of the database onto your own PC ([restore runbook](docs/restore-from-backup.md)) |

## Architecture

See [docs/architecture.md](docs/architecture.md).

## License

[AGPL-3.0](LICENSE). If you run a modified Luka as a service for others, you must publish your
changes.
