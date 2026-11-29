// Command api runs the Mibu HTTP API server.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/choiruladamm/mibu/apps/backend/internal/auth"
	"github.com/choiruladamm/mibu/apps/backend/internal/db"
	"github.com/choiruladamm/mibu/apps/backend/internal/server"
)

const (
	startupTimeout  = 15 * time.Second
	shutdownTimeout = 10 * time.Second
)

func main() {
	os.Exit(runMain())
}

func runMain() int {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := run(ctx); err != nil {
		slog.Error("api server exited with error", "err", err)
		return 1
	}

	return 0
}

func run(ctx context.Context) error {
	cfg, err := server.LoadConfig()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	logger := newLogger(cfg.Env)

	startupCtx, cancel := context.WithTimeout(ctx, startupTimeout)
	defer cancel()

	pool, err := db.Open(startupCtx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer pool.Close()

	if err := db.Migrate(startupCtx, pool); err != nil {
		return fmt.Errorf("migrate database: %w", err)
	}

	var googleVerifier auth.TokenVerifier

	if len(cfg.GoogleClientIDs) > 0 {
		googleVerifier, err = auth.NewGoogleVerifier(startupCtx, cfg.GoogleClientIDs)
		if err != nil {
			return fmt.Errorf("init google verifier: %w", err)
		}
	}

	app := server.New(pool, server.Options{
		Logger:         logger,
		GoogleVerifier: googleVerifier,
		MinAppVersion:  cfg.MinAppVersion,
	})
	addr := ":" + cfg.Port

	logger.InfoContext(ctx, "starting api server", "addr", addr, "env", cfg.Env)

	err = app.Listen(addr, fiber.ListenConfig{
		GracefulContext:       ctx,
		ShutdownTimeout:       shutdownTimeout,
		DisableStartupMessage: true,
	})
	if err != nil {
		return fmt.Errorf("listen %s: %w", addr, err)
	}

	return nil
}

func newLogger(env string) *slog.Logger {
	if env == "production" {
		return slog.New(slog.NewJSONHandler(os.Stdout, nil))
	}

	return slog.New(slog.NewTextHandler(os.Stdout, nil))
}
