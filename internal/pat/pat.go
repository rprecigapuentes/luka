// Package pat is Luka's personal access token mechanism, the part of the
// data-api design the backup phase needs first: tokens of the form
// `luka_pat_` + 32 random bytes in base64url, stored only as a SHA-256 hash,
// scoped, expiring and revocable. `luka token` and the `/v1` middleware of
// httpserver are thin callers of this package.
package pat

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/rprecigapuentes/luka/internal/auth"
	"github.com/rprecigapuentes/luka/internal/store"
)

// Prefix starts every token.
const Prefix = "luka_pat_"

// Scopes. Only ScopeExport can be created in the backup phase; read and write
// arrive with the data-api phase but are valid values of a stored row.
const (
	ScopeRead   = "read"
	ScopeWrite  = "write"
	ScopeExport = "export"
)

// Errors matched with errors.Is.
var (
	// ErrInvalidToken: missing, malformed or unknown token.
	ErrInvalidToken = errors.New("pat: invalid token")
	// ErrExpired: the token's expiry is not after the clock.
	ErrExpired = errors.New("pat: token expired")
	// ErrRevoked: the token was revoked.
	ErrRevoked = errors.New("pat: token revoked")
	// ErrUnknownID: Revoke named an id no token has.
	ErrUnknownID = errors.New("pat: unknown token id")
	// ErrScope: Create was asked for a scope this phase does not issue.
	ErrScope = errors.New("pat: scope not allowed")
)

// Token is what a token's row says, never the token or its hash.
type Token struct {
	ID        string
	Label     string // empty when none was given
	Scope     string
	CreatedAt time.Time
	ExpiresAt *time.Time // nil: never expires
	RevokedAt *time.Time // nil: not revoked
}

// Service issues, lists, revokes and authenticates tokens over the store.
type Service struct {
	db  *store.Store
	now func() time.Time
}

// Option customizes New.
type Option func(*Service)

// WithClock sets the time source for creation, expiry and revocation times.
func WithClock(now func() time.Time) Option { return func(s *Service) { s.now = now } }

// New builds a Service over an open database. The default clock is time.Now.
func New(db *store.Store, opts ...Option) *Service {
	s := &Service{db: db, now: time.Now}
	for _, o := range opts {
		o(s)
	}
	return s
}

// Create issues a token of the given scope that expires `days` days after the
// clock's now. It returns the token itself, shown to the owner once, and the
// stored row. Only ScopeExport is accepted (ErrScope otherwise, nothing
// stored); days must be positive. The row stores the lowercase hex SHA-256 of
// the whole token string (auth.HashToken) and a generated id.
func (s *Service) Create(ctx context.Context, scope string, days int, label string) (token string, t Token, err error) {
	if scope != ScopeExport {
		return "", Token{}, fmt.Errorf("%w: %q (this phase issues only %q)", ErrScope, scope, ScopeExport)
	}
	if days <= 0 {
		return "", Token{}, errors.New("pat: days must be positive")
	}
	secret, err := randomBytes(32)
	if err != nil {
		return "", Token{}, err
	}
	idb, err := randomBytes(16)
	if err != nil {
		return "", Token{}, err
	}
	token = Prefix + base64.RawURLEncoding.EncodeToString(secret)
	now := s.now().UTC()
	exp := now.Add(time.Duration(days) * 24 * time.Hour)
	t = Token{ID: hex.EncodeToString(idb), Label: label, Scope: scope, CreatedAt: now, ExpiresAt: &exp}
	err = s.db.AddAPIToken(ctx, store.APIToken{ID: t.ID, Label: label, Hash: auth.HashToken(token), Scope: scope,
		CreatedAt: now.Format(time.RFC3339Nano), ExpiresAt: exp.Format(time.RFC3339Nano)})
	if err != nil {
		return "", Token{}, err
	}
	return token, t, nil
}

func randomBytes(n int) ([]byte, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return nil, fmt.Errorf("pat: random: %w", err)
	}
	return b, nil
}

func fromRow(r store.APIToken) (Token, error) {
	t := Token{ID: r.ID, Label: r.Label, Scope: r.Scope}
	var err error
	if t.CreatedAt, err = time.Parse(time.RFC3339Nano, r.CreatedAt); err != nil {
		return Token{}, fmt.Errorf("pat: created_at of %s: %w", r.ID, err)
	}
	if r.ExpiresAt != "" {
		e, err := time.Parse(time.RFC3339Nano, r.ExpiresAt)
		if err != nil {
			return Token{}, fmt.Errorf("pat: expires_at of %s: %w", r.ID, err)
		}
		t.ExpiresAt = &e
	}
	if r.RevokedAt != "" {
		v, err := time.Parse(time.RFC3339Nano, r.RevokedAt)
		if err != nil {
			return Token{}, fmt.Errorf("pat: revoked_at of %s: %w", r.ID, err)
		}
		t.RevokedAt = &v
	}
	return t, nil
}

// List returns every token, oldest first. It carries no hash and no token.
func (s *Service) List(ctx context.Context) ([]Token, error) {
	rows, err := s.db.APITokens(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Token, 0, len(rows))
	for _, r := range rows {
		t, err := fromRow(r)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, nil
}

// Revoke marks the token revoked at the clock's now. An unknown id is
// ErrUnknownID and changes nothing. Revoking a revoked token succeeds and
// keeps its first revocation time.
func (s *Service) Revoke(ctx context.Context, id string) error {
	err := s.db.RevokeAPIToken(ctx, id, s.now().UTC().Format(time.RFC3339Nano))
	if errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("%w: %q", ErrUnknownID, id)
	}
	return err
}

// Authenticate resolves a bearer token string to its row. It fails with
// ErrInvalidToken (empty, wrong prefix, unknown), ErrExpired or ErrRevoked;
// the caller maps all three to the same 401.
func (s *Service) Authenticate(ctx context.Context, token string) (Token, error) {
	body, ok := strings.CutPrefix(token, Prefix)
	if !ok || len(body) != 43 {
		return Token{}, ErrInvalidToken
	}
	if raw, err := base64.RawURLEncoding.Strict().DecodeString(body); err != nil || len(raw) != 32 {
		return Token{}, ErrInvalidToken
	}
	row, err := s.db.APITokenByHash(ctx, auth.HashToken(token))
	if errors.Is(err, store.ErrNotFound) {
		return Token{}, ErrInvalidToken
	}
	if err != nil {
		return Token{}, err
	}
	t, err := fromRow(row)
	if err != nil {
		return Token{}, err
	}
	if t.RevokedAt != nil {
		return t, ErrRevoked
	}
	if t.ExpiresAt != nil && !t.ExpiresAt.After(s.now()) {
		return t, ErrExpired
	}
	return t, nil
}
