package main

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"

	"github.com/choiruladamm/mibu/apps/backend/internal/auth"
	"github.com/choiruladamm/mibu/apps/backend/internal/server"
	"github.com/choiruladamm/mibu/apps/backend/internal/testdb"
)

const (
	flagEmail    = "--email"
	flagPassword = "--password"
)

func TestAdminCLIFlow(t *testing.T) {
	t.Parallel()

	pool, schemaURL := testdb.Open(t)
	ctx := t.Context()

	var stdout, stderr bytes.Buffer

	// 1. Provision QA user via create-qa.
	err := run(ctx, []string{"create-qa", flagEmail, "qa@mibu.app", flagPassword, "initial-pass-1"}, schemaURL, &stdout, &stderr)
	if err != nil {
		t.Fatalf("create-qa failed: %v (stderr: %s)", err, stderr.String())
	}

	if !strings.Contains(stdout.String(), "qa@mibu.app") || strings.Contains(stdout.String(), "initial-pass-1") {
		t.Fatalf("unexpected create-qa output: %q", stdout.String())
	}

	// 2. Log in via HTTP API with the provisioned QA credentials.
	app := server.New(pool, server.Options{
		Logger: slog.New(slog.DiscardHandler),
	})

	token := postPasswordLogin(t, app, "qa@mibu.app", "initial-pass-1", http.StatusOK)

	// 3. Rotate QA password via set-qa-password.
	stdout.Reset()
	stderr.Reset()

	err = run(ctx, []string{"set-qa-password", flagEmail, "qa@mibu.app", flagPassword, "rotated-pass-2"}, schemaURL, &stdout, &stderr)
	if err != nil {
		t.Fatalf("set-qa-password failed: %v (stderr: %s)", err, stderr.String())
	}

	postPasswordLogin(t, app, "qa@mibu.app", "initial-pass-1", http.StatusUnauthorized)
	newToken := postPasswordLogin(t, app, "qa@mibu.app", "rotated-pass-2", http.StatusOK)

	// 4. Revoke all sessions via revoke-sessions.
	stdout.Reset()
	stderr.Reset()

	err = run(ctx, []string{"revoke-sessions", flagEmail, "qa@mibu.app"}, schemaURL, &stdout, &stderr)
	if err != nil {
		t.Fatalf("revoke-sessions failed: %v (stderr: %s)", err, stderr.String())
	}

	if !strings.Contains(stdout.String(), "revoked 2 session(s)") {
		t.Fatalf("expected 2 revoked sessions in stdout, got %q", stdout.String())
	}

	assertTokenUnauthorized(t, app, token)
	assertTokenUnauthorized(t, app, newToken)
}

func TestAdminSetQAPasswordRejectsNonQA(t *testing.T) {
	t.Parallel()

	pool, schemaURL := testdb.Open(t)
	ctx := t.Context()

	if _, err := pool.Exec(ctx, "INSERT INTO users (email, is_qa) VALUES ($1, false)", "regular@mibu.app"); err != nil {
		t.Fatalf("insert regular user: %v", err)
	}

	var stdout, stderr bytes.Buffer

	if err := run(ctx, []string{"set-qa-password", flagEmail, "regular@mibu.app", flagPassword, "nope-pass-1"}, schemaURL, &stdout, &stderr); err == nil {
		t.Fatal("expected set-qa-password to reject non-QA user")
	}
}

func assertTokenUnauthorized(t *testing.T, app *fiber.App, token string) {
	t.Helper()

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/me", nil)
	req.Header.Set(fiber.HeaderAuthorization, "Bearer "+token)

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("GET /me: %v", err)
	}

	if closeErr := resp.Body.Close(); closeErr != nil {
		t.Errorf("close body: %v", closeErr)
	}

	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("revoked token status = %d, want 401", resp.StatusCode)
	}
}

func postPasswordLogin(t *testing.T, app *fiber.App, email, password string, wantStatus int) string {
	t.Helper()

	raw, err := json.Marshal(map[string]string{
		"email":       email,
		"password":    password,
		"device_name": "Admin Test Device",
	})
	if err != nil {
		t.Fatalf("marshal login payload: %v", err)
	}

	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/auth/password", bytes.NewReader(raw))
	req.Header.Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("POST /auth/password: %v", err)
	}

	defer func() {
		if closeErr := resp.Body.Close(); closeErr != nil {
			t.Errorf("close response body: %v", closeErr)
		}
	}()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read login response: %v", err)
	}

	if resp.StatusCode != wantStatus {
		t.Fatalf("POST /auth/password status = %d (%s), want %d", resp.StatusCode, body, wantStatus)
	}

	if wantStatus != http.StatusOK {
		return ""
	}

	var res auth.Result
	if err := json.Unmarshal(body, &res); err != nil {
		t.Fatalf("decode login response: %v", err)
	}

	if res.Token == "" {
		t.Fatal("expected non-empty token on successful login")
	}

	return res.Token
}
