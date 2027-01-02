// Package events publishes committed changes to clients that hold a stream open.
package events

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/database"
)

const (
	channel = "runtime_events"

	retention = "7 days"

	pruneInterval = time.Hour

	retryDelay = 2 * time.Second
)

// Event says what changed without carrying its content.
type Event struct {
	Workspace uuid.UUID

	Type string

	Resource uuid.UUID

	// Scope limits delivery to principals who can see it. Zero delivers to everyone with a grant in the workspace.
	Scope uuid.UUID

	Environment *uuid.UUID
}

// Append stores an event that becomes visible when the transaction commits.
func Append(ctx context.Context, tx pgx.Tx, event Event) error {
	const statement = `
		INSERT INTO events (workspace_id, type, resource_id, scope_id, environment_id)
		VALUES ($1, $2, nullif($3, '00000000-0000-0000-0000-000000000000'::uuid),
			nullif($4, '00000000-0000-0000-0000-000000000000'::uuid), $5)`

	_, err := tx.Exec(ctx, statement, event.Workspace, event.Type, event.Resource, event.Scope, event.Environment)

	if err != nil {
		return fmt.Errorf("append event: %w", err)
	}

	if _, err := tx.Exec(ctx, "SELECT pg_notify($1, $2)", channel, event.Workspace.String()); err != nil {
		return fmt.Errorf("notify event: %w", err)
	}

	return nil
}

// Broadcast tells every workspace about something that concerns the whole installation. It carries no details.
func Broadcast(ctx context.Context, tx pgx.Tx, kind string, resource uuid.UUID) error {
	rows, err := tx.Query(ctx, "SELECT id FROM workspaces ORDER BY id")

	if err != nil {
		return fmt.Errorf("list workspaces: %w", err)
	}

	workspaces, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])

	if err != nil {
		return fmt.Errorf("list workspaces: %w", err)
	}

	for _, workspace := range workspaces {
		if err := Append(ctx, tx, Event{Workspace: workspace, Type: kind, Resource: resource}); err != nil {
			return err
		}
	}

	return nil
}

// Hub wakes streams when their workspace has new events. Streams also poll, so a lost notification only adds delay.
type Hub struct {
	pool *pgxpool.Pool

	mutex sync.Mutex

	streams map[uuid.UUID]map[chan struct{}]struct{}
}

func NewHub(pool *pgxpool.Pool) *Hub {
	return &Hub{pool: pool, streams: map[uuid.UUID]map[chan struct{}]struct{}{}}
}

// Run listens for notifications and prunes old events until the context ends.
func (hub *Hub) Run(ctx context.Context) {
	var tasks sync.WaitGroup

	tasks.Go(func() {
		hub.prune(ctx)
	})

	for ctx.Err() == nil {
		if err := hub.listen(ctx); err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "Event notifications interrupted. Streams will poll until they resume.", "error", err)
		}

		wait(ctx, retryDelay)
	}

	tasks.Wait()
}

func (hub *Hub) listen(ctx context.Context) error {
	connection, err := hub.pool.Acquire(ctx)

	if err != nil {
		return fmt.Errorf("acquire listener: %w", err)
	}

	// A listening connection must not return to the pool.
	raw := connection.Hijack()

	defer func() {
		_ = raw.Close(context.WithoutCancel(ctx))
	}()

	if _, err := raw.Exec(ctx, "LISTEN "+channel); err != nil {
		return fmt.Errorf("listen: %w", err)
	}

	for {
		notification, err := raw.WaitForNotification(ctx)

		if err != nil {
			return fmt.Errorf("wait for notification: %w", err)
		}

		if workspace, err := uuid.Parse(notification.Payload); err == nil {
			hub.wake(workspace)
		}
	}
}

func (hub *Hub) wake(workspace uuid.UUID) {
	hub.mutex.Lock()

	defer hub.mutex.Unlock()

	for signal := range hub.streams[workspace] {
		// One pending signal is enough because a stream reads everything new.
		select {
		case signal <- struct{}{}:
		default:
		}
	}
}

// Watch signals when the workspace has new events, until the returned function is called.
func (hub *Hub) Watch(workspace uuid.UUID) (<-chan struct{}, func()) {
	return hub.join(workspace)
}

func (hub *Hub) join(workspace uuid.UUID) (<-chan struct{}, func()) {
	signal := make(chan struct{}, 1)

	hub.mutex.Lock()

	defer hub.mutex.Unlock()

	if hub.streams[workspace] == nil {
		hub.streams[workspace] = map[chan struct{}]struct{}{}
	}

	hub.streams[workspace][signal] = struct{}{}

	return signal, func() {
		hub.mutex.Lock()

		defer hub.mutex.Unlock()

		delete(hub.streams[workspace], signal)

		if len(hub.streams[workspace]) == 0 {
			delete(hub.streams, workspace)
		}
	}
}

func (hub *Hub) prune(ctx context.Context) {
	for ctx.Err() == nil {
		if err := Prune(ctx, hub.pool, retention); err != nil && !errors.Is(err, context.Canceled) {
			slog.WarnContext(ctx, "Old events could not be pruned.", "error", err)
		}

		wait(ctx, pruneInterval)
	}
}

// Prune deletes events older than a PostgreSQL interval and records the horizon that makes older cursors reset.
func Prune(ctx context.Context, source database.Source, age string) error {
	const statement = `
		WITH pruned AS (DELETE FROM events WHERE at < now() - $1::text::interval RETURNING transaction)
		UPDATE event_horizon SET transaction = greatest(transaction, (SELECT max(transaction) FROM pruned))
		WHERE EXISTS (SELECT 1 FROM pruned)`

	if _, err := source.Exec(ctx, statement, age); err != nil {
		return fmt.Errorf("prune events: %w", err)
	}

	return nil
}

func wait(ctx context.Context, delay time.Duration) {
	timer := time.NewTimer(delay)

	defer timer.Stop()

	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}
