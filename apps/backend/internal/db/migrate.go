package db

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Migrate applies all pending embedded SQL migrations against pool.
func Migrate(ctx context.Context, pool *pgxpool.Pool) (retErr error) {
	subFS, err := fs.Sub(migrationsFS, "migrations")
	if err != nil {
		return fmt.Errorf("open embedded migrations: %w", err)
	}

	sqlDB := stdlib.OpenDBFromPool(pool)

	provider, err := goose.NewProvider(goose.DialectPostgres, sqlDB, subFS)
	if err != nil {
		return errors.Join(fmt.Errorf("create migration provider: %w", err), sqlDB.Close())
	}

	defer func() {
		// Closing the provider closes sqlDB, leaving the underlying pgxpool open.
		if closeErr := provider.Close(); closeErr != nil {
			retErr = errors.Join(retErr, fmt.Errorf("close migration provider: %w", closeErr))
		}
	}()

	if _, err := provider.Up(ctx); err != nil {
		return fmt.Errorf("apply migrations: %w", err)
	}

	return nil
}
