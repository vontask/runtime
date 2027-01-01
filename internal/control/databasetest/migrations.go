package databasetest

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/vontask/runtime/internal/control/database"
)

// directory is relative to every package beside this one, where go test runs the package's tests.
const directory = "../database/migrations"

// departure is how long the sessions of a server that has stopped may take to disappear.
const departure = 30 * time.Second

// Migrations returns a function that moves the pool's database up or down to a version. Versions above latest are left
// out, and goose.MaxVersion keeps all of them.
//
// Nobody else may use the database meanwhile. A migration locks several tables in an order of its own, so it can
// deadlock with the background work of a running server. Stop a server first, and serve the result with
// controltest.Join.
func Migrations(t testing.TB, pool *pgxpool.Pool, latest int64) func(version int64, up bool) {
	t.Helper()

	numbers, err := database.Numbers()

	if err != nil {
		t.Fatal(err)
	}

	var excluded []int64

	for _, number := range numbers {
		if number > latest {
			excluded = append(excluded, number)
		}
	}

	connection := stdlib.OpenDB(*pool.Config().ConnConfig)

	// One session, so that every other one belongs to somebody else.
	connection.SetMaxOpenConns(1)

	t.Cleanup(func() { _ = connection.Close() })

	provider, err := goose.NewProvider(
		goose.DialectPostgres, connection, os.DirFS(directory), goose.WithExcludeVersions(excluded),
	)

	if err != nil {
		t.Fatal(err)
	}

	return func(version int64, up bool) {
		t.Helper()

		// The pool's sessions also remember types and plans of the previous tables.
		pool.Reset()

		if err := vacate(t.Context(), connection); err != nil {
			t.Fatalf("move to %d: %v", version, err)
		}

		if up {
			_, err = provider.UpTo(t.Context(), version)
		} else {
			_, err = provider.DownTo(t.Context(), version)
		}

		if err != nil {
			t.Fatalf("move to %d: %v", version, err)
		}
	}
}

// vacate waits until no other session is connected to the database. A cancelled statement can hold its locks for a
// moment after the worker that sent it has ended.
func vacate(ctx context.Context, connection *sql.DB) error {
	const statement = `
		SELECT count(*), coalesce(string_agg(DISTINCT left(query, 100), '; '), '') FROM pg_stat_activity
		WHERE datname = current_database() AND backend_type = 'client backend' AND pid <> pg_backend_pid()`

	for limit := time.Now().Add(departure); ; {
		var sessions int
		var queries string

		if err := connection.QueryRowContext(ctx, statement).Scan(&sessions, &queries); err != nil {
			return fmt.Errorf("list sessions: %w", err)
		}

		if sessions == 0 {
			return nil
		}

		if time.Now().After(limit) {
			return fmt.Errorf("%d other sessions still use the database: %s", sessions, queries)
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}
