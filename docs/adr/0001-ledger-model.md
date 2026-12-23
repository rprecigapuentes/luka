# 0001. Ledger model

Status: proposed (spec: `specs/data-api`, next PR).

## Context
Luka stores `transactions` (with one `category_id`) and signed `entries` balanced by implicit
income and expense accounts. It cannot split a purchase across categories, record a pending card
charge, reconcile against a bank balance, or keep a foreign amount. Firefly, GnuCash and Beancount
put the category on the line that carries the amount; every bank feed has a pending status; GnuCash
and Firefly keep reconciliation per line and the foreign amount on the row.

## Decision
- Move the category from the transaction to the entry. A transaction with several categorised
  entries is a split. Existing rows migrate by copying the transaction's category to its entries.
- Add `status` (`pending`, `posted`) to transactions. Pending transactions do not change the
  settled balance; they are reported as reserved.
- Add `reconciled_at` to entries and a `balance_assertions` table (account, date, amount).
- Add optional `foreign_amount`, `foreign_currency` and `fx_rate` (decimal text) to entries.
- Add `payee`, `notes`, `external_id` (unique per account) and `import_batch_id` to transactions;
  `categories.parent_id` (one level).
- Keep integer minor units, text ids, no physical deletes, the weekly allowance and the current
  account kinds.

## Alternatives
- Keep the model and bolt splits on as child transactions (Lunch Money). Rejected: parents then
  need hiding rules in every query.
- Full chart-of-accounts double entry. Rejected: heavier for one owner, no gain over implicit accounts.
- Do nothing. Cheapest, but the owner cannot record a mixed purchase or a pending charge.

## Consequences
One migration touching the transaction table (SQLite table rebuild, forward only, data kept, tested
by export, migrate, import). Services and tools move from `category on transaction` to
`category on entry`; existing tool inputs keep working and set the category on the single entry.
