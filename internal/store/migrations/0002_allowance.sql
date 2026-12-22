CREATE TABLE allowance_rules (
  id             INTEGER PRIMARY KEY AUTOINCREMENT,
  amount         INTEGER NOT NULL CHECK (amount > 0),
  currency       TEXT NOT NULL CHECK (currency IN ('COP', 'USD', 'EUR')),
  week_start_day INTEGER NOT NULL CHECK (week_start_day BETWEEN 0 AND 6), -- 0 = Sunday
  starts_on      TEXT NOT NULL,
  ends_on        TEXT
);
