package server_test

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/choiruladamm/mibu/apps/backend/internal/db"
	"github.com/choiruladamm/mibu/apps/backend/internal/server"
)

const defaultTestDatabaseURL = "postgres://localhost:5432/mibu_test?sslmode=disable"

func TestLoadConfig(t *testing.T) {
	t.Run("missing database url", func(t *testing.T) {
		t.Setenv("DATABASE_URL", "")
		t.Setenv("PORT", "")
		t.Setenv("APP_ENV", "")

		if _, err := server.LoadConfig(); err == nil {
			t.Fatal("expected error when DATABASE_URL is empty")
		}
	})

	t.Run("defaults port and env", func(t *testing.T) {
		t.Setenv("DATABASE_URL", defaultTestDatabaseURL)
		t.Setenv("PORT", "")
		t.Setenv("APP_ENV", "")

		cfg, err := server.LoadConfig()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		if cfg.DatabaseURL != defaultTestDatabaseURL {
			t.Errorf("got database url %q, want %q", cfg.DatabaseURL, defaultTestDatabaseURL)
		}

		if cfg.Port != "8080" {
			t.Errorf("got port %q, want %q", cfg.Port, "8080")
		}

		if cfg.Env != "development" {
			t.Errorf("got env %q, want %q", cfg.Env, "development")
		}
	})

	t.Run("custom port and env", func(t *testing.T) {
		t.Setenv("DATABASE_URL", defaultTestDatabaseURL)
		t.Setenv("PORT", "9090")
		t.Setenv("APP_ENV", "production")

		cfg, err := server.LoadConfig()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		if cfg.Port != "9090" {
			t.Errorf("got port %q, want %q", cfg.Port, "9090")
		}

		if cfg.Env != "production" {
			t.Errorf("got env %q, want %q", cfg.Env, "production")
		}
	})
}

func TestHealthEndpoint(t *testing.T) {
	t.Parallel()

	databaseURL := os.Getenv("TEST_DATABASE_URL")
	if databaseURL == "" {
		databaseURL = defaultTestDatabaseURL
	}

	ctx := t.Context()

	pool, err := db.Open(ctx, databaseURL)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}

	t.Cleanup(pool.Close)

	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatalf("migrate test database: %v", err)
	}

	logger := slog.New(slog.DiscardHandler)
	app := server.New(pool, logger)

	t.Run("returns ok when database is reachable", func(t *testing.T) {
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

		closedPool, err := db.Open(ctx, databaseURL)
		if err != nil {
			t.Fatalf("open closed test pool: %v", err)
		}

		closedPool.Close()

		closedApp := server.New(closedPool, logger)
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
}
