package sync_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	stdsync "sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/choiruladamm/mibu/apps/backend/internal/auth"
	"github.com/choiruladamm/mibu/apps/backend/internal/server"
	mibusync "github.com/choiruladamm/mibu/apps/backend/internal/sync"
	"github.com/choiruladamm/mibu/apps/backend/internal/testdb"
)

const (
	pushPath        = "/sync/push"
	pullPath        = "/sync/pull"
	testTimestamp1  = "2026-10-15T12:30:00Z"
	testTimestamp2  = "2026-10-15T12:35:00Z"
	testTimestamp3  = "2026-10-15T12:40:00Z"
	testPasswordStr = "sync-test-pass-1"
)

type testAccount struct {
	userID uuid.UUID
	token  string
}

func newSyncTestApp(t *testing.T, pool *pgxpool.Pool) *fiber.App {
	t.Helper()

	return server.New(pool, server.Options{
		Logger: slog.New(slog.DiscardHandler),
		// High limits so parallel test logins never hit password throttling.
		PasswordIPLimit:     1000,
		PasswordEmailLimit:  1000,
		PasswordLimitWindow: time.Minute,
	})
}

func createSignedInUser(t *testing.T, pool *pgxpool.Pool, app *fiber.App, email string) testAccount {
	t.Helper()

	user, err := auth.CreateQAUser(t.Context(), pool, email, testPasswordStr)
	if err != nil {
		t.Fatalf("create user %s: %v", email, err)
	}

	status, raw := doSyncRequest(t, app, http.MethodPost, "/auth/password", map[string]string{
		"email":       email,
		"password":    testPasswordStr,
		"device_name": "test-device",
	}, "")
	if status != http.StatusOK {
		t.Fatalf("login %s failed: status=%d body=%s", email, status, raw)
	}

	var res auth.Result
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatalf("decode login result: %v", err)
	}

	return testAccount{
		userID: user.ID,
		token:  res.Token,
	}
}

func doSyncRequest(
	t *testing.T,
	app *fiber.App,
	method string,
	path string,
	payload any,
	token string,
) (int, []byte) {
	t.Helper()

	var body io.Reader

	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal request body: %v", err)
		}

		body = bytes.NewReader(raw)
	}

	req := httptest.NewRequestWithContext(t.Context(), method, path, body)
	if payload != nil {
		req.Header.Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)
	}

	if token != "" {
		req.Header.Set(fiber.HeaderAuthorization, "Bearer "+token)
	}

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("%s %s failed: %v", method, path, err)
	}

	defer func() {
		if closeErr := resp.Body.Close(); closeErr != nil {
			t.Errorf("close response body: %v", closeErr)
		}
	}()

	respBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response body: %v", err)
	}

	return resp.StatusCode, respBytes
}

func pushOK(t *testing.T, app *fiber.App, token string, mutations []mibusync.Mutation) mibusync.PushResponse {
	t.Helper()

	status, raw := doSyncRequest(t, app, http.MethodPost, pushPath, map[string]any{
		testKeyMutations: mutations,
	}, token)
	if status != http.StatusOK {
		t.Fatalf("POST %s status = %d, want 200 (body=%s)", pushPath, status, raw)
	}

	var resp mibusync.PushResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("decode push response: %v", err)
	}

	return resp
}

func pullOK(t *testing.T, app *fiber.App, token, query string) mibusync.PullResponse {
	t.Helper()

	path := pullPath
	if query != "" {
		path += "?" + query
	}

	status, raw := doSyncRequest(t, app, http.MethodGet, path, nil, token)
	if status != http.StatusOK {
		t.Fatalf("GET %s status = %d, want 200 (body=%s)", path, status, raw)
	}

	var resp mibusync.PullResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("decode pull response: %v", err)
	}

	return resp
}

func decodeRecordData(t *testing.T, raw json.RawMessage) map[string]any {
	t.Helper()

	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()

	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		t.Fatalf("decode record data: %v", err)
	}

	return m
}

