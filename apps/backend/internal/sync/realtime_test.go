package sync_test

import (
	"errors"
	"log/slog"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/fasthttp/websocket"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/choiruladamm/mibu/apps/backend/internal/db"
	"github.com/choiruladamm/mibu/apps/backend/internal/server"
	mibusync "github.com/choiruladamm/mibu/apps/backend/internal/sync"
	"github.com/choiruladamm/mibu/apps/backend/internal/testdb"
)

const (
	pokeTimeout = time.Second
	quietPeriod = 300 * time.Millisecond
)

type pokeMessage struct {
	Type   string `json:"type"`
	SyncID int64  `json:"sync_id"`
}

type instance struct {
	app   *fiber.App
	hub   *mibusync.Hub
	wsURL string
}

// startInstance runs one API instance (app and hub) on a real loopback listener.
func startInstance(t *testing.T, pool *pgxpool.Pool, hub *mibusync.Hub) instance {
	t.Helper()

	if hub == nil {
		var err error

		hub, err = mibusync.StartHub(t.Context(), pool, slog.New(slog.DiscardHandler))
		if err != nil {
			t.Fatalf("start hub: %v", err)
		}
	}

	app := server.New(pool, server.Options{
		Logger:              slog.New(slog.DiscardHandler),
		PasswordIPLimit:     1000,
		PasswordEmailLimit:  1000,
		PasswordLimitWindow: time.Minute,
		SyncHub:             hub,
	})

	var lc net.ListenConfig

	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	go func() {
		_ = app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true}) // Stopped by Shutdown in cleanup.
	}()

	t.Cleanup(func() {
		hub.Close()

		if err := app.Shutdown(); err != nil {
			t.Errorf("shutdown app: %v", err)
		}
	})

	return instance{app: app, hub: hub, wsURL: "ws://" + ln.Addr().String() + "/sync/ws"}
}

func dialSocket(t *testing.T, wsURL, token string) (*websocket.Conn, int, error) {
	t.Helper()

	header := http.Header{}
	if token != "" {
		header.Set(fiber.HeaderAuthorization, "Bearer "+token)
	}

	conn, resp, err := websocket.DefaultDialer.DialContext(t.Context(), wsURL, header)

	status := 0
	if resp != nil {
		status = resp.StatusCode

		if closeErr := resp.Body.Close(); closeErr != nil {
			t.Errorf("close handshake body: %v", closeErr)
		}
	}

	if conn != nil {
		t.Cleanup(func() { _ = conn.Close() }) // Already closed by some tests.
	}

	return conn, status, err
}

func mustDialSocket(t *testing.T, wsURL, token string) *websocket.Conn {
	t.Helper()

	conn, status, err := dialSocket(t, wsURL, token)
	if err != nil {
		t.Fatalf("dial %s: status=%d err=%v", wsURL, status, err)
	}

	return conn
}

func readPoke(t *testing.T, conn *websocket.Conn, timeout time.Duration) pokeMessage {
	t.Helper()

	if err := conn.SetReadDeadline(time.Now().Add(timeout)); err != nil {
		t.Fatalf("set read deadline: %v", err)
	}

	var msg pokeMessage
	if err := conn.ReadJSON(&msg); err != nil {
		t.Fatalf("read poke within %s: %v", timeout, err)
	}

	if msg.Type != "poke" {
		t.Fatalf("message type = %q, want poke", msg.Type)
	}

	return msg
}

// expectNoMessage asserts silence for quietPeriod. A timed-out read breaks the
// connection, so call it last on a socket.
func expectNoMessage(t *testing.T, conn *websocket.Conn) {
	t.Helper()

	if err := conn.SetReadDeadline(time.Now().Add(quietPeriod)); err != nil {
		t.Fatalf("set read deadline: %v", err)
	}

	_, raw, err := conn.ReadMessage()
	if netErr, ok := errors.AsType[net.Error](err); ok && netErr.Timeout() {
		return
	}

	t.Fatalf("unexpected message: %s (err=%v)", raw, err)
}

