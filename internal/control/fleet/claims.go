package fleet

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/protocol"
)

const (
	// claimTries bounds how often one look for work competes with others for the same operation.
	claimTries = 20

	sweepTimeout = 5 * time.Second

	// firstInLine holds when the instance of operation o has nothing earlier to finish.
	firstInLine = `
		NOT EXISTS (SELECT 1 FROM operations earlier
			WHERE earlier.instance_id = o.instance_id AND (earlier.state = 'leased'
				OR (earlier.state = 'queued' AND (earlier.created_at, earlier.id) < (o.created_at, o.id))))`

	// liveOperation holds when operation o belongs to a live deployment.
	liveOperation = `
		(o.kind = 'deploy' AND EXISTS (SELECT 1 FROM deployments d WHERE d.id = o.deployment_id AND d.live))`

	// sustainable holds unless operation o has to keep an application running and agent a would restart it, or agent a
	// does not know how to carry it out. An instance without a release has nothing running.
	sustainable = `
		(o.kind <> 'import' OR o.import ->> 'pass' = 'discard' OR 'data_import' = ANY (a.capabilities)) AND
		(o.kind <> 'run-hooks' OR 'change_hooks' = ANY (a.capabilities)) AND
		(o.kind <> 'restore' OR o.restore ->> 'accept' = 'true' OR 'restore_undo' = ANY (a.capabilities)) AND
		('live' = ANY (a.capabilities) OR NOT ` + liveOperation + `
			OR NOT EXISTS (SELECT 1 FROM instance_observations seen
				WHERE seen.instance_id = o.instance_id AND seen.agent_id = o.agent_id AND seen.release_id IS NOT NULL))`
)

// opening is an operation an agent may be able to claim.
type opening struct {
	operation uuid.UUID

	target uuid.UUID

	deployment *uuid.UUID
}

// claimOperation leases the agent's oldest operation whose instance has nothing earlier to finish. It returns nil when
// there is none. An operation whose deployment cannot be judged is passed over, and is the error only when the agent
// has no other work.
func (handler *Handler) claimOperation(ctx context.Context, caller agentIdentity) (*lease, error) {
	const find = `
		SELECT o.id, t.id, CASE WHEN o.kind = 'deploy' THEN o.deployment_id END
		FROM operations o JOIN agents a ON a.id = o.agent_id
		JOIN instances i ON i.id = o.instance_id
		JOIN targets t ON t.application_id = i.application_id AND t.environment_id = i.environment_id
		WHERE o.agent_id = $1 AND o.state = 'queued' AND a.revoked_at IS NULL AND o.id <> ALL ($2)
			AND (o.detached OR (i.agent_id = o.agent_id AND i.placement = o.placement))
			AND ` + firstInLine + ` AND ` + sustainable + `
		ORDER BY o.created_at, o.id LIMIT 1`

	scan := func(row pgx.CollectableRow) (found opening, err error) {
		err = row.Scan(&found.operation, &found.target, &found.deployment)

		return found, err
	}

	passed := []uuid.UUID{}

	var refusal error

	for range claimTries {
		openings, err := collectRows(ctx, handler.pool, scan, "find operation", find, caller.id, passed)

		if err != nil {
			return nil, err
		}

		if len(openings) == 0 {
			break
		}

		held, err := handler.takeOpening(ctx, caller, openings[0])

		if held != nil {
			return held, nil
		}

		if err == nil {
			continue
		}

		if !errors.Is(err, errGate) {
			return nil, err
		}

		refusal = err
		passed = append(passed, openings[0].operation)
	}

	return nil, refusal
}

