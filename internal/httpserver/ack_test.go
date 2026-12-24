package httpserver_test

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The tests of BK-T6 (R37.2 to R37.2e): POST /v1/export/ack and the record of
// the archives the server served. Tokens are built at run time; every value is
// synthetic.

type ackRow struct {
	Machine, SHA256, VerifiedAt, CreatedAt string
}

// rawDB opens the rig's database file beside the server, like scopedToken.
func (r *exRig) rawDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(r.path)+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func (r *exRig) acks(t *testing.T) []ackRow {
	t.Helper()
	rows, err := r.rawDB(t).Query(`SELECT machine, archive_sha256, verified_at, created_at FROM backup_acks ORDER BY id`)
	if err != nil {
		t.Fatalf("reading backup_acks: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var out []ackRow
	for rows.Next() {
		var a ackRow
		if err := rows.Scan(&a.Machine, &a.SHA256, &a.VerifiedAt, &a.CreatedAt); err != nil {
			t.Fatal(err)
		}
		out = append(out, a)
	}
	return out
}

func (r *exRig) served(t *testing.T) map[string]string {
	t.Helper()
	rows, err := r.rawDB(t).Query(`SELECT sha256, served_at FROM served_exports`)
	if err != nil {
		t.Fatalf("reading served_exports: %v", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]string{}
	for rows.Next() {
		var h, at string
		if err := rows.Scan(&h, &at); err != nil {
			t.Fatal(err)
		}
		out[h] = at
	}
	return out
}

// postAck sends body to POST /v1/export/ack; an empty token sends no Authorization.
func (r *exRig) postAck(t *testing.T, token, body string) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, r.ts.URL+"/v1/export/ack", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := r.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, b
}

// ackBody builds the JSON body of an acknowledgement.
func ackBody(machine, sha, verifiedAt string) string {
	b, _ := json.Marshal(map[string]string{"machine": machine, "archive_sha256": sha, "verified_at": verifiedAt})
	return string(b)
}

// serveOne exports once and returns the archive's hash, which the server
// served and so may be acknowledged.
func (r *exRig) serveOne(t *testing.T, token string) string {
	t.Helper()
	resp, body := r.export(t, token)
	if resp.StatusCode != 200 {
		t.Fatalf("export: %d %s", resp.StatusCode, body)
	}
	h := resp.Header.Get("X-Luka-Archive-SHA256")
	if h != sum(body) {
		t.Fatalf("export hash header %q is not the body's hash", h)
	}
	return h
}

const verifiedAt = "2026-12-20T15:00:00Z"

func parseTime(t *testing.T, what, s string) time.Time {
	t.Helper()
	ts, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		t.Fatalf("%s %q is not RFC 3339: %v", what, s, err)
	}
	return ts
}

// R37.2: a served hash is stored with the machine and the receipt time.
func TestAckStored(t *testing.T) {
	r := newExRig(t)
	r.seed(t)
	tok, _ := r.exportToken(t)
	h := r.serveOne(t, tok)

	resp, body := r.postAck(t, tok, ackBody("laptop.home", h, verifiedAt))
	if resp.StatusCode != 200 {
		t.Fatalf("status %d: %s", resp.StatusCode, body)
	}
	if mt := resp.Header.Get("Content-Type"); !strings.HasPrefix(mt, "application/json") {
		t.Errorf("Content-Type %q, want application/json", mt)
	}
	if resp.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("Cache-Control %q, want no-store", resp.Header.Get("Cache-Control"))
	}
	var got map[string]any
	if err := json.Unmarshal(body, &got); err != nil || len(got) != 1 || got["status"] != "ok" {
		t.Fatalf("body %q, want {\"status\":\"ok\"}", body)
	}
	acks := r.acks(t)
	if len(acks) != 1 || acks[0].Machine != "laptop.home" || acks[0].SHA256 != h {
		t.Fatalf("backup_acks = %+v", acks)
	}
	if !parseTime(t, "verified_at", acks[0].VerifiedAt).Equal(parseTime(t, "sent", verifiedAt)) {
		t.Errorf("verified_at %q, want %s", acks[0].VerifiedAt, verifiedAt)
	}

	t.Run("another machine acknowledging the same archive is a new row", func(t *testing.T) {
		resp, body := r.postAck(t, tok, ackBody("phone-1", h, verifiedAt))
		if resp.StatusCode != 200 {
			t.Fatalf("status %d: %s", resp.StatusCode, body)
		}
		if n := len(r.acks(t)); n != 2 {
			t.Fatalf("%d rows, want 2", n)
		}
	})
	t.Run("RFC 3339 forms of verified_at", func(t *testing.T) {
		for i, v := range []string{"2026-12-20T10:00:00-05:00", "2026-12-20T15:00:00.123456789Z", "2026-12-20T15:00:00+00:00"} {
			resp, body := r.postAck(t, tok, ackBody(fmt.Sprintf("form-%d", i), h, v))
			if resp.StatusCode != 200 {
				t.Errorf("verified_at %q: status %d: %s", v, resp.StatusCode, body)
			}
		}
	})
	t.Run("machine names of R37.0", func(t *testing.T) {
		for _, m := range []string{"a", strings.Repeat("A", 64), "Host_1.lan-2"} {
			resp, body := r.postAck(t, tok, ackBody(m, h, verifiedAt))
			if resp.StatusCode != 200 {
				t.Errorf("machine %q: status %d: %s", m, resp.StatusCode, body)
			}
		}
	})
}

