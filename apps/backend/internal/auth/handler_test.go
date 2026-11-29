package auth_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/choiruladamm/mibu/apps/backend/internal/auth"
	"github.com/choiruladamm/mibu/apps/backend/internal/testdb"
)

const testMePath = "/me"

type apiErrorBody struct {
	Error string `json:"error"`
}

type googleSignInRequest struct {
	IDToken    string `json:"id_token"`
	DeviceName string `json:"device_name,omitempty"`
}

type passwordSignInRequest struct {
	Email      string `json:"email"`
	Password   string `json:"password"`
	DeviceName string `json:"device_name,omitempty"`
}

func bearerHeaders(token string) map[string]string {
	return map[string]string{
		fiber.HeaderAuthorization: "Bearer " + token,
	}
}

func newAuthTestApp(
	t *testing.T,
	pool *pgxpool.Pool,
	verifier auth.TokenVerifier,
	minVersion string,
	limitCfg auth.PasswordLimitConfig,
) *fiber.App {
	t.Helper()

	app := fiber.New(fiber.Config{
		ErrorHandler: func(c fiber.Ctx, err error) error {
			if fiberErr, ok := errors.AsType[*fiber.Error](err); ok {
				return c.Status(fiberErr.Code).JSON(fiber.Map{"error": fiberErr.Message})
			}

			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "internal server error"})
		},
	})

	app.Get("/health", func(c fiber.Ctx) error {
		return c.Status(fiber.StatusOK).JSON(fiber.Map{"status": "ok"})
	})

	if minVersion != "" {
		parsed, err := auth.ParseVersion(minVersion)
		if err != nil {
			t.Fatalf("parse min version %q: %v", minVersion, err)
		}

		app.Use(auth.MinAppVersionMiddleware(parsed))
	}

	auth.RegisterRoutes(app, pool, auth.HandlerConfig{
		GoogleVerifier: verifier,
		PasswordLimit:  limitCfg,
	})

	return app
}

func doJSONRequest(
	t *testing.T,
	app *fiber.App,
	method string,
	path string,
	payload any,
	headers map[string]string,
) (int, []byte) {
	t.Helper()

	var body io.Reader

	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal request body: %v", err)
		}

		body = bytes.NewReader(raw)
	}

	req := httptest.NewRequestWithContext(t.Context(), method, path, body)
	if payload != nil {
		req.Header.Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)
	}

	for k, v := range headers {
		req.Header.Set(k, v)
	}

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("%s %s failed: %v", method, path, err)
	}

	defer func() {
		if closeErr := resp.Body.Close(); closeErr != nil {
			t.Errorf("close response body: %v", closeErr)
		}
	}()

	respBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response body: %v", err)
	}

	return resp.StatusCode, respBytes
}

func TestGoogleSignInReuseUser(t *testing.T) {
	t.Parallel()

	pool, _ := testdb.Open(t)
	key := generateTestRSAKey(t)
	verifier := newTestGoogleVerifier(t, &key.PublicKey, []string{testIOSClientID, testAndroidClientID})
	app := newAuthTestApp(t, pool, verifier, "", auth.PasswordLimitConfig{})
	now := time.Now()

	iosToken := signTestRS256JWT(t, key, defaultTestClaims(now, "google-sub-reuse", testIOSClientID, "Rina@Example.com"))
	res1 := signInGoogleOK(t, app, iosToken, "iPhone 15")

	if res1.Token == "" || res1.User.ID == uuid.Nil || res1.User.Email != "rina@example.com" {
		t.Fatalf("unexpected first sign-in result: %+v", res1)
	}

	androidToken := signTestRS256JWT(t, key, defaultTestClaims(now, "google-sub-reuse", testAndroidClientID, "rina@example.com"))
	res2 := signInGoogleOK(t, app, androidToken, "Pixel 9")

	if res2.User.ID != res1.User.ID {
		t.Fatalf("expected same user id %s, got %s", res1.User.ID, res2.User.ID)
	}

	if res2.Token == res1.Token {
		t.Fatal("expected distinct session tokens per sign-in")
	}

	meStatus, meRaw := doJSONRequest(t, app, http.MethodGet, testMePath, nil, bearerHeaders(res1.Token))
	if meStatus != http.StatusOK {
		t.Fatalf("GET /me status = %d, body = %s", meStatus, meRaw)
	}

	sessions := listSessionIDs(t, app, res2.Token)
	if len(sessions) != 2 {
		t.Fatalf("got %d sessions, want 2", len(sessions))
	}
}

