package auth

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/limiter"
	"github.com/google/uuid"

	"github.com/choiruladamm/mibu/apps/backend/internal/db"
)

// AppVersionHeader is the HTTP header carrying the client app version.
const AppVersionHeader = "X-App-Version"

const (
	defaultPasswordIPLimit     = 20
	defaultPasswordEmailLimit  = 5
	defaultPasswordLimitWindow = 15 * time.Minute
)

type localsKey int

const (
	localsKeyUserID localsKey = iota + 1
	localsKeySessionID
)

// PasswordLimitConfig configures per-IP and per-email throttling on password sign-in.
type PasswordLimitConfig struct {
	IPLimit    int
	EmailLimit int
	Window     time.Duration
}

// UserIDFromContext returns the authenticated user ID stored in Fiber locals.
func UserIDFromContext(c fiber.Ctx) (uuid.UUID, bool) {
	id := fiber.Locals[uuid.UUID](c, localsKeyUserID)

	return id, id != uuid.Nil
}

// SessionIDFromContext returns the authenticated session ID stored in Fiber locals.
func SessionIDFromContext(c fiber.Ctx) (uuid.UUID, bool) {
	id := fiber.Locals[uuid.UUID](c, localsKeySessionID)

	return id, id != uuid.Nil
}

// SessionMiddleware authenticates Bearer session tokens and stores user and session IDs in Fiber locals.
func SessionMiddleware(conn db.DBTX) fiber.Handler {
	return func(c fiber.Ctx) error {
		token, ok := parseBearerToken(c.Get(fiber.HeaderAuthorization))
		if !ok {
			return fiber.NewError(fiber.StatusUnauthorized, "unauthorized")
		}

		session, err := AuthenticateSession(c.Context(), conn, token)
		if err != nil {
			if errors.Is(err, ErrUnauthorized) {
				return fiber.NewError(fiber.StatusUnauthorized, "unauthorized")
			}

			return err
		}

		fiber.Locals(c, localsKeyUserID, session.UserID)
		fiber.Locals(c, localsKeySessionID, session.ID)

		return c.Next()
	}
}

// MinAppVersionMiddleware rejects requests whose X-App-Version header is missing, malformed,
// or older than minVersion with 426 Upgrade Required. Missing headers are allowed only for /health.
func MinAppVersionMiddleware(minVersion SemVer) fiber.Handler {
	return func(c fiber.Ctx) error {
		if c.Path() == "/health" {
			return c.Next()
		}

		raw := strings.TrimSpace(c.Get(AppVersionHeader))
		if raw == "" {
			return fiber.NewError(fiber.StatusUpgradeRequired, "app update required")
		}

		clientVer, err := ParseVersion(raw)
		if err != nil || clientVer.LessThan(minVersion) {
			return fiber.NewError(fiber.StatusUpgradeRequired, "app update required")
		}

		return c.Next()
	}
}

// PasswordLimiters returns per-IP and per-lowercased-email rate-limiting middleware for password login.
func PasswordLimiters(cfg PasswordLimitConfig) (fiber.Handler, fiber.Handler) {
	ipLimit := cfg.IPLimit
	if ipLimit <= 0 {
		ipLimit = defaultPasswordIPLimit
	}

	emailLimit := cfg.EmailLimit
	if emailLimit <= 0 {
		emailLimit = defaultPasswordEmailLimit
	}

	window := cfg.Window
	if window <= 0 {
		window = defaultPasswordLimitWindow
	}

	limitReached := func(_ fiber.Ctx) error {
		return fiber.NewError(fiber.StatusTooManyRequests, "too many login attempts")
	}

	// ponytail: Fiber's default in-memory limiter is per-process; if the API scales
	// beyond a single instance, swap Storage for a shared backend (PostgreSQL or Redis).
	ipLimiter := limiter.New(limiter.Config{
		Max:          ipLimit,
		Expiration:   window,
		LimitReached: limitReached,
	})

	emailLimiter := limiter.New(limiter.Config{
		Max:        emailLimit,
		Expiration: window,
		Next: func(c fiber.Ctx) bool {
			return extractLowerEmail(c.Body()) == ""
		},
		KeyGenerator: func(c fiber.Ctx) string {
			return "email:" + extractLowerEmail(c.Body())
		},
		LimitReached: limitReached,
	})

	return ipLimiter, emailLimiter
}

func parseBearerToken(header string) (string, bool) {
	scheme, token, ok := strings.Cut(strings.TrimSpace(header), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}

	token = strings.TrimSpace(token)
	if token == "" || strings.ContainsAny(token, " \t\r\n") {
		return "", false
	}

	return token, true
}

func extractLowerEmail(body []byte) string {
	var payload struct {
		Email string `json:"email"`
	}

	if err := json.Unmarshal(body, &payload); err != nil {
		return ""
	}

	return normalizeEmail(payload.Email)
}