// R37.2: created_at is the server's receipt time (its clock), not verified_at.
func TestAckUsesServerReceiptTime(t *testing.T) {
	r := newExRig(t)
	r.seed(t)
	tok, _ := r.exportToken(t)
	h := r.serveOne(t, tok)
	r.clk.Advance(3 * time.Hour)
	receipt := r.clk.Now()
	for _, claimed := range []string{"2020-01-01T00:00:00Z", "2099-01-01T00:00:00Z", receipt.Add(-90 * time.Minute).Format(time.RFC3339)} {
		resp, body := r.postAck(t, tok, ackBody("m-"+claimed[:4], h, claimed))
		if resp.StatusCode != 200 {
			t.Fatalf("status %d: %s", resp.StatusCode, body)
		}
	}
	acks := r.acks(t)
	if len(acks) != 3 {
		t.Fatalf("%d rows, want 3: %+v", len(acks), acks)
	}
	for _, a := range acks {
		if got := parseTime(t, "created_at", a.CreatedAt); !got.Equal(receipt) {
			t.Errorf("created_at %s, want the server clock %s (verified_at %s)", a.CreatedAt, receipt.Format(time.RFC3339), a.VerifiedAt)
		}
		if a.CreatedAt == a.VerifiedAt {
			t.Errorf("created_at repeats verified_at: %+v", a)
		}
	}
	// A later receipt gets the later time.
	r.clk.Advance(time.Hour)
	if resp, body := r.postAck(t, tok, ackBody("later", h, verifiedAt)); resp.StatusCode != 200 {
		t.Fatalf("status %d: %s", resp.StatusCode, body)
	}
	acks = r.acks(t)
	if got := parseTime(t, "created_at", acks[3].CreatedAt); !got.Equal(r.clk.Now()) {
		t.Errorf("created_at %s, want %s", got, r.clk.Now())
	}
}

// R37.2b: a hash the server never served is a 400 and nothing is stored.
func TestAckUnknownHashRejected(t *testing.T) {
	r := newExRig(t)
	r.seed(t)
	tok, _ := r.exportToken(t)
	served := r.serveOne(t, tok)

	never := strings.Repeat("ab", 32)
	if never == served {
		t.Fatal("the test hash equals the served one")
	}
	resp, body := r.postAck(t, tok, ackBody("laptop", never, verifiedAt))
	wantProblem(t, "unknown hash", resp, body, 400, "invalid_argument")
	notOAuthChallenge(t, "unknown hash", resp)
	if acks := r.acks(t); len(acks) != 0 {
		t.Fatalf("stored %+v for an unknown hash", acks)
	}
	// The hash of the archive's body with one more byte was not served either.
	_, raw := r.export(t, tok)
	resp, body = r.postAck(t, tok, ackBody("laptop", sum(append(raw, 0)), verifiedAt))
	wantProblem(t, "altered archive hash", resp, body, 400, "invalid_argument")
	if n := len(r.acks(t)); n != 0 {
		t.Fatalf("%d rows stored, want 0", n)
	}
	// An acknowledgement on a server that served nothing is the same 400.
	empty := newExRig(t)
	etok, _ := empty.exportToken(t)
	resp, body = empty.postAck(t, etok, ackBody("laptop", served, verifiedAt))
	wantProblem(t, "nothing served", resp, body, 400, "invalid_argument")
}

// R37.2d: the same machine acknowledging the same hash again is a 200 with no second row.
func TestAckIdempotent(t *testing.T) {
	r := newExRig(t)
	r.seed(t)
	tok, _ := r.exportToken(t)
	h := r.serveOne(t, tok)
	for i := 0; i < 3; i++ {
		resp, body := r.postAck(t, tok, ackBody("laptop", h, verifiedAt))
		if resp.StatusCode != 200 {
			t.Fatalf("ack %d: status %d: %s", i, resp.StatusCode, body)
		}
		var got map[string]any
		if err := json.Unmarshal(body, &got); err != nil || got["status"] != "ok" {
			t.Fatalf("ack %d: body %q", i, body)
		}
		r.clk.Advance(time.Minute)
	}
	if acks := r.acks(t); len(acks) != 1 {
		t.Fatalf("%d rows after 3 identical acks, want 1: %+v", len(acks), acks)
	}
	// A second archive from the same machine is a second row.
	r.clk.Advance(time.Hour)
	if resp, body := r.postAck(t, tok, ackBody("laptop2", h, verifiedAt)); resp.StatusCode != 200 {
		t.Fatalf("status %d: %s", resp.StatusCode, body)
	}
	if n := len(r.acks(t)); n != 2 {
		t.Fatalf("%d rows, want 2", n)
	}
}