func loadFixtureExample(t *testing.T, entity string) mibusync.Patch {
	t.Helper()

	raw, err := fs.ReadFile(contractsDirFS(), entity+".json")
	if err != nil {
		t.Fatalf("read fixture %s.json: %v", entity, err)
	}

	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()

	var fixture entityFixture
	if err := dec.Decode(&fixture); err != nil {
		t.Fatalf("parse fixture %s.json: %v", entity, err)
	}

	return fixture.Example
}

func newCategoryMutation(mutID, groupID, catID, name string) mibusync.Mutation {
	return mibusync.Mutation{
		MutationID: mutID,
		GroupID:    groupID,
		Entity:     mibusync.EntityCategories,
		ID:         catID,
		Patch: mibusync.Patch{
			"emoji":            "🍜",
			"name":             name,
			"kind":             "expense",
			"sort_order":       int64(0),
			"is_payday":        false,
			testFieldCreatedAt: testTimestamp1,
			testFieldUpdatedAt: testTimestamp1,
			testFieldDeletedAt: nil,
		},
	}
}

func newTransactionMutation(mutID, groupID, txID string, catID any, amount int64) mibusync.Mutation {
	return mibusync.Mutation{
		MutationID: mutID,
		GroupID:    groupID,
		Entity:     mibusync.EntityTransactions,
		ID:         txID,
		Patch: mibusync.Patch{
			testFieldAmount:     amount,
			testFieldCategoryID: catID,
			testFieldPlace:      "warung bu tini",
			testFieldNote:       "makan siang",
			"tags":              "harian",
			"at":                testTimestamp1,
			testFieldCreatedAt:  testTimestamp1,
			testFieldUpdatedAt:  testTimestamp1,
			testFieldDeletedAt:  nil,
		},
	}
}

func buildAllFixtureMutations(t *testing.T, userID uuid.UUID) []mibusync.Mutation {
	t.Helper()

	entitiesOrder := []string{
		mibusync.EntityProfiles,
		mibusync.EntityCategories,
		mibusync.EntityTransactions,
		mibusync.EntityBudgets,
		mibusync.EntityLimits,
		mibusync.EntityPeriodRules,
	}

	mutations := make([]mibusync.Mutation, 0, len(entitiesOrder))

	for _, entity := range entitiesOrder {
		example := loadFixtureExample(t, entity)
		recID, _ := example[testFieldID].(string)

		if entity == mibusync.EntityProfiles {
			recID = userID.String()
			example[testFieldID] = recID
		}

		mutations = append(mutations, mibusync.Mutation{
			MutationID: uuid.NewString(),
			Entity:     entity,
			ID:         recID,
			Patch:      example,
		})
	}

	return mutations
}

func TestSyncFixtureRoundTripAndPushExample(t *testing.T) {
	t.Parallel()

	pool, _ := testdb.Open(t)
	app := newSyncTestApp(t, pool)
	acct := createSignedInUser(t, pool, app, "fixtures@example.com")

	mutations := buildAllFixtureMutations(t, acct.userID)
	pushResp := pushOK(t, app, acct.token, mutations)

	assertAllApplied(t, pushResp, len(mutations))

	pullResp := pullOK(t, app, acct.token, "after=0")
	if len(pullResp.Records) != len(mutations) || pullResp.HasMore || pullResp.SyncID != pushResp.SyncID {
		t.Fatalf("unexpected fixture pull response: %+v", pullResp)
	}

	// Replay contracts/sync/push.example.json (category ...0001 already exists from above).
	rawEx, err := fs.ReadFile(contractsDirFS(), "push.example.json")
	if err != nil {
		t.Fatalf("read push.example.json: %v", err)
	}

	var ex pushFixture
	if err := json.Unmarshal(rawEx, &ex); err != nil {
		t.Fatalf("parse push.example.json: %v", err)
	}

	exResp := pushOK(t, app, acct.token, ex.Request.Mutations)
	assertPushExampleOutcome(t, exResp)
}

