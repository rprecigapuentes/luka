# MVP requirements

`spec_status: approved` (owner, 2026-12-22). Each criterion is one test. **Result** stays `—` until that test runs.

## Scope

In: accounts, income, expenses, transfers between own accounts (including paying a card),
categories, a weekly spending allowance, voids, JSON export and import, MCP over stdio.

Out of the MVP: interest and installment schedules, payoff plans, statement import, investments,
the built-in agent, REST, the web app, remote MCP, multiple currencies in one total.

## R1. Money

| ID | Criterion | Result |
|---|---|---|
| R1.1 | WHEN an expense of COP 50,000 is recorded on an account holding COP 200,000 THE SYSTEM SHALL show a balance of COP 150,000 | pass (unit) |
| R1.2 | WHEN income of COP 1,000,000 is recorded on an empty account THE SYSTEM SHALL show a balance of COP 1,000,000 | pass (unit) |
| R1.3 | WHEN COP 100,000 moves between two own accounts THE SYSTEM SHALL leave the month's income and expense totals unchanged | pass (unit) |
| R1.4 | WHEN COP 300,000 is paid from a savings account to a credit card THE SYSTEM SHALL reduce both the savings balance and the card debt by COP 300,000 and count no expense | pass (unit) |
| R1.5 | WHEN a purchase is recorded on a credit card THE SYSTEM SHALL count it as an expense once and increase the card debt | pass (unit) |
| R1.6 | IF an amount is zero, negative or has more than two decimals THEN THE SYSTEM SHALL reject it | pass (unit) |
| R1.7 | IF a currency is not COP, USD or EUR, or differs from its account's currency, THEN THE SYSTEM SHALL reject it | pass (unit) |
| R1.8 | WHEN an account is created with an opening balance THE SYSTEM SHALL not count that balance as income or expense | pass (unit) |
| R1.9 | THE SYSTEM SHALL store and return amounts as exact decimals, never as floating point | pass (unit) |
| R1.10 | THE SYSTEM SHALL use `America/Bogota` to decide what "today" and "this week" are | pass (unit) |

## R2. Corrections

| ID | Criterion | Result |
|---|---|---|
| R2.1 | WHEN the same idempotency key is sent twice THE SYSTEM SHALL store one transaction and return it both times | pass (unit) |
| R2.2 | WHEN a transaction is voided THE SYSTEM SHALL exclude it from balances and totals | pass (unit) |
| R2.3 | WHEN a transaction is voided THE SYSTEM SHALL keep its row with the void date and reason | pass (unit) |
| R2.4 | THE SYSTEM SHALL record the source (`mcp`, `cli`, `import`) of every write | pass (unit) |

## R3. Weekly allowance

| ID | Criterion | Result |
|---|---|---|
| R3.1 | WHEN the owner sets an allowance of COP 250,000 per week starting on a Tuesday THE SYSTEM SHALL use weeks from Tuesday to Monday | pass (unit) |
| R3.2 | WHEN COP 70,000 of expenses in allowance categories are recorded in the current week THE SYSTEM SHALL report COP 180,000 left | pass (unit) |
| R3.3 | WHEN an expense is in a category outside the allowance (rent, utilities, debt payments) THE SYSTEM SHALL not reduce the allowance | pass (unit) |
| R3.4 | WHEN a week ends with COP 30,000 unspent THE SYSTEM SHALL add it to the next week; WHEN it ends COP 30,000 over THE SYSTEM SHALL subtract it from the next week | pass (unit) |

## R4. MCP

| ID | Criterion | Result |
|---|---|---|
| R4.1 | THE SYSTEM SHALL expose `record_expense`, `record_income`, `transfer`, `list_transactions`, `balances`, `week_allowance` and `void_transaction` over MCP stdio | pass (unit) |
| R4.2 | WHILE write tools are disabled THE SYSTEM SHALL list and accept only read tools | pass (unit) |
| R4.3 | WHEN `balances` is called THE SYSTEM SHALL return each account's balance, total debt and net worth already computed | pass (unit) |
| R4.4 | WHEN a tool receives invalid input THE SYSTEM SHALL return a structured error naming the field, without writing anything | pass (unit) |
| R4.5 | THE SYSTEM SHALL pass the MCP conformance checks for the 2026-07-28 revision over stdio | partial: SDK v1.9.1 negotiates 2026-07-28 over stdio (tested); the external conformance suite has not been run |
| R4.6 | WHEN `create_account` is called with a valid kind, currency and signed opening balance THE SYSTEM SHALL create the account without counting the opening balance as income or expense, and IF the id exists THEN return a `conflict` error | pass (unit) |
| R4.7 | WHEN `create_category` is called THE SYSTEM SHALL create the category with its `in_allowance` flag, and IF the id exists THEN return a `conflict` error | pass (unit) |
| R4.8 | WHEN `set_allowance` is called THE SYSTEM SHALL start a weekly allowance on the given weekday and end the previous one the day before | pass (unit) |
| R4.9 | WHEN `list_accounts` or `list_categories` is called THE SYSTEM SHALL return every account or category with its id | pass (unit) |
| R4.10 | WHILE write tools are disabled THE SYSTEM SHALL neither list nor accept `create_account`, `create_category` or `set_allowance` | pass (unit) |

## R5. Data ownership

| ID | Criterion | Result |
|---|---|---|
| R5.1 | WHEN `luka export` runs THE SYSTEM SHALL write one JSON file per table plus a manifest with the schema version and row counts | pass (unit) |
| R5.2 | WHEN `luka import` reads an export into an empty database THE SYSTEM SHALL reproduce identical balances and totals | pass (unit) |
| R5.3 | THE SYSTEM SHALL keep all data in one SQLite file whose path the owner chooses | pass (unit) |
