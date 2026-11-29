package server_test

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/choiruladamm/mibu/apps/backend/internal/db"
	"github.com/choiruladamm/mibu/apps/backend/internal/server"
	"github.com/choiruladamm/mibu/apps/backend/internal/testdb"
)

const defaultTestDatabaseURL = "postgres://localhost:5432/mibu_test?sslmode=disable"

func TestLoadConfig(t *testing.T) {
	t.Run("missing database url", func(t *testing.T) {
		t.Setenv("DATABASE_URL", "")
		t.Setenv("PORT", "")
		t.Setenv("APP_ENV", "")
		t.Setenv("GOOGLE_CLIENT_IDS", "")
		t.Setenv("MIN_APP_VERSION", "")

		if _, err := server.LoadConfig(); err == nil {
			t.Fatal("expected error when DATABASE_URL is empty")
		}
	})

	t.Run("defaults port and env", func(t *testing.T) {
		t.Setenv("DATABASE_URL", defaultTestDatabaseURL)
		t.Setenv("PORT", "")
		t.Setenv("APP_ENV", "")
		t.Setenv("GOOGLE_CLIENT_IDS", "")
		t.Setenv("MIN_APP_VERSION", "")

		cfg, err := server.LoadConfig()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		assertConfig(t, cfg, server.Config{
			DatabaseURL:     defaultTestDatabaseURL,
			Port:            "8080",
			Env:             "development",
			GoogleClientIDs: []string{},
			MinAppVersion:   "",
		})
	})

	t.Run("custom values including google client ids and min version", func(t *testing.T) {
		t.Setenv("DATABASE_URL", defaultTestDatabaseURL)
		t.Setenv("PORT", "9090")
		t.Setenv("APP_ENV", "production")
		t.Setenv("GOOGLE_CLIENT_IDS", " ios-id , android-id, , server-id ")
		t.Setenv("MIN_APP_VERSION", "1.2.0")

		cfg, err := server.LoadConfig()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		assertConfig(t, cfg, server.Config{
			DatabaseURL:     defaultTestDatabaseURL,
			Port:            "9090",
			Env:             "production",
			GoogleClientIDs: []string{"ios-id", "android-id", "server-id"},
			MinAppVersion:   "1.2.0",
		})
	})

	t.Run("invalid min app version", func(t *testing.T) {
		t.Setenv("DATABASE_URL", defaultTestDatabaseURL)
		t.Setenv("PORT", "")
		t.Setenv("APP_ENV", "")
		t.Setenv("GOOGLE_CLIENT_IDS", "")
		t.Setenv("MIN_APP_VERSION", "not-a-version")

		if _, err := server.LoadConfig(); err == nil {
			t.Fatal("expected error for invalid MIN_APP_VERSION")
		}
	})
}

func assertConfig(t *testing.T, got, want server.Config) {
	t.Helper()

	if got.DatabaseURL != want.DatabaseURL {
		t.Errorf("got database url %q, want %q", got.DatabaseURL, want.DatabaseURL)
	}

	if got.Port != want.Port {
		t.Errorf("got port %q, want %q", got.Port, want.Port)
	}

	if got.Env != want.Env {
		t.Errorf("got env %q, want %q", got.Env, want.Env)
	}

	if !slices.Equal(got.GoogleClientIDs, want.GoogleClientIDs) {
		t.Errorf("got google client ids %v, want %v", got.GoogleClientIDs, want.GoogleClientIDs)
	}

	if got.MinAppVersion != want.MinAppVersion {
		t.Errorf("got min app version %q, want %q", got.MinAppVersion, want.MinAppVersion)
	}
}

func TestHealthEndpoint(t *testing.T) {
	t.Parallel()

	pool, schemaURL := testdb.Open(t)
	ctx := t.Context()
	logger := slog.New(slog.DiscardHandler)
	app := server.New(pool, server.Options{
		Logger:        logger,
		MinAppVersion: "1.2.0",
	})

	t.Run("returns ok without app version header when database is reachable", func(t *testing.T) {
		t.Parallel()

		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/health", nil)

		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("request /health: %v", err)
		}

		defer func() {
			if closeErr := resp.Body.Close(); closeErr != nil {
				t.Errorf("close response body: %v", closeErr)
			}
		}()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("got status %d, want %d", resp.StatusCode, http.StatusOK)
		}

		var body struct {
			Status string `json:"status"`
		}

		if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
			t.Fatalf("decode response: %v", err)
		}

		if body.Status != "ok" {
			t.Errorf("got status %q, want %q", body.Status, "ok")
		}
	})

	t.Run("returns service unavailable when pool is closed", func(t *testing.T) {
		t.Parallel()

		closedPool, err := db.Open(ctx, schemaURL)
		if err != nil {
			t.Fatalf("open closed test pool: %v", err)
		}

		closedPool.Close()

		closedApp := server.New(closedPool, server.Options{Logger: logger})
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/health", nil)

		resp, err := closedApp.Test(req)
		if err != nil {
			t.Fatalf("request /health on closed pool: %v", err)
		}

		defer func() {
			if closeErr := resp.Body.Close(); closeErr != nil {
				t.Errorf("close response body: %v", closeErr)
			}
		}()

		if resp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("got status %d, want %d", resp.StatusCode, http.StatusServiceUnavailable)
		}
	})

	t.Run("enforces minimum app version on non-health routes", func(t *testing.T) {
		t.Parallel()

		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/me", nil)

		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("request /me without header: %v", err)
		}

		defer func() {
			if closeErr := resp.Body.Close(); closeErr != nil {
				t.Errorf("close response body: %v", closeErr)
			}
		}()

		if resp.StatusCode != http.StatusUpgradeRequired {
			t.Fatalf("got status %d, want %d", resp.StatusCode, http.StatusUpgradeRequired)
		}
	})
}
