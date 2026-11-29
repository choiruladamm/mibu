package sync

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	stdsync "sync"
	"sync/atomic"
	"time"

	"github.com/gofiber/contrib/v3/websocket"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/choiruladamm/mibu/apps/backend/internal/db"
)

const (
	notifyChannel = "sync"

	defaultPingInterval = 30 * time.Second
	defaultPongWait     = 60 * time.Second
	writeWait           = 10 * time.Second
	queryTimeout        = 5 * time.Second
	closeTimeout        = 5 * time.Second

	minListenBackoff = 100 * time.Millisecond
	maxListenBackoff = 30 * time.Second
)

// pokeMessage is the only server-to-client message on /sync/ws.
type pokeMessage struct {
	Type   string `json:"type"`
	SyncID int64  `json:"sync_id"`
}

// client is one open socket. pokes holds at most one pending sync ID, so a slow
// socket never blocks the hub; closed is closed by the hub on shutdown.
type client struct {
	userID uuid.UUID
	pokes  chan int64
	closed chan struct{}
}

// poke queues syncID without blocking. If a poke is already pending, the
// higher sync ID of the two is kept.
func (c *client) poke(syncID int64) {
	for {
		select {
		case c.pokes <- syncID:
			return
		default:
		}

		select {
		case pending := <-c.pokes:
			syncID = max(syncID, pending)
		default:
		}
	}
}

// Hub listens on the PostgreSQL sync channel over one dedicated connection and
// pokes the sockets of the notified user held by this instance.
type Hub struct {
	pool   *pgxpool.Pool
	logger *slog.Logger

	pingInterval time.Duration
	pongWait     time.Duration
	listenerPID  atomic.Uint32

	cancel   context.CancelFunc
	loopDone chan struct{}

	mu       stdsync.Mutex
	isClosed bool
	clients  map[uuid.UUID]map[*client]struct{}
	sockets  stdsync.WaitGroup
}

// StartHub opens the listener connection and runs LISTEN before returning, so
// every push committed after StartHub returns reaches this instance. The hub
// runs until Close.
func StartHub(ctx context.Context, pool *pgxpool.Pool, logger *slog.Logger) (*Hub, error) {
	return startHub(ctx, pool, logger, defaultPingInterval, defaultPongWait)
}

func startHub(
	ctx context.Context,
	pool *pgxpool.Pool,
	logger *slog.Logger,
	pingInterval time.Duration,
	pongWait time.Duration,
) (*Hub, error) {
	conn, err := listen(ctx, pool)
	if err != nil {
		return nil, err
	}

	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	h := &Hub{
		pool:         pool,
		logger:       logger,
		pingInterval: pingInterval,
		pongWait:     pongWait,
		cancel:       cancel,
		loopDone:     make(chan struct{}),
		clients:      map[uuid.UUID]map[*client]struct{}{},
	}
	h.listenerPID.Store(conn.PgConn().PID())

	go h.run(runCtx, conn)

	return h, nil
}

// Close stops the listener, closes every open socket, and waits for them to
// finish. Call it before closing the pool; later calls only wait.
func (h *Hub) Close() {
	h.cancel()
	<-h.loopDone

	h.mu.Lock()
	if h.isClosed {
		h.mu.Unlock()
		h.sockets.Wait()

		return
	}

	h.isClosed = true

	for _, set := range h.clients {
		for c := range set {
			close(c.closed)
		}
	}
	h.mu.Unlock()

	h.sockets.Wait()
}

func listen(ctx context.Context, pool *pgxpool.Pool) (*pgx.Conn, error) {
	// A dedicated connection, not a pooled one held forever.
	conn, err := pgx.ConnectConfig(ctx, pool.Config().ConnConfig)
	if err != nil {
		return nil, fmt.Errorf("connect sync listener: %w", err)
	}

	if _, err := conn.Exec(ctx, "LISTEN "+notifyChannel); err != nil {
		closeConn(conn)

		return nil, fmt.Errorf("listen %s: %w", notifyChannel, err)
	}

	return conn, nil
}

func closeConn(conn *pgx.Conn) {
	ctx, cancel := context.WithTimeout(context.Background(), closeTimeout)
	defer cancel()

	_ = conn.Close(ctx) // Best-effort close of a listener that is being dropped.
}

func (h *Hub) run(ctx context.Context, conn *pgx.Conn) {
	defer close(h.loopDone)

	backoff := minListenBackoff

	for {
		err := h.receive(ctx, conn)
		closeConn(conn)

		if ctx.Err() != nil {
			return
		}

		h.logger.WarnContext(ctx, "sync listener lost", "err", err)

		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}

			backoff = min(backoff*2, maxListenBackoff)

			conn, err = listen(ctx, h.pool)
			if err == nil {
				break
			}

			h.logger.WarnContext(ctx, "sync listener reconnect failed", "err", err)
		}

		backoff = minListenBackoff

		h.listenerPID.Store(conn.PgConn().PID())
		// Notifications sent while disconnected are lost, so every socket pulls.
		h.pokeAll(ctx)
	}
}

func (h *Hub) receive(ctx context.Context, conn *pgx.Conn) error {
	for {
		n, err := conn.WaitForNotification(ctx)
		if err != nil {
			return fmt.Errorf("wait for notification: %w", err)
		}

		userID, syncID, err := parsePokePayload(n.Payload)
		if err != nil {
			h.logger.WarnContext(ctx, "invalid sync notification", "err", err)

			continue
		}

		h.pokeUser(userID, syncID)
	}
}

