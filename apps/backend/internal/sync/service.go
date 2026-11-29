package sync

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/choiruladamm/mibu/apps/backend/internal/db"
)

const (
	// MaxPushBatchSize is the maximum number of mutations accepted in a single push request.
	MaxPushBatchSize = 500
	// DefaultPullLimit is the default page size for pull requests when limit is omitted.
	DefaultPullLimit = 500
	// MaxPullLimit is the maximum page size allowed for pull requests.
	MaxPullLimit = 1000

	// StatusApplied indicates a mutation was accepted and persisted.
	StatusApplied = "applied"
	// StatusRejected indicates a mutation failed validation or its group failed.
	StatusRejected = "rejected"

	groupRejectedReason = "group_rejected"
)

var (
	// ErrBatchTooLarge indicates a push request contains more than MaxPushBatchSize mutations.
	ErrBatchTooLarge = errors.New("sync: push batch exceeds maximum size")
	// ErrUserNotFound indicates the authenticated user row no longer exists.
	ErrUserNotFound = errors.New("sync: user not found")
	// ErrInvalidCursor indicates a negative pull cursor was supplied.
	ErrInvalidCursor = errors.New("sync: after cursor must be non-negative")
)

// Mutation is a single client change sent to POST /sync/push.
type Mutation struct {
	MutationID string `json:"mutation_id"`
	GroupID    string `json:"group_id,omitempty"`
	Entity     string `json:"entity"`
	ID         string `json:"id"`
	Patch      Patch  `json:"patch"`
}

// MutationResult reports the server outcome for a single pushed mutation.
type MutationResult struct {
	MutationID string `json:"mutation_id"`
	Status     string `json:"status"`
	SyncID     int64  `json:"sync_id,omitempty"`
	Error      string `json:"error,omitempty"`
}

// PushResponse is the response payload returned by POST /sync/push.
type PushResponse struct {
	Results []MutationResult `json:"results"`
	SyncID  int64            `json:"sync_id"`
}

// PullRecord is a single merged record returned by GET /sync/pull.
type PullRecord struct {
	Entity string          `json:"entity"`
	ID     string          `json:"id"`
	SyncID int64           `json:"sync_id"`
	Data   json.RawMessage `json:"data"`
}

// PullResponse is the paginated response payload returned by GET /sync/pull.
type PullResponse struct {
	Records []PullRecord `json:"records"`
	SyncID  int64        `json:"sync_id"`
	HasMore bool         `json:"has_more"`
}

type indexedMutation struct {
	index    int
	mutation Mutation
}

type rejectionError struct {
	reason string
}

func (e rejectionError) Error() string {
	return e.reason
}

