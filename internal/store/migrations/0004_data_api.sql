CREATE TABLE import_batches (
 id TEXT PRIMARY KEY, source TEXT NOT NULL, created_at TEXT NOT NULL,
 row_count INTEGER NOT NULL CHECK (row_count >= 0), voided_at TEXT,
 rev INTEGER NOT NULL DEFAULT 0
) STRICT;
-- phase: import_batches

CREATE TABLE categories_new (
 id TEXT PRIMARY KEY, name TEXT NOT NULL,
 in_allowance INTEGER NOT NULL DEFAULT 0 CHECK (in_allowance IN (0,1)),
 archived_at TEXT, parent_id TEXT REFERENCES categories(id) CHECK (parent_id <> id),
 rev INTEGER NOT NULL DEFAULT 0
) STRICT;
INSERT INTO categories_new (id,name,in_allowance,archived_at,rev)
 SELECT id,name,in_allowance,archived_at,1 FROM categories;
DROP TABLE categories;
ALTER TABLE categories_new RENAME TO categories;
-- phase: categories

CREATE TABLE transactions_new (
 seq INTEGER PRIMARY KEY AUTOINCREMENT, id TEXT NOT NULL UNIQUE,
 date TEXT NOT NULL, kind TEXT NOT NULL CHECK (kind IN ('expense','income','transfer')),
 description TEXT NOT NULL DEFAULT '', category_id TEXT REFERENCES categories(id),
 idempotency_key TEXT NOT NULL UNIQUE, source TEXT NOT NULL, voided_at TEXT, void_reason TEXT,
 created_at TEXT NOT NULL,
 status TEXT NOT NULL DEFAULT 'posted' CHECK (status IN ('posted','pending')),
 payee TEXT, notes TEXT, external_id TEXT, external_account_id TEXT REFERENCES accounts(id),
 import_batch_id TEXT REFERENCES import_batches(id),
 updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
 rev INTEGER NOT NULL DEFAULT 0,
 CHECK ((external_id IS NULL) = (external_account_id IS NULL))
) STRICT;
INSERT INTO transactions_new (seq,id,date,kind,description,category_id,idempotency_key,source,voided_at,void_reason,created_at,rev)
 SELECT seq,id,date,kind,description,category_id,idempotency_key,source,voided_at,void_reason,created_at,1 FROM transactions;
DROP TABLE transactions;
ALTER TABLE transactions_new RENAME TO transactions;
-- phase: transactions

CREATE TABLE entries_new (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 transaction_id TEXT NOT NULL REFERENCES transactions(id),
 account_id TEXT NOT NULL REFERENCES accounts(id), amount INTEGER NOT NULL,
 currency TEXT NOT NULL CHECK (currency IN ('COP','USD','EUR')),
 category_id TEXT REFERENCES categories(id), reconciled_at TEXT,
 foreign_amount TEXT, foreign_currency TEXT, fx_rate TEXT, rev INTEGER NOT NULL DEFAULT 0,
 CHECK ((foreign_amount IS NULL) = (foreign_currency IS NULL))
) STRICT;
INSERT INTO entries_new (id,transaction_id,account_id,amount,currency,category_id,rev)
 SELECT e.id,e.transaction_id,e.account_id,e.amount,e.currency,
 CASE WHEN t.kind IN ('expense','income') THEN t.category_id END,1
 FROM entries e LEFT JOIN transactions t ON t.id=e.transaction_id;
DROP TABLE entries;
ALTER TABLE entries_new RENAME TO entries;
-- phase: entries

CREATE INDEX transactions_date ON transactions(date) WHERE voided_at IS NULL;
CREATE INDEX transactions_status ON transactions(status) WHERE status='pending';
CREATE INDEX transactions_category ON transactions(category_id);
CREATE INDEX transactions_payee ON transactions(payee);
CREATE INDEX transactions_batch ON transactions(import_batch_id);
CREATE INDEX transactions_rev ON transactions(rev);
CREATE UNIQUE INDEX transactions_external ON transactions(external_account_id,external_id) WHERE external_id IS NOT NULL;
CREATE INDEX entries_transaction ON entries(transaction_id);
CREATE INDEX entries_account ON entries(account_id,transaction_id);
CREATE INDEX entries_category ON entries(category_id);
CREATE INDEX entries_rev ON entries(rev);
CREATE INDEX categories_parent ON categories(parent_id);
-- phase: indexes

