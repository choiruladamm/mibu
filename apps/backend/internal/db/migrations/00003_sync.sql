-- +goose Up
CREATE SEQUENCE sync_id_seq;

CREATE TABLE records (
    user_id uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    entity text NOT NULL,
    id text NOT NULL,
    data jsonb NOT NULL,
    field_sync jsonb NOT NULL,
    sync_id bigint NOT NULL,
    PRIMARY KEY (user_id, entity, id)
);

CREATE INDEX records_user_id_sync_id_idx ON records (user_id, sync_id);

CREATE TABLE mutations (
    user_id uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    mutation_id text NOT NULL,
    sync_id bigint,
    result jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, mutation_id)
);

-- +goose Down
DROP TABLE IF EXISTS mutations;
DROP TABLE IF EXISTS records;
DROP SEQUENCE IF EXISTS sync_id_seq;
