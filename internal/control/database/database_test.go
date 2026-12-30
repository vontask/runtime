package database_test

import (
	"sync"
	"testing"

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
