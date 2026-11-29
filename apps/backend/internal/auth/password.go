package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"golang.org/x/crypto/argon2"
)

const (
	// OWASP Password Storage Cheat Sheet minimum for Argon2id: m=19 MiB, t=2, p=1.
	argonMemoryKiB uint32 = 19 * 1024
	argonTime      uint32 = 2
	argonThreads   uint8  = 1
	argonSaltLen          = 16
	argonKeyLen    uint32 = 32
	maxPasswordLen        = 1024
)

// dummyVerifyWork spends the same Argon2id work as VerifyPassword so unknown or
// non-QA accounts do not leak existence through response timing.
func dummyVerifyWork(password string) {
	if len(password) > maxPasswordLen {
		password = password[:maxPasswordLen]
	}

	var salt [argonSaltLen]byte

	_ = argon2.IDKey(
		[]byte(password),
		salt[:],
		argonTime,
		argonMemoryKiB,
		argonThreads,
		argonKeyLen,
	)
}

// HashPassword hashes password with Argon2id and encodes it in PHC string format.
func HashPassword(password string) (string, error) {
	if password == "" || len(password) > maxPasswordLen {
		return "", ErrInvalidPassword
	}

	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("generate password salt: %w", err)
	}

	key := argon2.IDKey(
		[]byte(password),
		salt,
		argonTime,
		argonMemoryKiB,
		argonThreads,
		argonKeyLen,
	)

	encodedSalt := base64.RawStdEncoding.EncodeToString(salt)
	encodedKey := base64.RawStdEncoding.EncodeToString(key)

	return fmt.Sprintf(
		"$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version,
		argonMemoryKiB,
		argonTime,
		argonThreads,
		encodedSalt,
		encodedKey,
	), nil
}

// VerifyPassword checks password against an Argon2id PHC hash in constant time.
func VerifyPassword(password, encodedHash string) (bool, error) {
	if password == "" || len(password) > maxPasswordLen {
		return false, nil
	}

	params, salt, expectedKey, err := decodeArgon2PHC(encodedHash)
	if err != nil {
		return false, err
	}

	derivedKey := argon2.IDKey(
		[]byte(password),
		salt,
		params.time,
		params.memory,
		params.threads,
		params.keyLen,
	)

	return subtle.ConstantTimeCompare(derivedKey, expectedKey) == 1, nil
}

type argon2Params struct {
	memory  uint32
	time    uint32
	threads uint8
	keyLen  uint32
}

func decodeArgon2PHC(encoded string) (argon2Params, []byte, []byte, error) {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" {
		return argon2Params{}, nil, nil, errors.New("auth: invalid argon2id hash format")
	}

	versionStr, ok := strings.CutPrefix(parts[2], "v=")
	if !ok {
		return argon2Params{}, nil, nil, errors.New("auth: missing argon2id version")
	}

	version, err := strconv.Atoi(versionStr)
	if err != nil || version != argon2.Version {
		return argon2Params{}, nil, nil, errors.New("auth: unsupported argon2id version")
	}

	params, err := parseArgon2Params(parts[3])
	if err != nil {
		return argon2Params{}, nil, nil, err
	}

	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(salt) == 0 {
		return argon2Params{}, nil, nil, errors.New("auth: invalid argon2id salt")
	}

	key, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(key) == 0 || len(key) > 1024 {
		return argon2Params{}, nil, nil, errors.New("auth: invalid argon2id hash")
	}

	params.keyLen = uint32(len(key)) //nolint:gosec // length is bounded to [1, 1024] directly above

	return params, salt, key, nil
}

func parseArgon2Params(raw string) (argon2Params, error) {
	var params argon2Params

	for item := range strings.SplitSeq(raw, ",") {
		k, v, ok := strings.Cut(item, "=")
		if !ok {
			return argon2Params{}, errors.New("auth: malformed argon2id parameter")
		}

		if err := assignArgon2Param(&params, k, v); err != nil {
			return argon2Params{}, err
		}
	}

	if params.memory == 0 || params.time == 0 || params.threads == 0 {
		return argon2Params{}, errors.New("auth: incomplete argon2id parameters")
	}

	return params, nil
}

func assignArgon2Param(params *argon2Params, key, val string) error {
	switch key {
	case "m":
		n, err := strconv.ParseUint(val, 10, 32)
		if err != nil || n == 0 {
			return errors.New("auth: invalid argon2id memory parameter")
		}

		params.memory = uint32(n)
	case "t":
		n, err := strconv.ParseUint(val, 10, 32)
		if err != nil || n == 0 {
			return errors.New("auth: invalid argon2id time parameter")
		}

		params.time = uint32(n)
	case "p":
		n, err := strconv.ParseUint(val, 10, 8)
		if err != nil || n == 0 {
			return errors.New("auth: invalid argon2id parallelism parameter")
		}

		params.threads = uint8(n)
	default:
		return errors.New("auth: unknown argon2id parameter")
	}

	return nil
}
