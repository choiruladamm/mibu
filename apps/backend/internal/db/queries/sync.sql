-- name: LockUserForSync :one
SELECT id
FROM users
WHERE id = $1
FOR UPDATE;

-- name: NextSyncID :one
SELECT nextval('sync_id_seq')::bigint AS sync_id;

-- name: GetMutation :one
SELECT mutation_id, sync_id, result
FROM mutations
WHERE user_id = $1 AND mutation_id = $2;

-- name: InsertMutation :exec
INSERT INTO mutations (user_id, mutation_id, sync_id, result)
VALUES ($1, $2, sqlc.narg('sync_id'), $3)
ON CONFLICT (user_id, mutation_id) DO NOTHING;

-- name: GetRecord :one
SELECT user_id, entity, id, data, field_sync, sync_id
FROM records
WHERE user_id = $1 AND entity = $2 AND id = $3;

-- name: RecordExists :one
SELECT EXISTS (
    SELECT 1
    FROM records
    WHERE user_id = $1 AND entity = $2 AND id = $3
) AS exists;

-- name: UpsertRecord :exec
INSERT INTO records (user_id, entity, id, data, field_sync, sync_id)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (user_id, entity, id) DO UPDATE
SET data = EXCLUDED.data,
    field_sync = EXCLUDED.field_sync,
    sync_id = EXCLUDED.sync_id;

-- name: ListRecordsAfter :many
SELECT entity, id, data, sync_id
FROM records
WHERE user_id = $1 AND sync_id > $2
ORDER BY sync_id ASC
LIMIT $3;

-- name: MaxSyncID :one
SELECT COALESCE(MAX(sync_id), 0)::bigint AS sync_id
FROM records
WHERE user_id = $1;

-- name: NotifySync :exec
SELECT pg_notify('sync', sqlc.arg('payload')::text);