// takeOpening leases the operation, or returns nil when somebody else took it or its deployment may not continue.
func (handler *Handler) takeOpening(ctx context.Context, caller agentIdentity, found opening) (*lease, error) {
	const lock = `
		SELECT o.id FROM operations o JOIN agents a ON a.id = o.agent_id
		JOIN instances i ON i.id = o.instance_id
		WHERE o.id = $1 AND o.state = 'queued' AND a.revoked_at IS NULL
			AND (o.detached OR (i.agent_id = o.agent_id AND i.placement = o.placement))
			AND ` + firstInLine + ` AND ` + sustainable + `
		FOR UPDATE OF o SKIP LOCKED`

	const take = `
		UPDATE operations o SET state = 'leased', attempt = o.attempt + 1, lease_expires_at = $2,
			started_at = coalesce(o.started_at, $3)
		FROM instances i WHERE o.id = $1 AND i.id = o.instance_id
		RETURNING o.id::text, o.attempt, o.kind, i.id::text, o.placement, i.name, i.ordinal, coalesce(i.server_uuid::text, ''),
			i.provider, o.running,
			o.release_id, o.release_digest, o.takeover, o.erase, o.restore, o.import, o.quiesce, o.hook_selection,
			coalesce((SELECT d.change_hooks FROM deployments d WHERE d.id = o.deployment_id), ''), ` + liveOperation

	const record = `
		INSERT INTO operation_attempts (workspace_id, operation_id, attempt, agent_id, started_at)
		VALUES ($1, $2, $3, $4, $5)`

	var held *lease

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if _, err := lockTarget(ctx, tx, found.target, false); err != nil {
			return err
		}

		locked, err := collectRows(ctx, tx, pgx.RowTo[uuid.UUID], "lock operation", lock, found.operation)

		if err != nil || len(locked) == 0 {
			return err
		}

		var kind string
		var instance uuid.UUID
		var origin *uuid.UUID

		if err := tx.QueryRow(
			ctx, "SELECT kind, instance_id, (takeover ->> 'instanceId')::uuid FROM operations WHERE id = $1", found.operation,
		).Scan(&kind, &instance, &origin); err != nil {
			return fmt.Errorf("read operation kind: %w", err)
		}

		if kind != string(protocol.KindStop) && kind != string(protocol.KindRemove) &&
			kind != string(protocol.KindErase) && kind != string(protocol.KindImport) {
			now, err := handler.clock(ctx, tx)
			if err != nil {
				return err
			}

			held, err := heldAt(ctx, tx, caller.workspace, instance, now)
			if err != nil {
				return err
			}

			// A takeover also moves data away from another instance.
			if !held && origin != nil {
				held, err = heldAt(ctx, tx, caller.workspace, *origin, now)

				if err != nil {
					return err
				}
			}

			if held {
				ended := outcome{
					status: protocol.StatusCancelled, code: "instance_held", message: holdMessage,
				}
				if err := concludeOperation(ctx, tx, found.operation, ended, now); err != nil {
					return err
				}
				return nil
			}
		}

		if found.deployment != nil {
			allowed, err := handler.recheckDeployment(ctx, tx, caller, found)

			if err != nil || !allowed {
				return err
			}
		}

		now, err := handler.clock(ctx, tx)

		if err != nil {
			return err
		}

		taken := &lease{}
		message := &taken.message

		err = tx.QueryRow(ctx, take, found.operation, now.Add(protocol.LeaseDuration), now).Scan(
			&message.ID,
			&message.Attempt,
			&message.Kind,
			&message.InstanceID,
			&message.Placement,
			&message.Name,
			&message.Ordinal,
			&message.ServerUUID,
			&message.Provider,
			&message.Running,
			&taken.release,
			&taken.digest,
			&message.Takeover,
			&message.Erase,
			&message.Restore,
			&message.Import,
			&message.Quiesce,
			&message.Selection,
			&message.ChangeHooks,
			&message.Live,
		)

		if err != nil {
			return fmt.Errorf("lease operation: %w", err)
		}

		err = runStatement(
			ctx, tx, "record attempt", record, caller.workspace, found.operation, message.Attempt, caller.id, now,
		)

		if err != nil {
			return err
		}

		message.AgentID = caller.id.String()

		held = taken

		return announceOperation(ctx, tx, found.operation)
	})

	if err != nil {
		return nil, err
	}

	return held, nil
}

