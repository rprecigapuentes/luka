package auth_test

import (
	"strings"
	"testing"

	"github.com/rprecigapuentes/luka/internal/auth"
)

// Cheap parameters keep the tests fast; production uses auth.DefaultParams.
var fast = auth.Params{MemoryKiB: 64, Iterations: 1, Parallelism: 1}

// R8.10
func TestHashIsArgon2idPHCAndVerifies(t *testing.T) {
	h, err := auth.HashPasswordWith("correct horse", fast)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(h, "$argon2id$v=19$m=64,t=1,p=1$") || strings.Contains(h, "correct horse") {
		t.Fatalf("hash = %q", h)
	}
	if ok, err := auth.VerifyPassword(h, "correct horse"); err != nil || !ok {
		t.Fatalf("right password: %v, %v", ok, err)
	}
	if ok, err := auth.VerifyPassword(h, "wrong"); err != nil || ok {
		t.Fatalf("wrong password: %v, %v", ok, err)
	}
}

func TestSamePasswordGivesDifferentHashes(t *testing.T) {
	a, _ := auth.HashPasswordWith("x", fast)
	b, _ := auth.HashPasswordWith("x", fast)
	if a == b {
		t.Fatal("salt is not random")
	}
}

func TestDefaultParamsAreStrong(t *testing.T) {
	p := auth.DefaultParams
	if p.MemoryKiB < 64*1024 || p.Iterations < 3 || p.Parallelism < 1 {
		t.Fatalf("weak defaults: %+v", p)
	}
}

func TestMalformedHashesAreRejected(t *testing.T) {
	good, _ := auth.HashPasswordWith("x", fast)
	for _, bad := range []string{
		"", "plaintext", "$argon2i$v=19$m=64,t=1,p=1$c2FsdHNhbHRzYWx0$aGFzaA",
		"$argon2id$v=18$m=64,t=1,p=1$c2FsdHNhbHRzYWx0$aGFzaGhhc2hoYXNoaGFzaA",
		"$argon2id$v=19$m=0,t=1,p=1$c2FsdHNhbHRzYWx0$aGFzaGhhc2hoYXNoaGFzaA",
		"$argon2id$v=19$m=64,t=1,p=1$!!!$aGFzaA",
		strings.TrimSuffix(good, good[len(good)-4:]) + "!!!!",
	} {
		if err := auth.ValidateHash(bad); err == nil {
			t.Errorf("ValidateHash(%q) accepted", bad)
		}
		if ok, err := auth.VerifyPassword(bad, "x"); ok || err == nil {
			t.Errorf("VerifyPassword(%q) = %v, %v", bad, ok, err)
		}
	}
	if err := auth.ValidateHash(good); err != nil {
		t.Fatalf("good hash rejected: %v", err)
	}
}

func TestEmptyPasswordIsRejected(t *testing.T) {
	if _, err := auth.HashPasswordWith("", fast); err == nil {
		t.Fatal("empty password hashed")
	}
}