func TestGoogleSignInRejections(t *testing.T) {
	t.Parallel()

	pool, _ := testdb.Open(t)
	key := generateTestRSAKey(t)
	verifier := newTestGoogleVerifier(t, &key.PublicKey, []string{testIOSClientID, testAndroidClientID})
	app := newAuthTestApp(t, pool, verifier, "", auth.PasswordLimitConfig{})
	now := time.Now()

	expired := defaultTestClaims(now, "sub-expired", testIOSClientID, "exp@example.com")
	expired.Expiry = now.Add(-time.Minute).Unix()
	expired.IssuedAt = now.Add(-time.Hour).Unix()

	unverified := defaultTestClaims(now, "sub-unverified", testIOSClientID, "unverified@example.com")
	unverified.EmailVerified = false

	cases := []struct {
		name   string
		claims testJWTClaims
	}{
		{name: "wrong audience", claims: defaultTestClaims(now, "sub-wrong-aud", "unknown-client", "aud@example.com")},
		{name: "expired token", claims: expired},
		{name: "email not verified", claims: unverified},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			token := signTestRS256JWT(t, key, tc.claims)
			status, raw := doJSONRequest(t, app, http.MethodPost, "/auth/google", googleSignInRequest{
				IDToken: token,
			}, nil)

			if status != http.StatusUnauthorized {
				t.Fatalf("got status %d (%s), want %d", status, raw, http.StatusUnauthorized)
			}
		})
	}
}

// Google accounts are keyed by (issuer, subject); a shared or reused email must
// not block sign-in or merge accounts.
func TestGoogleSignInSharedEmail(t *testing.T) {
	t.Parallel()

	pool, _ := testdb.Open(t)
	key := generateTestRSAKey(t)
	verifier := newTestGoogleVerifier(t, &key.PublicKey, []string{testIOSClientID})
	app := newAuthTestApp(t, pool, verifier, "", auth.PasswordLimitConfig{})
	now := time.Now()

	qaUser, err := auth.CreateQAUser(t.Context(), pool, "dewi@example.com", "strong-qa-pass-1")
	if err != nil {
		t.Fatalf("create qa user: %v", err)
	}

	first := signInGoogleOK(t, app, signTestRS256JWT(t, key, defaultTestClaims(now, "google-sub-a", testIOSClientID, "Dewi@example.com")), "iPhone")
	second := signInGoogleOK(t, app, signTestRS256JWT(t, key, defaultTestClaims(now, "google-sub-b", testIOSClientID, "dewi@example.com")), "Pixel")

	if first.User.ID == qaUser.ID || second.User.ID == qaUser.ID || first.User.ID == second.User.ID {
		t.Fatalf("expected three distinct users, got qa=%s first=%s second=%s", qaUser.ID, first.User.ID, second.User.ID)
	}

	if _, err := auth.SetQAPassword(t.Context(), pool, "dewi@example.com", "strong-qa-pass-2"); err != nil {
		t.Fatalf("set qa password with shared email: %v", err)
	}
}