func TestRealtimePokeAcrossInstances(t *testing.T) {
	t.Parallel()

	pool, schemaURL := testdb.Open(t)

	poolB, err := db.Open(t.Context(), schemaURL)
	if err != nil {
		t.Fatalf("open second pool: %v", err)
	}

	t.Cleanup(poolB.Close)

	instA := startInstance(t, pool, nil)
	instB := startInstance(t, poolB, nil)
	acct := createSignedInUser(t, pool, instA.app, "realtime-cross@example.com")

	sock := mustDialSocket(t, instB.wsURL, acct.token)
	if got := readPoke(t, sock, pokeTimeout); got.SyncID != 0 {
		t.Fatalf("initial poke sync_id = %d, want 0", got.SyncID)
	}

	resp := pushOK(t, instA.app, acct.token, []mibusync.Mutation{
		newCategoryMutation(uuid.NewString(), "", uuid.NewString(), "Makan"),
	})
	if resp.SyncID == 0 {
		t.Fatal("push applied nothing")
	}

	if got := readPoke(t, sock, pokeTimeout); got.SyncID != resp.SyncID {
		t.Fatalf("poke sync_id = %d, want %d", got.SyncID, resp.SyncID)
	}

	late := mustDialSocket(t, instB.wsURL, acct.token)
	if got := readPoke(t, late, pokeTimeout); got.SyncID != resp.SyncID {
		t.Fatalf("initial poke after push sync_id = %d, want %d", got.SyncID, resp.SyncID)
	}
}

func TestRealtimeSkipsRejectedPushesAndOtherUsers(t *testing.T) {
	t.Parallel()

	pool, _ := testdb.Open(t)
	instA := startInstance(t, pool, nil)
	instB := startInstance(t, pool, nil)
	alice := createSignedInUser(t, pool, instA.app, "realtime-alice@example.com")
	bob := createSignedInUser(t, pool, instA.app, "realtime-bob@example.com")

	aliceSock := mustDialSocket(t, instB.wsURL, alice.token)
	bobSock := mustDialSocket(t, instB.wsURL, bob.token)

	readPoke(t, aliceSock, pokeTimeout)
	readPoke(t, bobSock, pokeTimeout)

	bobResp := pushOK(t, instA.app, bob.token, []mibusync.Mutation{
		newCategoryMutation(uuid.NewString(), "", uuid.NewString(), "Transport"),
	})
	if got := readPoke(t, bobSock, pokeTimeout); got.SyncID != bobResp.SyncID {
		t.Fatalf("bob poke sync_id = %d, want %d", got.SyncID, bobResp.SyncID)
	}

	rejected := pushOK(t, instA.app, alice.token, []mibusync.Mutation{
		newTransactionMutation(uuid.NewString(), "", uuid.NewString(), uuid.NewString(), 25000),
	})
	if rejected.Results[0].Status != mibusync.StatusRejected {
		t.Fatalf("push status = %q, want rejected", rejected.Results[0].Status)
	}

	// Neither bob's applied push nor alice's rejected one may reach alice.
	expectNoMessage(t, aliceSock)
}

func TestRealtimeSocketRequiresSession(t *testing.T) {
	t.Parallel()

	pool, _ := testdb.Open(t)
	inst := startInstance(t, pool, nil)
	acct := createSignedInUser(t, pool, inst.app, "realtime-revoked@example.com")

	status, raw := doSyncRequest(t, inst.app, http.MethodPost, "/auth/logout", nil, acct.token)
	if status != http.StatusOK && status != http.StatusNoContent {
		t.Fatalf("logout status = %d (body=%s)", status, raw)
	}

	tests := []struct {
		name  string
		token string
	}{
		{name: "missing", token: ""},
		{name: "invalid", token: "not-a-session-token"},
		{name: "revoked", token: acct.token},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			conn, gotStatus, err := dialSocket(t, inst.wsURL, tc.token)
			if conn != nil || err == nil {
				t.Fatal("socket upgraded without a valid session")
			}

			if gotStatus != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401", gotStatus)
			}
		})
	}
}

