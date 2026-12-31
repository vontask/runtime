package loop

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/events"
)

// condition is a problem that somebody should look at. It stays one condition however often Loop runs into it.
type condition struct {
	id uuid.UUID

	target target

	code string

	path string

	// resource is the change it concerns, or the application.
	resource uuid.UUID
}

// presentConditions lists what is wrong now. A person's own decision is not a problem.
const presentConditions = `
	SELECT c.workspace_id, c.application_id, c.environment_id, coalesce(c.reason, c.state) AS code, c.path,
		(min(c.id::text))::uuid AS resource
	FROM loop_changes c
	WHERE c.current AND (
		(c.state IN ('held', 'conflict', 'suppressed') AND c.reason <> 'suspended')
		OR (c.state = 'rejected' AND c.reason = 'proposal_rejected' AND c.ruling IS NULL)
	)
	GROUP BY 1, 2, 3, 4, 5
	UNION ALL
	SELECT c.workspace_id, c.application_id, c.environment_id, 'escalated', c.path, (min(c.id::text))::uuid
	FROM loop_changes c
	WHERE c.current AND c.action = 'escalate'
		AND c.state IN ('observed', 'pending', 'held', 'conflict', 'proposed', 'withheld', 'suppressed')
	GROUP BY 1, 2, 3, 5
	UNION ALL
	SELECT t.workspace_id, t.application_id, t.environment_id, 'suspended', '', t.application_id
	FROM loop_targets t WHERE t.suspended_at IS NOT NULL
	UNION ALL
	SELECT t.workspace_id, t.application_id, t.environment_id, 'reconciliation_failed', '', t.application_id
	FROM loop_targets t WHERE t.attempts > 0`

// ReviewConditions raises attention once for each condition that has lasted, and records when one that was raised ends.
// Only one server does so at a time.
func (handler *Handler) ReviewConditions(ctx context.Context) error {
	const lock = "SELECT pg_try_advisory_xact_lock(hashtextextended('runtime_loop_conditions', 0))"

	const begin = `
		INSERT INTO loop_conditions (id, workspace_id, application_id, environment_id, code, path, resource_id)
		SELECT gen_random_uuid(), p.workspace_id, p.application_id, p.environment_id, p.code, p.path, p.resource
		FROM (` + presentConditions + `) p
		ON CONFLICT (application_id, environment_id, code, path) DO NOTHING`

	const lasting = `
		UPDATE loop_conditions SET raised_at = now()
		WHERE raised_at IS NULL AND since <= now() - interval '5 minutes'
		RETURNING id, workspace_id, application_id, environment_id, code, path, resource_id`

	const end = `
		DELETE FROM loop_conditions k WHERE NOT EXISTS (
			SELECT 1 FROM (` + presentConditions + `) p
			WHERE p.application_id = k.application_id AND p.environment_id = k.environment_id AND p.code = k.code
				AND p.path = k.path
		) RETURNING k.id, k.workspace_id, k.application_id, k.environment_id, k.code, k.path, k.resource_id,
			k.raised_at IS NOT NULL`

	ctx = access.Attach(ctx, principal)

	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		var locked bool

		if err := tx.QueryRow(ctx, lock).Scan(&locked); err != nil || !locked {
			return errors.Join(err)
		}

		if _, err := tx.Exec(ctx, begin); err != nil {
			return fmt.Errorf("record Loop conditions: %w", err)
		}

		ended, err := listConditions(ctx, tx, end, true)

		if err != nil {
			return err
		}

		for _, condition := range ended {
			if err := announceCondition(ctx, tx, condition, "recovered", "attention.resolved"); err != nil {
				return err
			}
		}

		raised, err := listConditions(ctx, tx, lasting, false)

		if err != nil {
			return err
		}

		for _, condition := range raised {
			if err := announceCondition(ctx, tx, condition, "alarmed", "attention.raised"); err != nil {
				return err
			}
		}

		return nil
	})
}

// listConditions returns the changed rows. With a last column, it leaves out the ones where that is false.
func listConditions(ctx context.Context, tx pgx.Tx, statement string, filtered bool) ([]condition, error) {
	rows, err := tx.Query(ctx, statement)

	if err != nil {
		return nil, fmt.Errorf("review Loop conditions: %w", err)
	}

	defer rows.Close()

	found := []condition{}

	for rows.Next() {
		var item condition

		wanted := true

		columns := []any{
			&item.id, &item.target.workspace, &item.target.application, &item.target.environment, &item.code,
			&item.path, &item.resource,
		}

		if filtered {
			columns = append(columns, &wanted)
		}

		if err := rows.Scan(columns...); err != nil {
			return nil, fmt.Errorf("review Loop conditions: %w", err)
		}

		if wanted {
			found = append(found, item)
		}
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("review Loop conditions: %w", err)
	}

	return found, nil
}

func announceCondition(ctx context.Context, tx pgx.Tx, condition condition, state string, notice string) error {
	target := condition.target

	if err := recordTarget(ctx, tx, target, state, condition.code, condition.path, uuid.Nil); err != nil {
		return err
	}

	return events.Append(ctx, tx, events.Event{
		Workspace:   target.workspace,
		Type:        notice,
		Resource:    condition.resource,
		Scope:       target.application,
		Environment: &target.environment,
	})
}