// R37.2e and R37.0: errors are problem+json of the data-api shape and store nothing.
func TestAckErrorShape(t *testing.T) {
	r := newExRig(t)
	r.seed(t)
	tok, _ := r.exportToken(t)
	h := r.serveOne(t, tok)
	pad := strings.Repeat(" ", 5000) // leading whitespace: valid JSON, over 4 KiB

	cases := []struct{ name, body string }{
		{"empty body", ""},
		{"not JSON", "machine=laptop"},
		{"JSON array", "[]"},
		{"JSON null", "null"},
		{"empty machine", ackBody("", h, verifiedAt)},
		{"machine of 65 characters", ackBody(strings.Repeat("a", 65), h, verifiedAt)},
		{"machine with a space", ackBody("my laptop", h, verifiedAt)},
		{"machine with a slash", ackBody("../etc", h, verifiedAt)},
		{"machine with a non-ASCII letter", ackBody("portátil", h, verifiedAt)},
		{"machine with a newline", ackBody("a\nb", h, verifiedAt)},
		{"machine missing", fmt.Sprintf(`{"archive_sha256":%q,"verified_at":%q}`, h, verifiedAt)},
		{"machine not a string", fmt.Sprintf(`{"machine":7,"archive_sha256":%q,"verified_at":%q}`, h, verifiedAt)},
		{"sha256 missing", fmt.Sprintf(`{"machine":"m","verified_at":%q}`, verifiedAt)},
		{"sha256 empty", ackBody("m", "", verifiedAt)},
		{"sha256 of 63 characters", ackBody("m", h[:63], verifiedAt)},
		{"sha256 of 65 characters", ackBody("m", h+"0", verifiedAt)},
		{"sha256 not hex", ackBody("m", strings.Repeat("z", 64), verifiedAt)},
		{"verified_at missing", fmt.Sprintf(`{"machine":"m","archive_sha256":%q}`, h)},
		{"verified_at empty", ackBody("m", h, "")},
		{"verified_at not a time", ackBody("m", h, "yesterday")},
		{"verified_at a date only", ackBody("m", h, "2026-12-20")},
		{"verified_at without a zone", ackBody("m", h, "2026-12-20T15:00:00")},
		{"verified_at a number", fmt.Sprintf(`{"machine":"m","archive_sha256":%q,"verified_at":1766242800}`, h)},
		{"unknown field", fmt.Sprintf(`{"machine":"m","archive_sha256":%q,"verified_at":%q,"extra":1}`, h, verifiedAt)},
		{"body over 4 KiB", pad + ackBody("m", h, verifiedAt)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			resp, body := r.postAck(t, tok, c.body)
			wantProblem(t, c.name, resp, body, 400, "invalid_argument")
			notOAuthChallenge(t, c.name, resp)
			if resp.Header.Get("Cache-Control") != "no-store" {
				t.Errorf("Cache-Control %q, want no-store", resp.Header.Get("Cache-Control"))
			}
		})
	}
	if acks := r.acks(t); len(acks) != 0 {
		t.Fatalf("rejected requests stored %+v", acks)
	}
	// Just under 4 KiB of leading whitespace is still accepted.
	ok := strings.Repeat(" ", 3000) + ackBody("m", h, verifiedAt)
	if resp, body := r.postAck(t, tok, ok); resp.StatusCode != 200 {
		t.Fatalf("a 3 KiB body: status %d: %s", resp.StatusCode, body)
	}
}

