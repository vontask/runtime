// Package databasetest gives each test its own migrated PostgreSQL database.
package databasetest

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofrs/flock"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/vontask/runtime/internal/control/database"
)

const (
	image = "postgres:18-alpine"

	template = "runtime_template"

	unfinished = "runtime_template_unfinished"

	// timeout includes waiting for other packages to finish preparing.
	timeout = 5 * time.Minute

	attempts = 3

	probes = 15

	pause = 2 * time.Second
)

// start returns the server shared by every package of one go test command. Test binaries with the same parent process
// have the same testcontainers session, so they find the container by name and the reaper removes it after the last one
// exits.
var start = sync.OnceValues(func() (address string, failure error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)

	defer cancel()

	// The system releases the lock when a process dies.
	lock := flock.New(filepath.Join(os.TempDir(), "vontask-runtime-databasetest.lock"))

	if _, err := lock.TryLockContext(ctx, 100*time.Millisecond); err != nil {
		return "", fmt.Errorf("wait for other test packages: %w", err)
	}

	defer func() {
		failure = errors.Join(failure, lock.Close())
	}()

	awaitDocker(ctx)

	// The reaper may remove the container just as it is found, which the next attempt repairs.
	for range attempts {
		address, failure = prepare(ctx)

		if failure == nil || ctx.Err() != nil {
			break
		}
	}

	return address, failure
})

// awaitDocker waits a limited time for Docker to answer. Testcontainers looks for Docker once per process and keeps a
// failure, so retrying it would be useless. It reports the error itself if Docker never answers.
func awaitDocker(ctx context.Context) {
	for range probes {
		err := exec.CommandContext(ctx, "docker", "info", "--format", "{{.ServerVersion}}").Run()

		if err == nil || errors.Is(err, exec.ErrNotFound) || ctx.Err() != nil {
			return
		}

		time.Sleep(pause)
	}
}

func prepare(ctx context.Context) (string, error) {
	container, err := postgres.Run(
		ctx,
		image,
		testcontainers.WithReuseByName("vontask-runtime-test-"+testcontainers.SessionID()),
		postgres.WithDatabase("postgres"),
		postgres.WithUsername("postgres"),
		postgres.WithPassword("test-only"),
		postgres.BasicWaitStrategies(),
		// Durability is irrelevant here and flushing dominates the time to create each database.
		testcontainers.WithCmdArgs("-c", "fsync=off", "-c", "full_page_writes=off", "-c", "max_connections=1000"),
	)

	if err != nil {
		return "", fmt.Errorf("start PostgreSQL: %w", err)
	}

	address, err := container.ConnectionString(ctx, "sslmode=disable")

	if err != nil {
		return "", fmt.Errorf("locate PostgreSQL: %w", err)
	}

	return address, migrate(ctx, address)
}

// migrate creates the template unless another package has. It gets its final name only once complete, so a package that
// dies halfway leaves nothing that looks usable.
func migrate(ctx context.Context, address string) error {
	server, err := database.Open(ctx, address)

	if err != nil {
		return err
	}

	defer server.Close()

	var present bool

	err = server.QueryRow(ctx, "SELECT EXISTS (SELECT FROM pg_database WHERE datname = $1)", template).Scan(&present)

	if err != nil {
		return fmt.Errorf("find template: %w", err)
	}

	if present {
		return nil
	}

	for _, statement := range []string{
		"DROP DATABASE IF EXISTS " + unfinished + " WITH (FORCE)",
		"CREATE DATABASE " + unfinished,
	} {
		if err := run(ctx, server, statement); err != nil {
			return err
		}
	}

	pool, err := database.Open(ctx, rename(address, unfinished))

	if err != nil {
		return err
	}

	err = database.Migrate(ctx, pool)

	// A database cannot be renamed or copied while a connection to it is open.
	pool.Close()

	if err != nil {
		return err
	}

	return run(ctx, server, "ALTER DATABASE "+unfinished+" RENAME TO "+template)
}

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

var (
	adminMutex   sync.Mutex
	adminPool    *pgxpool.Pool
	adminAddress string
)

func adminConnection(address string) (*pgxpool.Pool, error) {
	adminMutex.Lock()

	defer adminMutex.Unlock()

	if adminPool != nil {
		if adminAddress != address {
			return nil, errors.New("the database test admin connection changed address")
		}

		return adminPool, nil
	}

	limited, cancel := context.WithTimeout(context.Background(), timeout)

	defer cancel()

	pool, err := database.Open(limited, address)

	if err != nil {
		return nil, err
	}

	adminPool, adminAddress = pool, address

	return pool, nil
}

func execute(ctx context.Context, address string, statement string) error {
	pool, err := adminConnection(address)

	if err != nil {
		return err
	}

	return run(ctx, pool, statement)
}

func run(ctx context.Context, source database.Source, statement string) error {
	if _, err := source.Exec(ctx, statement); err != nil {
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