func TestQAPasswordSignInAndNoEnumeration(t *testing.T) {
	t.Parallel()

	pool, _ := testdb.Open(t)
	key := generateTestRSAKey(t)
	verifier := newTestGoogleVerifier(t, &key.PublicKey, []string{testIOSClientID})
	app := newAuthTestApp(t, pool, verifier, "", auth.PasswordLimitConfig{
		IPLimit:    50,
		EmailLimit: 50,
		Window:     time.Minute,
	})

	qaUser, err := auth.CreateQAUser(t.Context(), pool, "qa.tester@example.com", "strong-qa-pass-1")
	if err != nil {
		t.Fatalf("create qa user: %v", err)
	}

	// Create an ordinary non-QA user through Google sign-in.
	googleToken := signTestRS256JWT(t, key, defaultTestClaims(time.Now(), "regular-user-sub", testIOSClientID, "regular.user@example.com"))
	signInGoogleOK(t, app, googleToken, "iPhone")

	// QA sign-in with mixed-case email succeeds.
	loginRes := loginQA(t, app, "QA.Tester@Example.com", "strong-qa-pass-1", "QA Phone")
	if loginRes.User.ID != qaUser.ID || loginRes.Token == "" {
		t.Fatalf("unexpected qa login result: %+v", loginRes)
	}

	// Wrong password, non-QA user, and unknown email must all return the exact same 401 JSON body.
	wrongPassStatus, wrongPassRaw := doJSONRequest(t, app, http.MethodPost, "/auth/password", passwordSignInRequest{
		Email:    "qa.tester@example.com",
		Password: "wrong-password",
	}, nil)

	nonQAStatus, nonQARaw := doJSONRequest(t, app, http.MethodPost, "/auth/password", passwordSignInRequest{
		Email:    "regular.user@example.com",
		Password: "any-password",
	}, nil)

	unknownStatus, unknownRaw := doJSONRequest(t, app, http.MethodPost, "/auth/password", passwordSignInRequest{
		Email:    "nobody@example.com",
		Password: "any-password",
	}, nil)

	if wrongPassStatus != http.StatusUnauthorized ||
		nonQAStatus != http.StatusUnauthorized ||
		unknownStatus != http.StatusUnauthorized {
		t.Fatalf("got statuses wrong=%d nonQA=%d unknown=%d, want all 401", wrongPassStatus, nonQAStatus, unknownStatus)
	}

	if !bytes.Equal(wrongPassRaw, nonQARaw) || !bytes.Equal(wrongPassRaw, unknownRaw) {
		t.Fatalf("error responses diverged: wrong=%s nonQA=%s unknown=%s", wrongPassRaw, nonQARaw, unknownRaw)
	}
}

func TestPasswordThrottling(t *testing.T) {
	t.Parallel()

	const badPass = "bad-password"

	t.Run("throttles per lowercased email", func(t *testing.T) {
		t.Parallel()

		pool, _ := testdb.Open(t)
		app := newAuthTestApp(t, pool, nil, "", auth.PasswordLimitConfig{
			IPLimit:    100,
			EmailLimit: 2,
			Window:     time.Minute,
		})

		for _, email := range []string{"Throttle@Example.com", "throttle@example.com"} {
			status, _ := doJSONRequest(t, app, http.MethodPost, "/auth/password", passwordSignInRequest{
				Email:    email,
				Password: badPass,
			}, nil)
			if status != http.StatusUnauthorized {
				t.Fatalf("expected 401 before limit reached, got %d", status)
			}
		}

		status, raw := doJSONRequest(t, app, http.MethodPost, "/auth/password", passwordSignInRequest{
			Email:    "THROTTLE@example.com",
			Password: badPass,
		}, nil)
		if status != http.StatusTooManyRequests {
			t.Fatalf("expected 429 after email limit, got %d (%s)", status, raw)
		}

		var errBody apiErrorBody
		if err := json.Unmarshal(raw, &errBody); err != nil || errBody.Error == "" {
			t.Fatalf("expected json error body on 429, got %s", raw)
		}
	})

	t.Run("throttles per ip across different emails", func(t *testing.T) {
		t.Parallel()

		pool, _ := testdb.Open(t)
		app := newAuthTestApp(t, pool, nil, "", auth.PasswordLimitConfig{
			IPLimit:    2,
			EmailLimit: 100,
			Window:     time.Minute,
		})

		for _, email := range []string{"a@example.com", "b@example.com"} {
			status, _ := doJSONRequest(t, app, http.MethodPost, "/auth/password", passwordSignInRequest{
				Email:    email,
				Password: badPass,
			}, nil)
			if status != http.StatusUnauthorized {
				t.Fatalf("expected 401 before ip limit, got %d", status)
			}
		}

		status, raw := doJSONRequest(t, app, http.MethodPost, "/auth/password", passwordSignInRequest{
			Email:    "c@example.com",
			Password: badPass,
		}, nil)
		if status != http.StatusTooManyRequests {
			t.Fatalf("expected 429 after ip limit, got %d (%s)", status, raw)
		}
	})
}