// R37.2: the route belongs to the export scope, like the export route.
func TestAckScopeAndAuth(t *testing.T) {
	r := newExRig(t)
	r.seed(t)
	tok, _ := r.exportToken(t)
	h := r.serveOne(t, tok)
	good := ackBody("laptop", h, verifiedAt)

	t.Run("no token", func(t *testing.T) {
		resp, body := r.postAck(t, "", good)
		wantProblem(t, "no token", resp, body, 401, "unauthenticated")
		notOAuthChallenge(t, "no token", resp)
		if resp.Header.Get("WWW-Authenticate") != "Bearer" {
			t.Errorf("WWW-Authenticate %q, want Bearer", resp.Header.Get("WWW-Authenticate"))
		}
	})
	t.Run("a token nobody issued", func(t *testing.T) {
		resp, body := r.postAck(t, randomToken(t), good)
		wantProblem(t, "unknown token", resp, body, 401, "unauthenticated")
	})
	t.Run("revoked token", func(t *testing.T) {
		rev, id := r.exportToken(t)
		if err := r.pat.Revoke(t.Context(), id); err != nil {
			t.Fatal(err)
		}
		resp, body := r.postAck(t, rev, good)
		wantProblem(t, "revoked", resp, body, 401, "unauthenticated")
	})
	t.Run("expired token", func(t *testing.T) {
		old, _ := r.exportToken(t) // 30 days
		r.clk.Advance(31 * 24 * time.Hour)
		defer r.clk.Advance(-31 * 24 * time.Hour)
		resp, body := r.postAck(t, old, good)
		wantProblem(t, "expired", resp, body, 401, "unauthenticated")
	})
	for _, scope := range []string{"read", "write"} {
		t.Run(scope+" token", func(t *testing.T) {
			resp, body := r.postAck(t, r.scopedToken(t, scope), good)
			wantProblem(t, scope, resp, body, 403, "insufficient_scope")
			notOAuthChallenge(t, scope, resp)
		})
	}
	if acks := r.acks(t); len(acks) != 0 {
		t.Fatalf("refused requests stored %+v", acks)
	}
	t.Run("the export token is accepted", func(t *testing.T) {
		if resp, body := r.postAck(t, tok, good); resp.StatusCode != 200 {
			t.Fatalf("status %d: %s", resp.StatusCode, body)
		}
	})
	t.Run("rate limited with the export route's budget", func(t *testing.T) {
		// 30 requests per token per minute are shared by both export routes.
		rl := newExRig(t)
		rl.seed(t)
		rtok, _ := rl.exportToken(t)
		rh := rl.serveOne(t, rtok) // 1 of 30
		for i := 2; i <= 30; i++ {
			if resp, body := rl.postAck(t, rtok, ackBody("laptop", rh, verifiedAt)); resp.StatusCode != 200 {
				t.Fatalf("request %d: status %d: %s", i, resp.StatusCode, body)
			}
		}
		resp, body := rl.postAck(t, rtok, ackBody("laptop", rh, verifiedAt))
		wantProblem(t, "31st request", resp, body, 429, "rate_limited")
		retryAfter(t, "31st request", resp)
	})
}

// R37.2: every archive served by GET /v1/export is recorded in the same request.
func TestExportRecordsServedHash(t *testing.T) {
	r := newExRig(t)
	r.seed(t)
	tok, _ := r.exportToken(t)

	// Nothing is recorded by a refused export.
	if resp, _ := r.export(t, randomToken(t)); resp.StatusCode != 401 {
		t.Fatalf("status %d, want 401", resp.StatusCode)
	}
	if got := r.served(t); len(got) != 0 {
		t.Fatalf("a refused export recorded %v", got)
	}

	r.clk.Advance(time.Minute)
	h1 := r.serveOne(t, tok) // readable the moment the body was read: recorded before the response ends
	got := r.served(t)
	at, ok := got[h1]
	if !ok || len(got) != 1 {
		t.Fatalf("served_exports = %v, want exactly %s", got, h1)
	}
	if !parseTime(t, "served_at", at).Equal(r.clk.Now()) {
		t.Errorf("served_at %s, want the server clock %s", at, r.clk.Now())
	}

	// A changed ledger and a later clock serve another archive: both are recorded.
	r.clk.Advance(time.Hour)
	if _, err := r.rawDB(t).Exec(`UPDATE schema_meta SET revision = revision + 1`); err != nil {
		t.Fatal(err)
	}
	h2 := r.serveOne(t, tok)
	if h2 == h1 {
		t.Fatal("two exports at different times and revisions have the same hash")
	}
	got = r.served(t)
	if len(got) != 2 || got[h1] == "" || got[h2] == "" {
		t.Fatalf("served_exports = %v, want %s and %s", got, h1, h2)
	}
	if !parseTime(t, "served_at", got[h2]).Equal(r.clk.Now()) {
		t.Errorf("served_at of the second archive %s, want %s", got[h2], r.clk.Now())
	}
	// Serving the same archive again is not an error and adds no row.
	if again := r.serveOne(t, tok); again == h2 {
		if got := r.served(t); len(got) != 2 {
			t.Fatalf("served_exports has %d rows after a repeat, want 2", len(got))
		}
	}
	// Both served hashes can be acknowledged.
	for _, h := range []string{h1, h2} {
		if resp, body := r.postAck(t, tok, ackBody("laptop", h, verifiedAt)); resp.StatusCode != 200 {
			t.Fatalf("ack of %s: %d %s", h, resp.StatusCode, body)
		}
	}
}
