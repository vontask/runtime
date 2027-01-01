package fleet

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/protocol"
)

const (
	// silence is longer than the deadline after which screens show an agent as offline, so that a short interruption
	// announces nothing.
	silence = 90 * time.Second

	presenceBatch = 100
)

// watch is how long this server has been able to hear agents. Only the background loop uses it.
type watch struct {
	since time.Time

	seen time.Time
}

// AnnounceAgents records agent.offline for an agent that has been silent for too long, and agent.online when an
// announced one reports again. The announced state changes in the same transaction as the event, so several servers
// announce each change once. A server judges silence only after it has listened for that long itself, both after it
// starts and after a pause in which it reached no database, so that an outage of the server announces no agent.
func (handler *Handler) AnnounceAgents(ctx context.Context) error {
	const lose = `
		UPDATE agents SET announced_offline_at = $1 WHERE id IN (
			SELECT id FROM agents
			WHERE announced_offline_at IS NULL AND revoked_at IS NULL AND reported_at <= $2
			ORDER BY id LIMIT $3 FOR NO KEY UPDATE SKIP LOCKED
		) RETURNING id, workspace_id`

	const regain = `
		UPDATE agents SET announced_offline_at = NULL WHERE id IN (
			SELECT id FROM agents
			WHERE announced_offline_at IS NOT NULL AND revoked_at IS NULL AND reported_at > announced_offline_at
			ORDER BY id LIMIT $1 FOR NO KEY UPDATE SKIP LOCKED
		) RETURNING id, workspace_id`

	var now time.Time

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		now, err = handler.clock(ctx, tx)

		if err != nil {
			return err
		}

		if err := announceAgents(ctx, tx, "agent.online", regain, presenceBatch); err != nil {
			return err
		}

		since := handler.watch.since

		if since.IsZero() || now.Sub(handler.watch.seen) > protocol.ReportDeadline || now.Sub(since) < silence {
			return nil
		}

		return announceAgents(ctx, tx, "agent.offline", lose, now, now.Add(-silence), presenceBatch)
	})

	if err != nil {
		return fmt.Errorf("announce agents: %w", err)
	}

	if handler.watch.since.IsZero() || now.Sub(handler.watch.seen) > protocol.ReportDeadline {
		handler.watch.since = now
	}

	handler.watch.seen = now

	return nil
}

// announceAgents records one event for every agent that the statement changes.
func announceAgents(ctx context.Context, tx pgx.Tx, action string, statement string, arguments ...any) error {
	type agent struct {
		id uuid.UUID

		workspace uuid.UUID
	}

	rows, err := tx.Query(ctx, statement, arguments...)

	if err != nil {
		return fmt.Errorf("%s: %w", action, err)
	}

	changed, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (found agent, err error) {
		err = row.Scan(&found.id, &found.workspace)

		return found, err
	})

	if err != nil {
		return fmt.Errorf("%s: %w", action, err)
	}

	for _, item := range changed {
		record := audit.Record{Workspace: item.workspace, Action: action, Kind: "agent", Resource: item.id}

		if err := audit.Write(access.Attach(ctx, access.System), tx, record); err != nil {
			return err
		}
	}

	return nil
}