// Push applies a batch of client mutations in a single serialized PostgreSQL transaction
// for userID, preserving idempotency per mutation_id and atomicity per non-empty group_id.
func Push(
	ctx context.Context,
	pool *pgxpool.Pool,
	userID uuid.UUID,
	mutations []Mutation,
) (resp PushResponse, retErr error) {
	if len(mutations) > MaxPushBatchSize {
		return PushResponse{}, ErrBatchTooLarge
	}

	if len(mutations) == 0 {
		return PushResponse{
			Results: []MutationResult{},
			SyncID:  0,
		}, nil
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		return PushResponse{}, fmt.Errorf("begin sync push tx: %w", err)
	}

	defer func() {
		if rbErr := rollbackTx(ctx, tx); rbErr != nil {
			retErr = errors.Join(retErr, rbErr)
		}
	}()

	if _, err := db.New(tx).LockUserForSync(ctx, userID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return PushResponse{}, ErrUserNotFound
		}

		return PushResponse{}, fmt.Errorf("lock user for sync: %w", err)
	}

	results := make([]MutationResult, len(mutations))
	units := partitionMutationUnits(mutations)

	for _, unit := range units {
		if err := processMutationUnit(ctx, tx, userID, unit, results); err != nil {
			return PushResponse{}, err
		}
	}

	maxSyncID := maxAppliedSyncID(results)

	// Postgres delivers NOTIFY only on commit, so a rolled-back push never pokes.
	if maxSyncID > 0 {
		if err := db.New(tx).NotifySync(ctx, formatPokePayload(userID, maxSyncID)); err != nil {
			return PushResponse{}, fmt.Errorf("notify sync: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return PushResponse{}, fmt.Errorf("commit sync push tx: %w", err)
	}

	return PushResponse{
		Results: results,
		SyncID:  maxSyncID,
	}, nil
}

func maxAppliedSyncID(results []MutationResult) int64 {
	var maxSyncID int64

	for _, r := range results {
		if r.Status == StatusApplied && r.SyncID > maxSyncID {
			maxSyncID = r.SyncID
		}
	}

	return maxSyncID
}

// Pull returns up to limit records for userID with sync_id greater than after,
// ordered by ascending sync_id.
func Pull(
	ctx context.Context,
	conn db.DBTX,
	userID uuid.UUID,
	after int64,
	limit int,
) (PullResponse, error) {
	if after < 0 {
		return PullResponse{}, ErrInvalidCursor
	}

	effectiveLimit := normalizePullLimit(limit)

	rows, err := db.New(conn).ListRecordsAfter(ctx, db.ListRecordsAfterParams{
		UserID: userID,
		SyncID: after,
		Limit:  int32(effectiveLimit + 1), //nolint:gosec // effectiveLimit is bounded to MaxPullLimit (1000).
	})
	if err != nil {
		return PullResponse{}, fmt.Errorf("list sync records: %w", err)
	}

	hasMore := len(rows) > effectiveLimit
	if hasMore {
		rows = rows[:effectiveLimit]
	}

	records := make([]PullRecord, 0, len(rows))
	cursor := after

	for _, row := range rows {
		records = append(records, PullRecord{
			Entity: row.Entity,
			ID:     row.ID,
			SyncID: row.SyncID,
			Data:   json.RawMessage(row.Data),
		})
		cursor = row.SyncID
	}

	return PullResponse{
		Records: records,
		SyncID:  cursor,
		HasMore: hasMore,
	}, nil
}

func normalizePullLimit(limit int) int {
	if limit <= 0 {
		return DefaultPullLimit
	}

	if limit > MaxPullLimit {
		return MaxPullLimit
	}

	return limit
}

// partitionMutationUnits groups mutations sharing a non-empty group_id into atomic units
// positioned at each group's first appearance, while leaving ungrouped mutations as
// single-element units in request order.
func partitionMutationUnits(mutations []Mutation) [][]indexedMutation {
	units := make([][]indexedMutation, 0, len(mutations))
	groupPos := make(map[string]int)

	for i, m := range mutations {
		item := indexedMutation{index: i, mutation: m}
		if m.GroupID == "" {
			units = append(units, []indexedMutation{item})

			continue
		}

		if pos, exists := groupPos[m.GroupID]; exists {
			units[pos] = append(units[pos], item)

			continue
		}

		groupPos[m.GroupID] = len(units)
		units = append(units, []indexedMutation{item})
	}

	return units
}

func processMutationUnit(
	ctx context.Context,
	tx pgx.Tx,
	userID uuid.UUID,
	unit []indexedMutation,
	results []MutationResult,
) (retErr error) {
	outerQueries := db.New(tx)

	pending, err := resolveExistingMutations(ctx, outerQueries, userID, unit, results)
	if err != nil {
		return err
	}

	if len(pending) == 0 {
		return nil
	}

	if dupIdx := findDuplicateMutationID(pending); dupIdx >= 0 {
		return recordUnitRejection(
			ctx,
			outerQueries,
			userID,
			pending,
			dupIdx,
			"duplicate mutation_id",
			results,
		)
	}

	sp, err := tx.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin savepoint: %w", err)
	}

	defer func() {
		if rbErr := rollbackTx(ctx, sp); rbErr != nil {
			retErr = errors.Join(retErr, rbErr)
		}
	}()

	applied := make([]MutationResult, 0, len(pending))

	for i, item := range pending {
		res, applyErr := applyMutation(ctx, sp, userID, item.mutation)
		if applyErr != nil {
			rejErr, isRejection := errors.AsType[rejectionError](applyErr)
			if !isRejection {
				return applyErr
			}

			if rbErr := sp.Rollback(ctx); rbErr != nil {
				return fmt.Errorf("rollback savepoint: %w", rbErr)
			}

			return recordUnitRejection(
				ctx,
				outerQueries,
				userID,
				pending,
				i,
				rejErr.reason,
				results,
			)
		}

		applied = append(applied, res)
	}

	if err := sp.Commit(ctx); err != nil {
		return fmt.Errorf("release savepoint: %w", err)
	}

	for i, item := range pending {
		results[item.index] = applied[i]
	}

	return nil
}

