CREATE TABLE schema_meta (
  version INTEGER NOT NULL
);
INSERT INTO schema_meta (version) VALUES (0);

CREATE TABLE accounts (
  id           TEXT PRIMARY KEY,
  name         TEXT NOT NULL,
  kind         TEXT NOT NULL CHECK (kind IN ('savings', 'cash', 'credit_card', 'loan')),
  currency     TEXT NOT NULL CHECK (currency IN ('COP', 'USD', 'EUR')),
  opening      INTEGER NOT NULL,
  opening_date TEXT NOT NULL,
  archived_at  TEXT
);

CREATE TABLE categories (
  id           TEXT PRIMARY KEY,
  name         TEXT NOT NULL,
  in_allowance INTEGER NOT NULL DEFAULT 0 CHECK (in_allowance IN (0, 1)),
  archived_at  TEXT
);

CREATE TABLE transactions (
  seq             INTEGER PRIMARY KEY AUTOINCREMENT,
  id              TEXT NOT NULL UNIQUE,
  date            TEXT NOT NULL,
  kind            TEXT NOT NULL CHECK (kind IN ('expense', 'income', 'transfer')),
  description     TEXT NOT NULL DEFAULT '',
  category_id     TEXT REFERENCES categories (id),
  idempotency_key TEXT NOT NULL UNIQUE,
  source          TEXT NOT NULL,
  voided_at       TEXT,
  void_reason     TEXT,
  created_at      TEXT NOT NULL
);
CREATE INDEX transactions_date ON transactions (date);

CREATE TABLE entries (
  id             INTEGER PRIMARY KEY AUTOINCREMENT,
  transaction_id TEXT NOT NULL REFERENCES transactions (id),
  account_id     TEXT NOT NULL REFERENCES accounts (id),
  amount         INTEGER NOT NULL,
  currency       TEXT NOT NULL
);
CREATE INDEX entries_transaction ON entries (transaction_id);
CREATE INDEX entries_account ON entries (account_id);