func assertAllApplied(t *testing.T, resp mibusync.PushResponse, wantCount int) {
	t.Helper()

	if len(resp.Results) != wantCount {
		t.Fatalf("got %d results, want %d", len(resp.Results), wantCount)
	}

	for i, res := range resp.Results {
		if res.Status != mibusync.StatusApplied || res.SyncID <= 0 {
			t.Fatalf("mutation %d not applied: %+v", i, res)
		}
	}
}

func assertPushExampleOutcome(t *testing.T, resp mibusync.PushResponse) {
	t.Helper()

	if len(resp.Results) != 2 {
		t.Fatalf("push example got %d results, want 2", len(resp.Results))
	}

	if resp.Results[0].Status != mibusync.StatusApplied || resp.Results[0].SyncID <= 0 {
		t.Errorf("example mutation 0 = %+v, want applied", resp.Results[0])
	}

	if resp.Results[1].Status != mibusync.StatusRejected || resp.Results[1].Error != "unknown category" {
		t.Errorf("example mutation 1 = %+v, want rejected unknown category", resp.Results[1])
	}

	if resp.SyncID != resp.Results[0].SyncID {
		t.Errorf("example response sync_id = %d, want %d", resp.SyncID, resp.Results[0].SyncID)
	}
}

func TestSyncIdempotencyRetryAfterLostResponse(t *testing.T) {
	t.Parallel()

	pool, _ := testdb.Open(t)
	app := newSyncTestApp(t, pool)
	acct := createSignedInUser(t, pool, app, "retry@example.com")

	catID := uuid.NewString()
	mutOK := uuid.NewString()
	mutBad := uuid.NewString()

	batch := []mibusync.Mutation{
		newCategoryMutation(mutOK, "", catID, "makan"),
		newTransactionMutation(mutBad, "", uuid.NewString(), uuid.NewString(), -10000),
	}

	first := pushOK(t, app, acct.token, batch)
	if first.Results[0].Status != mibusync.StatusApplied || first.Results[1].Status != mibusync.StatusRejected {
		t.Fatalf("unexpected first push results: %+v", first)
	}

	// Apply a newer edit to the same category before retrying the lost response.
	editResp := pushOK(t, app, acct.token, []mibusync.Mutation{
		{
			MutationID: uuid.NewString(),
			Entity:     mibusync.EntityCategories,
			ID:         catID,
			Patch: mibusync.Patch{
				"name":             "makan dan minum",
				testFieldUpdatedAt: testTimestamp2,
			},
		},
	})
	if editResp.Results[0].Status != mibusync.StatusApplied {
		t.Fatalf("edit failed: %+v", editResp)
	}

	// Retry original batch: must return exact original results, allocate no new sync_id,
	// and leave the newer edit untouched.
	retry := pushOK(t, app, acct.token, batch)
	if retry.SyncID != first.SyncID {
		t.Fatalf("retry sync_id = %d, want %d", retry.SyncID, first.SyncID)
	}

	if retry.Results[0] != first.Results[0] || retry.Results[1] != first.Results[1] {
		t.Fatalf("retry results = %+v, want %+v", retry.Results, first.Results)
	}

	pullResp := pullOK(t, app, acct.token, "after=0")
	if len(pullResp.Records) != 1 {
		t.Fatalf("expected 1 record, got %d", len(pullResp.Records))
	}

	if pullResp.Records[0].SyncID != editResp.SyncID {
		t.Errorf("record sync_id changed on retry: got %d, want %d", pullResp.Records[0].SyncID, editResp.SyncID)
	}

	data := decodeRecordData(t, pullResp.Records[0].Data)
	if data["name"] != "makan dan minum" {
		t.Errorf("retry overwrote newer name: got %v", data["name"])
	}
}

