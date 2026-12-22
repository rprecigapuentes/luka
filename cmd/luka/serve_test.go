package main

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rprecigapuentes/luka/internal/store"
)

// R6.5: refuse to start, name the variable, keep stdout clean.
func TestServeRefusesToStartWithoutConfiguration(t *testing.T) {
	for _, v := range []string{"LUKA_PUBLIC_URL", "LUKA_OWNER_PASSWORD_HASH", "LUKA_SESSION_KEY"} {
		t.Setenv(v, "")
	}
	t.Setenv("LUKA_DB", filepath.Join(t.TempDir(), "luka.db"))
	var out, errOut bytes.Buffer
	code := run([]string{"serve"}, strings.NewReader(""), &out, &errOut)
	if code != 1 || out.Len() != 0 || !strings.Contains(errOut.String(), "LUKA_PUBLIC_URL") {
		t.Fatalf("code %d stdout %q stderr %q", code, out.String(), errOut.String())
	}
}

func TestRevokeRevokesEveryAuthorization(t *testing.T) {
	path := filepath.Join(t.TempDir(), "luka.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, f := range []string{"a", "b"} {
		if err := db.AddGrant(ctx, store.Grant{Family: f, ClientID: "c", Scope: "luka:read", Resource: "r", CreatedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	_ = db.Close()
	var out, errOut bytes.Buffer
	if code := run([]string{"revoke", "--db", path}, strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("code %d: %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "revoked 2") {
		t.Fatalf("stdout = %q", out.String())
	}
	if code := run([]string{"revoke", "--db", path}, strings.NewReader(""), &out, &errOut); code != 0 || !strings.Contains(out.String(), "revoked 0") {
		t.Fatalf("second run: %d %q", code, out.String())
	}
}
