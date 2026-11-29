package sync

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// StartHubWithHeartbeat starts a hub with short heartbeat timings for tests.
func StartHubWithHeartbeat(
	ctx context.Context,
	pool *pgxpool.Pool,
	logger *slog.Logger,
	pingInterval time.Duration,
	pongWait time.Duration,
) (*Hub, error) {
	return startHub(ctx, pool, logger, pingInterval, pongWait)
}

// ListenerPID returns the backend PID of the hub's current listener connection.
func (h *Hub) ListenerPID() uint32 {
	return h.listenerPID.Load()
}

// SocketCount returns how many sockets the hub holds for userID.
func (h *Hub) SocketCount(userID uuid.UUID) int {
	h.mu.Lock()
	defer h.mu.Unlock()

	return len(h.clients[userID])
}