func TestSyncFieldLevelMergeAndDeleteSemantics(t *testing.T) {
	t.Parallel()

	pool, _ := testdb.Open(t)
	app := newSyncTestApp(t, pool)
	acct := createSignedInUser(t, pool, app, "merge@example.com")

	catID := uuid.NewString()
	txID := uuid.NewString()

	pushOK(t, app, acct.token, []mibusync.Mutation{
		newCategoryMutation(uuid.NewString(), "", catID, "makan"),
		newTransactionMutation(uuid.NewString(), "", txID, catID, -45000),
	})

	// Client A edits place; Client B edits note -> both survive.
	pushOK(t, app, acct.token, []mibusync.Mutation{
		{
			MutationID: uuid.NewString(),
			Entity:     mibusync.EntityTransactions,
			ID:         txID,
			Patch:      mibusync.Patch{testFieldPlace: "kopi tuku", testFieldUpdatedAt: testTimestamp2},
		},
	})
	pushOK(t, app, acct.token, []mibusync.Mutation{
		{
			MutationID: uuid.NewString(),
			Entity:     mibusync.EntityTransactions,
			ID:         txID,
			Patch:      mibusync.Patch{testFieldNote: "es kopi susu", testFieldUpdatedAt: testTimestamp2},
		},
	})

	// Two clients edit same field (amount) -> later push wins.
	pushOK(t, app, acct.token, []mibusync.Mutation{
		{
			MutationID: uuid.NewString(),
			Entity:     mibusync.EntityTransactions,
			ID:         txID,
			Patch:      mibusync.Patch{testFieldAmount: int64(-22000)},
		},
	})
	pushOK(t, app, acct.token, []mibusync.Mutation{
		{
			MutationID: uuid.NewString(),
			Entity:     mibusync.EntityTransactions,
			ID:         txID,
			Patch:      mibusync.Patch{testFieldAmount: int64(-28000)},
		},
	})

	pulled := pullOK(t, app, acct.token, "after=0")
	txData := findRecordData(t, pulled.Records, mibusync.EntityTransactions, txID)

	if txData[testFieldPlace] != "kopi tuku" || txData[testFieldNote] != "es kopi susu" {
		t.Fatalf("disjoint field edits did not both survive: %+v", txData)
	}

	if num, ok := txData[testFieldAmount].(json.Number); !ok || num.String() != "-28000" {
		t.Fatalf("same-field conflict amount = %v, want -28000", txData[testFieldAmount])
	}

	// Delete beats concurrent edit that omits deleted_at.
	pushOK(t, app, acct.token, []mibusync.Mutation{
		{
			MutationID: uuid.NewString(),
			Entity:     mibusync.EntityTransactions,
			ID:         txID,
			Patch:      mibusync.Patch{testFieldDeletedAt: testTimestamp3, testFieldUpdatedAt: testTimestamp3},
		},
	})
	pushOK(t, app, acct.token, []mibusync.Mutation{
		{
			MutationID: uuid.NewString(),
			Entity:     mibusync.EntityTransactions,
			ID:         txID,
			Patch:      mibusync.Patch{testFieldNote: "concurrent edit after delete"},
		},
	})

	afterEdit := pullOK(t, app, acct.token, "after=0")
	txData = findRecordData(t, afterEdit.Records, mibusync.EntityTransactions, txID)

	if txData[testFieldDeletedAt] != testTimestamp3 {
		t.Fatalf("edit after delete cleared deleted_at: %+v", txData)
	}

	if txData[testFieldNote] != "concurrent edit after delete" {
		t.Fatalf("expected merged note on tombstone, got %v", txData[testFieldNote])
	}

	// Explicit deleted_at: null undeletes.
	pushOK(t, app, acct.token, []mibusync.Mutation{
		{
			MutationID: uuid.NewString(),
			Entity:     mibusync.EntityTransactions,
			ID:         txID,
			Patch:      mibusync.Patch{testFieldDeletedAt: nil, testFieldUpdatedAt: testTimestamp3},
		},
	})

	afterUndelete := pullOK(t, app, acct.token, "after=0")
	txData = findRecordData(t, afterUndelete.Records, mibusync.EntityTransactions, txID)

	if txData[testFieldDeletedAt] != nil {
		t.Fatalf("explicit undelete failed, deleted_at = %v", txData[testFieldDeletedAt])
	}
}

