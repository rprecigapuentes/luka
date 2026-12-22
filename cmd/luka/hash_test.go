package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/rprecigapuentes/luka/internal/auth"
)

// R10.1 with piped input: only the hash goes to stdout.
func TestHashPasswordFromPipe(t *testing.T) {
	var out, errOut bytes.Buffer
	code := run([]string{"hash-password"}, strings.NewReader("s3cret pass\n"), &out, &errOut)
	if code != 0 {
		t.Fatalf("code %d: %s", code, errOut.String())
	}
	hash := strings.TrimSpace(out.String())
	if strings.Count(out.String(), "\n") != 1 || !strings.HasPrefix(hash, "$argon2id$") {
		t.Fatalf("stdout = %q", out.String())
	}
	if ok, err := auth.VerifyPassword(hash, "s3cret pass"); err != nil || !ok {
		t.Fatalf("hash does not verify: %v %v", ok, err)
	}
	if strings.Contains(out.String()+errOut.String(), "s3cret") {
		t.Fatal("the password was echoed")
	}
}

func TestHashPasswordRejectsEmpty(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"hash-password"}, strings.NewReader("\n"), &out, &errOut); code == 0 || out.Len() != 0 {
		t.Fatalf("code %d, stdout %q", code, out.String())
	}
	if code := run([]string{"hash-password"}, strings.NewReader(""), &out, &errOut); code == 0 || out.Len() != 0 {
		t.Fatalf("no input: code %d", code)
	}
}

func TestConfirmTwice(t *testing.T) {
	seq := func(vals ...string) func() (string, error) {
		i := 0
		return func() (string, error) { v := vals[i]; i++; return v, nil }
	}
	if pw, err := confirmTwice(seq("abc", "abc")); err != nil || pw != "abc" {
		t.Fatalf("matching: %q %v", pw, err)
	}
	if _, err := confirmTwice(seq("abc", "abd")); err == nil {
		t.Fatal("mismatch accepted")
	}
	if _, err := confirmTwice(seq("", "")); err == nil {
		t.Fatal("empty accepted")
	}
	failing := func() (string, error) { return "", errors.New("boom") }
	if _, err := confirmTwice(failing); err == nil {
		t.Fatal("read error swallowed")
	}
}
