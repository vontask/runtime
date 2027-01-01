package database_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/databasetest"
)

func TestConcurrentServersMigrateOnce(t *testing.T) {
	address := databasetest.Address(t)
	pool := databasetest.Connect(t, address)

	if _, err := pool.Exec(t.Context(), "DROP SCHEMA public CASCADE; CREATE SCHEMA public"); err != nil {
		t.Fatal(err)
	}

	var group sync.WaitGroup

	for range 4 {
		other := databasetest.Connect(t, address)

		group.Go(func() {
			if err := database.Migrate(t.Context(), other); err != nil {
				t.Error(err)
			}
		})
	}

	group.Wait()

	var applied int

	err := pool.QueryRow(t.Context(), "SELECT count(*) FROM goose_db_version WHERE version_id = 1").Scan(&applied)

	if err != nil || applied != 1 {
		t.Fatalf("the first migration was recorded %d times: %v", applied, err)
	}
}

// awaitBlocked waits until a migration waits for the table.
func awaitBlocked(t *testing.T, pool *pgxpool.Pool, table string) {
	t.Helper()

	const statement = "SELECT EXISTS (SELECT FROM pg_locks WHERE relation = $1::text::regclass AND NOT granted)"

	for limit := time.Now().Add(time.Minute); ; time.Sleep(10 * time.Millisecond) {
		var blocked bool

		if err := pool.QueryRow(t.Context(), statement, table).Scan(&blocked); err != nil {
			t.Fatal(err)
		}

		if blocked {
			return
		}

		if time.Now().After(limit) {
			t.Fatalf("no migration waits for %s", table)
		}
	}
}

// outdated returns a database on which migration 249 is pending, and a transaction of an older server in it. That
// migration locks extension_event_deliveries before extension_logs, which the transaction already uses.
func outdated(t *testing.T) (*pgxpool.Pool, pgx.Tx) {
	t.Helper()

	pool := databasetest.Open(t)

	databasetest.Migrations(t, pool, goose.MaxVersion)(248, false)

	worker, err := pool.Begin(t.Context())

	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = worker.Rollback(context.Background()) })

	// PostgreSQL ends the session that notices a deadlock first, which is now always the migration.
	for _, statement := range []string{
		"SET LOCAL deadlock_timeout = '5min'", "LOCK TABLE extension_logs IN ROW EXCLUSIVE MODE",
	} {
		if _, err := worker.Exec(t.Context(), statement); err != nil {
			t.Fatal(err)
		}
	}

	return pool, worker
}

func TestMigrationSurvivesADeadlockWithAnotherServer(t *testing.T) {
	pool, worker := outdated(t)
	ended := make(chan error, 1)

	go func() { ended <- database.Migrate(t.Context(), pool) }()

	awaitBlocked(t, pool, "extension_logs")

	if _, err := worker.Exec(t.Context(), "LOCK TABLE extension_event_deliveries IN ROW EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}

	if err := worker.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}

	if err := <-ended; err != nil {
		t.Fatal(err)
	}
}

func TestMigrationGivesUpOnALockedTable(t *testing.T) {
	pool, worker := outdated(t)
	err := database.MigrateWithin(t.Context(), pool, 200*time.Millisecond, 10*time.Millisecond, 2)

	if !errors.Is(err, database.ErrSchemaBusy) {
		t.Fatalf("err = %v, want ErrSchemaBusy", err)
	}

	var limit string

	if err := pool.QueryRow(t.Context(), "SHOW lock_timeout").Scan(&limit); err != nil || limit != "0" {
		t.Errorf("the pool's lock_timeout = %q: %v", limit, err)
	}

	if err := worker.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}

	if err := database.Migrate(t.Context(), pool); err != nil {
		t.Fatalf("starting again: %v", err)
	}
}
