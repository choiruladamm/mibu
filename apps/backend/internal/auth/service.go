package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/choiruladamm/mibu/apps/backend/internal/db"
)

const (
	sessionTokenBytes      = 32
	maxDeviceNameRunes     = 255
	lastSeenUpdateInterval = time.Minute
)

// SessionInfo identifies an active authenticated session.
type SessionInfo struct {
	ID         uuid.UUID
	UserID     uuid.UUID
	DeviceName string
	CreatedAt  time.Time
	LastSeenAt time.Time
}

// UserSummary contains the public user fields returned on sign-in.
type UserSummary struct {
	ID    uuid.UUID `json:"id"`
	Email string    `json:"email"`
}

// Result contains the issued session token and authenticated user summary.
type Result struct {
	Token string      `json:"token"`
	User  UserSummary `json:"user"`
}

// GenerateSessionToken returns a 32-byte base64url session token and its SHA-256 hash.
func GenerateSessionToken() (string, []byte, error) {
	raw := make([]byte, sessionTokenBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", nil, fmt.Errorf("generate session token: %w", err)
	}

	token := base64.RawURLEncoding.EncodeToString(raw)

	return token, HashSessionToken(token), nil
}

// HashSessionToken returns the SHA-256 digest of a raw bearer session token.
func HashSessionToken(rawToken string) []byte {
	sum := sha256.Sum256([]byte(rawToken))

	return sum[:]
}

// SignInWithGoogle verifies rawIDToken, finds or creates the Mibu user, and issues a session.
func SignInWithGoogle(
	ctx context.Context,
	pool *pgxpool.Pool,
	verify TokenVerifier,
	rawIDToken string,
	deviceName string,
) (Result, error) {
	if verify == nil {
		return Result{}, ErrInvalidToken
	}

	identity, err := verify(ctx, rawIDToken)
	if err != nil {
		return Result{}, err
	}

	res, err := signInGoogleIdentity(ctx, pool, identity, deviceName)
	if err != nil && isUniqueViolation(err) {
		// Retry once if a concurrent first-time sign-in created the identity first.
		return signInGoogleIdentity(ctx, pool, identity, deviceName)
	}

	return res, err
}

func signInGoogleIdentity(
	ctx context.Context,
	pool *pgxpool.Pool,
	identity GoogleIdentity,
	deviceName string,
) (res Result, retErr error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return Result{}, fmt.Errorf("begin google sign-in tx: %w", err)
	}

	defer func() {
		if rbErr := rollbackTx(ctx, tx); rbErr != nil {
			retErr = errors.Join(retErr, rbErr)
		}
	}()

	q := db.New(tx)

	user, err := findOrCreateGoogleUser(ctx, q, identity)
	if err != nil {
		return Result{}, err
	}

	token, err := createSessionTx(ctx, q, user.ID, deviceName)
	if err != nil {
		return Result{}, err
	}

	if err := tx.Commit(ctx); err != nil {
		return Result{}, fmt.Errorf("commit google sign-in tx: %w", err)
	}

	return Result{
		Token: token,
		User: UserSummary{
			ID:    user.ID,
			Email: user.Email,
		},
	}, nil
}

func findOrCreateGoogleUser(ctx context.Context, q *db.Queries, identity GoogleIdentity) (db.User, error) {
	existing, err := q.GetIdentityByIssuerSubject(ctx, db.GetIdentityByIssuerSubjectParams{
		Issuer:  identity.Issuer,
		Subject: identity.Subject,
	})
	if err == nil {
		user, userErr := q.GetUserByID(ctx, existing.UserID)
		if userErr != nil {
			return db.User{}, fmt.Errorf("load user for identity: %w", userErr)
		}

		return user, nil
	}

	if !errors.Is(err, pgx.ErrNoRows) {
		return db.User{}, fmt.Errorf("lookup google identity: %w", err)
	}

	user, err := q.CreateUser(ctx, db.CreateUserParams{
		Email: identity.Email,
		IsQa:  false,
	})
	if err != nil {
		return db.User{}, fmt.Errorf("create google user: %w", err)
	}

	_, err = q.CreateIdentity(ctx, db.CreateIdentityParams{
		UserID:  user.ID,
		Issuer:  identity.Issuer,
		Subject: identity.Subject,
		Email:   identity.Email,
	})
	if err != nil {
		return db.User{}, fmt.Errorf("create google identity: %w", err)
	}

	return user, nil
}

