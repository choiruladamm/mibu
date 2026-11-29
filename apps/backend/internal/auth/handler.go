package auth

import (
	"errors"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// HandlerConfig configures dependencies for the auth HTTP routes.
type HandlerConfig struct {
	GoogleVerifier TokenVerifier
	PasswordLimit  PasswordLimitConfig
}

// RegisterRoutes mounts the authentication, account, and session routes on app.
func RegisterRoutes(app *fiber.App, pool *pgxpool.Pool, cfg HandlerConfig) {
	ipLimiter, emailLimiter := PasswordLimiters(cfg.PasswordLimit)

	app.Post("/auth/google", googleSignInHandler(pool, cfg.GoogleVerifier))
	app.Post("/auth/password", ipLimiter, emailLimiter, passwordSignInHandler(pool))

	requireAuth := SessionMiddleware(pool)
	app.Get("/me", requireAuth, meHandler(pool))
	app.Delete("/me", requireAuth, deleteMeHandler(pool))
	app.Post("/auth/logout", requireAuth, logoutHandler(pool))
	app.Get("/sessions", requireAuth, listSessionsHandler(pool))
	app.Delete("/sessions/:id", requireAuth, revokeSessionHandler(pool))
}

func googleSignInHandler(pool *pgxpool.Pool, verify TokenVerifier) fiber.Handler {
	return func(c fiber.Ctx) error {
		var req struct {
			IDToken    string `json:"id_token"`
			DeviceName string `json:"device_name"`
		}

		if err := c.Bind().JSON(&req); err != nil {
			return fiber.NewError(fiber.StatusBadRequest, "invalid request body")
		}

		if strings.TrimSpace(req.IDToken) == "" {
			return fiber.NewError(fiber.StatusBadRequest, "id_token is required")
		}

		if verify == nil {
			return fiber.NewError(fiber.StatusServiceUnavailable, "google sign-in unavailable")
		}

		res, err := SignInWithGoogle(
			c.Context(),
			pool,
			verify,
			req.IDToken,
			req.DeviceName,
		)
		if err != nil {
			if errors.Is(err, ErrInvalidToken) {
				return fiber.NewError(fiber.StatusUnauthorized, "invalid id token")
			}

			return err
		}

		return c.Status(fiber.StatusOK).JSON(res)
	}
}

func passwordSignInHandler(pool *pgxpool.Pool) fiber.Handler {
	return func(c fiber.Ctx) error {
		var req struct {
			Email      string `json:"email"`
			Password   string `json:"password"`
			DeviceName string `json:"device_name"`
		}

		if err := c.Bind().JSON(&req); err != nil {
			return fiber.NewError(fiber.StatusBadRequest, "invalid request body")
		}

		res, err := SignInWithPassword(
			c.Context(),
			pool,
			req.Email,
			req.Password,
			req.DeviceName,
		)
		if err != nil {
			if errors.Is(err, ErrInvalidCredentials) {
				return fiber.NewError(fiber.StatusUnauthorized, "invalid credentials")
			}

			return err
		}

		return c.Status(fiber.StatusOK).JSON(res)
	}
}

func meHandler(pool *pgxpool.Pool) fiber.Handler {
	type response struct {
		ID        uuid.UUID `json:"id"`
		Email     string    `json:"email"`
		IsQA      bool      `json:"is_qa"`
		CreatedAt time.Time `json:"created_at"`
	}

	return func(c fiber.Ctx) error {
		userID, ok := UserIDFromContext(c)
		if !ok {
			return fiber.NewError(fiber.StatusUnauthorized, "unauthorized")
		}

		user, err := GetUser(c.Context(), pool, userID)
		if err != nil {
			if errors.Is(err, ErrUserNotFound) {
				return fiber.NewError(fiber.StatusUnauthorized, "unauthorized")
			}

			return err
		}

		return c.Status(fiber.StatusOK).JSON(response{
			ID:        user.ID,
			Email:     user.Email,
			IsQA:      user.IsQa,
			CreatedAt: user.CreatedAt,
		})
	}
}

func logoutHandler(pool *pgxpool.Pool) fiber.Handler {
	return func(c fiber.Ctx) error {
		userID, ok := UserIDFromContext(c)
		if !ok {
			return fiber.NewError(fiber.StatusUnauthorized, "unauthorized")
		}

		sessionID, ok := SessionIDFromContext(c)
		if !ok {
			return fiber.NewError(fiber.StatusUnauthorized, "unauthorized")
		}

		if err := RevokeSession(c.Context(), pool, userID, sessionID); err != nil {
			if errors.Is(err, ErrSessionNotFound) {
				return fiber.NewError(fiber.StatusUnauthorized, "unauthorized")
			}

			return err
		}

		return c.SendStatus(fiber.StatusNoContent)
	}
}

func listSessionsHandler(pool *pgxpool.Pool) fiber.Handler {
	type sessionItem struct {
		ID         uuid.UUID `json:"id"`
		DeviceName string    `json:"device_name"`
		CreatedAt  time.Time `json:"created_at"`
		LastSeenAt time.Time `json:"last_seen_at"`
		Current    bool      `json:"current"`
	}

	type response struct {
		Sessions []sessionItem `json:"sessions"`
	}

	return func(c fiber.Ctx) error {
		userID, ok := UserIDFromContext(c)
		if !ok {
			return fiber.NewError(fiber.StatusUnauthorized, "unauthorized")
		}

		currentSessionID, _ := SessionIDFromContext(c)

		rows, err := ListSessions(c.Context(), pool, userID)
		if err != nil {
			return err
		}

		items := make([]sessionItem, 0, len(rows))
		for _, row := range rows {
			items = append(items, sessionItem{
				ID:         row.ID,
				DeviceName: row.DeviceName,
				CreatedAt:  row.CreatedAt,
				LastSeenAt: row.LastSeenAt,
				Current:    row.ID == currentSessionID,
			})
		}

		return c.Status(fiber.StatusOK).JSON(response{Sessions: items})
	}
}

func revokeSessionHandler(pool *pgxpool.Pool) fiber.Handler {
	return func(c fiber.Ctx) error {
		userID, ok := UserIDFromContext(c)
		if !ok {
			return fiber.NewError(fiber.StatusUnauthorized, "unauthorized")
		}

		targetID, err := uuid.Parse(c.Params("id"))
		if err != nil {
			return fiber.NewError(fiber.StatusBadRequest, "invalid session id")
		}

		if err := RevokeSession(c.Context(), pool, userID, targetID); err != nil {
			if errors.Is(err, ErrSessionNotFound) {
				return fiber.NewError(fiber.StatusNotFound, "session not found")
			}

			return err
		}

		return c.SendStatus(fiber.StatusNoContent)
	}
}

func deleteMeHandler(pool *pgxpool.Pool) fiber.Handler {
	return func(c fiber.Ctx) error {
		userID, ok := UserIDFromContext(c)
		if !ok {
			return fiber.NewError(fiber.StatusUnauthorized, "unauthorized")
		}

		if err := DeleteAccount(c.Context(), pool, userID); err != nil {
			if errors.Is(err, ErrUserNotFound) {
				return fiber.NewError(fiber.StatusUnauthorized, "unauthorized")
			}

			return err
		}

		return c.SendStatus(fiber.StatusNoContent)
	}
}
