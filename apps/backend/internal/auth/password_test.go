package auth_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/choiruladamm/mibu/apps/backend/internal/auth"
)

func TestHashAndVerifyPassword(t *testing.T) {
	t.Parallel()

	hash1, err := auth.HashPassword("correct-horse-battery")
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}

	if !strings.HasPrefix(hash1, "$argon2id$v=19$m=19456,t=2,p=1$") {
		t.Fatalf("unexpected phc format: %q", hash1)
	}

	hash2, err := auth.HashPassword("correct-horse-battery")
	if err != nil {
		t.Fatalf("hash password second time: %v", err)
	}

	if hash1 == hash2 {
		t.Fatal("expected distinct random salts to produce distinct hashes")
	}

	ok, err := auth.VerifyPassword("correct-horse-battery", hash1)
	if err != nil {
		t.Fatalf("verify valid password: %v", err)
	}

	if !ok {
		t.Fatal("expected valid password to verify")
	}

	ok, err = auth.VerifyPassword("wrong-password", hash1)
	if err != nil {
		t.Fatalf("verify wrong password: %v", err)
	}

	if ok {
		t.Fatal("expected wrong password to fail verification")
	}
}

func TestHashPasswordErrors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		password string
	}{
		{name: "empty password", password: ""},
		{name: "too long password", password: strings.Repeat("a", 1025)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, err := auth.HashPassword(tt.password)
			if !errors.Is(err, auth.ErrInvalidPassword) {
				t.Fatalf("got err %v, want %v", err, auth.ErrInvalidPassword)
			}
		})
	}
}

func TestVerifyPasswordMalformedHash(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		hash string
	}{
		{name: "empty hash", hash: ""},
		{name: "wrong algorithm", hash: "$bcrypt$v=19$m=19456,t=2,p=1$AAAA$BBBB"},
		{name: "wrong version", hash: "$argon2id$v=18$m=19456,t=2,p=1$AAAA$BBBB"},
		{name: "missing params", hash: "$argon2id$v=19$m=19456,t=2$AAAA$BBBB"},
		{name: "zero memory", hash: "$argon2id$v=19$m=0,t=2,p=1$AAAA$BBBB"},
		{name: "bad base64 salt", hash: "$argon2id$v=19$m=19456,t=2,p=1$!!!$BBBB"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ok, err := auth.VerifyPassword("any-password", tt.hash)
			if err == nil {
				t.Fatalf("expected error for hash %q, got ok=%v", tt.hash, ok)
			}
		})
	}
}
