package store_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/rprecigapuentes/luka/internal/store"
)

// R37.3-R37.3d at the store level. Every value is synthetic.

var staleNow = time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)

func ts(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func ago(d time.Duration) string { return ts(staleNow.Add(-d)) }

const day7 = 7 * 24 * time.Hour

var tokSeq int

// addTok stores a token of the scope created age ago; expires/revoked are
// offsets from staleNow (zero means unset).
func addTok(t *testing.T, s *store.Store, scope string, age time.Duration, expiresIn time.Duration, revoked bool) {
	t.Helper()
	tokSeq++
	tok := store.APIToken{ID: fmt.Sprintf("tk%d", tokSeq), Hash: fmt.Sprintf("%064d", tokSeq), Scope: scope, CreatedAt: ago(age)}
	if expiresIn != 0 {
		tok.ExpiresAt = ts(staleNow.Add(expiresIn))
	}
	ctx := context.Background()
	if err := s.AddAPIToken(ctx, tok); err != nil {
		t.Fatal(err)
	}
	if revoked {
		if err := s.RevokeAPIToken(ctx, tok.ID, ago(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
}

// addAck stores an acknowledgement received age ago. verifiedAgo is the
// client's own claim and must never matter.
func addAck(t *testing.T, s *store.Store, age, verifiedAgo time.Duration) {
	t.Helper()
	tokSeq++
	_, err := s.AddBackupAck(context.Background(), store.BackupAck{Machine: "m", SHA256: fmt.Sprintf("%064d", tokSeq),
		VerifiedAt: ago(verifiedAgo), CreatedAt: ago(age)})
	if err != nil {
		t.Fatal(err)
	}
}

func wantStale(t *testing.T, s *store.Store, want bool) {
	t.Helper()
	got, err := s.BackupStale(context.Background(), staleNow)
	if err != nil {
		t.Fatalf("BackupStale: %v", err)
	}
	if got != want {
		t.Fatalf("BackupStale = %v, want %v", got, want)
	}
}

// R37.3: an old export token and no acknowledgement at all.
func TestBackupStaleOldTokenNoAck(t *testing.T) {
	s, _ := open(t)
	addTok(t, s, "export", 8*24*time.Hour, 0, false)
	wantStale(t, s, true)
}

// R37.3: the only acknowledgement is older than 7 days.
func TestBackupStaleOldAck(t *testing.T) {
	s, _ := open(t)
	addTok(t, s, "export", 30*24*time.Hour, 0, false)
	addAck(t, s, 8*24*time.Hour, 8*24*time.Hour)
	wantStale(t, s, true)
}

// R37.3b: a recent acknowledgement clears it.
func TestBackupStaleFreshAck(t *testing.T) {
	s, _ := open(t)
	addTok(t, s, "export", 30*24*time.Hour, 0, false)
	addAck(t, s, 6*24*time.Hour, 6*24*time.Hour)
	wantStale(t, s, false)
}

// R37.3: the server receipt time counts, not the client's verified_at.
func TestBackupStaleUsesReceiptTime(t *testing.T) {
	s, _ := open(t)
	addTok(t, s, "export", 30*24*time.Hour, 0, false)
	addAck(t, s, time.Hour, 20*24*time.Hour) // received now, claims an old check
	wantStale(t, s, false)

	s2, _ := open(t)
	addTok(t, s2, "export", 30*24*time.Hour, 0, false)
	addAck(t, s2, 9*24*time.Hour, time.Hour) // claims a fresh check, received long ago
	wantStale(t, s2, true)
}

// R37.3: the newest acknowledgement decides, whatever the order of insertion.
func TestBackupStaleNewestAckWins(t *testing.T) {
	s, _ := open(t)
	addTok(t, s, "export", 30*24*time.Hour, 0, false)
	addAck(t, s, 2*24*time.Hour, 2*24*time.Hour)
	addAck(t, s, 20*24*time.Hour, 20*24*time.Hour)
	wantStale(t, s, false)
}

// R37.3d: no export token ever.
func TestBackupStaleNoToken(t *testing.T) {
	s, _ := open(t)
	wantStale(t, s, false)
	addAck(t, s, 30*24*time.Hour, 30*24*time.Hour)
	wantStale(t, s, false)
}

// R37.3d: a token younger than 7 days with no acknowledgement.
func TestBackupStaleYoungToken(t *testing.T) {
	s, _ := open(t)
	addTok(t, s, "export", 3*24*time.Hour, 0, false)
	wantStale(t, s, false)
}

// Boundaries: exactly 7 days is neither old enough (token) nor old (ack).
func TestBackupStaleBoundaries(t *testing.T) {
	cases := []struct {
		name     string
		tokenAge time.Duration
		ackAge   time.Duration // 0 = no ack
		want     bool
	}{
		{"token exactly 7d, no ack", day7, 0, false},
		{"token 7d+1s, no ack", day7 + time.Second, 0, true},
		{"ack exactly 7d", 30 * 24 * time.Hour, day7, false},
		{"ack 7d+1s", 30 * 24 * time.Hour, day7 + time.Second, true},
		{"ack 7d-1s", 30 * 24 * time.Hour, day7 - time.Second, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, _ := open(t)
			addTok(t, s, "export", c.tokenAge, 0, false)
			if c.ackAge > 0 {
				addAck(t, s, c.ackAge, c.ackAge)
			}
			wantStale(t, s, c.want)
		})
	}
}

// Any export token that ever existed counts, live or not: revoked and expired
// ones too. Read and write tokens never do.
func TestBackupStaleExportTokensInAnyState(t *testing.T) {
	old := 30 * 24 * time.Hour
	for name, tc := range map[string]struct {
		add  func(*testing.T, *store.Store)
		want bool
	}{
		"revoked": {func(t *testing.T, s *store.Store) { addTok(t, s, "export", old, 0, true) }, true},
		"expired": {func(t *testing.T, s *store.Store) { addTok(t, s, "export", old, -time.Hour, false) }, true},
		"future":  {func(t *testing.T, s *store.Store) { addTok(t, s, "export", old, 24*time.Hour, false) }, true},
		"read":    {func(t *testing.T, s *store.Store) { addTok(t, s, "read", old, 0, false) }, false},
		"write":   {func(t *testing.T, s *store.Store) { addTok(t, s, "write", old, 0, false) }, false},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := open(t)
			tc.add(t, s)
			wantStale(t, s, tc.want)
		})
	}
	// A dead export token younger than 7 days still does not count.
	s, _ := open(t)
	addTok(t, s, "export", 3*24*time.Hour, -time.Hour, true)
	wantStale(t, s, false)
}

// Regression: a token that expired (the 365-day case) used to silence the
// warning; staleness counts from the last good ack only.
func TestBackupStaleExpiredTokenStillStale(t *testing.T) {
	s, _ := open(t)
	// Created 400 days ago, expired 35 days ago.
	addTok(t, s, "export", 400*24*time.Hour, -35*24*time.Hour, false)
	wantStale(t, s, true)
	addAck(t, s, 8*24*time.Hour, 8*24*time.Hour)
	wantStale(t, s, true)
	addAck(t, s, 2*24*time.Hour, 2*24*time.Hour)
	wantStale(t, s, false)
}

// BackupStale writes nothing.
func TestBackupStaleReadsOnly(t *testing.T) {
	s, _ := open(t)
	addTok(t, s, "export", 30*24*time.Hour, 0, false)
	wantStale(t, s, true)
	acks, err := s.BackupAcks(context.Background())
	if err != nil || len(acks) != 0 {
		t.Fatalf("acks=%v err=%v", acks, err)
	}
}
