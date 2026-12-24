package pat_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rprecigapuentes/luka/internal/pat"
	"github.com/rprecigapuentes/luka/internal/store"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type rig struct {
	svc  *pat.Service
	db   *store.Store
	path string
	clk  *clock
}

func newRig(t *testing.T) rig {
	t.Helper()
	path := filepath.Join(t.TempDir(), "luka.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	clk := &clock{t: time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)}
	return rig{pat.New(db, pat.WithClock(clk.Now)), db, path, clk}
}

// rawRows reads api_tokens with a second connection, independent of the code under test.
func (r rig) rawRows(t *testing.T) [][]string {
	t.Helper()
	raw, err := sql.Open("sqlite", "file:"+filepath.ToSlash(r.path)+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = raw.Close() }()
	rows, err := raw.Query(`SELECT id, coalesce(label,''), hash, scope, created_at, coalesce(expires_at,''), coalesce(revoked_at,'') FROM api_tokens ORDER BY created_at, id`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out [][]string
	for rows.Next() {
		v := make([]string, 7)
		if err := rows.Scan(&v[0], &v[1], &v[2], &v[3], &v[4], &v[5], &v[6]); err != nil {
			t.Fatal(err)
		}
		out = append(out, v)
	}
	return out
}

func create(t *testing.T, r rig, label string) (string, pat.Token) {
	t.Helper()
	tok, row, err := r.svc.Create(context.Background(), pat.ScopeExport, 30, label)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	return tok, row
}

// R34.7a
func TestCreateTokenFormat(t *testing.T) {
	r := newRig(t)
	seen := map[string]bool{}
	for i := 0; i < 5; i++ {
		tok, _ := create(t, r, "")
		if !strings.HasPrefix(tok, pat.Prefix) || pat.Prefix != "luka_pat_" {
			t.Fatalf("token %q lacks the prefix", tok)
		}
		body := strings.TrimPrefix(tok, pat.Prefix)
		raw, err := base64.RawURLEncoding.DecodeString(body)
		if err != nil || len(raw) != 32 || len(body) != 43 {
			t.Fatalf("body is not 32 bytes of unpadded base64url: len %d, %v", len(body), err)
		}
		if seen[tok] {
			t.Fatal("two tokens are equal")
		}
		seen[tok] = true
	}
}

// R34.7: the row carries the hash of the token, the scope, the label and the expiry.
func TestCreateStoresOnlyHash(t *testing.T) {
	r := newRig(t)
	tok, row := create(t, r, "laptop")
	sum := sha256.Sum256([]byte(tok))
	wantHash := hex.EncodeToString(sum[:])
	rows := r.rawRows(t)
	if len(rows) != 1 {
		t.Fatalf("%d rows, want 1", len(rows))
	}
	got := rows[0]
	if got[0] != row.ID || got[0] == "" || got[1] != "laptop" || got[2] != wantHash || got[3] != "export" {
		t.Fatalf("row = %v, want id %q, label laptop, hash %s, scope export", got, row.ID, wantHash)
	}
	created, err := time.Parse(time.RFC3339Nano, got[4])
	if err != nil || !created.Equal(r.clk.Now()) {
		t.Fatalf("created_at %q, %v", got[4], err)
	}
	expires, err := time.Parse(time.RFC3339Nano, got[5])
	if err != nil || !expires.Equal(r.clk.Now().Add(30*24*time.Hour)) {
		t.Fatalf("expires_at %q, %v", got[5], err)
	}
	if got[6] != "" {
		t.Fatalf("revoked_at %q on a new token", got[6])
	}
	for _, cell := range got {
		if strings.Contains(cell, tok) || strings.Contains(cell, strings.TrimPrefix(tok, pat.Prefix)) {
			t.Fatalf("the token is stored: %v", got)
		}
	}
	if row.Scope != "export" || row.Label != "laptop" || !row.CreatedAt.Equal(r.clk.Now()) ||
		row.ExpiresAt == nil || !row.ExpiresAt.Equal(expires) || row.RevokedAt != nil {
		t.Fatalf("returned row = %+v", row)
	}
}

// The ids are distinct and not derived from the token.
func TestCreateIDsAreDistinct(t *testing.T) {
	r := newRig(t)
	seen := map[string]bool{}
	for i := 0; i < 5; i++ {
		tok, row := create(t, r, "")
		if row.ID == "" || len(row.ID) > 32 || seen[row.ID] || strings.Contains(tok, row.ID) {
			t.Fatalf("bad id %q for %d", row.ID, i)
		}
		seen[row.ID] = true
	}
}

// R34.7: only the export scope is issued in this phase.
func TestCreateRejectsOtherScopesAndBadDays(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	for _, scope := range []string{"read", "write", "", "admin", "EXPORT"} {
		if tok, _, err := r.svc.Create(ctx, scope, 30, ""); err == nil || tok != "" {
			t.Errorf("scope %q accepted", scope)
		} else if scope == "read" || scope == "write" {
			if !errors.Is(err, pat.ErrScope) {
				t.Errorf("scope %q: err %v, want ErrScope", scope, err)
			}
		}
	}
	for _, days := range []int{0, -1} {
		if _, _, err := r.svc.Create(ctx, pat.ScopeExport, days, ""); err == nil {
			t.Errorf("%d days accepted", days)
		}
	}
	if n := len(r.rawRows(t)); n != 0 {
		t.Fatalf("%d rows stored by rejected calls", n)
	}
}

// R34.9, R34.7f
func TestAuthenticate(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	tok, row := create(t, r, "laptop")

	got, err := r.svc.Authenticate(ctx, tok)
	if err != nil || got.ID != row.ID || got.Scope != "export" || got.Label != "laptop" {
		t.Fatalf("Authenticate = %+v, %v", got, err)
	}

	body := strings.TrimPrefix(tok, pat.Prefix)
	last := body[len(body)-1]
	flipped := body[:len(body)-1] + string(map[bool]byte{true: 'B', false: 'A'}[last == 'A'])
	for name, bad := range map[string]string{
		"empty":        "",
		"no prefix":    body,
		"prefix only":  pat.Prefix,
		"one char off": pat.Prefix + flipped,
		"truncated":    tok[:len(tok)-1],
		"padded":       tok + " ",
		"unknown":      pat.Prefix + base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("u", 32))),
	} {
		if _, err := r.svc.Authenticate(ctx, bad); !errors.Is(err, pat.ErrInvalidToken) {
			t.Errorf("%s: err %v, want ErrInvalidToken", name, err)
		}
	}
}