func TestSyncGroupAtomicityAndReferences(t *testing.T) {
	t.Parallel()

	pool, _ := testdb.Open(t)
	app := newSyncTestApp(t, pool)
	acct := createSignedInUser(t, pool, app, "groups@example.com")

	rolledBackCatID := uuid.NewString()
	validCatID := uuid.NewString()
	validTxID := uuid.NewString()
	badGroupID := uuid.NewString()
	goodGroupID := uuid.NewString()
	badGroupMut0 := uuid.NewString()
	badGroupMut1 := uuid.NewString()

	badGroup := []mibusync.Mutation{
		newCategoryMutation(badGroupMut0, badGroupID, rolledBackCatID, "harus batal"),
		{
			MutationID: badGroupMut1,
			GroupID:    badGroupID,
			Entity:     mibusync.EntityTransactions,
			ID:         uuid.NewString(),
			Patch: mibusync.Patch{
				testFieldAmount:     json.Number("1.5"),
				testFieldCategoryID: rolledBackCatID,
				"at":                testTimestamp1,
				testFieldCreatedAt:  testTimestamp1,
				testFieldUpdatedAt:  testTimestamp1,
			},
		},
	}

	batch := make([]mibusync.Mutation, 0, len(badGroup)+2)
	batch = append(batch, badGroup...)
	batch = append(
		batch,
		newCategoryMutation(uuid.NewString(), goodGroupID, validCatID, "transport"),
		newTransactionMutation(uuid.NewString(), goodGroupID, validTxID, validCatID, -15000),
	)

	resp := pushOK(t, app, acct.token, batch)

	if resp.Results[0].Status != mibusync.StatusRejected || resp.Results[0].Error != "group_rejected" {
		t.Fatalf("bad group member 0 = %+v, want group_rejected", resp.Results[0])
	}

	if resp.Results[1].Status != mibusync.StatusRejected || resp.Results[1].Error == "" || resp.Results[1].Error == "group_rejected" {
		t.Fatalf("bad group member 1 = %+v, want specific validation error", resp.Results[1])
	}

	if resp.Results[2].Status != mibusync.StatusApplied || resp.Results[3].Status != mibusync.StatusApplied {
		t.Fatalf("good group should apply: %+v", resp.Results[2:])
	}

	// Retrying the failed group returns identical rejected results.
	retryBad := pushOK(t, app, acct.token, badGroup)
	if retryBad.Results[0] != resp.Results[0] || retryBad.Results[1] != resp.Results[1] {
		t.Fatalf("retry of rejected group diverged: got %+v, want %+v", retryBad.Results, resp.Results[:2])
	}

	// Rolled-back category must not exist in pulled records.
	pulled := pullOK(t, app, acct.token, "after=0")
	if len(pulled.Records) != 2 {
		t.Fatalf("expected only 2 records from good group, got %d", len(pulled.Records))
	}

	// Soft-delete validCatID, then reference it from a new transaction -> must still be allowed.
	pushOK(t, app, acct.token, []mibusync.Mutation{
		{
			MutationID: uuid.NewString(),
			Entity:     mibusync.EntityCategories,
			ID:         validCatID,
			Patch:      mibusync.Patch{testFieldDeletedAt: testTimestamp2, testFieldUpdatedAt: testTimestamp2},
		},
	})

	softRefResp := pushOK(t, app, acct.token, []mibusync.Mutation{
		newTransactionMutation(uuid.NewString(), "", uuid.NewString(), validCatID, -9000),
	})
	if softRefResp.Results[0].Status != mibusync.StatusApplied {
		t.Fatalf("soft-deleted category reference should be valid, got %+v", softRefResp.Results[0])
	}
}

