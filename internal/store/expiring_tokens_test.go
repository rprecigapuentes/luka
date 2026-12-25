package store_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/rprecigapuentes/luka/internal/store"
)

// addNamed stores a token with an explicit id and label; expiresIn is an
// offset from staleNow (zero: never expires).
func addNamed(t *testing.T, s *store.Store, id, label, scope string, expiresIn time.Duration, revoked bool) {
	t.Helper()
	tokSeq++
	tok := store.APIToken{ID: id, Label: label, Hash: fmt.Sprintf("%064d", tokSeq), Scope: scope, CreatedAt: ago(60 * 24 * time.Hour)}
	if expiresIn != 0 {
		tok.ExpiresAt = ts(staleNow.Add(expiresIn))
	}
	ctx := context.Background()
	if err := s.AddAPIToken(ctx, tok); err != nil {
		t.Fatal(err)
	}
	if revoked {
		if err := s.RevokeAPIToken(ctx, id, ago(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
}

func expiringIDs(t *testing.T, s *store.Store) []string {
	t.Helper()
	got, err := s.ExpiringExportTokens(context.Background(), staleNow, 14*24*time.Hour)
	if err != nil {
		t.Fatalf("ExpiringExportTokens: %v", err)
	}
	var ids []string
	for _, tk := range got {
		ids = append(ids, tk.ID)
	}
	return ids
}

func wantIDs(t *testing.T, got []string, want ...string) {
	t.Helper()
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("ids = %v, want %v", got, want)
	}
}

// Window: active export tokens expiring in (0, 14d]; strict at now, inclusive at 14d.
func TestExpiringExportTokens(t *testing.T) {
	day := 24 * time.Hour
	s, _ := open(t)
	addNamed(t, s, "in14d", "L1", "export", 14*day, false)               // exactly 14 days: in
	addNamed(t, s, "past14d", "L2", "export", 14*day+time.Second, false) // out
	addNamed(t, s, "in1s", "L3", "export", time.Second, false)           // in
	addNamed(t, s, "expired", "L5", "export", -time.Hour, false)         // already expired: out
	addNamed(t, s, "revoked", "L6", "export", 5*day, true)               // revoked: out
	addNamed(t, s, "read", "L7", "read", 5*day, false)                   // scope: out
	addNamed(t, s, "write", "L8", "write", 5*day, false)                 // scope: out
	addNamed(t, s, "forever", "L9", "export", 0, false)                  // no expiry: out
	addNamed(t, s, "mid", "", "export", 7*day, false)                    // in, no label
	// Ordering: by expires_at, then id.
	addNamed(t, s, "tie-b", "", "export", 3*day, false)
	addNamed(t, s, "tie-a", "", "export", 3*day, false)

	got := expiringIDs(t, s)
	wantIDs(t, got, "in1s", "tie-a", "tie-b", "mid", "in14d")

	// Labels travel with the rows.
	rows, err := s.ExpiringExportTokens(context.Background(), staleNow, 14*day)
	if err != nil || len(rows) == 0 || rows[0].Label != "L3" {
		t.Fatalf("rows = %+v err = %v", rows, err)
	}
}

// Exactly now is already expired: excluded.
func TestExpiringExportTokensExcludesNow(t *testing.T) {
	s, _ := open(t)
	tokSeq++
	err := s.AddAPIToken(context.Background(), store.APIToken{ID: "atnow", Hash: fmt.Sprintf("%064d", tokSeq),
		Scope: "export", CreatedAt: ago(30 * 24 * time.Hour), ExpiresAt: ts(staleNow)})
	if err != nil {
		t.Fatal(err)
	}
	wantIDs(t, expiringIDs(t, s))
}

// A smaller window narrows the result; no tokens is an empty result, no error.
func TestExpiringExportTokensWindowArgument(t *testing.T) {
	s, _ := open(t)
	wantIDs(t, expiringIDs(t, s))
	addNamed(t, s, "a", "", "export", 2*24*time.Hour, false)
	addNamed(t, s, "b", "", "export", 10*24*time.Hour, false)
	got, err := s.ExpiringExportTokens(context.Background(), staleNow, 3*24*time.Hour)
	if err != nil || len(got) != 1 || got[0].ID != "a" {
		t.Fatalf("got %+v err %v", got, err)
	}
}
