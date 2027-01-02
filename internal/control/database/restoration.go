package database

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrSchemaRestoring means that a restoration of the control plane has begun in this database and not ended.
var ErrSchemaRestoring = errors.New("schema_restoring: a backup is being restored into this database, so the server does " +
	"not start. Repeat runtime-server recovery restore until it succeeds")

// The marker is not part of the migrations, because it exists before them. It keeps a server from using a database that
// holds only a part of a backup.
const marker = "recovery_restoration"

// FindRestoration returns the backup whose restoration has begun, or nil.
func FindRestoration(ctx context.Context, source Source) (*uuid.UUID, error) {
	var present bool

	if err := source.QueryRow(ctx, "SELECT to_regclass($1) IS NOT NULL", marker).Scan(&present); err != nil {
		return nil, fmt.Errorf("find an unfinished restoration: %w", err)
	}

	if !present {
		return nil, nil
	}

	var backup uuid.UUID

	if err := source.QueryRow(ctx, "SELECT backup_id FROM "+marker).Scan(&backup); err != nil {
		return nil, fmt.Errorf("read an unfinished restoration: %w", err)
	}

	return &backup, nil
}

// Vacant reports whether the database has no table.
func Vacant(ctx context.Context, source Source) (bool, error) {
	const statement = `
		SELECT NOT EXISTS (
			SELECT FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE c.relkind IN ('r', 'p', 'v', 'm') AND n.nspname NOT LIKE 'pg\_%' AND n.nspname <> 'information_schema'
		)`

	var vacant bool

	if err := source.QueryRow(ctx, statement).Scan(&vacant); err != nil {
		return false, fmt.Errorf("look for existing tables: %w", err)
	}

	return vacant, nil
}

// BeginRestoration deletes the schema with everything in it and leaves only the mark of a restoration.
func BeginRestoration(ctx context.Context, pool *pgxpool.Pool, backup uuid.UUID) error {
	// The statements are one transaction, because they are sent together.
	statement := "DROP SCHEMA IF EXISTS public CASCADE; CREATE SCHEMA public; CREATE TABLE " + marker +
		" (backup_id uuid PRIMARY KEY); INSERT INTO " + marker + " VALUES ('" + backup.String() + "')"

	if _, err := pool.Exec(ctx, statement); err != nil {
		return fmt.Errorf("empty the database: %w", err)
	}

	// Connections may have cached what no longer exists.
	pool.Reset()

	return nil
}

// EndRestoration removes the mark. It belongs into the transaction that completes the content.
func EndRestoration(ctx context.Context, source Source) error {
	if _, err := source.Exec(ctx, "DROP TABLE "+marker); err != nil {
		return fmt.Errorf("end the restoration: %w", err)
	}

	return nil
}

// Build applies exactly these migrations to an empty database, and refuses any that this version does not know.
func Build(ctx context.Context, pool *pgxpool.Pool, versions []int64) error {
	known, err := Numbers()

	if err != nil {
		return err
	}

	if err := recognise(known, versions); err != nil {
		return err
	}

	var excluded []int64

	for _, number := range known {
		if !slices.Contains(versions, number) {
			excluded = append(excluded, number)
		}
	}

	return apply(ctx, pool, patient, excluded)
}

// recognise returns ErrSchemaNewer when a migration is unknown.
func recognise(known []int64, applied []int64) error {
	for _, number := range applied {
		if _, found := slices.BinarySearch(known, number); !found {
			return fmt.Errorf("%w (unknown migration %d)", ErrSchemaNewer, number)
		}
	}

	return nil
}

// CheckVersions returns ErrSchemaNewer when a backup with these migrations needs a newer version of Runtime.
func CheckVersions(versions []int64) error {
	known, err := Numbers()

	if err != nil {
		return err
	}

	return recognise(known, versions)
}