func TestSessionLifecycleAndIsolation(t *testing.T) {
	t.Parallel()

	pool, _ := testdb.Open(t)
	app := newAuthTestApp(t, pool, nil, "", auth.PasswordLimitConfig{
		IPLimit:    50,
		EmailLimit: 50,
		Window:     time.Minute,
	})

	if _, err := auth.CreateQAUser(t.Context(), pool, "alice@example.com", "alice-pass-1"); err != nil {
		t.Fatalf("create alice: %v", err)
	}

	if _, err := auth.CreateQAUser(t.Context(), pool, "bob@example.com", "bob-pass-1"); err != nil {
		t.Fatalf("create bob: %v", err)
	}

	aliceRes1 := loginQA(t, app, "alice@example.com", "alice-pass-1", "Alice iPhone")
	aliceRes2 := loginQA(t, app, "alice@example.com", "alice-pass-1", "Alice iPad")
	bobRes := loginQA(t, app, "bob@example.com", "bob-pass-1", "Bob Android")

	if status, _ := doJSONRequest(t, app, http.MethodGet, testMePath, nil, nil); status != http.StatusUnauthorized {
		t.Fatalf("missing bearer status = %d, want 401", status)
	}

	if status, _ := doJSONRequest(t, app, http.MethodGet, testMePath, nil, bearerHeaders("unknown-token-value")); status != http.StatusUnauthorized {
		t.Fatalf("unknown bearer status = %d, want 401", status)
	}

	bobSessID := getSingleSessionID(t, app, bobRes.Token)

	// Alice cannot delete Bob's session -> 404.
	delOtherStatus, _ := doJSONRequest(t, app, http.MethodDelete, "/sessions/"+bobSessID.String(), nil, bearerHeaders(aliceRes1.Token))
	if delOtherStatus != http.StatusNotFound {
		t.Fatalf("deleting another user's session status = %d, want 404", delOtherStatus)
	}

	if status, _ := doJSONRequest(t, app, http.MethodGet, testMePath, nil, bearerHeaders(bobRes.Token)); status != http.StatusOK {
		t.Fatalf("bob session should remain active, got %d", status)
	}

	// Alice logs out her second session -> revoked session gets 401.
	if status, _ := doJSONRequest(t, app, http.MethodPost, "/auth/logout", nil, bearerHeaders(aliceRes2.Token)); status != http.StatusNoContent {
		t.Fatalf("logout status = %d, want 204", status)
	}

	if status, _ := doJSONRequest(t, app, http.MethodGet, testMePath, nil, bearerHeaders(aliceRes2.Token)); status != http.StatusUnauthorized {
		t.Fatalf("revoked session status = %d, want 401", status)
	}
}

