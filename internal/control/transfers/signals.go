package transfers

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/database"
)

const (
	signalChannel = "runtime_transfers"

	signalRetry = 2 * time.Second

	// pollInterval bounds the delay that a lost notification causes.
	pollInterval = 2 * time.Second
)

// switchboard wakes whoever waits for a transfer, or for work of an agent. Waiters also poll.
type switchboard struct {
	pool *pgxpool.Pool

	mutex sync.Mutex

	waiters map[uuid.UUID]map[chan struct{}]struct{}
}

func newSwitchboard(pool *pgxpool.Pool) *switchboard {
	return &switchboard{pool: pool, waiters: map[uuid.UUID]map[chan struct{}]struct{}{}}
}

func (board *switchboard) run(ctx context.Context) {
	for ctx.Err() == nil {
		if err := board.listen(ctx); err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "Transfer notifications interrupted. Transfers poll until then.", "error", err)
		}

		pause(ctx, signalRetry)
	}
}

func (board *switchboard) listen(ctx context.Context) error {
	connection, err := board.pool.Acquire(ctx)

	if err != nil {
		return fmt.Errorf("acquire listener: %w", err)
	}

	// A listening connection must not return to the pool.
	raw := connection.Hijack()

	defer func() {
		_ = raw.Close(context.WithoutCancel(ctx))
	}()

	if _, err := raw.Exec(ctx, "LISTEN "+signalChannel); err != nil {
		return fmt.Errorf("listen: %w", err)
	}

	for {
		notification, err := raw.WaitForNotification(ctx)

		if err != nil {
			return fmt.Errorf("wait for notification: %w", err)
		}

		if key, err := uuid.Parse(notification.Payload); err == nil {
			board.wake(key)
		}
	}
}

func (board *switchboard) wake(key uuid.UUID) {
	board.mutex.Lock()

	defer board.mutex.Unlock()

	for signal := range board.waiters[key] {
		// One pending signal is enough because a waiter looks at everything again.
		select {
		case signal <- struct{}{}:
		default:
		}
	}
}

func (board *switchboard) join(key uuid.UUID) (<-chan struct{}, func()) {
	signal := make(chan struct{}, 1)

	board.mutex.Lock()

	defer board.mutex.Unlock()

	if board.waiters[key] == nil {
		board.waiters[key] = map[chan struct{}]struct{}{}
	}

	board.waiters[key][signal] = struct{}{}

	return signal, func() {
		board.mutex.Lock()

		defer board.mutex.Unlock()

		delete(board.waiters[key], signal)

		if len(board.waiters[key]) == 0 {
			delete(board.waiters, key)
		}
	}
}

// notify takes effect when the transaction commits.
func notify(ctx context.Context, source database.Source, key uuid.UUID) error {
	if _, err := source.Exec(ctx, "SELECT pg_notify($1, $2)", signalChannel, key.String()); err != nil {
		return fmt.Errorf("notify transfers: %w", err)
	}

	return nil
}

func pause(ctx context.Context, delay time.Duration) {
	timer := time.NewTimer(delay)

	defer timer.Stop()

	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}
