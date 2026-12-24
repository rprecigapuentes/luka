package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/rprecigapuentes/luka/internal/pat"
	"github.com/rprecigapuentes/luka/internal/store"
)

var (
	tokenRe = regexp.MustCompile(`luka_pat_[A-Za-z0-9_-]+`)
	idRe    = regexp.MustCompile(`(?m)^id:[ \t]+(\S+)[ \t]*$`)
)

// cliSplit runs the command and returns the exit code and the two streams apart.
func cliSplit(args ...string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	code = run(args, strings.NewReader(""), &out, &errOut)
	return code, out.String(), errOut.String()
}

// createToken runs `luka token create` and returns the token and id it printed.
func createToken(t *testing.T, db string, extra ...string) (token, id string) {
	t.Helper()
	args := append([]string{"token", "create", "--db", db, "--scope", "export", "--days", "30"}, extra...)
	code, out, errOut := cliSplit(args...)
	if code != 0 {
		t.Fatalf("token create: %d\nstdout: %s\nstderr: %s", code, out, errOut)
	}
	toks := tokenRe.FindAllString(out, -1)
	ids := idRe.FindStringSubmatch(out)
	if len(toks) != 1 || ids == nil {
		t.Fatalf("stdout %q: want one token and an `id: ` line", out)
	}
	return toks[0], ids[1]
}

// rawTokens reads api_tokens with its own connection, as the file stands.
func rawTokens(t *testing.T, path string) [][]string {
	t.Helper()
	raw, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path)+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = raw.Close() }()
	rows, err := raw.Query(`SELECT id, coalesce(label,''), hash, scope, created_at, coalesce(expires_at,''), coalesce(revoked_at,'') FROM api_tokens ORDER BY id`)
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