// SignInWithPassword authenticates a QA-flagged user with a password credential and issues a session.
// Unknown emails, non-QA users, missing credentials, and wrong passwords all return ErrInvalidCredentials.
func SignInWithPassword(
	ctx context.Context,
	conn db.DBTX,
	email string,
	password string,
	deviceName string,
) (Result, error) {
	normalized := normalizeEmail(email)
	if normalized == "" || password == "" {
		dummyVerifyWork("dummy-password")

		return Result{}, ErrInvalidCredentials
	}

	q := db.New(conn)

	cred, err := q.GetQACredentialByEmail(ctx, normalized)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			dummyVerifyWork(password)

			return Result{}, ErrInvalidCredentials
		}

		return Result{}, fmt.Errorf("lookup qa credential: %w", err)
	}

	ok, err := VerifyPassword(password, cred.PasswordHash)
	if err != nil {
		return Result{}, fmt.Errorf("verify password: %w", err)
	}

	if !ok {
		return Result{}, ErrInvalidCredentials
	}

	token, err := createSessionTx(ctx, q, cred.ID, deviceName)
	if err != nil {
		return Result{}, err
	}

	return Result{
		Token: token,
		User: UserSummary{
			ID:    cred.ID,
			Email: cred.Email,
		},
	}, nil
}

// AuthenticateSession validates a bearer session token and refreshes last_seen_at
// at most once per minute.
func AuthenticateSession(ctx context.Context, conn db.DBTX, rawToken string) (SessionInfo, error) {
	if rawToken == "" {
		return SessionInfo{}, ErrUnauthorized
	}

	q := db.New(conn)
	tokenHash := HashSessionToken(rawToken)

	row, err := q.GetActiveSessionByTokenHash(ctx, tokenHash)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return SessionInfo{}, ErrUnauthorized
		}

		return SessionInfo{}, fmt.Errorf("lookup active session: %w", err)
	}

	if time.Since(row.LastSeenAt) >= lastSeenUpdateInterval {
		if err := q.TouchSessionLastSeen(ctx, row.ID); err != nil {
			return SessionInfo{}, fmt.Errorf("update session last seen: %w", err)
		}
	}

	return SessionInfo{
		ID:         row.ID,
		UserID:     row.UserID,
		DeviceName: row.DeviceName,
		CreatedAt:  row.CreatedAt,
		LastSeenAt: row.LastSeenAt,
	}, nil
}

// GetUser fetches a user by ID.
func GetUser(ctx context.Context, conn db.DBTX, userID uuid.UUID) (db.User, error) {
	user, err := db.New(conn).GetUserByID(ctx, userID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return db.User{}, ErrUserNotFound
		}

		return db.User{}, fmt.Errorf("get user: %w", err)
	}

	return user, nil
}

// ListSessions returns active sessions belonging to userID.
func ListSessions(ctx context.Context, conn db.DBTX, userID uuid.UUID) ([]db.ListActiveSessionsByUserRow, error) {
	rows, err := db.New(conn).ListActiveSessionsByUser(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("list sessions: %w", err)
	}

	return rows, nil
}

// RevokeSession revokes a single active session owned by userID.
func RevokeSession(ctx context.Context, conn db.DBTX, userID, sessionID uuid.UUID) error {
	affected, err := db.New(conn).RevokeSessionByIDAndUser(ctx, db.RevokeSessionByIDAndUserParams{
		ID:     sessionID,
		UserID: userID,
	})
	if err != nil {
		return fmt.Errorf("revoke session: %w", err)
	}

	if affected == 0 {
		return ErrSessionNotFound
	}

	return nil
}

// DeleteAccount permanently removes a user and cascades to identities, credentials, and sessions.
func DeleteAccount(ctx context.Context, conn db.DBTX, userID uuid.UUID) error {
	affected, err := db.New(conn).DeleteUser(ctx, userID)
	if err != nil {
		return fmt.Errorf("delete user: %w", err)
	}

	if affected == 0 {
		return ErrUserNotFound
	}

	return nil
}

