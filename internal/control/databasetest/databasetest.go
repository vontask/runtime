// Package databasetest gives each test its own migrated PostgreSQL database.
package databasetest

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/vontask/runtime/internal/control/database"
)

const (
	image = "postgres:18-alpine"

	template = "runtime_template"

	timeout = 2 * time.Minute
)

// start runs one container for each test binary. The testcontainers reaper removes it after the process exits.
var start = sync.OnceValues(func() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)

	defer cancel()

	container, err := postgres.Run(
		ctx,
		image,
		postgres.WithDatabase("postgres"),
		postgres.WithUsername("postgres"),
		postgres.WithPassword("test-only"),
		postgres.BasicWaitStrategies(),
		// Durability is irrelevant here and flushing dominates the time to create each database.
		testcontainers.WithCmdArgs("-c", "fsync=off", "-c", "full_page_writes=off", "-c", "max_connections=300"),
	)

	if err != nil {
		return "", fmt.Errorf("start PostgreSQL: %w", err)
	}

	address, err := container.ConnectionString(ctx, "sslmode=disable")

	if err != nil {
		return "", fmt.Errorf("locate PostgreSQL: %w", err)
	}

	if err := execute(ctx, address, "CREATE DATABASE "+template); err != nil {
		return "", err
	}

	pool, err := database.Open(ctx, rename(address, template))

	if err != nil {
		return "", err
	}

	// A template cannot be copied while a connection to it is open.
	defer pool.Close()

	return address, database.Migrate(ctx, pool)
})

// Open returns a pool on a new database that is dropped when the test ends. It skips the test in short mode.
func Open(t testing.TB) *pgxpool.Pool {
	t.Helper()

	return Connect(t, Address(t))
}

// Address creates the database and returns its URL, for tests that start a process or need several pools.
func Address(t testing.TB) string {
	t.Helper()

	if testing.Short() {
		t.Skip("needs PostgreSQL in Docker, which -short leaves out")
	}

	address, err := start()

	if err != nil {
		t.Fatalf("prepare test database: %v", err)
	}

	name := "test_" + strings.ReplaceAll(uuid.NewString(), "-", "")

	if err := execute(t.Context(), address, "CREATE DATABASE "+name+" TEMPLATE "+template); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		// The test's own context has already ended.
		if err := execute(context.Background(), address, "DROP DATABASE "+name+" WITH (FORCE)"); err != nil {
			t.Error(err)
		}
	})

	return rename(address, name)
}

// Connect opens a pool that is closed when the test ends.
func Connect(t testing.TB, address string) *pgxpool.Pool {
	t.Helper()

	pool, err := database.Open(t.Context(), address)

	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(pool.Close)

	return pool
}

func execute(ctx context.Context, address string, statement string) error {
	pool, err := database.Open(ctx, address)

	if err != nil {
		return err
	}

	defer pool.Close()

	if _, err := pool.Exec(ctx, statement); err != nil {
		return fmt.Errorf("run %q: %w", statement, err)
	}

	return nil
}

func rename(address string, name string) string {
	// The address came from the container, so it always parses.
	location, _ := url.Parse(address)
	location.Path = "/" + name

	return location.String()
}
