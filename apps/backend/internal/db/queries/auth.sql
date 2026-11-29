-- name: CreateUser :one
INSERT INTO users (email, is_qa)
VALUES ($1, $2)
RETURNING id, email, is_qa, created_at;

-- name: GetUserByID :one
SELECT id, email, is_qa, created_at
FROM users
WHERE id = $1;

-- name: GetUserByEmail :one
-- Email is unique only among QA accounts; prefer the QA account, then the oldest.
SELECT id, email, is_qa, created_at
FROM users
WHERE lower(email) = lower($1)
ORDER BY is_qa DESC, created_at
LIMIT 1;

-- name: DeleteUser :execrows
DELETE FROM users
WHERE id = $1;

-- name: GetIdentityByIssuerSubject :one
SELECT id, user_id, issuer, subject, email, created_at
FROM identities
WHERE issuer = $1 AND subject = $2;

-- name: CreateIdentity :one
INSERT INTO identities (user_id, issuer, subject, email)
VALUES ($1, $2, $3, $4)
RETURNING id, user_id, issuer, subject, email, created_at;

-- name: GetQACredentialByEmail :one
SELECT u.id, u.email, u.is_qa, u.created_at, pc.password_hash
FROM users u
JOIN password_credentials pc ON pc.user_id = u.id
WHERE lower(u.email) = lower($1) AND u.is_qa = true;

-- name: UpsertPasswordCredential :exec
INSERT INTO password_credentials (user_id, password_hash, updated_at)
VALUES ($1, $2, now())
ON CONFLICT (user_id) DO UPDATE
SET password_hash = EXCLUDED.password_hash,
    updated_at = now();

-- name: CreateSession :one
INSERT INTO sessions (user_id, token_hash, device_name)
VALUES ($1, $2, $3)
RETURNING id, user_id, token_hash, device_name, created_at, last_seen_at, revoked_at;

-- name: GetActiveSessionByTokenHash :one
SELECT id, user_id, device_name, created_at, last_seen_at
FROM sessions
WHERE token_hash = $1 AND revoked_at IS NULL;

-- name: TouchSessionLastSeen :exec
UPDATE sessions
SET last_seen_at = now()
WHERE id = $1
  AND revoked_at IS NULL
  AND last_seen_at < now() - interval '1 minute';

-- name: ListActiveSessionsByUser :many
SELECT id, device_name, created_at, last_seen_at
FROM sessions
WHERE user_id = $1 AND revoked_at IS NULL
ORDER BY last_seen_at DESC, created_at DESC;

-- name: RevokeSessionByIDAndUser :execrows
UPDATE sessions
SET revoked_at = now()
WHERE id = $1 AND user_id = $2 AND revoked_at IS NULL;

-- name: RevokeAllUserSessions :execrows
UPDATE sessions
SET revoked_at = now()
WHERE user_id = $1 AND revoked_at IS NULL;
