-- Debts: counterparties, debts and debt_events. accounts is rebuilt to widen
-- its kind check to the system-managed kinds receivable and payable, so the
-- store runs this script with foreign keys off (restored on every exit).
CREATE TABLE accounts_new (
 id TEXT PRIMARY KEY, name TEXT NOT NULL,
 kind TEXT NOT NULL CHECK (kind IN ('savings','cash','credit_card','loan','receivable','payable')),
 currency TEXT NOT NULL CHECK (currency IN ('COP','USD','EUR')),
 opening INTEGER NOT NULL, opening_date TEXT NOT NULL, archived_at TEXT,
 rev INTEGER NOT NULL DEFAULT 0,
 updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now'))
) STRICT;
INSERT INTO accounts_new (id,name,kind,currency,opening,opening_date,archived_at,rev,updated_at)
 SELECT id,name,kind,currency,opening,opening_date,archived_at,rev,updated_at FROM accounts;
DROP TABLE accounts;
ALTER TABLE accounts_new RENAME TO accounts;
-- phase: accounts

CREATE TABLE counterparties (
 id TEXT PRIMARY KEY,
 name TEXT NOT NULL UNIQUE CHECK (name <> ''),
 notes TEXT,
 source TEXT NOT NULL, rev INTEGER NOT NULL DEFAULT 0
) STRICT;
-- phase: counterparties

CREATE TABLE debts (
 id TEXT PRIMARY KEY,
 kind TEXT NOT NULL CHECK (kind IN ('loan','card_plan','informal')),
 account_id TEXT NOT NULL REFERENCES accounts(id) ON DELETE RESTRICT,
 counterparty_id TEXT REFERENCES counterparties(id) ON DELETE RESTRICT,
 direction TEXT CHECK (direction IN ('i_owe','owed_to_me')),
 purchase_transaction_id TEXT REFERENCES transactions(id) ON DELETE RESTRICT,
 origination_tx_id TEXT REFERENCES transactions(id) ON DELETE RESTRICT,
 opened_on TEXT,
 principal INTEGER NOT NULL CHECK (principal > 0),
 currency TEXT NOT NULL CHECK (currency IN ('COP','USD','EUR')),
 rate TEXT NOT NULL CHECK (length(rate) <= 40),
 rate_convention TEXT NOT NULL CHECK (rate_convention IN ('ea','nmv','em')),
 schedule_kind TEXT NOT NULL CHECK (schedule_kind IN ('french','constant_principal')),
 installments INTEGER NOT NULL CHECK (installments BETWEEN 1 AND 600),
 first_due_date TEXT,
 due_day INTEGER CHECK (due_day BETWEEN 1 AND 31),
 insurance_kind TEXT NOT NULL CHECK (insurance_kind IN ('none','fixed','per_mille_balance')),
 insurance_fixed INTEGER CHECK (insurance_fixed >= 0),
 insurance_per_mille TEXT CHECK (length(insurance_per_mille) <= 40),
 fee_per_installment INTEGER NOT NULL DEFAULT 0 CHECK (fee_per_installment >= 0),
 name TEXT, notes TEXT, closed_on TEXT,
 voided_at TEXT, void_reason TEXT, voided_source TEXT,
 created_at TEXT NOT NULL, source TEXT NOT NULL, rev INTEGER NOT NULL DEFAULT 0,
 CHECK ((voided_at IS NULL) = (void_reason IS NULL) AND (voided_at IS NULL) = (voided_source IS NULL)),
 CHECK (void_reason IS NULL OR void_reason <> ''),
 CHECK (kind = 'informal' OR (counterparty_id IS NULL AND direction IS NULL AND opened_on IS NULL AND origination_tx_id IS NULL)),
 CHECK (kind = 'card_plan' OR purchase_transaction_id IS NULL),
 CHECK (kind <> 'informal' OR (counterparty_id IS NOT NULL AND direction IS NOT NULL AND opened_on IS NOT NULL
   AND origination_tx_id IS NOT NULL AND first_due_date IS NULL AND due_day IS NULL)),
 CHECK (kind <> 'card_plan' OR purchase_transaction_id IS NOT NULL),
 CHECK (kind = 'informal' OR (first_due_date IS NOT NULL AND due_day IS NOT NULL)),
 CHECK (insurance_fixed IS NULL OR insurance_kind = 'fixed'),
 CHECK (insurance_per_mille IS NULL OR insurance_kind = 'per_mille_balance')
) STRICT;
-- phase: debts

CREATE TABLE debt_events (
 id TEXT PRIMARY KEY,
 seq INTEGER NOT NULL UNIQUE,
 debt_id TEXT NOT NULL REFERENCES debts(id) ON DELETE RESTRICT,
 kind TEXT NOT NULL CHECK (kind IN ('payment','prepayment','settlement')),
 on_date TEXT NOT NULL,
 principal INTEGER NOT NULL CHECK (principal >= 0),
 interest INTEGER NOT NULL DEFAULT 0 CHECK (interest >= 0),
 insurance INTEGER NOT NULL DEFAULT 0 CHECK (insurance >= 0),
 fees INTEGER NOT NULL DEFAULT 0 CHECK (fees >= 0),
 effect TEXT CHECK (effect IN ('reduce_term','reduce_installment')),
 principal_tx_id TEXT REFERENCES transactions(id) ON DELETE RESTRICT,
 cost_tx_id TEXT REFERENCES transactions(id) ON DELETE RESTRICT,
 voided_at TEXT, void_reason TEXT, voided_source TEXT, notes TEXT,
 created_at TEXT NOT NULL, source TEXT NOT NULL, rev INTEGER NOT NULL DEFAULT 0,
 CHECK (kind <> 'prepayment' OR effect IS NOT NULL),
 CHECK ((voided_at IS NULL) = (void_reason IS NULL) AND (voided_at IS NULL) = (voided_source IS NULL)),
 CHECK (void_reason IS NULL OR void_reason <> '')
) STRICT;
-- phase: debt_events

CREATE INDEX debts_account ON debts(account_id);
CREATE INDEX debts_counterparty ON debts(counterparty_id);
CREATE INDEX debts_purchase ON debts(purchase_transaction_id);
CREATE INDEX debts_origination ON debts(origination_tx_id);
CREATE INDEX debt_events_debt_date ON debt_events(debt_id, on_date);
CREATE INDEX debt_events_principal_tx ON debt_events(principal_tx_id);
CREATE INDEX debt_events_cost_tx ON debt_events(cost_tx_id);
-- phase: indexes