// CreateQAUser provisions a new QA-flagged user with an Argon2id password credential.
func CreateQAUser(
	ctx context.Context,
	pool *pgxpool.Pool,
	rawEmail string,
	password string,
) (user db.User, retErr error) {
	email, err := validateEmail(rawEmail)
	if err != nil {
		return db.User{}, err
	}

	hash, err := HashPassword(password)
	if err != nil {
		return db.User{}, err
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		return db.User{}, fmt.Errorf("begin create qa user tx: %w", err)
	}

	defer func() {
		if rbErr := rollbackTx(ctx, tx); rbErr != nil {
			retErr = errors.Join(retErr, rbErr)
		}
	}()

	q := db.New(tx)

	created, err := q.CreateUser(ctx, db.CreateUserParams{
		Email: email,
		IsQa:  true,
	})
	if err != nil {
		if isUniqueViolation(err) {
			return db.User{}, ErrEmailExists
		}

		return db.User{}, fmt.Errorf("create qa user: %w", err)
	}

	err = q.UpsertPasswordCredential(ctx, db.UpsertPasswordCredentialParams{
		UserID:       created.ID,
		PasswordHash: hash,
	})
	if err != nil {
		return db.User{}, fmt.Errorf("store qa password credential: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return db.User{}, fmt.Errorf("commit create qa user tx: %w", err)
	}

	return created, nil
}

// SetQAPassword replaces the Argon2id password credential for an existing QA user.
func SetQAPassword(ctx context.Context, conn db.DBTX, rawEmail, password string) (db.User, error) {
	email, err := validateEmail(rawEmail)
	if err != nil {
		return db.User{}, err
	}

	hash, err := HashPassword(password)
	if err != nil {
		return db.User{}, err
	}

	q := db.New(conn)

	user, err := q.GetUserByEmail(ctx, email)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return db.User{}, ErrUserNotFound
		}

		return db.User{}, fmt.Errorf("lookup user by email: %w", err)
	}

	if !user.IsQa {
		return db.User{}, ErrNotQAAccount
	}

	err = q.UpsertPasswordCredential(ctx, db.UpsertPasswordCredentialParams{
		UserID:       user.ID,
		PasswordHash: hash,
	})
	if err != nil {
		return db.User{}, fmt.Errorf("update qa password credential: %w", err)
	}

	return user, nil
}

// RevokeUserSessionsByEmail revokes all active sessions for the user with rawEmail.
func RevokeUserSessionsByEmail(ctx context.Context, conn db.DBTX, rawEmail string) (int64, error) {
	email, err := validateEmail(rawEmail)
	if err != nil {
		return 0, err
	}

	q := db.New(conn)

	user, err := q.GetUserByEmail(ctx, email)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, ErrUserNotFound
		}

		return 0, fmt.Errorf("lookup user by email: %w", err)
	}

	revoked, err := q.RevokeAllUserSessions(ctx, user.ID)
	if err != nil {
		return 0, fmt.Errorf("revoke user sessions: %w", err)
	}

	return revoked, nil
}

func createSessionTx(ctx context.Context, q *db.Queries, userID uuid.UUID, deviceName string) (string, error) {
	rawToken, tokenHash, err := GenerateSessionToken()
	if err != nil {
		return "", err
	}

	_, err = q.CreateSession(ctx, db.CreateSessionParams{
		UserID:     userID,
		TokenHash:  tokenHash,
		DeviceName: sanitizeDeviceName(deviceName),
	})
	if err != nil {
		return "", fmt.Errorf("create session: %w", err)
	}

	return rawToken, nil
}

func sanitizeDeviceName(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if utf8.RuneCountInString(trimmed) <= maxDeviceNameRunes {
		return trimmed
	}

	runes := []rune(trimmed)

	return string(runes[:maxDeviceNameRunes])
}

func rollbackTx(ctx context.Context, tx pgx.Tx) error {
	if err := tx.Rollback(ctx); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
		return fmt.Errorf("rollback transaction: %w", err)
	}

	return nil
}