// grace delays recovery of expired leases until agents have had one full lease in which to reach this server.
type grace struct {
	mutex sync.Mutex

	since time.Time
}

// passed reports whether the server has been ready for long enough. The first call after a reset starts the wait.
func (grace *grace) passed(now time.Time) bool {
	grace.mutex.Lock()

	defer grace.mutex.Unlock()

	if grace.since.IsZero() {
		grace.since = now
	}

	return now.Sub(grace.since) >= protocol.LeaseDuration
}

func (grace *grace) reset() {
	grace.mutex.Lock()

	defer grace.mutex.Unlock()

	grace.since = time.Time{}
}

// ExpireLeases returns abandoned operations to their queues and fails those that have no attempts left. It does nothing
// until this server has reached the database for one full lease duration without a failure. Each server waits for
// itself, because a server that has been ready that long is one the agents could have renewed with.
func (handler *Handler) ExpireLeases(ctx context.Context) error {
	expired, err := handler.findExpired(ctx)

	if err != nil {
		handler.grace.reset()

		return err
	}

	for _, item := range expired {
		concluded, err := handler.expireLease(ctx, item.operation, item.target)

		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}

			slog.ErrorContext(
				ctx, "An expired lease could not be recovered.", "operation", item.operation, "error", err,
			)
		}

		if concluded {
			handler.settleTarget(ctx, item.target)
		}
	}

	return nil
}

func (handler *Handler) findExpired(ctx context.Context) ([]opening, error) {
	const statement = `
		SELECT o.id, t.id FROM operations o
		JOIN instances i ON i.id = o.instance_id
		JOIN targets t ON t.application_id = i.application_id AND t.environment_id = i.environment_id
		WHERE o.state = 'leased' AND o.lease_expires_at <= $1 ORDER BY o.lease_expires_at LIMIT $2`

	scan := func(row pgx.CollectableRow) (found opening, err error) {
		err = row.Scan(&found.operation, &found.target)

		return found, err
	}

	// A database that stops answering is an outage too, even if it never returns an error.
	limited, cancel := context.WithTimeout(ctx, sweepTimeout)

	defer cancel()

	now, err := handler.clock(limited, handler.pool)

	if err != nil {
		return nil, err
	}

	if !handler.grace.passed(now) {
		return nil, nil
	}

	return collectRows(limited, handler.pool, scan, "find expired leases", statement, now, expiryBatch)
}

// recheckDeployment asks the gate again before an agent begins. It reports false after returning the deployment to
// awaiting_approval.
func (handler *Handler) recheckDeployment(
	ctx context.Context,
	tx pgx.Tx,
	caller agentIdentity,
	found opening,
) (bool, error) {
	if handler.gate == nil {
		return true, nil
	}

	candidate, owner, state, err := loadCandidate(ctx, tx, caller.workspace, *found.deployment)

	if err != nil {
		return false, err
	}

	// The gate decides for Runtime. The agent that happened to ask has no part in it.
	system := access.Attach(ctx, access.System)
	ruling, err := handler.judgeCandidate(system, tx, candidate)

	if err != nil {
		return false, err
	}

	// An attempt that expired while the deployment was held must wait for the deployment to start again.
	if ruling.Decision == DecisionAllow && state != awaiting {
		return true, nil
	}

	now, err := handler.clock(system, tx)

	if err != nil {
		return false, err
	}

	if state != awaiting {
		ruling.Message = "The deployment had started and is held again. " + ruling.explain()
	}

	// The agent is part of the reason, because it may have been away for as long as the approval was missing.
	details := map[string]any{"agentId": caller.id, "operationId": found.operation}

	return false, suspendRollout(system, tx, owner, candidate, ruling, details, now)
}
