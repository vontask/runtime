// Package database owns the PostgreSQL connection pool, schema migrations, and transactions.
package database

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Source runs statements on a pool or inside a transaction.
type Source interface {
	Exec(ctx context.Context, statement string, arguments ...any) (pgconn.CommandTag, error)

	Query(ctx context.Context, statement string, arguments ...any) (pgx.Rows, error)

	QueryRow(ctx context.Context, statement string, arguments ...any) pgx.Row
}

// Open connects and confirms that the database answers. The caller closes the pool.
func Open(ctx context.Context, address string) (*pgxpool.Pool, error) {
	config, err := pgxpool.ParseConfig(address)

	if err != nil {
		// The parse error can quote the address, which holds a password.
		return nil, errors.New("parse database URL: invalid address")
	}

	pool, err := pgxpool.NewWithConfig(ctx, config)

	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}

	if err := pool.Ping(ctx); err != nil {
		pool.Close()

		return nil, fmt.Errorf("reach database: %w", err)
	}

	return pool, nil
}

// Migrate applies pending migrations, and refuses a database that a newer version has changed. An advisory lock lets
// several servers start at once.
func Migrate(ctx context.Context, pool *pgxpool.Pool) (failure error) {
	if err := CheckSchema(ctx, pool); err != nil {
		return err
	}

	files, err := fs.Sub(migrations, "migrations")

	if err != nil {
		return fmt.Errorf("read migrations: %w", err)
	}

	locker, err := lock.NewPostgresSessionLocker(lock.WithLockTimeout(1, 300))

	if err != nil {
		return fmt.Errorf("prepare migration lock: %w", err)
	}

	connection := stdlib.OpenDBFromPool(pool)

	defer func() {
		failure = errors.Join(failure, connection.Close())
	}()

	// Branches number their migrations in separate ranges, so a database can already hold a later one than a merge adds.
	provider, err := goose.NewProvider(
		goose.DialectPostgres,
		connection,
		files,
		goose.WithSessionLocker(locker),
		goose.WithAllowOutofOrder(true),
	)

	if err != nil {
		return fmt.Errorf("prepare migrations: %w", err)
	}

	if _, err := provider.Up(ctx); err != nil {
		return fmt.Errorf("apply migrations: %w", err)
	}

	return nil
}

// Transact commits when work succeeds and rolls back otherwise. Work must not keep the transaction.
func Transact(ctx context.Context, pool *pgxpool.Pool, work func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, pool, work)
}

// Constraint returns the name of the violated constraint, or an empty string for any other error.
func Constraint(err error) string {
	var violation *pgconn.PgError

	if errors.As(err, &violation) {
		return violation.ConstraintName
	}

	return ""
}
