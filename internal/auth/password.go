// Package auth makes Luka its own single-owner OAuth 2.1 authorization server.
// This file holds the owner's password hashing: argon2id in the standard PHC
// string format, compared in constant time. Plaintext is never stored.
package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/argon2"
)

// Params are the argon2id cost parameters.
type Params struct {
	MemoryKiB   uint32
	Iterations  uint32
	Parallelism uint8
}

// DefaultParams: 64 MiB, 3 passes, 2 lanes.
var DefaultParams = Params{MemoryKiB: 64 * 1024, Iterations: 3, Parallelism: 2}

const (
	saltLen = 16
	keyLen  = 32
	// Upper bounds so a hostile or corrupt hash cannot demand gigabytes.
	maxMemoryKiB   = 1024 * 1024
	maxIterations  = 20
	maxParallelism = 32
)

var rawB64 = base64.RawStdEncoding

// HashPassword hashes with DefaultParams.
func HashPassword(password string) (string, error) { return HashPasswordWith(password, DefaultParams) }

// HashPasswordWith hashes with explicit parameters.
func HashPasswordWith(password string, p Params) (string, error) {
	if password == "" {
		return "", errors.New("auth: empty password")
	}
	if err := p.check(); err != nil {
		return "", err
	}
	salt := make([]byte, saltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(password), salt, p.Iterations, p.MemoryKiB, p.Parallelism, keyLen)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version,
		p.MemoryKiB, p.Iterations, p.Parallelism, rawB64.EncodeToString(salt), rawB64.EncodeToString(key)), nil
}

func (p Params) check() error {
	if p.MemoryKiB == 0 || p.MemoryKiB > maxMemoryKiB || p.Iterations == 0 || p.Iterations > maxIterations ||
		p.Parallelism == 0 || p.Parallelism > maxParallelism {
		return fmt.Errorf("auth: argon2id parameters out of range: %+v", p)
	}
	return nil
}

type parsedHash struct {
	params Params
	salt   []byte
	key    []byte
}

func parseHash(s string) (parsedHash, error) {
	var h parsedHash
	parts := strings.Split(s, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" {
		return h, errors.New("auth: not an argon2id PHC string")
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return h, errors.New("auth: unsupported argon2 version")
	}
	var m, t uint32
	var p uint8
	if n, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &m, &t, &p); err != nil || n != 3 {
		return h, errors.New("auth: bad argon2id parameters")
	}
	h.params = Params{MemoryKiB: m, Iterations: t, Parallelism: p}
	if err := h.params.check(); err != nil {
		return h, err
	}
	var err error
	if h.salt, err = rawB64.DecodeString(parts[4]); err != nil || len(h.salt) < 8 {
		return h, errors.New("auth: bad salt")
	}
	if h.key, err = rawB64.DecodeString(parts[5]); err != nil || len(h.key) < 16 {
		return h, errors.New("auth: bad hash")
	}
	return h, nil
}

// ValidateHash reports whether s is a usable argon2id PHC string.
func ValidateHash(s string) error {
	_, err := parseHash(s)
	return err
}

// VerifyPassword compares a password with a stored hash in constant time. A
// malformed hash is an error, never a match.
func VerifyPassword(hash, password string) (bool, error) {
	h, err := parseHash(hash)
	if err != nil {
		return false, err
	}
	got := argon2.IDKey([]byte(password), h.salt, h.params.Iterations, h.params.MemoryKiB, h.params.Parallelism, uint32(len(h.key)))
	return subtle.ConstantTimeCompare(got, h.key) == 1, nil
}