func sha(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// R34.7a
func TestTokenFormat(t *testing.T) {
	db := filepath.Join(t.TempDir(), "luka.db")
	seen := map[string]bool{}
	for i := 0; i < 3; i++ {
		tok, id := createToken(t, db)
		body := strings.TrimPrefix(tok, "luka_pat_")
		raw, err := base64.RawURLEncoding.DecodeString(body)
		if len(body) != 43 || err != nil || len(raw) != 32 {
			t.Fatalf("token body %d chars, %d bytes, %v: want 32 random bytes in unpadded base64url", len(body), len(raw), err)
		}
		if seen[tok] || id == "" || strings.Contains(tok, id) {
			t.Fatalf("repeated token or bad id %q", id)
		}
		seen[tok] = true
	}
}

// R34.7: the token is printed once; the database keeps its hash, scope, label and expiry.
func TestExportTokenStoredHashed(t *testing.T) {
	db := filepath.Join(t.TempDir(), "luka.db")
	before := time.Now().UTC().Truncate(time.Second)
	code, out, errOut := cliSplit("token", "create", "--db", db, "--scope", "export", "--days", "90", "--label", "laptop")
	after := time.Now().UTC()
	if code != 0 {
		t.Fatalf("code %d: %s %s", code, out, errOut)
	}
	token := tokenRe.FindString(out)
	id := idRe.FindStringSubmatch(out)
	if token == "" || id == nil {
		t.Fatalf("stdout %q has no token or id", out)
	}
	if n := strings.Count(out+errOut, token); n != 1 {
		t.Fatalf("the token is printed %d times, want once", n)
	}
	rows := rawTokens(t, db)
	if len(rows) != 1 {
		t.Fatalf("%d rows, want 1", len(rows))
	}
	r := rows[0]
	if r[0] != id[1] || r[1] != "laptop" || r[2] != sha(token) || r[3] != "export" || r[6] != "" {
		t.Fatalf("row = %v, want id %s, label laptop, hash of the token, scope export, not revoked", r, id[1])
	}
	created, err1 := time.Parse(time.RFC3339Nano, r[4])
	expires, err2 := time.Parse(time.RFC3339Nano, r[5])
	if err1 != nil || err2 != nil || created.Before(before) || created.After(after) || !expires.Equal(created.Add(90*24*time.Hour)) {
		t.Fatalf("created %q expires %q: want now and now+90 days (%v %v)", r[4], r[5], err1, err2)
	}
	// Neither the token nor its random part is in any file the database writes.
	body := strings.TrimPrefix(token, "luka_pat_")
	for _, suffix := range []string{"", "-wal", "-shm"} {
		b, err := os.ReadFile(db + suffix)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(b, []byte(body)) {
			t.Fatalf("the token is in %s", db+suffix)
		}
	}
	// The stored token authenticates, through the same core the server uses.
	s, err := store.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	got, err := pat.New(s).Authenticate(context.Background(), token)
	if err != nil || got.ID != id[1] || got.Scope != "export" {
		t.Fatalf("Authenticate = %+v, %v", got, err)
	}
}

// R34.7: only the export scope is issued in this phase, and the arguments are checked.
func TestTokenCreateRejectsBadArguments(t *testing.T) {
	db := filepath.Join(t.TempDir(), "luka.db")
	for name, args := range map[string][]string{
		"read scope":    {"--scope", "read", "--days", "30"},
		"write scope":   {"--scope", "write", "--days", "30"},
		"unknown scope": {"--scope", "admin", "--days", "30"},
		"no scope":      {"--days", "30"},
		"no days":       {"--scope", "export"},
		"zero days":     {"--scope", "export", "--days", "0"},
		"negative days": {"--scope", "export", "--days", "-5"},
		"days not int":  {"--scope", "export", "--days", "soon"},
	} {
		code, out, errOut := cliSplit(append([]string{"token", "create", "--db", db}, args...)...)
		if code == 0 || tokenRe.MatchString(out+errOut) || errOut == "" {
			t.Errorf("%s: code %d stdout %q stderr %q", name, code, out, errOut)
		}
		if name == "read scope" || name == "write scope" {
			if !strings.Contains(errOut, "scope") {
				t.Errorf("%s: stderr %q does not name the scope", name, errOut)
			}
		}
	}
	if _, err := os.Stat(db); err == nil { // a rejected command may not even open the database
		if n := len(rawTokens(t, db)); n != 0 {
			t.Fatalf("%d tokens stored by rejected commands", n)
		}
	}
}

type listRow struct{ id, scope, label, created, expires, revoked string }

// parseList reads `luka token list`: a header and one six-field line per token.
func parseList(t *testing.T, out string) map[string]listRow {
	t.Helper()
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	header := strings.ToLower(lines[0])
	for _, col := range []string{"id", "scope", "label", "created", "expires", "revoked"} {
		if !strings.Contains(header, col) {
			t.Fatalf("header %q lacks %q", lines[0], col)
		}
	}
	rows := map[string]listRow{}
	for _, l := range lines[1:] {
		f := strings.Fields(l)
		if len(f) != 6 {
			t.Fatalf("line %q has %d fields, want 6", l, len(f))
		}
		rows[f[0]] = listRow{f[0], f[1], f[2], f[3], f[4], f[5]}
	}
	return rows
}

// R34.7e
func TestTokenListShowsNoSecrets(t *testing.T) {
	db := filepath.Join(t.TempDir(), "luka.db")
	tokA, idA := createToken(t, db, "--label", "laptop")
	tokB, idB := createToken(t, db)
	if code, _, errOut := cliSplit("token", "revoke", "--db", db, idA); code != 0 {
		t.Fatalf("revoke: %d %s", code, errOut)
	}
	code, out, errOut := cliSplit("token", "list", "--db", db)
	if code != 0 {
		t.Fatalf("list: %d %s", code, errOut)
	}
	for _, secret := range []string{tokA, tokB, strings.TrimPrefix(tokA, "luka_pat_"), strings.TrimPrefix(tokB, "luka_pat_"), sha(tokA), sha(tokB), "luka_pat_"} {
		if strings.Contains(out+errOut, secret) {
			t.Fatalf("the listing shows a secret (%d chars): %s", len(secret), out)
		}
	}
	for _, r := range rawTokens(t, db) {
		if strings.Contains(out, r[2]) {
			t.Fatal("the listing shows a stored hash")
		}
	}
	rows := parseList(t, out)
	if len(rows) != 2 {
		t.Fatalf("%d rows, want 2: %s", len(rows), out)
	}
	a, b := rows[idA], rows[idB]
	if a.scope != "export" || a.label != "laptop" || b.label != "-" {
		t.Fatalf("rows: %+v %+v", a, b)
	}
	for _, r := range []listRow{a, b} {
		created, err1 := time.Parse(time.RFC3339, r.created)
		expires, err2 := time.Parse(time.RFC3339, r.expires)
		if err1 != nil || err2 != nil || expires.Sub(created) != 30*24*time.Hour {
			t.Fatalf("row %+v: created and expires want RFC 3339 times 30 days apart (%v %v)", r, err1, err2)
		}
	}
	if _, err := time.Parse(time.RFC3339, a.revoked); err != nil {
		t.Fatalf("revoked column of the revoked token = %q, want a time", a.revoked)
	}
	if b.revoked != "-" {
		t.Fatalf("revoked column of a live token = %q, want -", b.revoked)
	}
}

// R34.7f: revoking marks the row and the token stops authenticating; others are untouched.
func TestTokenRevoke(t *testing.T) {
	db := filepath.Join(t.TempDir(), "luka.db")
	tokA, idA := createToken(t, db)
	tokB, _ := createToken(t, db)
	code, out, errOut := cliSplit("token", "revoke", "--db", db, idA)
	if code != 0 || !strings.Contains(out, idA) || strings.Contains(out+errOut, tokA) {
		t.Fatalf("revoke: %d stdout %q stderr %q", code, out, errOut)
	}
	for _, r := range rawTokens(t, db) {
		if (r[0] == idA) != (r[6] != "") {
			t.Fatalf("row %v: only %s should be revoked", r, idA)
		}
	}
	s, err := store.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	svc := pat.New(s)
	if _, err := svc.Authenticate(context.Background(), tokA); !errors.Is(err, pat.ErrRevoked) {
		t.Fatalf("revoked token: %v, want ErrRevoked", err)
	}
	if _, err := svc.Authenticate(context.Background(), tokB); err != nil {
		t.Fatalf("the other token: %v", err)
	}
}

// R34.7g
func TestTokenRevokeUnknown(t *testing.T) {
	db := filepath.Join(t.TempDir(), "luka.db")
	tok, id := createToken(t, db)
	before := rawTokens(t, db)
	for _, bad := range []string{"missing", strings.ToUpper(id) + "x", id + "0"} {
		code, out, errOut := cliSplit("token", "revoke", "--db", db, bad)
		if code == 0 || errOut == "" || strings.Contains(out+errOut, tok) {
			t.Errorf("revoke %q: code %d stdout %q stderr %q, want non-zero and a message", bad, code, out, errOut)
		}
	}
	if !reflect.DeepEqual(before, rawTokens(t, db)) {
		t.Fatal("an unknown id changed the tokens")
	}
	// Without an id it is a usage error.
	if code, _, errOut := cliSplit("token", "revoke", "--db", db); code != 2 || !strings.Contains(errOut, "usage") {
		t.Fatalf("revoke without an id: %d %q", code, errOut)
	}
}

func TestTokenUsage(t *testing.T) {
	for _, args := range [][]string{{"token"}, {"token", "bogus"}} {
		if code, _, errOut := cliSplit(args...); code != 2 || !strings.Contains(errOut, "usage") {
			t.Errorf("%v: code %d stderr %q, want 2 and a usage line", args, code, errOut)
		}
	}
}
