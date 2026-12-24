// Package pat is Luka's personal access token mechanism, the part of the
// data-api design the backup phase needs first: tokens of the form
// `luka_pat_` + 32 random bytes in base64url, stored only as a SHA-256 hash,
// scoped, expiring and revocable. `luka token` and the `/v1` middleware of
// httpserver are thin callers of this package.
//
// STUB (BK-T3, tests first): every operation returns an error until the
// implementation task fills it in. The types, constants and signatures are
// the contract internal/pat/pat_test.go and the other BK-T3 tests rely on.
package pat

import (
	"context"
	"errors"
	"time"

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

var errNotImplemented = errors.New("not implemented")

// Create issues a token of the given scope that expires `days` days after the
// clock's now. It returns the token itself, shown to the owner once, and the
// stored row. Only ScopeExport is accepted (ErrScope otherwise, nothing
// stored); days must be positive. The row stores the lowercase hex SHA-256 of
// the whole token string (auth.HashToken) and a generated id.
func (s *Service) Create(ctx context.Context, scope string, days int, label string) (token string, t Token, err error) {
	return "", Token{}, errNotImplemented
}

// List returns every token, oldest first. It carries no hash and no token.
func (s *Service) List(ctx context.Context) ([]Token, error) {
	return nil, errNotImplemented
}

// Revoke marks the token revoked at the clock's now. An unknown id is
// ErrUnknownID and changes nothing. Revoking a revoked token succeeds and
// keeps its first revocation time.
func (s *Service) Revoke(ctx context.Context, id string) error {
	return errNotImplemented
}

// Authenticate resolves a bearer token string to its row. It fails with
// ErrInvalidToken (empty, wrong prefix, unknown), ErrExpired or ErrRevoked;
// the caller maps all three to the same 401.
func (s *Service) Authenticate(ctx context.Context, token string) (Token, error) {
	return Token{}, errNotImplemented
}
