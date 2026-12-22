-- Luka as its own OAuth authorization server (single owner). Only hashes of
-- tokens are stored.
CREATE TABLE oauth_clients (
  client_id     TEXT PRIMARY KEY,
  client_name   TEXT NOT NULL,
  redirect_uris TEXT NOT NULL, -- JSON array
  created_at    TEXT NOT NULL
);

CREATE TABLE oauth_grants (
  family_id  TEXT PRIMARY KEY,
  client_id  TEXT NOT NULL,
  scope      TEXT NOT NULL,
  resource   TEXT NOT NULL,
  created_at TEXT NOT NULL,
  revoked_at TEXT
);

CREATE TABLE oauth_tokens (
  hash       TEXT PRIMARY KEY, -- hex SHA-256
  kind       TEXT NOT NULL CHECK (kind IN ('access', 'refresh')),
  family_id  TEXT NOT NULL REFERENCES oauth_grants (family_id),
  expires_at TEXT NOT NULL,
  used_at    TEXT
);
CREATE INDEX oauth_tokens_family ON oauth_tokens (family_id);
