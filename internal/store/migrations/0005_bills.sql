CREATE TABLE obligations (
 id TEXT PRIMARY KEY,
 kind TEXT NOT NULL CHECK (kind IN ('recurring','one_off')),
 direction TEXT NOT NULL DEFAULT 'outflow' CHECK (direction IN ('outflow','inflow')),
 name TEXT NOT NULL, payee TEXT,
 amount INTEGER NOT NULL CHECK (amount > 0),
 amount_kind TEXT NOT NULL CHECK (amount_kind IN ('fixed','variable')),
 amount_min INTEGER, amount_max INTEGER,
 currency TEXT NOT NULL CHECK (currency IN ('COP','USD','EUR')),
 account_id TEXT REFERENCES accounts(id) ON DELETE RESTRICT,
 category_id TEXT REFERENCES categories(id) ON DELETE RESTRICT,
 frequency TEXT CHECK (frequency IN ('weekly','monthly','yearly')),
 interval_n INTEGER CHECK (interval_n BETWEEN 1 AND 60),
 due_day INTEGER CHECK (due_day BETWEEN 1 AND 31),
 due_month INTEGER CHECK (due_month BETWEEN 1 AND 12),
 due_weekday INTEGER CHECK (due_weekday BETWEEN 0 AND 6),
 weekend_rule TEXT NOT NULL DEFAULT 'none' CHECK (weekend_rule IN ('none','previous','next')),
 due_on TEXT,
 starts_on TEXT NOT NULL, ends_on TEXT,
 auto_debit INTEGER NOT NULL DEFAULT 0 CHECK (auto_debit IN (0,1)),
 late_fee INTEGER CHECK (late_fee >= 0),
 notes TEXT,
 created_at TEXT NOT NULL, source TEXT NOT NULL, rev INTEGER NOT NULL DEFAULT 0,
 CHECK (direction = 'outflow' OR (late_fee IS NULL AND auto_debit = 0)),
 CHECK (amount_kind = 'variable' OR (amount_min IS NULL AND amount_max IS NULL)),
 CHECK (amount_min IS NULL OR amount_min <= amount),
 CHECK (amount_max IS NULL OR amount <= amount_max),
 CHECK (
  (kind = 'one_off' AND due_on IS NOT NULL AND frequency IS NULL AND interval_n IS NULL
   AND due_day IS NULL AND due_month IS NULL AND due_weekday IS NULL)
  OR
  (kind = 'recurring' AND due_on IS NULL AND frequency IS NOT NULL AND interval_n IS NOT NULL
   AND ((frequency = 'monthly' AND due_day IS NOT NULL)
     OR (frequency = 'yearly' AND due_day IS NOT NULL AND due_month IS NOT NULL)
     OR (frequency = 'weekly' AND due_weekday IS NOT NULL)))
 )
) STRICT;
-- phase: obligations

CREATE TABLE obligation_payments (
 id TEXT PRIMARY KEY,
 obligation_id TEXT NOT NULL REFERENCES obligations(id) ON DELETE RESTRICT,
 due_date TEXT NOT NULL,
 expected_amount INTEGER NOT NULL CHECK (expected_amount > 0),
 status TEXT NOT NULL CHECK (status IN ('paid','skipped')),
 paid_on TEXT,
 transaction_id TEXT REFERENCES transactions(id) ON DELETE RESTRICT,
 created_tx INTEGER NOT NULL DEFAULT 0 CHECK (created_tx IN (0,1)),
 voided_at TEXT, void_reason TEXT, voided_source TEXT,
 created_at TEXT NOT NULL, source TEXT NOT NULL, rev INTEGER NOT NULL DEFAULT 0,
 CHECK ((status = 'skipped' AND transaction_id IS NULL) OR (status = 'paid' AND transaction_id IS NOT NULL)),
 CHECK ((voided_at IS NULL) = (void_reason IS NULL) AND (voided_at IS NULL) = (voided_source IS NULL))
) STRICT;
-- phase: obligation_payments

CREATE TABLE reminder_state (
 id INTEGER PRIMARY KEY CHECK (id = 1),
 last_run_on TEXT, attempt_day TEXT,
 attempts INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
 next_attempt_at TEXT
) STRICT;
-- phase: reminder_state

CREATE INDEX obligations_account ON obligations(account_id);
CREATE INDEX obligations_category ON obligations(category_id);
CREATE INDEX obligation_payments_obligation ON obligation_payments(obligation_id);
CREATE INDEX obligation_payments_transaction ON obligation_payments(transaction_id);
CREATE UNIQUE INDEX obligation_payments_occurrence ON obligation_payments(obligation_id, due_date) WHERE voided_at IS NULL;
CREATE UNIQUE INDEX obligation_payments_live_tx ON obligation_payments(transaction_id) WHERE transaction_id IS NOT NULL AND voided_at IS NULL;
UPDATE schema_meta SET version=5;
-- phase: indexes