func TestSyncCrossAccountIsolation(t *testing.T) {
	t.Parallel()

	pool, _ := testdb.Open(t)
	app := newSyncTestApp(t, pool)
	alice := createSignedInUser(t, pool, app, "alice-sync@example.com")
	bob := createSignedInUser(t, pool, app, "bob-sync@example.com")

	bobCatID := uuid.NewString()
	aliceCatID := uuid.NewString()

	pushOK(t, app, bob.token, []mibusync.Mutation{
		newCategoryMutation(uuid.NewString(), "", bobCatID, "bob makan"),
	})
	pushOK(t, app, alice.token, []mibusync.Mutation{
		newCategoryMutation(uuid.NewString(), "", aliceCatID, "alice makan"),
	})

	// Alice cannot reference Bob's category.
	crossRef := pushOK(t, app, alice.token, []mibusync.Mutation{
		newTransactionMutation(uuid.NewString(), "", uuid.NewString(), bobCatID, -10000),
	})
	if crossRef.Results[0].Status != mibusync.StatusRejected || crossRef.Results[0].Error != "unknown category" {
		t.Fatalf("cross-account category reference = %+v, want rejected unknown category", crossRef.Results[0])
	}

	// Alice cannot pull Bob's records, and Bob cannot pull Alice's records.
	alicePull := pullOK(t, app, alice.token, "after=0")
	if len(alicePull.Records) != 1 || alicePull.Records[0].ID != aliceCatID {
		t.Fatalf("alice pull leaked records: %+v", alicePull.Records)
	}

	bobPull := pullOK(t, app, bob.token, "after=0")
	if len(bobPull.Records) != 1 || bobPull.Records[0].ID != bobCatID {
		t.Fatalf("bob pull leaked records: %+v", bobPull.Records)
	}
}

func TestSyncPullPagination(t *testing.T) {
	t.Parallel()

	pool, _ := testdb.Open(t)
	app := newSyncTestApp(t, pool)
	acct := createSignedInUser(t, pool, app, "paginate@example.com")

	const totalRecords = 5

	mutations := make([]mibusync.Mutation, 0, totalRecords)
	for i := range totalRecords {
		mutations = append(mutations, newCategoryMutation(
			uuid.NewString(),
			"",
			uuid.NewString(),
			fmt.Sprintf("cat-%d", i),
		))
	}

	pushOK(t, app, acct.token, mutations)

	seen, pageLens, cursor := drainPullPages(t, app, acct.token, 2)
	if len(seen) != totalRecords {
		t.Fatalf("pulled %d total records, want %d (pages=%v)", len(seen), totalRecords, pageLens)
	}

	if len(pageLens) != 3 || pageLens[0] != 2 || pageLens[1] != 2 || pageLens[2] != 1 {
		t.Fatalf("unexpected page sizes: %v, want [2 2 1]", pageLens)
	}

	// Pulling after the latest cursor returns empty list and echoes after.
	empty := pullOK(t, app, acct.token, fmt.Sprintf("after=%d&limit=2", cursor))
	if len(empty.Records) != 0 || empty.HasMore || empty.SyncID != cursor {
		t.Fatalf("empty tail pull = %+v, want empty with sync_id=%d", empty, cursor)
	}
}

