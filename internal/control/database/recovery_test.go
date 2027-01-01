package database_test

import (
	"context"
	"errors"
	"net/url"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/databasetest"
)

const copyName = "update_20270101000000"

func execute(t *testing.T, address string, statements ...string) {
	t.Helper()

	pool := open(t, address)

	defer pool.Close()

	for _, statement := range statements {
		if _, err := pool.Exec(t.Context(), statement); err != nil {
			t.Fatal(err)
		}
	}
}

func open(t *testing.T, address string) *pgxpool.Pool {
	t.Helper()

	pool, err := database.Open(t.Context(), address)

	if err != nil {
		t.Fatal(err)
	}

	return pool
}

func notes(t *testing.T, address string) int {
	t.Helper()

	pool := open(t, address)

	defer pool.Close()

	var count int

	if err := pool.QueryRow(t.Context(), "SELECT count(*) FROM update_notes").Scan(&count); err != nil {
		t.Fatal(err)
	}

	return count
}

func prepare(t *testing.T) (string, *database.Recovery) {
	t.Helper()

	address := databasetest.Address(t)

	execute(t, address, "CREATE TABLE update_notes (text text)", "INSERT INTO update_notes VALUES ('before')")

	location, err := url.Parse(address)

	if err != nil {
		t.Fatal(err)
	}

	// An operator may limit the pool of the server in the same address.
	query := location.Query()

	query.Set("pool_max_conns", "20")

	location.RawQuery = query.Encode()

	recovery, err := database.NewRecovery(location.String())

	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		if err := recovery.Discard(context.Background(), copyName); err != nil {
			t.Error(err)
		}
	})

	return address, recovery
}

// migrated stands for a release whose migrations have run.
func migrated(t *testing.T, address string) {
	t.Helper()

	execute(t, address,
		"INSERT INTO goose_db_version (version_id, is_applied) VALUES (99999, true)",
		"INSERT INTO update_notes VALUES ('after')",
	)
}

func TestOldServerRefusesANewerSchema(t *testing.T) {
	address, recovery := prepare(t)

	if err := recovery.Copy(t.Context(), copyName); err != nil {
		t.Fatal(err)
	}

	migrated(t, address)

	pool := open(t, address)
	err := database.Migrate(t.Context(), pool)

	pool.Close()

	if !errors.Is(err, database.ErrSchemaNewer) {
		t.Fatalf("err = %v, want ErrSchemaNewer", err)
	}

	if err := recovery.Restore(t.Context(), copyName); err != nil {
		t.Fatal(err)
	}

	if count := notes(t, address); count != 1 {
		t.Errorf("rows = %d, want those from before the update", count)
	}

	pool = open(t, address)

	defer pool.Close()

	if err := database.Migrate(t.Context(), pool); err != nil {
		t.Errorf("the restored database does not fit the old version: %v", err)
	}

	// Nothing is left to return to, so a repetition after a crash changes nothing.
	pool.Close()

	if err := recovery.Restore(t.Context(), copyName); err != nil {
		t.Fatal(err)
	}

	if count := notes(t, address); count != 1 {
		t.Errorf("rows = %d after a repetition", count)
	}
}

func TestRestoreContinuesAfterACrash(t *testing.T) {
	address, recovery := prepare(t)

	if err := recovery.Copy(t.Context(), copyName); err != nil {
		t.Fatal(err)
	}

	migrated(t, address)

	location, err := url.Parse(address)

	if err != nil {
		t.Fatal(err)
	}

	name := location.Path[1:]
	location.Path = "/postgres"

	// The crash came after the first of the two changes of name.
	execute(t, location.String(), "ALTER DATABASE "+name+" RENAME TO "+name+"_update_00000000000000")

	if err := recovery.Restore(t.Context(), copyName); err != nil {
		t.Fatal(err)
	}

	if count := notes(t, address); count != 1 {
		t.Errorf("rows = %d, want those from before the update", count)
	}
}

func TestRestoreRefusesAnUnverifiedCopy(t *testing.T) {
	address, recovery := prepare(t)

	if err := recovery.Copy(t.Context(), copyName); err != nil {
		t.Fatal(err)
	}

	migrated(t, address)

	location, err := url.Parse(address)

	if err != nil {
		t.Fatal(err)
	}

	name := location.Path[1:]
	location.Path = "/postgres"

	execute(t, location.String(), "COMMENT ON DATABASE "+name+"_"+copyName+" IS NULL")

	if err := recovery.Restore(t.Context(), copyName); err == nil {
		t.Fatal("an unverified copy was restored")
	}

	if count := notes(t, address); count != 2 {
		t.Errorf("rows = %d, want the database unchanged", count)
	}
}

func TestInspectCountsPendingMigrations(t *testing.T) {
	pool := databasetest.Open(t)

	inspection, err := database.Inspect(t.Context(), pool)

	if err != nil {
		t.Fatal(err)
	}

	if inspection.Pending != 0 || inspection.Bytes == 0 || !inspection.Copyable {
		t.Errorf("inspection = %+v", inspection)
	}

	_, err = pool.Exec(t.Context(), "DELETE FROM goose_db_version WHERE version_id = (SELECT max(version_id) FROM goose_db_version)")

	if err != nil {
		t.Fatal(err)
	}

	if inspection, err = database.Inspect(t.Context(), pool); err != nil || inspection.Pending != 1 {
		t.Errorf("inspection = %+v, %v", inspection, err)
	}
}
