package sync

import (
	"errors"
	"strconv"
	"strings"

	"github.com/gofiber/contrib/v3/websocket"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/choiruladamm/mibu/apps/backend/internal/auth"
)

type socketUserKey struct{}

// RegisterRoutes mounts the sync push and pull endpoints behind session authentication,
// and the realtime socket when hub is not nil.
func RegisterRoutes(app *fiber.App, pool *pgxpool.Pool, hub *Hub) {
	requireAuth := auth.SessionMiddleware(pool)

	app.Post("/sync/push", requireAuth, pushHandler(pool))
	app.Get("/sync/pull", requireAuth, pullHandler(pool))

	if hub != nil {
		app.Get("/sync/ws", requireAuth, socketAuthHandler, websocket.New(socketHandler(hub)))
	}
}

// socketAuthHandler hands the authenticated user to the socket: the upgraded
// connection keeps a copy of the request locals.
func socketAuthHandler(c fiber.Ctx) error {
	userID, ok := auth.UserIDFromContext(c)
	if !ok {
		return fiber.NewError(fiber.StatusUnauthorized, "unauthorized")
	}

	fiber.Locals(c, socketUserKey{}, userID)

	return c.Next()
}

func socketHandler(hub *Hub) func(*websocket.Conn) {
	return func(conn *websocket.Conn) {
		userID, ok := conn.Locals(socketUserKey{}).(uuid.UUID)
		if !ok || userID == uuid.Nil {
			closeSocket(conn)

			return
		}

		hub.serve(conn, userID)
	}
}

func pushHandler(pool *pgxpool.Pool) fiber.Handler {
	return func(c fiber.Ctx) error {
		userID, ok := auth.UserIDFromContext(c)
		if !ok {
			return fiber.NewError(fiber.StatusUnauthorized, "unauthorized")
		}

		var req struct {
			Mutations []Mutation `json:"mutations"`
		}

		if err := c.Bind().JSON(&req); err != nil {
			return fiber.NewError(fiber.StatusBadRequest, "invalid request body")
		}

		if req.Mutations == nil {
			return fiber.NewError(fiber.StatusBadRequest, "mutations is required")
		}

		if len(req.Mutations) > MaxPushBatchSize {
			return fiber.NewError(fiber.StatusRequestEntityTooLarge, "too many mutations in batch")
		}

		resp, err := Push(c.Context(), pool, userID, req.Mutations)
		if err != nil {
			if errors.Is(err, ErrBatchTooLarge) {
				return fiber.NewError(fiber.StatusRequestEntityTooLarge, "too many mutations in batch")
			}

			if errors.Is(err, ErrUserNotFound) {
				return fiber.NewError(fiber.StatusUnauthorized, "unauthorized")
			}

			return err
		}

		return c.Status(fiber.StatusOK).JSON(resp)
	}
}

func pullHandler(pool *pgxpool.Pool) fiber.Handler {
	return func(c fiber.Ctx) error {
		userID, ok := auth.UserIDFromContext(c)
		if !ok {
			return fiber.NewError(fiber.StatusUnauthorized, "unauthorized")
		}

		after, err := parseAfterQuery(c.Query("after"))
		if err != nil {
			return fiber.NewError(fiber.StatusBadRequest, "invalid after parameter")
		}

		limit, err := parseLimitQuery(c.Query("limit"))
		if err != nil {
			return fiber.NewError(fiber.StatusBadRequest, "invalid limit parameter")
		}

		resp, err := Pull(c.Context(), pool, userID, after, limit)
		if err != nil {
			if errors.Is(err, ErrInvalidCursor) {
				return fiber.NewError(fiber.StatusBadRequest, "invalid after parameter")
			}

			return err
		}

		return c.Status(fiber.StatusOK).JSON(resp)
	}
}

func parseAfterQuery(raw string) (int64, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, nil
	}

	after, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil || after < 0 {
		return 0, ErrInvalidCursor
	}

	return after, nil
}

func parseLimitQuery(raw string) (int, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, nil
	}

	limit, err := strconv.Atoi(trimmed)
	if err != nil || limit <= 0 {
		return 0, errors.New("invalid limit")
	}

	return limit, nil
}
