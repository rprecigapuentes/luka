package store

import (
	"context"
	"database/sql"
	"fmt"
)

// APIToken is a stored api_tokens row. Timestamps are the RFC 3339 strings the
// table holds; empty means NULL. It never carries the token itself, and Hash is
// the lowercase hex SHA-256 only the pat package fills or reads.
type APIToken struct {
	ID, Label, Hash, Scope, CreatedAt, ExpiresAt, RevokedAt string
}

// AddAPIToken stores one token row.
func (s *Store) AddAPIToken(ctx context.Context, t APIToken) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO api_tokens (id,label,hash,scope,created_at,expires_at) VALUES (?,?,?,?,?,?)`,
		t.ID, nullable(t.Label), t.Hash, t.Scope, t.CreatedAt, nullable(t.ExpiresAt))
	if isUnique(err) {
		return fmt.Errorf("%w: api token", ErrExists)
	}
	return err
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

const apiTokenCols = `id, coalesce(label,''), hash, scope, created_at, coalesce(expires_at,''), coalesce(revoked_at,'')`

func scanAPIToken(r scanner) (APIToken, error) {
	var t APIToken
	err := r.Scan(&t.ID, &t.Label, &t.Hash, &t.Scope, &t.CreatedAt, &t.ExpiresAt, &t.RevokedAt)
	return t, err
}

// APITokenByHash returns the token whose stored hash is hash (ErrNotFound if none).
func (s *Store) APITokenByHash(ctx context.Context, hash string) (APIToken, error) {
	t, err := scanAPIToken(s.db.QueryRowContext(ctx, `SELECT `+apiTokenCols+` FROM api_tokens WHERE hash = ?`, hash))
	if err == sql.ErrNoRows {
		return APIToken{}, fmt.Errorf("%w: api token", ErrNotFound)
	}
	return t, err
}

// APITokens lists every token, oldest first.
func (s *Store) APITokens(ctx context.Context) ([]APIToken, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+apiTokenCols+` FROM api_tokens ORDER BY created_at, rowid`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []APIToken
	for rows.Next() {
		t, err := scanAPIToken(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// RevokeAPIToken sets revoked_at on the token with this id unless it is
// already set (the first time is kept). An unknown id is ErrNotFound.
func (s *Store) RevokeAPIToken(ctx context.Context, id, at string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `UPDATE api_tokens SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL`, at, id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		var c int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM api_tokens WHERE id = ?`, id).Scan(&c); err != nil {
			return err
		}
		if c == 0 {
			return fmt.Errorf("%w: api token", ErrNotFound)
		}
	}
	return tx.Commit()
}