CREATE TABLE accounts_new (
 id TEXT PRIMARY KEY, name TEXT NOT NULL,
 kind TEXT NOT NULL CHECK (kind IN ('savings','cash','credit_card','loan')),
 currency TEXT NOT NULL CHECK (currency IN ('COP','USD','EUR')),
 opening INTEGER NOT NULL, opening_date TEXT NOT NULL, archived_at TEXT,
 rev INTEGER NOT NULL DEFAULT 0,
 updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now'))
) STRICT;
INSERT INTO accounts_new (id,name,kind,currency,opening,opening_date,archived_at,rev)
 SELECT id,name,kind,currency,opening,opening_date,archived_at,1 FROM accounts;
DROP TABLE accounts;
ALTER TABLE accounts_new RENAME TO accounts;
-- phase: accounts
CREATE TABLE allowance_rules_new (
 id INTEGER PRIMARY KEY AUTOINCREMENT, amount INTEGER NOT NULL CHECK (amount > 0),
 currency TEXT NOT NULL CHECK (currency IN ('COP','USD','EUR')),
 week_start_day INTEGER NOT NULL CHECK (week_start_day BETWEEN 0 AND 6),
 starts_on TEXT NOT NULL, ends_on TEXT, rev INTEGER NOT NULL DEFAULT 0,
 updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now'))
) STRICT;
INSERT INTO allowance_rules_new (id,amount,currency,week_start_day,starts_on,ends_on,rev)
 SELECT id,amount,currency,week_start_day,starts_on,ends_on,1 FROM allowance_rules;
DROP TABLE allowance_rules;
ALTER TABLE allowance_rules_new RENAME TO allowance_rules;
-- phase: allowance_rules

CREATE TABLE balance_assertions (
 id INTEGER PRIMARY KEY, account_id TEXT NOT NULL REFERENCES accounts(id),
 on_date TEXT NOT NULL, amount INTEGER NOT NULL, created_at TEXT NOT NULL,
 rev INTEGER NOT NULL DEFAULT 0, UNIQUE(account_id,on_date)
) STRICT;
CREATE INDEX balance_assertions_account ON balance_assertions(account_id);
CREATE TABLE changes (
 id INTEGER PRIMARY KEY AUTOINCREMENT, rev INTEGER NOT NULL, at TEXT NOT NULL,
 entity TEXT NOT NULL, entity_id TEXT NOT NULL,
 action TEXT NOT NULL CHECK (action IN ('create','update','void','archive')),
 source TEXT NOT NULL, scope TEXT NOT NULL, before TEXT, after TEXT
) STRICT;
CREATE INDEX changes_rev ON changes(rev,id);
CREATE INDEX changes_entity ON changes(entity,entity_id);
CREATE TABLE idempotency_records (
 key TEXT PRIMARY KEY, operation TEXT NOT NULL, request_hash TEXT NOT NULL,
 status INTEGER NOT NULL, response TEXT NOT NULL, created_at TEXT NOT NULL
) STRICT;
CREATE TABLE preview_tokens (
 hash TEXT PRIMARY KEY, kind TEXT NOT NULL, input_hash TEXT NOT NULL,
 scope TEXT NOT NULL, expires_at TEXT NOT NULL, used_at TEXT
) STRICT;
CREATE TABLE api_tokens (
 hash TEXT PRIMARY KEY, scope TEXT NOT NULL CHECK (scope IN ('read','write')),
 created_at TEXT NOT NULL, expires_at TEXT, revoked_at TEXT
) STRICT;
-- phase: tables

ALTER TABLE schema_meta ADD COLUMN revision INTEGER NOT NULL DEFAULT 1;
ALTER TABLE schema_meta ADD COLUMN baseline INTEGER NOT NULL DEFAULT 1;
UPDATE schema_meta SET version=4, revision=1, baseline=1;
-- phase: metadata
