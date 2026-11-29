// Package auth implements Google OIDC sign-in, QA password authentication, and opaque sessions.
package auth

import (
	"errors"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
)

const pgUniqueViolationCode = "23505"

var (
	// ErrInvalidToken indicates an invalid, expired, or unverified Google ID token.
	ErrInvalidToken = errors.New("auth: invalid id token")
	// ErrInvalidCredentials indicates failed QA password authentication.
	ErrInvalidCredentials = errors.New("auth: invalid credentials")
	// ErrUnauthorized indicates a missing, unknown, or revoked session token.
	ErrUnauthorized = errors.New("auth: unauthorized")
	// ErrSessionNotFound indicates the target session does not exist for the user.
	ErrSessionNotFound = errors.New("auth: session not found")
	// ErrUserNotFound indicates no user exists for the requested identifier.
	ErrUserNotFound = errors.New("auth: user not found")
	// ErrNotQAAccount indicates a password operation targeted a non-QA user.
	ErrNotQAAccount = errors.New("auth: user is not a qa account")
	// ErrEmailExists indicates a user with the email already exists.
	ErrEmailExists = errors.New("auth: email already exists")
	// ErrInvalidEmail indicates a malformed or empty email address.
	ErrInvalidEmail = errors.New("auth: invalid email")
	// ErrInvalidPassword indicates an empty or overly long password.
	ErrInvalidPassword = errors.New("auth: invalid password")
)

func normalizeEmail(raw string) string {
	return strings.ToLower(strings.TrimSpace(raw))
}

func validateEmail(raw string) (string, error) {
	email := normalizeEmail(raw)
	if email == "" || strings.ContainsAny(email, " \t\r\n") {
		return "", ErrInvalidEmail
	}

	local, domain, ok := strings.Cut(email, "@")
	if !ok || local == "" || domain == "" || strings.Contains(domain, "@") {
		return "", ErrInvalidEmail
	}

	return email, nil
}

func isUniqueViolation(err error) bool {
	pgErr, ok := errors.AsType[*pgconn.PgError](err)

	return ok && pgErr.Code == pgUniqueViolationCode
}
