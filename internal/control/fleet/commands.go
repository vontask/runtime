package fleet

import (
	"context"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/idempotency"
	"github.com/vontask/runtime/internal/protocol"
)

// subject is what decides whether an instance can take a command.
type subject struct {
	target uuid.UUID

	application uuid.UUID

	environment uuid.UUID

	agent *uuid.UUID

	release *uuid.UUID

	running bool

	removed bool

	severed bool

	capabilities []string

	// abilities are those of the agent itself, whichever provider holds the instance.
	abilities []string
}

// queueCommand records the wanted running state and queues the command behind any deployment.
func (handler *Handler) queueCommand(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	instance uuid.UUID,
	action generated.InstanceCommandAction,
	chosen *generated.HookSelection,
	key *string,
) (generated.Operation, error) {
	// A queued restart that belongs to a deployment is that deployment's to end.
	const supersede = `
		SELECT id FROM operations
		WHERE instance_id = $1 AND state = 'queued' AND kind = ANY ($2) AND deployment_id IS NULL`

	const desire = "UPDATE instances SET desired_running = $2 WHERE id = $1"

	// A deployment or an installation that has not begun should finish in the state that is now wanted.
	const redirect = `
		UPDATE operations SET running = $2
		WHERE instance_id = $1 AND state = 'queued' AND kind IN ('deploy', 'reinstall')`

	selection, err := CheckSelection(action, chosen)

	if err != nil {
		return generated.Operation{}, err
	}

	found, err := findSubject(ctx, tx, workspace, instance)

	if err != nil {
		return generated.Operation{}, err
	}

	request := access.Request{
		Workspace:   workspace,
		Permission:  access.InstanceControl,
		Scope:       found.application,
		Environment: &found.environment,
		Instance:    instance,
	}

	if err := requireResource(ctx, tx, request, "instance"); err != nil {
		return generated.Operation{}, err
	}

	id, err := uuid.NewV7()

	if err != nil {
		return generated.Operation{}, fmt.Errorf("create operation ID: %w", err)
	}

	id, created, err := idempotency.Reserve(ctx, tx, idempotency.Claim{
		Workspace: workspace,
		Action:    "instance.command",
		Key:       key,
		Body:      map[string]any{"instance": instance, "action": action, "hooks": selection},
		Resource:  id,
	})

	if err != nil {
		return generated.Operation{}, err
	}

	if !created {
		return readOperation(ctx, tx, workspace, id)
	}

	if _, err := lockTarget(ctx, tx, found.target, false); err != nil {
		return generated.Operation{}, err
	}

	// The instance may have changed before the lock was taken.
	found, err = findSubject(ctx, tx, workspace, instance)

	if err != nil {
		return generated.Operation{}, err
	}

	if err := checkCommand(found); err != nil {
		return generated.Operation{}, err
	}

	reinstalls := action == generated.InstanceCommandActionReinstall
	hooks := action == generated.InstanceCommandActionRunHooks

	if hooks && !slices.Contains(found.abilities, string(protocol.CapabilityChangeHooks)) {
		return generated.Operation{}, fault.Unprocessable(
			"hooks_unsupported", "The instance's agent is too old to run change hooks. Update it.",
		)
	}

	moving, err := movingMigration(ctx, tx, instance)

	if err != nil {
		return generated.Operation{}, err
	}

	now, err := handler.clock(ctx, tx)

	if err != nil {
		return generated.Operation{}, err
	}

	if moving {
		return generated.Operation{}, fault.Conflict(
			"instance_moving", "The instance is moving between machines. Try again after the move.",
		)
	}

	if action != generated.InstanceCommandActionStop {
		if err := checkImport(ctx, tx, instance); err != nil {
			return generated.Operation{}, err
		}

		held, err := heldAt(ctx, tx, workspace, instance, now)
		if err != nil {
			return generated.Operation{}, err
		}
		if held {
			return generated.Operation{}, fault.Conflict("instance_held", holdMessage)
		}
	}

	if reinstalls {
		if err := handler.checkInstallation(ctx, tx, workspace, found); err != nil {
			return generated.Operation{}, err
		}
	}

	// An installation changes files and the other commands only the running state, so neither replaces the other.
	replaced := []string{string(protocol.KindStart), string(protocol.KindStop), string(protocol.KindRestart)}

	switch {
	case reinstalls:
		replaced = []string{string(protocol.KindReinstall)}
	case hooks:
		// Two commands may select different hooks, so neither replaces the other.
		replaced = []string{}
	}

	queued, err := collectRows(ctx, tx, pgx.RowTo[uuid.UUID], "find queued commands", supersede, instance, replaced)

	if err != nil {
		return generated.Operation{}, err
	}

	stopped := outcome{
		status: protocol.StatusCancelled, code: "superseded", message: "A later command replaced this one.",
	}

	if err := cancelOperations(ctx, tx, queued, false, stopped, now); err != nil {
		return generated.Operation{}, err
	}

	running := found.running

	if !reinstalls && !hooks {
		running = action != generated.InstanceCommandActionStop

		if err := runStatement(ctx, tx, "update desired state", desire, instance, running); err != nil {
			return generated.Operation{}, err
		}

		if err := runStatement(ctx, tx, "update queued operations", redirect, instance, running); err != nil {
			return generated.Operation{}, err
		}
	}

	author := access.Current(ctx)

	err = runStatement(
		ctx, tx, "queue command", insertOperation, id, workspace, instance, *found.agent, nil, nil, string(action),
		running, author.Kind, author.Identifier(), author.Name, now,
	)

	if err != nil {
		return generated.Operation{}, err
	}

	if hooks {
		err := runStatement(
			ctx, tx, "store hook selection", "UPDATE operations SET hook_selection = $2 WHERE id = $1", id, selection,
		)

		if err != nil {
			return generated.Operation{}, err
		}
	}

	if err := notifyWaiter(ctx, tx, *found.agent); err != nil {
		return generated.Operation{}, err
	}

	err = audit.Write(ctx, tx, audit.Record{
		Workspace:   workspace,
		Action:      "instance.commanded",
		Kind:        "instance",
		Resource:    instance,
		Scope:       found.application,
		Environment: &found.environment,
		Details:     map[string]any{"action": action, "operationId": id, "hooks": selection},
	})

	if err != nil {
		return generated.Operation{}, err
	}

	return readOperation(ctx, tx, workspace, id)
}