func drainPullPages(t *testing.T, app *fiber.App, token string, limit int) ([]string, []int, int64) {
	t.Helper()

	var (
		cursor   int64
		seen     []string
		pageLens []int
	)

	for {
		resp := pullOK(t, app, token, fmt.Sprintf("after=%d&limit=%d", cursor, limit))
		pageLens = append(pageLens, len(resp.Records))

		for _, rec := range resp.Records {
			if rec.SyncID <= cursor {
				t.Fatalf("non-increasing sync_id: got %d after %d", rec.SyncID, cursor)
			}

			cursor = rec.SyncID
			seen = append(seen, rec.ID)
		}

		if resp.SyncID != cursor {
			t.Fatalf("page sync_id = %d, want %d", resp.SyncID, cursor)
		}

		if !resp.HasMore {
			return seen, pageLens, cursor
		}
	}
}

func TestSyncConcurrentPushesNeverSkipCursor(t *testing.T) {
	t.Parallel()

	pool, _ := testdb.Open(t)
	app := newSyncTestApp(t, pool)
	acct := createSignedInUser(t, pool, app, "concurrent@example.com")

	const (
		workers       = 6
		pushesPerWork = 5
		totalExpected = workers * pushesPerWork
	)

	expectedIDs, workerMutations := buildConcurrentTestBatches(workers, pushesPerWork)

	var (
		writersDone atomic.Bool
		pushWG      stdsync.WaitGroup
		pollWG      stdsync.WaitGroup
		errCh       = make(chan error, workers)
		pulled      = make(map[string]bool, totalExpected)
		pollErr     error
	)

	for _, batch := range workerMutations {
		pushWG.Go(func() {
			if err := runWorkerPushes(t, pool, acct.userID, batch); err != nil {
				errCh <- err
			}
		})
	}

	pollWG.Go(func() {
		pollErr = pollUntilWritersDone(t, pool, acct.userID, &writersDone, pulled)
	})

	pushWG.Wait()
	writersDone.Store(true)
	pollWG.Wait()
	close(errCh)

	for err := range errCh {
		t.Fatalf("concurrent push failed: %v", err)
	}

	if pollErr != nil {
		t.Fatalf("concurrent pull failed: %v", pollErr)
	}

	if len(pulled) != totalExpected {
		t.Fatalf("pulled %d unique records, want %d (cursor skipped a commit)", len(pulled), totalExpected)
	}

	for id := range expectedIDs {
		if !pulled[id] {
			t.Errorf("record %s was never observed by pull loop", id)
		}
	}
}

func buildConcurrentTestBatches(workers, pushesPerWorker int) (map[string]bool, [][]mibusync.Mutation) {
	expectedIDs := make(map[string]bool, workers*pushesPerWorker)
	batches := make([][]mibusync.Mutation, workers)

	for w := range workers {
		batches[w] = make([]mibusync.Mutation, 0, pushesPerWorker)

		for j := range pushesPerWorker {
			recID := uuid.NewString()
			expectedIDs[recID] = true
			batches[w] = append(batches[w], newCategoryMutation(
				uuid.NewString(),
				"",
				recID,
				fmt.Sprintf("w%d-%d", w, j),
			))
		}
	}

	return expectedIDs, batches
}

func runWorkerPushes(
	t *testing.T,
	pool *pgxpool.Pool,
	userID uuid.UUID,
	mutations []mibusync.Mutation,
) error {
	t.Helper()

	for _, m := range mutations {
		res, err := mibusync.Push(t.Context(), pool, userID, []mibusync.Mutation{m})
		if err != nil {
			return err
		}

		if len(res.Results) != 1 || res.Results[0].Status != mibusync.StatusApplied {
			return fmt.Errorf("mutation not applied: %+v", res)
		}
	}

	return nil
}

func pollUntilWritersDone(
	t *testing.T,
	pool *pgxpool.Pool,
	userID uuid.UUID,
	writersDone *atomic.Bool,
	pulled map[string]bool,
) error {
	t.Helper()

	var cursor int64

	for {
		doneBeforePull := writersDone.Load()

		resp, err := mibusync.Pull(t.Context(), pool, userID, cursor, 4)
		if err != nil {
			return err
		}

		for _, rec := range resp.Records {
			if rec.SyncID <= cursor {
				return fmt.Errorf("cursor regressed: got %d after %d", rec.SyncID, cursor)
			}

			cursor = rec.SyncID
			pulled[rec.ID] = true
		}

		if resp.HasMore {
			continue
		}

		if doneBeforePull {
			return nil
		}
	}
}

