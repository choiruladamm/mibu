// Package testdb provides isolated per-test PostgreSQL schemas for integration tests.
package testdb

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/choiruladamm/mibu/apps/backend/internal/db"
)

const (
	defaultTestDatabaseURL = "postgres://localhost:5432/mibu_test?sslmode=disable"
	cleanupTimeout         = 5 * time.Second
)

// Open creates an isolated schema in the test database, runs all migrations against it,
// and registers cleanup to drop the schema when the test finishes.
func Open(t *testing.T) (*pgxpool.Pool, string) {
	t.Helper()

	baseURL := os.Getenv("TEST_DATABASE_URL")
	if baseURL == "" {
		baseURL = defaultTestDatabaseURL
	}

	schemaName := newSchemaName(t)
	ctx := t.Context()

	adminPool, err := db.Open(ctx, baseURL)
	if err != nil {
		t.Fatalf("open base test database: %v", err)
	}

	ident := pgx.Identifier{schemaName}.Sanitize()

	if _, err := adminPool.Exec(ctx, "CREATE SCHEMA "+ident); err != nil {
		adminPool.Close()
		t.Fatalf("create test schema %q: %v", schemaName, err)
	}

	schemaURL := withSearchPath(t, baseURL, schemaName)

	pool, err := db.Open(ctx, schemaURL)
	if err != nil {
		adminPool.Close()
		t.Fatalf("open schema test pool: %v", err)
	}

	t.Cleanup(func() {
		pool.Close()

		dropCtx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
		defer cancel()

		if _, dropErr := adminPool.Exec(dropCtx, "DROP SCHEMA IF EXISTS "+ident+" CASCADE"); dropErr != nil {
			t.Errorf("drop test schema %q: %v", schemaName, dropErr)
		}

		adminPool.Close()
	})

	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatalf("migrate test schema %q: %v", schemaName, err)
	}

	return pool, schemaURL
}

func newSchemaName(t *testing.T) string {
	t.Helper()

	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		t.Fatalf("generate schema suffix: %v", err)
	}

	return "test_" + hex.EncodeToString(buf[:])
}

func withSearchPath(t *testing.T, rawURL, schema string) string {
	t.Helper()

	parsed, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("parse test database url: %v", err)
	}

	q := parsed.Query()
	q.Set("search_path", schema+",public")
	parsed.RawQuery = q.Encode()

	return parsed.String()
}