func resolveExistingMutations(
	ctx context.Context,
	q *db.Queries,
	userID uuid.UUID,
	unit []indexedMutation,
	results []MutationResult,
) ([]indexedMutation, error) {
	pending := make([]indexedMutation, 0, len(unit))

	for _, item := range unit {
		mutID := item.mutation.MutationID
		if strings.TrimSpace(mutID) == "" {
			pending = append(pending, item)

			continue
		}

		existing, err := q.GetMutation(ctx, db.GetMutationParams{
			UserID:     userID,
			MutationID: mutID,
		})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				pending = append(pending, item)

				continue
			}

			return nil, fmt.Errorf("lookup mutation %q: %w", mutID, err)
		}

		var stored MutationResult
		if err := json.Unmarshal(existing.Result, &stored); err != nil {
			return nil, fmt.Errorf("decode stored mutation result %q: %w", mutID, err)
		}

		results[item.index] = stored
	}

	return pending, nil
}

func findDuplicateMutationID(pending []indexedMutation) int {
	seen := make(map[string]struct{}, len(pending))

	for i, item := range pending {
		mutID := item.mutation.MutationID
		if mutID == "" {
			continue
		}

		if _, exists := seen[mutID]; exists {
			return i
		}

		seen[mutID] = struct{}{}
	}

	return -1
}

func recordUnitRejection(
	ctx context.Context,
	q *db.Queries,
	userID uuid.UUID,
	pending []indexedMutation,
	failedIdx int,
	reason string,
	results []MutationResult,
) error {
	for i, item := range pending {
		errMsg := groupRejectedReason
		if i == failedIdx {
			errMsg = reason
		}

		res := MutationResult{
			MutationID: item.mutation.MutationID,
			Status:     StatusRejected,
			Error:      errMsg,
		}
		results[item.index] = res

		if strings.TrimSpace(res.MutationID) == "" {
			continue
		}

		if err := persistMutationResult(ctx, q, userID, res, nil); err != nil {
			return err
		}
	}

	return nil
}