func TestSyncDeleteMeCascadesRecordsAndMutations(t *testing.T) {
	t.Parallel()

	pool, _ := testdb.Open(t)
	app := newSyncTestApp(t, pool)
	acct := createSignedInUser(t, pool, app, "cascade-sync@example.com")

	pushOK(t, app, acct.token, []mibusync.Mutation{
		newCategoryMutation(uuid.NewString(), "", uuid.NewString(), "makan"),
	})

	delStatus, delRaw := doSyncRequest(t, app, http.MethodDelete, "/me", nil, acct.token)
	if delStatus != http.StatusNoContent {
		t.Fatalf("DELETE /me status = %d (%s), want 204", delStatus, delRaw)
	}

	for _, table := range []string{"records", testKeyMutations} {
		var count int
		if err := pool.QueryRow(
			t.Context(),
			"SELECT count(*) FROM "+table+" WHERE user_id = $1",
			acct.userID,
		).Scan(&count); err != nil {
			t.Fatalf("count %s: %v", table, err)
		}

		if count != 0 {
			t.Errorf("expected 0 rows in %s after DELETE /me, got %d", table, count)
		}
	}
}

func TestSyncHTTPValidationAndLimits(t *testing.T) {
	t.Parallel()

	pool, _ := testdb.Open(t)
	app := newSyncTestApp(t, pool)
	acct := createSignedInUser(t, pool, app, "limits@example.com")

	// Unauthenticated requests -> 401.
	if status, _ := doSyncRequest(t, app, http.MethodPost, pushPath, map[string]any{testKeyMutations: []any{}}, ""); status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated push = %d, want 401", status)
	}

	if status, _ := doSyncRequest(t, app, http.MethodGet, pullPath, nil, ""); status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated pull = %d, want 401", status)
	}

	// Empty batch -> 200 with empty results array and sync_id 0.
	emptyResp := pushOK(t, app, acct.token, []mibusync.Mutation{})
	if len(emptyResp.Results) != 0 || emptyResp.SyncID != 0 {
		t.Fatalf("empty push = %+v, want empty results and sync_id 0", emptyResp)
	}

	// Missing mutations key -> 400.
	if status, _ := doSyncRequest(t, app, http.MethodPost, pushPath, map[string]any{}, acct.token); status != http.StatusBadRequest {
		t.Fatalf("missing mutations = %d, want 400", status)
	}

	// Over MaxPushBatchSize (501 mutations) -> 413.
	tooMany := make([]mibusync.Mutation, mibusync.MaxPushBatchSize+1)
	if status, _ := doSyncRequest(t, app, http.MethodPost, pushPath, map[string]any{testKeyMutations: tooMany}, acct.token); status != http.StatusRequestEntityTooLarge {
		t.Fatalf("501 mutations status = %d, want 413", status)
	}

	// Invalid pull query params -> 400.
	for _, query := range []string{"after=-1", "after=abc", "limit=0", "limit=-5", "limit=abc"} {
		if status, _ := doSyncRequest(t, app, http.MethodGet, pullPath+"?"+query, nil, acct.token); status != http.StatusBadRequest {
			t.Errorf("GET %s?%s status = %d, want 400", pullPath, query, status)
		}
	}
}

func findRecordData(t *testing.T, records []mibusync.PullRecord, entity, id string) map[string]any {
	t.Helper()

	for _, rec := range records {
		if rec.Entity == entity && rec.ID == id {
			return decodeRecordData(t, rec.Data)
		}
	}

	t.Fatalf("record %s/%s not found in pulled records", entity, id)

	return nil
}