func TestSessionLastSeenThrottling(t *testing.T) {
	t.Parallel()

	pool, _ := testdb.Open(t)
	app := newAuthTestApp(t, pool, nil, "", auth.PasswordLimitConfig{})

	if _, err := auth.CreateQAUser(t.Context(), pool, "seen@example.com", "seen-pass-1"); err != nil {
		t.Fatalf("create user: %v", err)
	}

	res := loginQA(t, app, "seen@example.com", "seen-pass-1", "iPhone")
	sessID := getSingleSessionID(t, app, res.Token)
	initialLastSeen := querySessionLastSeen(t, pool, sessID)

	if status, _ := doJSONRequest(t, app, http.MethodGet, testMePath, nil, bearerHeaders(res.Token)); status != http.StatusOK {
		t.Fatalf("GET /me status = %d, want 200", status)
	}

	if afterImmediate := querySessionLastSeen(t, pool, sessID); !afterImmediate.Equal(initialLastSeen) {
		t.Fatalf("last_seen_at updated within 1m window: before=%v after=%v", initialLastSeen, afterImmediate)
	}

	staleTime := time.Now().Add(-2 * time.Minute).UTC()
	if _, err := pool.Exec(t.Context(), "UPDATE sessions SET last_seen_at = $1 WHERE id = $2", staleTime, sessID); err != nil {
		t.Fatalf("backdate last_seen_at: %v", err)
	}

	if status, _ := doJSONRequest(t, app, http.MethodGet, testMePath, nil, bearerHeaders(res.Token)); status != http.StatusOK {
		t.Fatalf("GET /me after stale last_seen_at status = %d, want 200", status)
	}

	if afterStale := querySessionLastSeen(t, pool, sessID); !afterStale.After(staleTime.Add(time.Minute)) {
		t.Fatalf("expected last_seen_at to refresh after >1m, got %v (stale was %v)", afterStale, staleTime)
	}
}

func TestDeleteMeCascades(t *testing.T) {
	t.Parallel()

	pool, _ := testdb.Open(t)
	key := generateTestRSAKey(t)
	verifier := newTestGoogleVerifier(t, &key.PublicKey, []string{testIOSClientID})
	app := newAuthTestApp(t, pool, verifier, "", auth.PasswordLimitConfig{})

	idToken := signTestRS256JWT(t, key, defaultTestClaims(time.Now(), "delete-me-sub", testIOSClientID, "delete.me@example.com"))
	res := signInGoogleOK(t, app, idToken, "iPhone")

	hash, err := auth.HashPassword("cascade-check-pass")
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}

	if _, err := pool.Exec(
		t.Context(),
		"INSERT INTO password_credentials (user_id, password_hash) VALUES ($1, $2)",
		res.User.ID,
		hash,
	); err != nil {
		t.Fatalf("insert password credential: %v", err)
	}

	delStatus, delRaw := doJSONRequest(t, app, http.MethodDelete, testMePath, nil, bearerHeaders(res.Token))
	if delStatus != http.StatusNoContent {
		t.Fatalf("DELETE /me status = %d (%s), want 204", delStatus, delRaw)
	}

	if meStatus, _ := doJSONRequest(t, app, http.MethodGet, testMePath, nil, bearerHeaders(res.Token)); meStatus != http.StatusUnauthorized {
		t.Fatalf("GET /me after DELETE /me status = %d, want 401", meStatus)
	}

	for _, check := range []struct {
		table string
		query string
	}{
		{table: "users", query: "SELECT count(*) FROM users WHERE id = $1"},
		{table: "identities", query: "SELECT count(*) FROM identities WHERE user_id = $1"},
		{table: "password_credentials", query: "SELECT count(*) FROM password_credentials WHERE user_id = $1"},
		{table: "sessions", query: "SELECT count(*) FROM sessions WHERE user_id = $1"},
	} {
		var count int
		if err := pool.QueryRow(t.Context(), check.query, res.User.ID).Scan(&count); err != nil {
			t.Fatalf("count %s: %v", check.table, err)
		}

		if count != 0 {
			t.Errorf("expected 0 rows in %s after DELETE /me, got %d", check.table, count)
		}
	}
}