func applyMutation(
	ctx context.Context,
	sp pgx.Tx,
	userID uuid.UUID,
	m Mutation,
) (MutationResult, error) {
	if strings.TrimSpace(m.MutationID) == "" {
		return MutationResult{}, rejectionError{reason: "mutation_id is required"}
	}

	spec, ok := LookupEntity(m.Entity)
	if !ok {
		return MutationResult{}, rejectionError{reason: fmt.Sprintf("unknown entity %q", m.Entity)}
	}

	q := db.New(sp)

	existingData, existingFieldSync, isNew, err := loadExistingRecord(ctx, q, userID, m.Entity, m.ID)
	if err != nil {
		return MutationResult{}, err
	}

	validated, valErr := ValidatePatch(spec, m.ID, userID, m.Patch, isNew)
	if valErr != nil {
		return MutationResult{}, rejectionError{reason: valErr.Error()}
	}

	if err := checkReferences(ctx, q, userID, validated.References); err != nil {
		return MutationResult{}, err
	}

	syncID, err := q.NextSyncID(ctx)
	if err != nil {
		return MutationResult{}, fmt.Errorf("allocate sync id: %w", err)
	}

	mergedData, mergedFieldSync := MergePatch(existingData, existingFieldSync, validated.Fields, syncID)

	dataJSON, err := json.Marshal(mergedData)
	if err != nil {
		return MutationResult{}, fmt.Errorf("marshal record data: %w", err)
	}

	fieldSyncJSON, err := json.Marshal(mergedFieldSync)
	if err != nil {
		return MutationResult{}, fmt.Errorf("marshal field sync: %w", err)
	}

	err = q.UpsertRecord(ctx, db.UpsertRecordParams{
		UserID:    userID,
		Entity:    m.Entity,
		ID:        m.ID,
		Data:      dataJSON,
		FieldSync: fieldSyncJSON,
		SyncID:    syncID,
	})
	if err != nil {
		return MutationResult{}, fmt.Errorf("upsert record: %w", err)
	}

	res := MutationResult{
		MutationID: m.MutationID,
		Status:     StatusApplied,
		SyncID:     syncID,
	}

	if err := persistMutationResult(ctx, q, userID, res, &syncID); err != nil {
		return MutationResult{}, err
	}

	return res, nil
}

func loadExistingRecord(
	ctx context.Context,
	q *db.Queries,
	userID uuid.UUID,
	entity string,
	recordID string,
) (map[string]any, map[string]int64, bool, error) {
	row, err := q.GetRecord(ctx, db.GetRecordParams{
		UserID: userID,
		Entity: entity,
		ID:     recordID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil, true, nil
		}

		return nil, nil, false, fmt.Errorf("load record %s/%s: %w", entity, recordID, err)
	}

	data, err := decodeJSONMap(row.Data)
	if err != nil {
		return nil, nil, false, fmt.Errorf("decode record data %s/%s: %w", entity, recordID, err)
	}

	fieldSync := map[string]int64{}
	if err := json.Unmarshal(row.FieldSync, &fieldSync); err != nil {
		return nil, nil, false, fmt.Errorf("decode field sync %s/%s: %w", entity, recordID, err)
	}

	return data, fieldSync, false, nil
}

func checkReferences(
	ctx context.Context,
	q *db.Queries,
	userID uuid.UUID,
	refs []EntityRef,
) error {
	for _, ref := range refs {
		exists, err := q.RecordExists(ctx, db.RecordExistsParams{
			UserID: userID,
			Entity: ref.Entity,
			ID:     ref.ID,
		})
		if err != nil {
			return fmt.Errorf("check reference %s/%s: %w", ref.Entity, ref.ID, err)
		}

		if !exists {
			if ref.Entity == EntityCategories {
				return rejectionError{reason: "unknown category"}
			}

			return rejectionError{reason: fmt.Sprintf("unknown %s reference", ref.Entity)}
		}
	}

	return nil
}

func persistMutationResult(
	ctx context.Context,
	q *db.Queries,
	userID uuid.UUID,
	res MutationResult,
	syncID *int64,
) error {
	raw, err := json.Marshal(res)
	if err != nil {
		return fmt.Errorf("marshal mutation result %q: %w", res.MutationID, err)
	}

	err = q.InsertMutation(ctx, db.InsertMutationParams{
		UserID:     userID,
		MutationID: res.MutationID,
		Result:     raw,
		SyncID:     syncID,
	})
	if err != nil {
		return fmt.Errorf("store mutation result %q: %w", res.MutationID, err)
	}

	return nil
}

func decodeJSONMap(raw []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()

	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		return nil, err
	}

	if m == nil {
		return map[string]any{}, nil
	}

	return m, nil
}

func rollbackTx(ctx context.Context, tx pgx.Tx) error {
	if err := tx.Rollback(ctx); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
		return fmt.Errorf("rollback transaction: %w", err)
	}

	return nil
}
