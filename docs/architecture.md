# Architecture

Status: approved direction (2026-12-22); details change through the specs in [specs/](../specs/README.md).

## Decisions

| Decision | Choice | Why |
|---|---|---|
| Language | Go | One static binary, low memory, easy self-hosting, official MCP SDK, strong for APIs |
| Storage | SQLite, one file per installation | The data is a single file the owner controls; no server; continuous backup with Litestream |
| Users | One user per installation | Personal finance; a second person runs their own instance |
| License | AGPL-3.0 | Keeps hosted forks open |
| Agent frameworks | None (no LangGraph) | Luka's flows are short tool loops; a framework would add a second language and little value |
| Money | Decimal amounts as strings in every interface; integers of minor units or `numeric` text in storage; floats forbidden | Exactness |

## Layers

```text
   Claude / any MCP client        Luka web app (later)          Terminal
          │ MCP                       │ REST + SSE                 │
          ▼                           ▼                            ▼
 ┌──────────────────────────────── luka (one Go binary) ───────────────────────────────┐
 │  MCP adapter            REST adapter (OpenAPI 3.1)           CLI (incl. luka chat)  │
 │        │                        │                                   │               │
 │        │                ┌───────┴──────────── built-in agent ───────┘               │
 │        │                │   loop · provider port · confirmation gate · memory       │
 │        └────────────────┴──────────────┬────────────────────────────────────────────│
 │                              tool registry (one source of truth)                    │
 │                                         │                                           │
 │                              services (use cases)                                   │
 │                                         │                                           │
 │      pure domain: double-entry ledger, installments, M.V./E.A. rates,               │
 │      weekly allowance, projections, payoff plans                                    │
 │                                         │                                           │
 │                              storage port                                           │
 └─────────────────────────────────────────┼───────────────────────────────────────────┘
                                           ▼
                SQLite file ──► luka export (JSON per table) ──► owner's private repo
                     └──► Litestream (continuous backup)
```

- **Hexagonal.** The domain knows nothing about HTTP, MCP, SQL or LLMs. Adapters are thin.
- **One tool registry** for the agent-facing surface: every tool is defined once (name, description, input and output
  JSON Schema, risk level, handler) and the MCP server and the built-in agent expose that registry. The REST API is a
  thin adapter over the same services, with its own OpenAPI contract checked against them (ADR 0003).
- **Risk levels.** `read`, `write` (reversible: can be voided) and `destructive`. Writes carry an
  idempotency key and record their source (`mcp`, `rest`, `agent`, `cli`, `import`). Nothing is
  physically deleted; corrections are voids.
- **Short, structured answers.** Tools return totals already computed, so no agent ever adds numbers.

## MCP server

- Follows MCP revision 2026-07-28: stateless Streamable HTTP; stdio for local use.
- Read-only by default; write tools enabled by configuration; destructive tools require an explicit
  confirmation argument and show a preview first.
- Remote access from a phone uses OAuth 2.1 as the spec requires (later phase).
- **23 tools today** (budget 30), every one with annotations, an input schema and an `outputSchema`:

| Area | Reads | Writes |
|---|---|---|
| Ledger (12) | `balances`, `list_transactions`, `week_allowance`, `list_accounts`, `list_categories` | `create_account`, `create_category`, `record_expense`, `record_income`, `transfer`, `set_allowance`, `void_transaction` |
| Bills (7) | `upcoming_payments`, `commitments_summary`, `pending_confirmations` | `record_obligation`, `update_obligation`, `mark_obligation_paid`, `void_obligation_payment` |
| Debts (4) | `debts_summary` | `record_debt`, `record_debt_payment`, `void_record` |

  Debts cover French loans, card installment plans and informal debts (see
  [ADR 0005](adr/0005-debt-model.md)); upcoming installments also appear in `upcoming_payments` and
  `commitments_summary`. Backups are not a tool: `luka backup` runs outside MCP
  ([restore runbook](restore-from-backup.md)).

## Built-in agent

The owner can talk to Luka without an external client: `luka chat` in a terminal, and a chat panel
in the web app later.

| Piece | Design |
|---|---|
| Loop | A plain Go tool-use loop: send messages and the tool registry's schemas to the model, run the tools it calls, feed the results back, stop on a final answer or a step limit |
| Provider port | One interface. The first adapter is **Ollama** (owner's decision, 2026-12-22): a local model, no cost per message and no data leaving the machine. Later adapters: any OpenAI-compatible endpoint and Anthropic (official Go SDK), each with the owner's own key |
| Confirmation gate | `read` tools run directly. `write` tools stop and show a confirmation card ("Record expense COP 35,000 · Delivery · Nu card — confirm?"); the owner can allow auto-confirm per tool. `destructive` tools always ask |
| Money rule | The system prompt and the tool design force every figure through a tool; the agent never computes balances or projections itself |
| Memory | Conversations, messages and tool calls are stored in the same SQLite file and exported to JSON like everything else |
| Untrusted text | Descriptions from imported statements are data: tool results mark them as such, and no tool lets the agent act on instructions found in them |
| Cost control | Token usage is recorded per conversation; a daily spending cap stops the agent when reached |
| Streaming | Server-Sent Events from `luka serve` to the web app; plain streaming in the terminal |
| Observability | OpenTelemetry traces with the generative-AI semantic conventions, readable by any evaluator |

## Testing

| Layer | How | When |
|---|---|---|
| Domain | Unit and property-based tests | Every commit |
| REST | Contract tests against the OpenAPI document | Every commit |
| MCP protocol | Conformance tests and MCP Inspector | Every commit |
| Built-in agent | Tool-loop tests with recorded model responses (no network, no cost) | Every commit |
| Agent behavior | 20–50 real tasks ("log a COP 35,000 delivery", "how much is left this week?") with the expected end state, scored deterministically plus an LLM judge, run through both MCP and the built-in agent | Once per release, because it costs money |
| Secrets | `gitleaks` over the full history | Every commit |

## Data ownership

- `luka export` writes one JSON file per table, with a manifest and a schema version.
- `luka import` reads that export back, so an installation can be rebuilt from files alone.
- Test fixtures are synthetic. Real personal data never enters this repository.
