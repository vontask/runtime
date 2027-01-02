// Package database owns the PostgreSQL connection pool, schema migrations, and transactions.
package database

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"
)

// ErrSchemaBusy means that another session kept a table locked that a migration has to change. The migrations before that
// one stay applied, and starting again continues with it.
var ErrSchemaBusy = errors.New("schema_busy: another program is using the database, so its migrations cannot finish. " +
	"Stop other servers, backups, and tools that use this database, then start again")

//go:embed migrations/*.sql
var migrations embed.FS

// patience limits how long migrations wait for other sessions.
type patience struct {
	// wait is the longest wait for one lock. Everybody else who needs the table queues behind it meanwhile.
	wait time.Duration

	// pause lets that queue pass before the next attempt.
	pause time.Duration

	attempts int
}

// patient are the limits of a server that starts.
var patient = patience{wait: 5 * time.Second, pause: 3 * time.Second, attempts: 10}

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
// several servers start at once. A table that another session keeps locked ends it with ErrSchemaBusy.
func Migrate(ctx context.Context, pool *pgxpool.Pool) error {
	return migrate(ctx, pool, patient)
}

func migrate(ctx context.Context, pool *pgxpool.Pool, limits patience) error {
	if err := CheckSchema(ctx, pool); err != nil {
		return err
	}

	return apply(ctx, pool, limits, nil)
}

// apply runs the pending migrations except those that are excluded.
func apply(ctx context.Context, pool *pgxpool.Pool, limits patience, excluded []int64) (failure error) {
	files, err := fs.Sub(migrations, "migrations")

	if err != nil {
		return fmt.Errorf("read migrations: %w", err)
	}

	locker, err := lock.NewPostgresSessionLocker(lock.WithLockTimeout(1, 300))

	if err != nil {
		return fmt.Errorf("prepare migration lock: %w", err)
	}

	// The limit applies to the whole session, so the connections of the pool must not receive it.
	restrict := func(ctx context.Context, session *pgx.Conn) error {
		_, err := session.Exec(ctx, fmt.Sprintf("SET lock_timeout = %d", limits.wait.Milliseconds()))

		return err
	}

	connection := stdlib.OpenDB(*pool.Config().ConnConfig, stdlib.OptionAfterConnect(restrict))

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
		goose.WithExcludeVersions(excluded),
	)

	if err != nil {
		return fmt.Errorf("prepare migrations: %w", err)
	}

	// Every migration is one transaction, so an attempt that lost a lock has left nothing of the migration it was at.
	for attempt := 1; ; attempt++ {
		_, err := provider.Up(ctx)

		if err == nil {
			return nil
		}

		if !contended(err) {
			return fmt.Errorf("apply migrations: %w", err)
		}

		if attempt >= limits.attempts {
			return fmt.Errorf("apply migrations: %w: %w", ErrSchemaBusy, err)
		}

		slog.WarnContext(ctx, "A migration waits for another program that uses the database.", "error", err)

		select {
		case <-ctx.Done():
			return fmt.Errorf("apply migrations: %w", ctx.Err())
		case <-time.After(limits.pause):
		}
	}
}

// contended reports whether PostgreSQL gave up on a lock that another session held, or chose this session to end a
// deadlock.
func contended(err error) bool {
	const unavailable, deadlocked = "55P03", "40P01"

	var failure *pgconn.PgError

	return errors.As(err, &failure) && (failure.Code == unavailable || failure.Code == deadlocked)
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
