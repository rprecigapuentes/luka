# MVP design

`spec_status: approved` (owner, 2026-12-22). The overall architecture is in [docs/architecture.md](../../docs/architecture.md).

## Packages

| Package | Responsibility |
|---|---|
| `cmd/luka` | Entry point and subcommands (`mcp`, `export`, `import`, `version`) |
| `internal/money` | `Amount` (decimal, currency), parsing, arithmetic, formatting; no floats |
| `internal/ledger` | Pure domain: accounts, transactions, entries, balances, allowance weeks |
| `internal/service` | Use cases; validation; idempotency; the only callers of storage |
| `internal/store` | Storage port and the SQLite adapter (pure-Go driver, migrations embedded) |
| `internal/tools` | The tool registry: name, description, JSON Schemas, risk level, handler |
| `internal/mcpserver` | Exposes the registry through the official MCP Go SDK |
| `internal/export` | JSON export and import |

## Data model

| Table | Main fields |
|---|---|
| `accounts` | id, name, kind (`savings`, `cash`, `credit_card`, `loan`), currency, opening balance, opening date, archived_at |
| `categories` | id, name, in_allowance (bool), archived_at |
| `transactions` | id, date, kind (`expense`, `income`, `transfer`), description, category_id, idempotency_key (unique), source, voided_at, void_reason, created_at |
| `entries` | id, transaction_id, account_id, amount (signed, minor units as integer), currency |
| `allowance_rules` | id, amount, currency, week_start_day, starts_on, ends_on |
| `schema_meta` | version |

Opening balances live on the account, not in a transaction, so they never count as income or
expense. A transfer's entries sum to zero; an expense has one negative entry and an income one
positive entry, balanced against implicit income and expense accounts. A credit card or loan account holds a negative
balance when money is owed. Net worth is the sum of all account balances.

Amounts are stored as integer minor units (cents) in COP, USD and EUR, and travel as decimal
strings (`"35000.00"`) in every interface.

## Tools

| Tool | Risk | Input | Output |
|---|---|---|---|
| `record_expense` | write | amount, account, category, description, date?, idempotency_key | transaction, new account balance, allowance left |
| `record_income` | write | amount, account, description, date?, idempotency_key | transaction, new balance |
| `transfer` | write | amount, from, to, date?, idempotency_key | transaction, both balances |
| `list_transactions` | read | from?, to?, account?, category?, limit | rows and totals |
| `balances` | read | — | accounts, total assets, total debt, net worth |
| `week_allowance` | read | date? | week range, allowance, spent, carried over, left |
| `void_transaction` | write | id, reason | voided transaction, balances affected |

## Libraries

- MCP: the official Go SDK (`github.com/modelcontextprotocol/go-sdk`).
- SQLite: a pure-Go driver, so the binary builds without CGO.
- No ORM; plain SQL in the store package.

Exact versions are pinned when the first task starts.