// movingMigration reports whether a relocation is between stopping the source and switching machines, or a clone still
// waits for its copied files. Anything that ran for such a clone would fill the directory the files are placed in.
func movingMigration(ctx context.Context, source database.Source, instance uuid.UUID) (bool, error) {
	const statement = `
		SELECT EXISTS (SELECT 1 FROM instance_migrations
				WHERE instance_id = $1 AND kind = 'relocate' AND state IN ('stopping', 'settling', 'switching'))
			OR EXISTS (SELECT 1 FROM instance_migrations
				WHERE target_instance_id = $1 AND kind = 'clone' AND state IN ('reserving', 'copying'))`

	var moving bool

	if err := source.QueryRow(ctx, statement, instance).Scan(&moving); err != nil {
		return false, fmt.Errorf("read moving migration: %w", err)
	}

	return moving, nil
}

// CheckMoving refuses an action while an instance is between machines, its files are still being copied to it, or an
// import into it is unfinished.
func CheckMoving(ctx context.Context, source database.Source, instance uuid.UUID) error {
	moving, err := movingMigration(ctx, source, instance)

	if err != nil {
		return err
	}

	if moving {
		return fault.Conflict("instance_moving", "The instance is moving between machines. Try again after the move.")
	}

	return checkImport(ctx, source, instance)
}

func checkCommand(found subject) error {
	offered := provider{Capabilities: found.capabilities}

	switch {
	case found.removed:
		return fault.Conflict("instance_removing", "The instance is being removed.")
	case found.agent == nil:
		return fault.Conflict("instance_pending", "The instance has not been placed on a machine yet.")
	case found.severed:
		return fault.Conflict("agent_revoked", "The machine's agent was revoked, so nothing can reach the instance.")
	case !offered.offers(protocol.CapabilityLifecycle):
		return fault.Unprocessable("provider_unsupported", "What the instance runs with cannot start or stop applications.")
	case found.release == nil:
		return fault.Conflict("not_deployed", "Deploy a release to the instance first.")
	default:
		return nil
	}
}

// checkInstallation refuses a new installation of a release that has none.
func (handler *Handler) checkInstallation(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, found subject) error {
	manifest, _, err := handler.loader(ctx, tx, workspace, *found.release)

	if err != nil {
		return fmt.Errorf("load release: %w", err)
	}

	if manifest.Workload.Install == nil {
		return fault.Conflict("nothing_to_install", "The instance's release has no installation procedure.")
	}

	if !(provider{Capabilities: found.capabilities}).offers(protocol.CapabilityProcedures) {
		return fault.Unprocessable("provider_unsupported", "What the instance runs with cannot run procedures.")
	}

	return nil
}

func findSubject(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	instance uuid.UUID,
) (subject, error) {
	const statement = `
		SELECT t.id, i.application_id, i.environment_id, i.agent_id, i.desired_release_id, i.desired_running,
			i.desired_removed, a.revoked_at IS NOT NULL, coalesce(p.capabilities, '{}'),
			coalesce(a.capabilities, '{}')
		FROM instances i
		JOIN targets t ON t.application_id = i.application_id AND t.environment_id = i.environment_id
		LEFT JOIN agents a ON a.id = i.agent_id
		LEFT JOIN agent_providers p ON p.agent_id = i.agent_id AND p.name = i.provider
		WHERE i.workspace_id = $1 AND i.id = $2`

	scan := func(row pgx.CollectableRow) (found subject, err error) {
		err = row.Scan(
			&found.target,
			&found.application,
			&found.environment,
			&found.agent,
			&found.release,
			&found.running,
			&found.removed,
			&found.severed,
			&found.capabilities,
			&found.abilities,
		)

		return found, err
	}

	return collectOne(ctx, source, scan, "instance", statement, workspace, instance)
}
