package database

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// MigrateWithin is Migrate with limits that suit a test.
func MigrateWithin(ctx context.Context, pool *pgxpool.Pool, wait time.Duration, pause time.Duration, attempts int) error {
	return migrate(ctx, pool, patience{wait: wait, pause: pause, attempts: attempts})
}
