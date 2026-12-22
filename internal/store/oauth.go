package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// OAuthClient is a client registered through Dynamic Client Registration.
type OAuthClient struct {
	ID           string
	Name         string
	RedirectURIs []string
}

// Grant is one authorization the owner gave a client; its tokens form a family.
type Grant struct {
	Family    string
	ClientID  string
	Scope     string
	Resource  string
	CreatedAt time.Time
	RevokedAt time.Time // zero while active
}

// Active reports whether the grant has not been revoked.
func (g Grant) Active() bool { return g.RevokedAt.IsZero() }

// OAuthToken is a stored token hash with its family's grant.
type OAuthToken struct {
	Kind      string // "access" or "refresh"
	ExpiresAt time.Time
	UsedAt    time.Time // refresh tokens, once rotated
	Grant     Grant
}

func ts(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func parseTS(s string) (time.Time, error) { return time.Parse(time.RFC3339Nano, s) }

// AddOAuthClient stores a registered client.
func (s *Store) AddOAuthClient(ctx context.Context, c OAuthClient, now time.Time) error {
	uris, err := json.Marshal(c.RedirectURIs)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO oauth_clients (client_id, client_name, redirect_uris, created_at) VALUES (?,?,?,?)`,
		c.ID, c.Name, string(uris), ts(now))
	if isUnique(err) {
		return fmt.Errorf("%w: client %s", ErrExists, c.ID)
	}
	return err
}

// OAuthClient returns a registered client.
func (s *Store) OAuthClient(ctx context.Context, id string) (OAuthClient, error) {
	var c OAuthClient
	var uris string
	err := s.db.QueryRowContext(ctx, `SELECT client_id, client_name, redirect_uris FROM oauth_clients WHERE client_id = ?`, id).Scan(&c.ID, &c.Name, &uris)
	if errors.Is(err, sql.ErrNoRows) {
		return c, fmt.Errorf("%w: client %s", ErrNotFound, id)
	}
	if err != nil {
		return c, err
	}
	return c, json.Unmarshal([]byte(uris), &c.RedirectURIs)
}

// CountOAuthClients is the number of registered clients.
func (s *Store) CountOAuthClients(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM oauth_clients`).Scan(&n)
	return n, err
}

// AddGrant starts a token family.
func (s *Store) AddGrant(ctx context.Context, g Grant) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO oauth_grants (family_id, client_id, scope, resource, created_at) VALUES (?,?,?,?,?)`,
		g.Family, g.ClientID, g.Scope, g.Resource, ts(g.CreatedAt))
	return err
}

// AddToken stores the hash of an access or refresh token.
func (s *Store) AddToken(ctx context.Context, hash, kind, family string, expires time.Time) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO oauth_tokens (hash, kind, family_id, expires_at) VALUES (?,?,?,?)`, hash, kind, family, ts(expires))
	return err
}

// Token looks a token up by hash, with its family's grant.
func (s *Store) Token(ctx context.Context, hash string) (OAuthToken, error) {
	var t OAuthToken
	var exp, created string
	var used, revoked sql.NullString
	err := s.db.QueryRowContext(ctx, `
SELECT t.kind, t.expires_at, t.used_at, g.family_id, g.client_id, g.scope, g.resource, g.created_at, g.revoked_at
FROM oauth_tokens t JOIN oauth_grants g ON g.family_id = t.family_id WHERE t.hash = ?`, hash).
		Scan(&t.Kind, &exp, &used, &t.Grant.Family, &t.Grant.ClientID, &t.Grant.Scope, &t.Grant.Resource, &created, &revoked)
	if errors.Is(err, sql.ErrNoRows) {
		return t, ErrNotFound
	}
	if err != nil {
		return t, err
	}
	if t.ExpiresAt, err = parseTS(exp); err != nil {
		return t, err
	}
	if t.Grant.CreatedAt, err = parseTS(created); err != nil {
		return t, err
	}
	if used.Valid {
		if t.UsedAt, err = parseTS(used.String); err != nil {
			return t, err
		}
	}
	if revoked.Valid {
		if t.Grant.RevokedAt, err = parseTS(revoked.String); err != nil {
			return t, err
		}
	}
	return t, nil
}

// UseRefreshToken marks a refresh token used. It reports false when it was
// already used, so two concurrent refreshes cannot both succeed.
func (s *Store) UseRefreshToken(ctx context.Context, hash string, now time.Time) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE oauth_tokens SET used_at = ? WHERE hash = ? AND kind = 'refresh' AND used_at IS NULL`, ts(now), hash)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// RevokeFamily revokes one grant and with it all its tokens.
func (s *Store) RevokeFamily(ctx context.Context, family string, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE oauth_grants SET revoked_at = ? WHERE family_id = ? AND revoked_at IS NULL`, ts(now), family)
	return err
}

// RevokeAllGrants revokes every active grant and returns how many.
func (s *Store) RevokeAllGrants(ctx context.Context, now time.Time) (int, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE oauth_grants SET revoked_at = ? WHERE revoked_at IS NULL`, ts(now))
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}