func TestMinAppVersionMiddleware(t *testing.T) {
	t.Parallel()

	pool, _ := testdb.Open(t)
	app := newAuthTestApp(t, pool, nil, "1.2.0", auth.PasswordLimitConfig{})

	tests := []struct {
		name       string
		path       string
		version    string
		wantStatus int
	}{
		{name: "health allows missing header", path: "/health", version: "", wantStatus: http.StatusOK},
		{name: "missing header rejected", path: testMePath, version: "", wantStatus: http.StatusUpgradeRequired},
		{name: "invalid header rejected", path: testMePath, version: "bad", wantStatus: http.StatusUpgradeRequired},
		{name: "older version rejected", path: testMePath, version: "1.1.9", wantStatus: http.StatusUpgradeRequired},
		{name: "prerelease of min rejected", path: testMePath, version: "1.2.0-beta.1", wantStatus: http.StatusUpgradeRequired},
		{name: "exact min passes version check", path: testMePath, version: "1.2.0", wantStatus: http.StatusUnauthorized},
		{name: "newer version passes version check", path: testMePath, version: "1.3.0+12", wantStatus: http.StatusUnauthorized},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			headers := map[string]string{}
			if tt.version != "" {
				headers[auth.AppVersionHeader] = tt.version
			}

			status, raw := doJSONRequest(t, app, http.MethodGet, tt.path, nil, headers)
			if status != tt.wantStatus {
				t.Fatalf("got status %d (%s), want %d", status, raw, tt.wantStatus)
			}
		})
	}
}

func signInGoogleOK(t *testing.T, app *fiber.App, idToken, device string) auth.Result {
	t.Helper()

	status, raw := doJSONRequest(t, app, http.MethodPost, "/auth/google", googleSignInRequest{
		IDToken:    idToken,
		DeviceName: device,
	}, nil)
	if status != http.StatusOK {
		t.Fatalf("POST /auth/google status = %d, body = %s", status, raw)
	}

	var res auth.Result
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatalf("decode google sign-in: %v", err)
	}

	return res
}

func loginQA(t *testing.T, app *fiber.App, email, password, device string) auth.Result {
	t.Helper()

	status, raw := doJSONRequest(t, app, http.MethodPost, "/auth/password", passwordSignInRequest{
		Email:      email,
		Password:   password,
		DeviceName: device,
	}, nil)
	if status != http.StatusOK {
		t.Fatalf("login %s failed: %d %s", email, status, raw)
	}

	var res auth.Result
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatalf("decode login %s: %v", email, err)
	}

	return res
}

func listSessionIDs(t *testing.T, app *fiber.App, token string) []uuid.UUID {
	t.Helper()

	status, raw := doJSONRequest(t, app, http.MethodGet, "/sessions", nil, bearerHeaders(token))
	if status != http.StatusOK {
		t.Fatalf("GET /sessions failed: %d %s", status, raw)
	}

	var body struct {
		Sessions []struct {
			ID uuid.UUID `json:"id"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("decode sessions: %v", err)
	}

	ids := make([]uuid.UUID, 0, len(body.Sessions))
	for _, s := range body.Sessions {
		ids = append(ids, s.ID)
	}

	return ids
}

func getSingleSessionID(t *testing.T, app *fiber.App, token string) uuid.UUID {
	t.Helper()

	ids := listSessionIDs(t, app, token)
	if len(ids) != 1 {
		t.Fatalf("expected 1 session, got %d", len(ids))
	}

	return ids[0]
}

func querySessionLastSeen(t *testing.T, pool *pgxpool.Pool, sessionID uuid.UUID) time.Time {
	t.Helper()

	var lastSeen time.Time
	if err := pool.QueryRow(t.Context(), "SELECT last_seen_at FROM sessions WHERE id = $1", sessionID).Scan(&lastSeen); err != nil {
		t.Fatalf("query session last_seen_at: %v", err)
	}

	return lastSeen
}
