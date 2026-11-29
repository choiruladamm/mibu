package server

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/gofiber/fiber/v3"
	recoverer "github.com/gofiber/fiber/v3/middleware/recover"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/choiruladamm/mibu/apps/backend/internal/auth"
	"github.com/choiruladamm/mibu/apps/backend/internal/sync"
)

const healthPingTimeout = 2 * time.Second

// Options configures optional server dependencies and middleware behavior.
type Options struct {
	Logger              *slog.Logger
	GoogleVerifier      auth.TokenVerifier
	MinAppVersion       string
	PasswordIPLimit     int
	PasswordEmailLimit  int
	PasswordLimitWindow time.Duration
	// SyncHub serves /sync/ws when set.
	SyncHub *sync.Hub
}

// New constructs the Fiber HTTP application with middleware and routes.
func New(pool *pgxpool.Pool, opts Options) *fiber.App {
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}

	app := fiber.New(fiber.Config{
		ErrorHandler: errorHandler(logger),
		// Behind Coolify's Traefik, c.IP() would be the proxy for every request and
		// the password limiter would share one bucket. Traefik sets X-Real-Ip to the
		// client address; trust it only from private/loopback proxy addresses.
		TrustProxy:  true,
		ProxyHeader: "X-Real-Ip",
		TrustProxyConfig: fiber.TrustProxyConfig{
			Loopback: true,
			Private:  true,
		},
	})

	app.Use(recoverer.New())
	app.Use(requestLogger(logger))

	app.Get("/health", healthHandler(pool, logger))

	if opts.MinAppVersion != "" {
		if minVer, err := auth.ParseVersion(opts.MinAppVersion); err == nil {
			app.Use(auth.MinAppVersionMiddleware(minVer))
		}
	}

	auth.RegisterRoutes(app, pool, auth.HandlerConfig{
		GoogleVerifier: opts.GoogleVerifier,
		PasswordLimit: auth.PasswordLimitConfig{
			IPLimit:    opts.PasswordIPLimit,
			EmailLimit: opts.PasswordEmailLimit,
			Window:     opts.PasswordLimitWindow,
		},
	})

	sync.RegisterRoutes(app, pool, opts.SyncHub)

	return app
}

func healthHandler(pool *pgxpool.Pool, logger *slog.Logger) fiber.Handler {
	return func(c fiber.Ctx) error {
		ctx, cancel := context.WithTimeout(c.Context(), healthPingTimeout)
		defer cancel()

		if err := pool.Ping(ctx); err != nil {
			logger.ErrorContext(ctx, "health check ping failed", "err", err)

			return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{
				"status": "unavailable",
			})
		}

		return c.Status(fiber.StatusOK).JSON(fiber.Map{
			"status": "ok",
		})
	}
}

func requestLogger(logger *slog.Logger) fiber.Handler {
	return func(c fiber.Ctx) error {
		start := time.Now()
		err := c.Next()
		status := c.Response().StatusCode()

		if fiberErr, ok := errors.AsType[*fiber.Error](err); ok {
			status = fiberErr.Code
		} else if err != nil {
			status = fiber.StatusInternalServerError
		}

		logger.InfoContext(
			c.Context(),
			"http request",
			"method", c.Method(),
			"path", c.Path(),
			"status", status,
			"duration_ms", time.Since(start).Milliseconds(),
		)

		return err
	}
}

func errorHandler(logger *slog.Logger) fiber.ErrorHandler {
	return func(c fiber.Ctx, err error) error {
		if fiberErr, ok := errors.AsType[*fiber.Error](err); ok {
			return c.Status(fiberErr.Code).JSON(fiber.Map{
				"error": fiberErr.Message,
			})
		}

		logger.ErrorContext(
			c.Context(),
			"unhandled request error",
			"method", c.Method(),
			"path", c.Path(),
			"err", err,
		)

		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": "internal server error",
		})
	}
}
