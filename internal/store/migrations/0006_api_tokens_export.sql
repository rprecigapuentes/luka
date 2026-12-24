-- Rebuild api_tokens: a generated id, an optional label, a UNIQUE hash and the
-- export scope. Old rows are kept; their ids are random (not derived from the
-- hash) and their labels are NULL.
CREATE TABLE api_tokens_new (
 id TEXT PRIMARY KEY, label TEXT,
 hash TEXT NOT NULL UNIQUE,
 scope TEXT NOT NULL CHECK (scope IN ('read','write','export')),
 created_at TEXT NOT NULL, expires_at TEXT, revoked_at TEXT
) STRICT;
-- phase: create

INSERT INTO api_tokens_new (id,label,hash,scope,created_at,expires_at,revoked_at)
 SELECT lower(hex(randomblob(16))),NULL,hash,scope,created_at,expires_at,revoked_at FROM api_tokens;
-- phase: copy

DROP TABLE api_tokens;
ALTER TABLE api_tokens_new RENAME TO api_tokens;
-- phase: swap
