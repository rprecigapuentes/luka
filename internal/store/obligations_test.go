package store_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/rprecigapuentes/luka/internal/ledger"
	"github.com/rprecigapuentes/luka/internal/store"
)

func oneObligation(id string) store.Obligation {
	one, day := 1, 15
	return store.Obligation{ID: id, Kind: "recurring", Direction: "outflow", Name: "internet", AmountKind: "fixed",
		Amount: 9000000, Currency: "COP", Frequency: "monthly", Interval: &one, DueDay: &day, WeekendRule: "none",
		StartsOn: "2026-12-01", CreatedAt: "2026-12-22T10:00:00Z", Source: "mcp"}
}

// R28.3, R28.3b: the key, hash and response are stored with the write, and a
// failing write leaves neither the row nor the key.
func TestWriteObligationIdempotency(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	insert := func(id string) func(*store.ObligationTx) ([]byte, error) {
		return func(tx *store.ObligationTx) ([]byte, error) {
			return []byte(id), tx.Insert(oneObligation(id))
		}
	}
	resp, replayed, err := s.WriteObligation(ctx, "k", "op", "h1", now, insert("a"))
	if err != nil || replayed || string(resp) != "a" {
		t.Fatalf("first = %q, %v, %v", resp, replayed, err)
	}
	// Same key, operation and hash: the stored response, fn not called.
	resp, replayed, err = s.WriteObligation(ctx, "k", "op", "h1", now, func(*store.ObligationTx) ([]byte, error) {
		t.Fatal("fn called on a replay")
		return nil, nil
	})
	if err != nil || !replayed || string(resp) != "a" {
		t.Fatalf("replay = %q, %v, %v", resp, replayed, err)
	}
	for _, c := range []struct{ op, hash string }{{"op", "h2"}, {"other", "h1"}} {
		if _, _, err := s.WriteObligation(ctx, "k", c.op, c.hash, now, insert("b")); !errors.Is(err, store.ErrIdempotencyMismatch) {
			t.Fatalf("%+v: err = %v, want ErrIdempotencyMismatch", c, err)
		}
	}
	// A failing fn rolls back its writes and does not consume the key.
	boom := errors.New("boom")
	_, _, err = s.WriteObligation(ctx, "k2", "op", "h", now, func(tx *store.ObligationTx) ([]byte, error) {
		if err := tx.Insert(oneObligation("c")); err != nil {
			return nil, err
		}
		return nil, boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if _, err := s.Obligation(ctx, "c"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("rolled-back obligation: %v", err)
	}
	if _, replayed, err := s.WriteObligation(ctx, "k2", "op", "h", now, insert("c")); err != nil || replayed {
		t.Fatalf("key reused after a failure: %v, %v", replayed, err)
	}
	list, err := s.Obligations(ctx)
	if err != nil || len(list) != 2 || list[0].ID != "a" || list[1].ID != "c" {
		t.Fatalf("list = %+v, %v", list, err)
	}
}

// R28.6: an account's currency and archived state are readable in the write transaction.
func TestObligationTxAccountState(t *testing.T) {
	s, path := open(t)
	ctx := context.Background()
	if err := s.AddAccount(ctx, account(t, "nu", ledger.Savings, "0")); err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = raw.Close() }()
	now := time.Now()
	check := func(wantArchived bool) {
		t.Helper()
		_, _, err := s.WriteObligation(ctx, "k"+time.Now().String(), "op", "h", now, func(tx *store.ObligationTx) ([]byte, error) {
			a, err := tx.Account("nu")
			if err != nil || a.Currency != "COP" || a.Archived != wantArchived {
				t.Fatalf("account = %+v, %v; want COP archived=%v", a, err, wantArchived)
			}
			if _, err := tx.Account("ghost"); !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("unknown account: %v", err)
			}
			return []byte("{}"), nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	check(false)
	if _, err := raw.Exec(`UPDATE accounts SET archived_at = '2026-12-10T00:00:00Z' WHERE id = 'nu'`); err != nil {
		t.Fatal(err)
	}
	check(true)
}