func TestRealtimeListenerReconnects(t *testing.T) {
	t.Parallel()

	pool, _ := testdb.Open(t)
	inst := startInstance(t, pool, nil)
	acct := createSignedInUser(t, pool, inst.app, "realtime-reconnect@example.com")

	first := pushOK(t, inst.app, acct.token, []mibusync.Mutation{
		newCategoryMutation(uuid.NewString(), "", uuid.NewString(), "Belanja"),
	})

	sock := mustDialSocket(t, inst.wsURL, acct.token)
	readPoke(t, sock, pokeTimeout)

	oldPID := inst.hub.ListenerPID()

	var terminated bool
	if err := pool.QueryRow(t.Context(), "SELECT pg_terminate_backend($1)", int64(oldPID)).Scan(&terminated); err != nil {
		t.Fatalf("terminate listener: %v", err)
	}

	if !terminated {
		t.Fatalf("listener backend %d not terminated", oldPID)
	}

	// The reconnect poke may be missed notifications, so it carries the current max.
	if got := readPoke(t, sock, 3*time.Second); got.SyncID != first.SyncID {
		t.Fatalf("reconnect poke sync_id = %d, want %d", got.SyncID, first.SyncID)
	}

	if inst.hub.ListenerPID() == oldPID {
		t.Fatal("listener PID unchanged after reconnect")
	}

	next := pushOK(t, inst.app, acct.token, []mibusync.Mutation{
		newCategoryMutation(uuid.NewString(), "", uuid.NewString(), "Hiburan"),
	})
	if got := readPoke(t, sock, pokeTimeout); got.SyncID != next.SyncID {
		t.Fatalf("poke after reconnect sync_id = %d, want %d", got.SyncID, next.SyncID)
	}
}

func TestRealtimeDropsSilentSockets(t *testing.T) {
	t.Parallel()

	pool, _ := testdb.Open(t)

	hub, err := mibusync.StartHubWithHeartbeat(
		t.Context(),
		pool,
		slog.New(slog.DiscardHandler),
		50*time.Millisecond,
		200*time.Millisecond,
	)
	if err != nil {
		t.Fatalf("start hub: %v", err)
	}

	inst := startInstance(t, pool, hub)
	acct := createSignedInUser(t, pool, inst.app, "realtime-silent@example.com")

	// The client never reads, so it never answers pings.
	mustDialSocket(t, inst.wsURL, acct.token)
	waitForSocketCount(t, hub, acct.userID, 1)
	waitForSocketCount(t, hub, acct.userID, 0)

	// A client that closes is removed too.
	closer := mustDialSocket(t, inst.wsURL, acct.token)
	readPoke(t, closer, pokeTimeout)
	waitForSocketCount(t, hub, acct.userID, 1)

	if err := closer.Close(); err != nil {
		t.Fatalf("close client: %v", err)
	}

	waitForSocketCount(t, hub, acct.userID, 0)
}

func TestRealtimeHubCloseClosesSockets(t *testing.T) {
	t.Parallel()

	pool, _ := testdb.Open(t)
	inst := startInstance(t, pool, nil)
	acct := createSignedInUser(t, pool, inst.app, "realtime-shutdown@example.com")

	sock := mustDialSocket(t, inst.wsURL, acct.token)
	readPoke(t, sock, pokeTimeout)

	inst.hub.Close()

	if err := sock.SetReadDeadline(time.Now().Add(pokeTimeout)); err != nil {
		t.Fatalf("set read deadline: %v", err)
	}

	_, _, err := sock.ReadMessage()
	if !websocket.IsCloseError(err, websocket.CloseGoingAway) {
		t.Fatalf("read after hub close: err = %v, want going-away close", err)
	}

	// A socket that connects after Close is refused.
	late := mustDialSocket(t, inst.wsURL, acct.token)
	if err := late.SetReadDeadline(time.Now().Add(pokeTimeout)); err != nil {
		t.Fatalf("set read deadline: %v", err)
	}

	if _, _, err := late.ReadMessage(); err == nil {
		t.Fatal("socket opened after hub close received a message")
	}
}

func waitForSocketCount(t *testing.T, hub *mibusync.Hub, userID uuid.UUID, want int) {
	t.Helper()

	deadline := time.Now().Add(2 * time.Second)
	for hub.SocketCount(userID) != want {
		if time.Now().After(deadline) {
			t.Fatalf("socket count = %d, want %d", hub.SocketCount(userID), want)
		}

		time.Sleep(10 * time.Millisecond)
	}
}