func (h *Hub) pokeUser(userID uuid.UUID, syncID int64) {
	h.mu.Lock()
	defer h.mu.Unlock()

	for c := range h.clients[userID] {
		c.poke(syncID)
	}
}

// ponytail: one MaxSyncID query per connected user after a listener reconnect;
// batch with user_id = ANY($1) if an instance holds many users.
func (h *Hub) pokeAll(ctx context.Context) {
	h.mu.Lock()
	userIDs := make([]uuid.UUID, 0, len(h.clients))

	for userID := range h.clients {
		userIDs = append(userIDs, userID)
	}
	h.mu.Unlock()

	for _, userID := range userIDs {
		syncID, err := db.New(h.pool).MaxSyncID(ctx, userID)
		if err != nil {
			h.logger.WarnContext(ctx, "load max sync id", "err", err)
		}

		// On error the poke still goes out: the client pulls from its own cursor.
		h.pokeUser(userID, syncID)
	}
}

func (h *Hub) register(c *client) bool {
	h.mu.Lock()
	defer h.mu.Unlock()

	if h.isClosed {
		return false
	}

	set, ok := h.clients[c.userID]
	if !ok {
		set = map[*client]struct{}{}
		h.clients[c.userID] = set
	}

	set[c] = struct{}{}

	h.sockets.Add(1)

	return true
}

func (h *Hub) unregister(c *client) {
	h.mu.Lock()
	defer h.mu.Unlock()

	set := h.clients[c.userID]
	delete(set, c)

	if len(set) == 0 {
		delete(h.clients, c.userID)
	}

	h.sockets.Done()
}

// serve runs one socket until the client goes away, stops answering pings, or
// the hub closes. It is the socket's only writer.
func (h *Hub) serve(conn *websocket.Conn, userID uuid.UUID) {
	c := &client{
		userID: userID,
		pokes:  make(chan int64, 1),
		closed: make(chan struct{}),
	}

	if !h.register(c) {
		closeSocket(conn)

		return
	}
	defer h.unregister(c)

	readerDone := make(chan struct{})

	defer func() {
		_ = conn.Close() // The peer may already be gone; the reader exits either way.

		<-readerDone
	}()

	go h.readUntilClosed(conn, readerDone)

	// The hijacked socket has no request context left.
	ctx, cancel := context.WithTimeout(context.Background(), queryTimeout)
	syncID, err := db.New(h.pool).MaxSyncID(ctx, userID)

	cancel()

	if err != nil {
		h.logger.Error("load max sync id for socket", "err", err)

		return
	}

	c.poke(syncID)

	if err := h.writeLoop(conn, c, readerDone); err != nil && !isClosedSocketErr(err) {
		h.logger.Warn("sync socket write failed", "err", err)
	}
}

// readUntilClosed discards client messages and keeps the read deadline moving
// on every pong; a client that stops answering pings times out here.
func (h *Hub) readUntilClosed(conn *websocket.Conn, done chan<- struct{}) {
	defer close(done)

	_ = conn.SetReadDeadline(time.Now().Add(h.pongWait)) // A failed deadline surfaces as a read error.

	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(h.pongWait))
	})

	for {
		if _, _, err := conn.NextReader(); err != nil {
			return
		}
	}
}

func (h *Hub) writeLoop(conn *websocket.Conn, c *client, readerDone <-chan struct{}) error {
	ticker := time.NewTicker(h.pingInterval)
	defer ticker.Stop()

	for {
		select {
		case syncID := <-c.pokes:
			if err := conn.SetWriteDeadline(time.Now().Add(writeWait)); err != nil {
				return fmt.Errorf("set write deadline: %w", err)
			}

			if err := conn.WriteJSON(pokeMessage{Type: "poke", SyncID: syncID}); err != nil {
				return fmt.Errorf("write poke: %w", err)
			}
		case <-ticker.C:
			if err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(writeWait)); err != nil {
				return fmt.Errorf("write ping: %w", err)
			}
		case <-readerDone:
			return nil
		case <-c.closed:
			closeSocket(conn)

			return nil
		}
	}
}

func closeSocket(conn *websocket.Conn) {
	msg := websocket.FormatCloseMessage(websocket.CloseGoingAway, "")
	// Best-effort close frame; the connection is closed right after.
	_ = conn.WriteControl(websocket.CloseMessage, msg, time.Now().Add(writeWait))
	_ = conn.Close() // Best-effort close of a socket that is going away.
}

func isClosedSocketErr(err error) bool {
	return websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway) ||
		errors.Is(err, websocket.ErrCloseSent)
}

func formatPokePayload(userID uuid.UUID, syncID int64) string {
	return userID.String() + ":" + strconv.FormatInt(syncID, 10)
}

func parsePokePayload(payload string) (uuid.UUID, int64, error) {
	rawUser, rawSync, ok := strings.Cut(payload, ":")
	if !ok {
		return uuid.Nil, 0, fmt.Errorf("payload %q: missing separator", payload)
	}

	userID, err := uuid.Parse(rawUser)
	if err != nil {
		return uuid.Nil, 0, fmt.Errorf("payload %q: user id: %w", payload, err)
	}

	syncID, err := strconv.ParseInt(rawSync, 10, 64)
	if err != nil {
		return uuid.Nil, 0, fmt.Errorf("payload %q: sync id: %w", payload, err)
	}

	return userID, syncID, nil
}
