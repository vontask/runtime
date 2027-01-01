package fleet

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
)

// leftover is a target or an unfinished deployment of an application that is being archived.
type leftover struct {
	id uuid.UUID

	application uuid.UUID

	environment uuid.UUID

	// replicas is what a target wants. A deployment has none.
	replicas int

	// state is that of a deployment. A target has none.
	state string
}

// HoldTargets locks every target beneath a scope and reports whether any wants instances or still has one, and how many
// there are. The caller has locked the scopes, so that no target can be added or scaled up meanwhile.
func (handler *Handler) HoldTargets(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	scope uuid.UUID,
) (bool, int, error) {
	const lock = `
		SELECT t.replicas FROM targets t JOIN scopes s ON s.id = t.application_id
		WHERE t.workspace_id = $1 AND $2 = ANY (s.lineage) ORDER BY t.id FOR NO KEY UPDATE OF t`

	wanted, err := collectRows(ctx, tx, pgx.RowTo[int], "lock targets", lock, workspace, scope)

	if err != nil {
		return false, 0, err
	}

	remaining, err := CountRemaining(ctx, tx, workspace, scope)
	occupied := remaining > 0

	for _, replicas := range wanted {
		occupied = occupied || replicas > 0
	}

	return occupied, remaining, err
}

// CountRemaining counts the instances beneath a scope that have not been removed.
func CountRemaining(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	scope uuid.UUID,
) (int, error) {
	const statement = `
		SELECT count(*) FROM instances i JOIN scopes s ON s.id = i.application_id
		WHERE i.workspace_id = $1 AND $2 = ANY (s.lineage) AND i.removed_at IS NULL`

	var remaining int

	if err := source.QueryRow(ctx, statement, workspace, scope).Scan(&remaining); err != nil {
		return 0, fmt.Errorf("count remaining instances: %w", err)
	}

	return remaining, nil
}

// RetireTargets cancels every unfinished deployment beneath a scope and scales its targets to zero. The background loop
// then removes the instances as it does after any other scaling. The caller holds the targets through HoldTargets and
// has authorised the current principal.
func (handler *Handler) RetireTargets(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, scope uuid.UUID) error {
	const running = `
		SELECT t.id, t.application_id, t.environment_id, t.replicas, '' FROM targets t
		JOIN scopes s ON s.id = t.application_id
		WHERE t.workspace_id = $1 AND $2 = ANY (s.lineage) AND t.replicas > 0 ORDER BY t.id`

	const unfinished = `
		SELECT d.id, d.application_id, d.environment_id, 0, d.state FROM deployments d
		JOIN scopes s ON s.id = d.application_id
		WHERE d.workspace_id = $1 AND $2 = ANY (s.lineage) AND d.state IN ('awaiting_approval', 'pending', 'running')
			AND NOT d.cancelling
		ORDER BY d.id`

	const empty = `
		UPDATE targets t SET replicas = 0, updated_at = $3 FROM scopes s
		WHERE s.id = t.application_id AND t.workspace_id = $1 AND $2 = ANY (s.lineage) AND t.replicas > 0`

	now, err := handler.clock(ctx, tx)

	if err != nil {
		return err
	}

	deployments, err := collectRows(ctx, tx, scanLeftover, "read deployments", unfinished, workspace, scope)

	if err != nil {
		return err
	}

	for _, deployment := range deployments {
		if err := endDeployment(ctx, tx, deployment.id, deployment.state, now); err != nil {
			return err
		}

		if err := deployment.record(ctx, tx, workspace, "deployment.cancelled", "deployment", nil); err != nil {
			return err
		}
	}

	targets, err := collectRows(ctx, tx, scanLeftover, "read targets", running, workspace, scope)

	if err != nil {
		return err
	}

	if err := runStatement(ctx, tx, "scale targets", empty, workspace, scope, now); err != nil {
		return err
	}

	for _, target := range targets {
		details := map[string]any{"replicas": 0, "previousReplicas": target.replicas}

		if err := target.record(ctx, tx, workspace, "target.updated", "target", details); err != nil {
			return err
		}
	}

	return nil
}

func scanLeftover(row pgx.CollectableRow) (found leftover, err error) {
	err = row.Scan(&found.id, &found.application, &found.environment, &found.replicas, &found.state)

	return found, err
}

func (leftover leftover) record(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	action string,
	kind string,
	details map[string]any,
) error {
	return audit.Write(ctx, tx, audit.Record{
		Workspace:   workspace,
		Action:      action,
		Kind:        kind,
		Resource:    leftover.id,
		Scope:       leftover.application,
		Environment: &leftover.environment,
		Details:     details,
	})
}