// R34.9: expiry follows the injected clock.
func TestAuthenticateExpiry(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	tok, _ := create(t, r, "")
	r.clk.Advance(30*24*time.Hour - time.Second)
	if _, err := r.svc.Authenticate(ctx, tok); err != nil {
		t.Fatalf("one second before expiry: %v", err)
	}
	r.clk.Advance(2 * time.Second)
	if _, err := r.svc.Authenticate(ctx, tok); !errors.Is(err, pat.ErrExpired) {
		t.Fatalf("one second after expiry: %v, want ErrExpired", err)
	}
}

// R34.7f
func TestRevokeStopsAuthentication(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	tok, row := create(t, r, "")
	other, _ := create(t, r, "other")
	r.clk.Advance(time.Hour)
	if err := r.svc.Revoke(ctx, row.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.svc.Authenticate(ctx, tok); !errors.Is(err, pat.ErrRevoked) {
		t.Fatalf("revoked token: %v, want ErrRevoked", err)
	}
	if _, err := r.svc.Authenticate(ctx, other); err != nil {
		t.Fatalf("another token was affected: %v", err)
	}
	rows := r.rawRows(t)
	var revokedAt string
	for _, v := range rows {
		if v[0] == row.ID {
			revokedAt = v[6]
		} else if v[6] != "" {
			t.Fatalf("another row was revoked: %v", v)
		}
	}
	if at, err := time.Parse(time.RFC3339Nano, revokedAt); err != nil || !at.Equal(r.clk.Now()) {
		t.Fatalf("revoked_at %q, %v, want the clock's now", revokedAt, err)
	}
	// Revoking again succeeds and keeps the first time.
	r.clk.Advance(time.Hour)
	if err := r.svc.Revoke(ctx, row.ID); err != nil {
		t.Fatalf("second revoke: %v", err)
	}
	for _, v := range r.rawRows(t) {
		if v[0] == row.ID && v[6] != revokedAt {
			t.Fatalf("second revoke moved revoked_at from %q to %q", revokedAt, v[6])
		}
	}
}

// R34.7g
func TestRevokeUnknownChangesNothing(t *testing.T) {
	r := newRig(t)
	create(t, r, "a")
	before := r.rawRows(t)
	for _, id := range []string{"missing", "", "%", "' OR 1=1 --"} {
		if err := r.svc.Revoke(context.Background(), id); !errors.Is(err, pat.ErrUnknownID) {
			t.Errorf("Revoke(%q) = %v, want ErrUnknownID", id, err)
		}
	}
	if !reflect.DeepEqual(before, r.rawRows(t)) {
		t.Fatal("rows changed")
	}
}

// R34.7e: List says everything about a token except its hash and value.
func TestListHasNoSecrets(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	tok1, a := create(t, r, "first")
	r.clk.Advance(time.Minute)
	tok2, b := create(t, r, "")
	r.clk.Advance(time.Minute)
	if err := r.svc.Revoke(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	list, err := r.svc.List(ctx)
	if err != nil || len(list) != 2 {
		t.Fatalf("List = %+v, %v", list, err)
	}
	if list[0].ID != a.ID || list[1].ID != b.ID {
		t.Fatalf("not oldest first: %+v", list)
	}
	if list[0].Label != "first" || list[0].RevokedAt == nil || !list[0].RevokedAt.Equal(r.clk.Now()) || list[1].RevokedAt != nil || list[1].Label != "" {
		t.Fatalf("List = %+v", list)
	}
	if list[0].Scope != "export" || list[0].ExpiresAt == nil || !list[0].CreatedAt.Equal(r.clk.Now().Add(-2*time.Minute)) {
		t.Fatalf("List[0] = %+v", list[0])
	}
	// The type cannot carry a secret.
	ty := reflect.TypeOf(pat.Token{})
	for i := 0; i < ty.NumField(); i++ {
		n := strings.ToLower(ty.Field(i).Name)
		if strings.Contains(n, "hash") || strings.Contains(n, "token") || strings.Contains(n, "secret") {
			t.Errorf("Token has a field %s", ty.Field(i).Name)
		}
	}
	dump := strings.ToLower(strings.Join([]string{a.ID, b.ID}, " "))
	for _, tk := range []string{tok1, tok2} {
		if strings.Contains(dump, strings.ToLower(tk)) {
			t.Fatal("an id contains a token")
		}
	}
}
