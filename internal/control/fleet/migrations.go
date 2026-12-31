package fleet

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/idempotency"
	"github.com/vontask/runtime/internal/control/quotas"
	"github.com/vontask/runtime/internal/protocol"
)

const (
	migrationColumns = `
		m.id, m.workspace_id, m.kind, m.state, m.instance_id, m.target_instance_id, m.source_agent_id,
		m.source_placement, m.target_agent_id, m.release_id, m.transfer_id, m.final_transfer_id,
		m.stop_operation_id, m.deploy_operation_id, m.source_running, m.target_running, m.cancelling, m.code,
		m.message, m.author_kind, m.author_id, m.author_name, m.created_at, m.updated_at, m.switched_at,
		m.accepted_at, m.finished_at, m.source_scope_id, m.source_environment_id, m.settle_deadline,
		m.list_digest, m.entries, m.bytes`

	openMigration = `('reserving', 'stopping', 'copying', 'switching', 'settling', 'starting', 'started')`

	settlingDefault = 30 * time.Minute

	terminalMigration = `('accepted', 'failed', 'cancelled')`

	// A detached erasure names the placement of the moved data that it deletes.
	insertMovedErasure = `
		INSERT INTO operations (id, workspace_id, instance_id, agent_id, kind, running, author_kind, author_id,
			author_name, created_at, placement, detached, erase)
		VALUES ($1, $2, $3, $4, 'erase', false, $5, $6, $7, $8::timestamptz, $9::bigint, true,
			jsonb_build_object('placement', $9::bigint))`
)

// migration carries the generated record and the scope it belongs to.
type migration struct {
	generated.InstanceMigration

	scope uuid.UUID

	environment uuid.UUID
}

func scanMigration(row pgx.CollectableRow) (migration, error) {
	var found migration
	author := &found.Author

	err := row.Scan(
		&found.ID, &found.WorkspaceID, &found.Kind, &found.State, &found.InstanceID, &found.TargetInstanceID,
		&found.SourceAgentID, &found.SourcePlacement, &found.TargetAgentID, &found.ReleaseID, &found.TransferID,
		&found.FinalTransferID, &found.StopOperationID, &found.DeployOperationID, &found.SourceRunning,
		&found.TargetRunning, &found.Cancelling, &found.Code, &found.Message, &author.Kind, &author.ID, &author.Name,
		&found.CreatedAt, &found.UpdatedAt, &found.SwitchedAt, &found.AcceptedAt, &found.FinishedAt, &found.scope,
		&found.environment, &found.SettleDeadline, &found.ListDigest, &found.Entries, &found.Bytes,
	)

	return found, err
}

func readMigration(ctx context.Context, source database.Source, workspace, id uuid.UUID, lock bool) (migration, error) {
	statement := "SELECT " + migrationColumns + " FROM instance_migrations m WHERE m.workspace_id = $1 AND m.id = $2"

	if lock {
		statement += " FOR UPDATE OF m"
	}

	return collectOne(ctx, source, scanMigration, "migration", statement, workspace, id)
}

func (handler *Handler) ListInstanceMigrations(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	params generated.ListInstanceMigrationsParams,
) {
	statement := "SELECT " + migrationColumns + `
		FROM instance_migrations m JOIN instances i ON i.id = m.instance_id
		WHERE m.workspace_id = $1 AND ($2::uuid IS NULL OR m.id < $2)
			AND ($3::uuid IS NULL OR m.instance_id = $3 OR m.target_instance_id = $3)
			AND ($4::text IS NULL OR m.kind = $4) AND ($5::text IS NULL OR m.state = $5)
			AND ` + access.Clause("i.application_id", "i.environment_id", 6) + `
		ORDER BY m.id DESC LIMIT $8`

	ctx := r.Context()

	if err := access.Anywhere(ctx, handler.pool, workspaceID, access.InstanceRead); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	before, err := httpapi.Position[uuid.UUID](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit(params.Limit)
	principal := access.Current(ctx).ID
	roles := access.Roles(access.InstanceRead)

	items, err := collectRows(
		ctx, handler.pool, scanMigration, "list migrations", statement, workspaceID, before, params.InstanceID,
		params.Kind, params.State, principal, roles, limit+1,
	)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	listed := make([]generated.InstanceMigration, len(items))

	for index, item := range items {
		listed[index] = item.InstanceMigration
	}

	paged, next, err := httpapi.Paginate(listed, limit, func(item generated.InstanceMigration) uuid.UUID {
		return item.ID
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.InstanceMigrationPage{Items: paged, NextCursor: next})
}

func (handler *Handler) GetInstanceMigration(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	migrationID generated.MigrationPath,
) {
	ctx := r.Context()
	found, err := readMigration(ctx, handler.pool, workspaceID, migrationID, false)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if err := handler.authoriseMigration(ctx, handler.pool, found, access.InstanceRead); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, found.InstanceMigration)
}

func (handler *Handler) authoriseMigration(
	ctx context.Context,
	source database.Source,
	found migration,
	permission access.Permission,
) error {
	request := access.Request{
		Workspace: found.WorkspaceID, Permission: permission, Scope: found.scope, Environment: &found.environment,
	}

	return requireResource(ctx, source, request, "instance")
}

func (handler *Handler) CreateInstanceMigration(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	params generated.CreateInstanceMigrationParams,
) {
	var body generated.InstanceMigrationCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	ctx := r.Context()
	var created generated.InstanceMigration

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		found, err := findSubject(ctx, tx, workspaceID, body.InstanceID)

		if err != nil {
			return err
		}

		for _, permission := range []access.Permission{access.InstanceControl, access.FileWrite} {
			request := access.Request{
				Workspace: workspaceID, Permission: permission, Scope: found.application, Environment: &found.environment,
			}

			if err := requireResource(ctx, tx, request, "instance"); err != nil {
				return err
			}
		}

		if found.removed {
			return fault.Missing("instance")
		}

		if found.agent == nil || found.severed {
			return fault.Conflict("instance_unplaced", "The instance is not placed on a reachable agent.")
		}

		if _, err := lockTarget(ctx, tx, found.target, false); err != nil {
			return err
		}

		var migrating bool

		if err := tx.QueryRow(ctx, `
			SELECT EXISTS (SELECT 1 FROM instance_migrations
				WHERE instance_id = $1 AND state NOT IN ('accepted', 'failed', 'cancelled'))`,
			body.InstanceID,
		).Scan(&migrating); err != nil {
			return fmt.Errorf("read active migration: %w", err)
		}

		if migrating {
			return fault.Conflict("migration_active", "The instance already has an unfinished migration.")
		}

		var open bool

		if err := tx.QueryRow(ctx, `
			SELECT EXISTS (SELECT 1 FROM operations WHERE instance_id = $1 AND state IN ('queued', 'leased'))`,
			body.InstanceID,
		).Scan(&open); err != nil {
			return fmt.Errorf("read open operations: %w", err)
		}

		if open {
			return fault.Conflict("instance_busy", "The instance has an unfinished operation. Let it finish first.")
		}

		sourceAgent := *found.agent
		targetAgent := body.TargetAgentID

		if body.Kind == generated.Relocate && targetAgent == sourceAgent {
			return fault.Invalid("A relocation needs a destination agent that differs from the source.")
		}

		able, err := transfersAble(ctx, tx, workspaceID, targetAgent)

		if err != nil {
			return err
		}

		if !able {
			return fault.Conflict("agent_cannot_transfer", "The destination agent cannot take part in transfers.")
		}

		var sourcePlacement int64
		var provider string
		var memory, cpu int64
		var sourceName string

		if err := tx.QueryRow(ctx, `
			SELECT placement, provider, reserved_memory_bytes, reserved_cpu_millis, name FROM instances
			WHERE workspace_id = $1 AND id = $2`,
			workspaceID, body.InstanceID,
		).Scan(&sourcePlacement, &provider, &memory, &cpu, &sourceName); err != nil {
			return fmt.Errorf("read instance: %w", err)
		}

		releaseID := found.release

		if body.ReleaseID != nil {
			releaseID = body.ReleaseID
		}

		if releaseID == nil {
			return fault.Conflict("instance_not_deployed", "The instance has no release yet. Deploy it first.")
		}

		id, err := uuid.NewV7()

		if err != nil {
			return fmt.Errorf("create migration ID: %w", err)
		}

		id, createdNew, err := idempotency.Reserve(ctx, tx, idempotency.Claim{
			Workspace: workspaceID, Action: "instance.migration", Key: params.IdempotencyKey,
			Body: map[string]any{
				"kind": body.Kind, "instance": body.InstanceID, "agent": targetAgent, "name": body.Name,
				"release": body.ReleaseID, "running": body.TargetRunning,
			},
			Resource: id,
		})

		if err != nil {
			return err
		}

		if !createdNew {
			existing, err := readMigration(ctx, tx, workspaceID, id, false)

			if err == nil {
				created = existing.InstanceMigration
			}

			return err
		}

		now, err := handler.clock(ctx, tx)

		if err != nil {
			return err
		}

		targetInstance := body.InstanceID
		targetRunning := found.running

		if body.Kind == generated.Clone {
			targetInstance, err = uuid.NewV7()

			if err != nil {
				return fmt.Errorf("create clone instance ID: %w", err)
			}

			name := sourceName + "-clone"

			if body.Name != nil {
				name = *body.Name
			}

			if name == "" || len(name) > 255 {
				return fault.Invalid("The clone name must have between 1 and 255 bytes.")
			}

			if body.TargetRunning != nil {
				targetRunning = *body.TargetRunning
			}

			var ordinal int

			if err := tx.QueryRow(ctx, `
				SELECT coalesce(max(ordinal), -1) + 1 FROM instances
				WHERE application_id = $1 AND environment_id = $2`,
				found.application, found.environment,
			).Scan(&ordinal); err != nil {
				return fmt.Errorf("choose clone ordinal: %w", err)
			}

			author := access.Current(ctx)
			if err := quotas.Check(ctx, tx, quotas.Request{
				Workspace: workspaceID, Resource: quotas.ResourceInstances, Scope: found.application, Amount: 1,
			}); err != nil {
				return err
			}

			if _, err := tx.Exec(ctx,
				`UPDATE targets SET replicas = replicas + 1, replicas_author_kind = $2, replicas_author_id = $3
				WHERE id = $1`, found.target, author.Kind, author.Identifier(),
			); err != nil {
				return fmt.Errorf("make room for clone: %w", err)
			}

			_, err = tx.Exec(ctx, `
				INSERT INTO instances (id, workspace_id, application_id, environment_id, ordinal, name, provider,
					agent_id, placement, desired_running, desired_release_id, reserved_memory_bytes,
					reserved_cpu_millis, created_at)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 1, false, $9, $10, $11, $12)`,
				targetInstance, workspaceID, found.application, found.environment, ordinal, name, provider,
				targetAgent, *releaseID, memory, cpu, now,
			)

			if err != nil {
				return fmt.Errorf("create clone instance: %w", err)
			}
		}

		author := access.Current(ctx)

		_, err = tx.Exec(ctx, `
			INSERT INTO instance_migrations (id, workspace_id, kind, state, instance_id, target_instance_id,
				source_agent_id, source_placement, target_agent_id, source_scope_id, source_environment_id,
				release_id, source_running, target_running, author_kind, author_id, author_name, created_at,
				updated_at)
			VALUES ($1, $2, $3, 'reserving', $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $17)`,
			id, workspaceID, body.Kind, body.InstanceID, targetInstance, sourceAgent, sourcePlacement, targetAgent,
			found.application, found.environment, *releaseID, found.running, targetRunning, author.Kind,
			nullableID(author.ID), author.Name, now,
		)

		if err != nil {
			if isUniqueViolation(err) {
				return fault.Conflict("migration_active", "The instance already has an unfinished migration.")
			}

			return fmt.Errorf("create migration: %w", err)
		}

		record := audit.Record{
			Workspace: workspaceID, Action: "instance.migration_requested", Kind: "instance", Resource: id,
			Scope: found.application, Environment: &found.environment,
			Details: map[string]any{
				"kind": body.Kind, "instanceId": body.InstanceID, "targetInstanceId": targetInstance,
				"sourceAgentId": sourceAgent, "targetAgentId": targetAgent, "releaseId": *releaseID,
			},
		}

		if err := audit.Write(ctx, tx, record); err != nil {
			return err
		}

		stored, err := readMigration(ctx, tx, workspaceID, id, false)

		if err != nil {
			return err
		}

		created = stored.InstanceMigration

		return nil
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	_ = handler.AdvanceMigrations(ctx)

	if current, err := readMigration(ctx, handler.pool, workspaceID, created.ID, false); err == nil {
		created = current.InstanceMigration
	}

	httpapi.Respond(w, r, http.StatusCreated, created)
}

func nullableID(id uuid.UUID) *uuid.UUID {
	if id == uuid.Nil {
		return nil
	}

	return &id
}

func migrationAuthor(found migration) access.Principal {
	var id uuid.UUID

	if found.Author.ID != nil {
		id = *found.Author.ID
	}

	return access.Principal{Kind: string(found.Author.Kind), ID: id, Name: found.Author.Name}
}

func isUniqueViolation(err error) bool {
	var failure interface{ SQLState() string }

	return errors.As(err, &failure) && failure.SQLState() == "23505"
}

func transfersAble(ctx context.Context, source database.Source, workspace, agent uuid.UUID) (bool, error) {
	const statement = `
		SELECT EXISTS (SELECT 1 FROM agents
			WHERE workspace_id = $1 AND id = $2 AND revoked_at IS NULL AND $3 = ANY (capabilities))`

	var able bool

	if err := source.QueryRow(ctx, statement, workspace, agent, protocol.CapabilityTransfers).Scan(&able); err != nil {
		return false, fmt.Errorf("read agent: %w", err)
	}

	return able, nil
}

func (handler *Handler) CancelInstanceMigration(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	migrationID generated.MigrationPath,
) {
	ctx := r.Context()
	var result migration

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		found, err := readMigration(ctx, tx, workspaceID, migrationID, true)

		if err != nil {
			return err
		}

		if err := handler.authoriseMigration(ctx, tx, found, access.InstanceControl); err != nil {
			return err
		}

		if found.State == generated.InstanceMigrationStateCancelled {
			result = found

			return nil
		}

		if found.State == generated.InstanceMigrationStateAccepted || found.SwitchedAt != nil {
			return fault.Conflict("migration_switched", "The instance has already switched machines.")
		}

		now, err := handler.clock(ctx, tx)

		if err != nil {
			return err
		}

		if handler.transfers != nil {
			for _, transfer := range []*uuid.UUID{found.TransferID, found.FinalTransferID} {
				if transfer == nil {
					continue
				}

				if err := handler.transfers.CancelTree(ctx, workspaceID, *transfer, "migration_cancelled"); err != nil {
					return err
				}
			}
		}

		var pending []uuid.UUID

		if found.StopOperationID != nil {
			pending = append(pending, *found.StopOperationID)
		}

		if err := cancelOperations(ctx, tx, pending, true, outcome{
			status: protocol.StatusCancelled, code: "cancelled", message: "The migration was cancelled.",
		}, now); err != nil {
			return err
		}

		if found.Kind == generated.Relocate {
			if found.StopOperationID != nil && found.SourceRunning {
				if _, err := tx.Exec(ctx,
					"UPDATE instances SET desired_running = true WHERE id = $1 AND agent_id = $2 AND placement = $3",
					found.InstanceID, found.SourceAgentID, found.SourcePlacement,
				); err != nil {
					return fmt.Errorf("restore source: %w", err)
				}

				if err := handler.queueCommandAt(ctx, tx, found, found.InstanceID, found.SourceAgentID,
					protocol.KindStart, true, now); err != nil {
					return err
				}
			} else if found.StopOperationID != nil {
				if err := handler.queueCommandAt(ctx, tx, found, found.InstanceID, found.SourceAgentID,
					protocol.KindStop, false, now); err != nil {
					return err
				}
			}
		} else {
			_, err = tx.Exec(ctx, `
				UPDATE instances SET desired_removed = true, removed_at = $2 WHERE id = $1 AND removed_at IS NULL`,
				found.TargetInstanceID, now)

			if err != nil {
				return fmt.Errorf("discard clone: %w", err)
			}

			if _, err := tx.Exec(ctx, "UPDATE targets SET replicas = greatest(replicas - 1, 0) WHERE id = $1",
				found.targetFor(ctx, tx)); err != nil {
				return fmt.Errorf("release clone replica: %w", err)
			}
		}

		_, err = tx.Exec(ctx, `
			UPDATE instance_migrations SET state = 'cancelled', cancelling = true, code = 'cancelled',
				message = 'The migration was cancelled.', finished_at = $2, updated_at = $2
			WHERE workspace_id = $1 AND id = $3`, workspaceID, now, migrationID)

		if err != nil {
			return fmt.Errorf("cancel migration: %w", err)
		}

		record := audit.Record{
			Workspace: workspaceID, Action: "instance.migration_cancelled", Kind: "instance", Resource: migrationID,
			Scope: found.scope, Environment: &found.environment,
			Details: map[string]any{"kind": found.Kind, "instanceId": found.InstanceID},
		}

		if err := audit.Write(ctx, tx, record); err != nil {
			return err
		}

		stored, err := readMigration(ctx, tx, workspaceID, migrationID, false)

		if err == nil {
			result = stored
		}

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, result.InstanceMigration)
}

// targetFor returns the target id of an instance inside a transaction.
func (found migration) targetFor(ctx context.Context, tx pgx.Tx) uuid.UUID {
	var id uuid.UUID

	_ = tx.QueryRow(ctx, `
		SELECT t.id FROM instances i JOIN targets t
			ON t.application_id = i.application_id AND t.environment_id = i.environment_id
		WHERE i.id = $1`, found.InstanceID).Scan(&id)

	return id
}

func (handler *Handler) AcceptInstanceMigration(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	migrationID generated.MigrationPath,
) {
	ctx := r.Context()
	var result migration

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		found, err := readMigration(ctx, tx, workspaceID, migrationID, true)

		if err != nil {
			return err
		}

		if err := handler.authoriseMigration(ctx, tx, found, access.InstanceControl); err != nil {
			return err
		}

		if found.Kind != generated.Relocate {
			return fault.Conflict("migration_not_accepted", "Only a relocation is accepted by a person.")
		}

		if found.State == generated.InstanceMigrationStateAccepted {
			result = found

			return nil
		}

		if found.State != generated.InstanceMigrationStateStarted {
			return fault.Conflict("migration_not_started", "The destination has not started yet.")
		}

		now, err := handler.clock(ctx, tx)

		if err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, `
			UPDATE instance_migrations SET state = 'accepted', accepted_at = $2, finished_at = $2, updated_at = $2
			WHERE workspace_id = $1 AND id = $3`, workspaceID, now, migrationID); err != nil {
			return fmt.Errorf("accept migration: %w", err)
		}

		if _, err := tx.Exec(ctx, `
			UPDATE moved_data SET accepted_at = $2 WHERE migration_id = $1 AND erased_at IS NULL`,
			migrationID, now); err != nil {
			return fmt.Errorf("accept moved data: %w", err)
		}

		record := audit.Record{
			Workspace: workspaceID, Action: "instance.move_accepted", Kind: "instance", Resource: migrationID,
			Scope: found.scope, Environment: &found.environment,
			Details: map[string]any{"instanceId": found.InstanceID, "targetAgentId": found.TargetAgentID},
		}

		if err := audit.Write(ctx, tx, record); err != nil {
			return err
		}

		stored, err := readMigration(ctx, tx, workspaceID, migrationID, false)

		if err == nil {
			result = stored
		}

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, result.InstanceMigration)
}

func (handler *Handler) queueCommandAt(
	ctx context.Context,
	tx pgx.Tx,
	found migration,
	instance uuid.UUID,
	agent uuid.UUID,
	kind protocol.Kind,
	running bool,
	now time.Time,
) error {
	id, err := uuid.NewV7()

	if err != nil {
		return fmt.Errorf("create operation ID: %w", err)
	}

	author := found.Author

	if err := runStatement(ctx, tx, "queue migration command", insertOperation, id, found.WorkspaceID, instance,
		agent, nil, nil, string(kind), running, string(author.Kind), author.ID, author.Name, now); err != nil {
		return err
	}

	if err := notifyWaiter(ctx, tx, agent); err != nil {
		return err
	}

	return nil
}

// AdvanceMigrations moves every open relocation and clone one step forward, and queues the deletions that the
// retention rule of each workspace has made due. Several servers may call it at once.
func (handler *Handler) AdvanceMigrations(ctx context.Context) error {
	const list = "SELECT m.workspace_id, m.id FROM instance_migrations m WHERE m.state IN " + openMigration +
		" ORDER BY m.created_at, m.id LIMIT 50"

	type entry struct {
		workspace uuid.UUID

		id uuid.UUID
	}

	rows, err := handler.pool.Query(ctx, list)

	if err != nil {
		return fmt.Errorf("list migrations: %w", err)
	}

	entries, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (entry, error) {
		var item entry
		err := row.Scan(&item.workspace, &item.id)

		return item, err
	})

	if err != nil {
		return fmt.Errorf("list migrations: %w", err)
	}

	var failures []error

	for _, item := range entries {
		if err := handler.advanceMigration(ctx, item.workspace, item.id); err != nil && ctx.Err() == nil {
			failures = append(failures, err)
		}
	}

	if err := handler.expireMovedData(ctx); err != nil {
		failures = append(failures, err)
	}

	return errors.Join(failures...)
}

func (handler *Handler) advanceMigration(ctx context.Context, workspace, id uuid.UUID) error {
	found, err := readMigration(ctx, handler.pool, workspace, id, false)

	if err != nil {
		return err
	}

	switch found.State {
	case generated.InstanceMigrationStateReserving:
		return handler.beginMigration(ctx, workspace, id)
	case generated.InstanceMigrationStateStopping:
		return handler.stoppingMigration(ctx, workspace, id)
	case generated.InstanceMigrationStateCopying:
		return handler.copyingMigration(ctx, workspace, id)
	case generated.InstanceMigrationStateSettling:
		return handler.settlingMigration(ctx, workspace, id)
	case generated.InstanceMigrationStateStarting:
		return handler.startingMigration(ctx, workspace, id)
	default:
		return nil
	}
}

func (handler *Handler) beginMigration(ctx context.Context, workspace, id uuid.UUID) error {
	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		found, err := readMigration(ctx, tx, workspace, id, true)

		if err != nil || found.State != generated.InstanceMigrationStateReserving {
			return err
		}

		if err := handler.authoriseMigration(ctx, tx, found, access.FileWrite); err != nil {
			return handler.failMigration(ctx, tx, found, "forbidden", err.Error(), false)
		}

		if found.Kind == generated.Clone {
			return handler.beginTree(ctx, tx, found, "copy", true, 3)
		}

		return handler.beginTree(ctx, tx, found, "initial", false, 3)
	})
}

func (handler *Handler) beginTree(
	ctx context.Context,
	tx pgx.Tx,
	found migration,
	pass string,
	commit bool,
	class int,
) error {
	if handler.transfers == nil {
		return handler.failMigration(ctx, tx, found, "transfers_missing", "Transfers are not available.", false)
	}

	now, err := handler.clock(ctx, tx)

	if err != nil {
		return err
	}

	purpose := "relocate"
	targetPlacement := found.SourcePlacement + 1

	if found.Kind == generated.Clone {
		purpose, targetPlacement = "clone", 1
	}

	transfer, err := handler.transfers.BeginTree(ctx, TreeTransferRequest{
		Workspace: found.WorkspaceID, Purpose: purpose, Class: class, SourceAgent: found.SourceAgentID,
		TargetAgent: found.TargetAgentID, SourceInstance: found.InstanceID, TargetInstance: found.TargetInstanceID,
		SourcePlacement: found.SourcePlacement, TargetPlacement: targetPlacement, Scope: found.scope,
		Environment: found.environment, Author: migrationAuthor(found), TreeID: found.ID.String(), TreePass: pass,
		TreeCommit: commit,
	})

	if err != nil {
		var failure *fault.Error

		if errors.As(err, &failure) {
			return handler.failMigration(ctx, tx, found, failure.Code, failure.Message, found.Kind == generated.Relocate)
		}

		return err
	}

	if pass == "final" {
		timeout := handler.settling
		if timeout <= 0 {
			timeout = settlingDefault
		}

		if _, err := tx.Exec(ctx, `
			UPDATE instance_migrations SET state = 'settling', final_transfer_id = $3, settle_deadline = $4,
				updated_at = $5 WHERE workspace_id = $1 AND id = $2`,
			found.WorkspaceID, found.ID, transfer, now.Add(timeout), now); err != nil {
			return fmt.Errorf("start final transfer: %w", err)
		}

		return nil
	}

	if _, err := tx.Exec(ctx, `
		UPDATE instance_migrations SET state = 'copying', transfer_id = $3, updated_at = $4
		WHERE workspace_id = $1 AND id = $2`, found.WorkspaceID, found.ID, transfer, now); err != nil {
		return fmt.Errorf("start transfer: %w", err)
	}

	return nil
}

func (handler *Handler) stoppingMigration(ctx context.Context, workspace, id uuid.UUID) error {
	found, err := readMigration(ctx, handler.pool, workspace, id, false)

	if err != nil || found.StopOperationID == nil {
		return err
	}

	state, code, err := readOperationOutcome(ctx, handler.pool, *found.StopOperationID)

	if err != nil {
		return err
	}

	if state == "succeeded" {
		return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
			locked, err := readMigration(ctx, tx, workspace, id, true)

			if err != nil || locked.State != generated.InstanceMigrationStateStopping {
				return err
			}

			return handler.beginTree(ctx, tx, locked, "final", true, 1)
		})
	}

	if state == "failed" || state == "cancelled" {
		return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
			locked, err := readMigration(ctx, tx, workspace, id, true)

			if err != nil || locked.State != generated.InstanceMigrationStateStopping {
				return err
			}

			if code == "" {
				code = "stop_failed"
			}

			return handler.failMigration(ctx, tx, locked, code, "The source could not be stopped.", true)
		})
	}

	return nil
}

func readOperationOutcome(ctx context.Context, source database.Source, id uuid.UUID) (string, string, error) {
	const statement = "SELECT state, coalesce(code, '') FROM operations WHERE id = $1"

	var state, code string
	err := source.QueryRow(ctx, statement, id).Scan(&state, &code)

	if errors.Is(err, pgx.ErrNoRows) {
		return "failed", "operation_missing", nil
	}

	if err != nil {
		return "", "", fmt.Errorf("read operation: %w", err)
	}

	return state, code, nil
}

func (handler *Handler) copyingMigration(ctx context.Context, workspace, id uuid.UUID) error {
	found, err := readMigration(ctx, handler.pool, workspace, id, false)

	if err != nil {
		return err
	}

	if found.TransferID == nil {
		return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
			locked, err := readMigration(ctx, tx, workspace, id, true)

			if err != nil || locked.TransferID != nil {
				return err
			}

			if locked.Kind == generated.Clone {
				return handler.beginTree(ctx, tx, locked, "copy", true, 3)
			}

			return handler.beginTree(ctx, tx, locked, "initial", false, 3)
		})
	}

	if handler.transfers == nil {
		return nil
	}

	state, code, err := handler.transfers.TreeOutcome(ctx, workspace, *found.TransferID)

	if err != nil {
		return err
	}

	switch state {
	case "succeeded":
		if found.Kind == generated.Clone {
			return handler.startClone(ctx, workspace, id)
		}

		return handler.stopForMigration(ctx, workspace, id)
	case "failed", "cancelled", "expired":
		return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
			locked, err := readMigration(ctx, tx, workspace, id, true)

			if err != nil || locked.State != generated.InstanceMigrationStateCopying {
				return err
			}

			if code == "" {
				code = "transfer_failed"
			}

			return handler.failMigration(ctx, tx, locked, code, "The data could not be copied.", true)
		})
	}

	return nil
}

// stopForMigration queues the source stop after the initial pass and keeps new work off the instance until switch.
func (handler *Handler) stopForMigration(ctx context.Context, workspace, id uuid.UUID) error {
	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		locked, err := readMigration(ctx, tx, workspace, id, true)

		if err != nil || locked.State != generated.InstanceMigrationStateCopying {
			return err
		}

		now, err := handler.clock(ctx, tx)

		if err != nil {
			return err
		}

		operation, err := uuid.NewV7()

		if err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, "UPDATE instances SET desired_running = false WHERE id = $1", locked.InstanceID); err != nil {
			return fmt.Errorf("stop source desire: %w", err)
		}

		author := locked.Author

		if err := runStatement(ctx, tx, "queue stop", insertOperation, operation, workspace, locked.InstanceID,
			locked.SourceAgentID, nil, nil, string(protocol.KindStop), false, string(author.Kind), author.ID,
			author.Name, now); err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, "UPDATE operations SET quiesce = true WHERE id = $1", operation); err != nil {
			return fmt.Errorf("mark relocation stop: %w", err)
		}

		if err := notifyWaiter(ctx, tx, locked.SourceAgentID); err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, `
			UPDATE instance_migrations SET state = 'stopping', stop_operation_id = $3, updated_at = $4
			WHERE workspace_id = $1 AND id = $2`, workspace, id, operation, now); err != nil {
			return fmt.Errorf("advance migration: %w", err)
		}

		return nil
	})
}

func (handler *Handler) startClone(ctx context.Context, workspace, id uuid.UUID) error {
	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		locked, err := readMigration(ctx, tx, workspace, id, true)

		if err != nil || locked.State != generated.InstanceMigrationStateCopying {
			return err
		}

		now, err := handler.clock(ctx, tx)

		if err != nil {
			return err
		}

		operation, err := uuid.NewV7()

		if err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, `
			UPDATE instances SET desired_running = $2, desired_release_id = $3
			WHERE id = $1`, locked.TargetInstanceID, locked.TargetRunning, locked.ReleaseID); err != nil {
			return fmt.Errorf("prepare clone: %w", err)
		}

		author := locked.Author

		if err := runStatement(ctx, tx, "queue clone deploy", insertOperation, operation, workspace,
			locked.TargetInstanceID, locked.TargetAgentID, nil, locked.ReleaseID, string(protocol.KindDeploy),
			locked.TargetRunning, string(author.Kind), author.ID, author.Name, now); err != nil {
			return err
		}

		if err := notifyWaiter(ctx, tx, locked.TargetAgentID); err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, `
			UPDATE instance_migrations SET state = 'starting', deploy_operation_id = $3, updated_at = $4
			WHERE workspace_id = $1 AND id = $2`, workspace, id, operation, now); err != nil {
			return fmt.Errorf("start clone: %w", err)
		}

		return nil
	})
}

func (handler *Handler) settlingMigration(ctx context.Context, workspace, id uuid.UUID) error {
	found, err := readMigration(ctx, handler.pool, workspace, id, false)

	if err != nil || found.FinalTransferID == nil {
		if err == nil && found.State == generated.InstanceMigrationStateSettling && found.FinalTransferID == nil {
			return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
				locked, err := readMigration(ctx, tx, workspace, id, true)

				if err != nil || locked.FinalTransferID != nil ||
					locked.State != generated.InstanceMigrationStateSettling {
					return err
				}

				return handler.beginTree(ctx, tx, locked, "final", true, 1)
			})
		}

		return err
	}

	if handler.transfers == nil {
		return nil
	}

	state, code, err := handler.transfers.TreeOutcome(ctx, workspace, *found.FinalTransferID)

	if err != nil {
		return err
	}

	if state == "succeeded" {
		return handler.switchMigration(ctx, workspace, id)
	}

	if state == "failed" || state == "cancelled" || state == "expired" {
		return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
			locked, err := readMigration(ctx, tx, workspace, id, true)

			if err != nil || locked.State != generated.InstanceMigrationStateSettling {
				return err
			}

			if code == "" {
				code = "transfer_failed"
			}

			return handler.failMigration(ctx, tx, locked, code, "The final copy failed.", true)
		})
	}

	now, err := handler.clock(ctx, handler.pool)

	if err != nil {
		return err
	}

	if found.SettleDeadline != nil && now.Before(*found.SettleDeadline) {
		return nil
	}

	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		locked, err := readMigration(ctx, tx, workspace, id, true)

		if err != nil || locked.State != generated.InstanceMigrationStateSettling {
			return err
		}

		return handler.failMigration(ctx, tx, locked, "settling_timeout",
			"The final copy did not finish in time, so the source was restored.", true)
	})
}

func (handler *Handler) switchMigration(ctx context.Context, workspace, id uuid.UUID) error {
	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		locked, err := readMigration(ctx, tx, workspace, id, true)

		if err != nil || (locked.State != generated.InstanceMigrationStateSettling &&
			locked.State != generated.InstanceMigrationStateCopying) {
			return err
		}

		now, err := handler.clock(ctx, tx)

		if err != nil {
			return err
		}

		var currentAgent uuid.UUID
		var placement int64
		var removed bool

		err = tx.QueryRow(ctx, `
			SELECT agent_id, placement, removed_at IS NOT NULL FROM instances
			WHERE workspace_id = $1 AND id = $2 FOR UPDATE`, workspace, locked.InstanceID).
			Scan(&currentAgent, &placement, &removed)

		if errors.Is(err, pgx.ErrNoRows) || removed || currentAgent != locked.SourceAgentID ||
			placement != locked.SourcePlacement {
			return handler.failMigration(ctx, tx, locked, "instance_moved", "The instance changed before the switch.", true)
		}

		if err != nil {
			return fmt.Errorf("lock source instance: %w", err)
		}

		if err := handler.reserveAt(ctx, tx, locked); err != nil {
			return err
		}

		operation, err := uuid.NewV7()

		if err != nil {
			return err
		}

		next := placement + 1

		if _, err := tx.Exec(ctx, `
			UPDATE instances SET agent_id = $2, placement = $3, desired_running = $4
			WHERE id = $1`, locked.InstanceID, locked.TargetAgentID, next, locked.SourceRunning); err != nil {
			return fmt.Errorf("switch instance: %w", err)
		}

		author := locked.Author

		if err := runStatement(ctx, tx, "queue relocation deploy", insertOperation, operation, workspace,
			locked.InstanceID, locked.TargetAgentID, nil, locked.ReleaseID, string(protocol.KindDeploy),
			locked.SourceRunning, string(author.Kind), author.ID, author.Name, now); err != nil {
			return err
		}

		if err := notifyWaiter(ctx, tx, locked.TargetAgentID); err != nil {
			return err
		}

		moved, err := uuid.NewV7()

		if err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, `
			INSERT INTO moved_data (id, workspace_id, instance_id, agent_id, placement, migration_id, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
			ON CONFLICT (instance_id, agent_id, placement) DO NOTHING`,
			moved, workspace, locked.InstanceID, locked.SourceAgentID, locked.SourcePlacement, locked.ID, now); err != nil {
			return fmt.Errorf("record moved data: %w", err)
		}

		var listDigest *string
		var entries, bytes *int64
		summaryTransfer := locked.TransferID
		if locked.FinalTransferID != nil {
			summaryTransfer = locked.FinalTransferID
		}

		if summaryTransfer != nil {
			if err := tx.QueryRow(ctx, `
				SELECT tree_list_digest, tree_entries, tree_bytes FROM transfers WHERE id = $1`,
				*summaryTransfer).Scan(&listDigest, &entries, &bytes); err != nil {
				return fmt.Errorf("read verified tree summary: %w", err)
			}
		}

		if _, err := tx.Exec(ctx, `
			UPDATE instance_migrations SET state = 'starting', switched_at = $3, deploy_operation_id = $4,
				updated_at = $3, list_digest = $5, entries = $6, bytes = $7 WHERE workspace_id = $1 AND id = $2`,
			workspace, id, now, operation, listDigest, entries, bytes); err != nil {
			return fmt.Errorf("switch migration: %w", err)
		}

		details := map[string]any{
			"migrationId": id, "fromAgentId": locked.SourceAgentID, "toAgentId": locked.TargetAgentID,
			"fromPlacement": placement, "placement": next, "operationId": operation,
		}

		if listDigest != nil {
			details["listDigest"] = *listDigest
		}

		if entries != nil {
			details["entries"] = *entries
		}

		if bytes != nil {
			details["bytes"] = *bytes
		}

		return audit.Write(ctx, tx, audit.Record{
			Workspace: workspace, Action: "instance.switched", Kind: "instance", Resource: locked.InstanceID,
			Scope: locked.scope, Environment: &locked.environment, Details: details,
		})
	})
}

// reserveAt checks that the destination agent has room for the instance's reservations.
func (handler *Handler) reserveAt(ctx context.Context, tx pgx.Tx, found migration) error {
	var memory, cpu, usedMemory, usedCPU int64

	err := tx.QueryRow(ctx, `
		SELECT a.memory_bytes, a.cpu_millis FROM agents a
		WHERE a.workspace_id = $1 AND a.id = $2 AND a.revoked_at IS NULL`,
		found.WorkspaceID, found.TargetAgentID).Scan(&memory, &cpu)

	if errors.Is(err, pgx.ErrNoRows) {
		return handler.failMigration(ctx, tx, found, "agent_missing", "The destination agent is not available.", true)
	}

	if err != nil {
		return fmt.Errorf("read destination capacity: %w", err)
	}

	if err := tx.QueryRow(ctx, `
		SELECT coalesce(sum(reserved_memory_bytes), 0), coalesce(sum(reserved_cpu_millis), 0)
		FROM instances WHERE agent_id = $1 AND removed_at IS NULL AND id <> $2`,
		found.TargetAgentID, found.InstanceID).Scan(&usedMemory, &usedCPU); err != nil {
		return fmt.Errorf("read used capacity: %w", err)
	}

	var wantedMemory, wantedCPU int64

	if err := tx.QueryRow(ctx, `
		SELECT reserved_memory_bytes, reserved_cpu_millis FROM instances WHERE id = $1`,
		found.InstanceID).Scan(&wantedMemory, &wantedCPU); err != nil {
		return fmt.Errorf("read reservation: %w", err)
	}

	if memory > 0 && usedMemory+wantedMemory > memory || cpu > 0 && usedCPU+wantedCPU > cpu {
		return handler.failMigration(ctx, tx, found, "insufficient_capacity",
			"The destination machine does not have enough capacity.", true)
	}

	return nil
}

func (handler *Handler) startingMigration(ctx context.Context, workspace, id uuid.UUID) error {
	found, err := readMigration(ctx, handler.pool, workspace, id, false)

	if err != nil || found.DeployOperationID == nil {
		return err
	}

	state, code, err := readOperationOutcome(ctx, handler.pool, *found.DeployOperationID)

	if err != nil {
		return err
	}

	if state == "succeeded" {
		return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
			locked, err := readMigration(ctx, tx, workspace, id, true)

			if err != nil || locked.State != generated.InstanceMigrationStateStarting {
				return err
			}

			now, err := handler.clock(ctx, tx)

			if err != nil {
				return err
			}

			if locked.Kind == generated.Clone {
				_, err = tx.Exec(ctx, `
					UPDATE instance_migrations SET state = 'accepted', accepted_at = $3, finished_at = $3,
						updated_at = $3 WHERE workspace_id = $1 AND id = $2`, workspace, id, now)

				if err != nil {
					return fmt.Errorf("complete clone: %w", err)
				}

				return audit.Write(ctx, tx, audit.Record{
					Workspace: workspace, Action: "instance.clone_completed", Kind: "instance",
					Resource: locked.TargetInstanceID, Scope: locked.scope, Environment: &locked.environment,
					Details: map[string]any{
						"migrationId": id, "sourceInstanceId": locked.InstanceID, "targetAgentId": locked.TargetAgentID,
					},
				})
			}

			_, err = tx.Exec(ctx, `
				UPDATE instance_migrations SET state = 'started', updated_at = $3
				WHERE workspace_id = $1 AND id = $2`, workspace, id, now)

			if err != nil {
				return fmt.Errorf("destination started: %w", err)
			}

			return audit.Write(ctx, tx, audit.Record{
				Workspace: workspace, Action: "instance.relocated", Kind: "instance", Resource: locked.InstanceID,
				Scope: locked.scope, Environment: &locked.environment,
				Details: map[string]any{
					"migrationId": id, "sourceAgentId": locked.SourceAgentID, "targetAgentId": locked.TargetAgentID,
				},
			})
		})
	}

	if state == "failed" || state == "cancelled" {
		return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
			locked, err := readMigration(ctx, tx, workspace, id, true)

			if err != nil || locked.State != generated.InstanceMigrationStateStarting {
				return err
			}

			if code == "" {
				code = "start_failed"
			}

			return handler.failMigration(ctx, tx, locked, code, "The destination could not start the instance.", false)
		})
	}

	return nil
}

// failMigration ends a migration without success. When recoverSource is true, a relocation puts the source back as it
// was, because the placement never switched.
func (handler *Handler) failMigration(
	ctx context.Context,
	tx pgx.Tx,
	found migration,
	code string,
	message string,
	recoverSource bool,
) error {
	now, err := handler.clock(ctx, tx)

	if err != nil {
		return err
	}

	if handler.transfers != nil && found.SwitchedAt == nil {
		for _, transfer := range []*uuid.UUID{found.TransferID, found.FinalTransferID} {
			if transfer == nil {
				continue
			}

			if err := handler.transfers.CancelTree(ctx, found.WorkspaceID, *transfer, code); err != nil {
				return err
			}
		}
	}

	if recoverSource && found.Kind == generated.Relocate && found.SwitchedAt == nil && found.StopOperationID != nil {
		if found.SourceRunning {
			if _, err := tx.Exec(ctx, `
				UPDATE instances SET desired_running = true
				WHERE id = $1 AND agent_id = $2 AND placement = $3 AND removed_at IS NULL`,
				found.InstanceID, found.SourceAgentID, found.SourcePlacement); err != nil {
				return fmt.Errorf("restore source: %w", err)
			}

			if err := handler.queueCommandAt(ctx, tx, found, found.InstanceID, found.SourceAgentID,
				protocol.KindStart, true, now); err != nil {
				return err
			}
		} else if err := handler.queueCommandAt(ctx, tx, found, found.InstanceID, found.SourceAgentID,
			protocol.KindStop, false, now); err != nil {
			return err
		}
	}

	if found.Kind == generated.Clone && found.SwitchedAt == nil && found.State != generated.InstanceMigrationStateStarting {
		if _, err := tx.Exec(ctx, `
			UPDATE instances SET desired_removed = true, removed_at = $2 WHERE id = $1 AND removed_at IS NULL`,
			found.TargetInstanceID, now); err != nil {
			return fmt.Errorf("discard clone: %w", err)
		}

		if _, err := tx.Exec(ctx, "UPDATE targets SET replicas = greatest(replicas - 1, 0) WHERE id = $1",
			found.targetFor(ctx, tx)); err != nil {
			return fmt.Errorf("release clone replica: %w", err)
		}
	}

	if _, err := tx.Exec(ctx, `
		UPDATE instance_migrations SET state = 'failed', code = $3, message = $4, finished_at = $5, updated_at = $5
		WHERE workspace_id = $1 AND id = $2 AND state NOT IN `+terminalMigration,
		found.WorkspaceID, found.ID, code, message, now); err != nil {
		return fmt.Errorf("fail migration: %w", err)
	}

	if err := audit.Write(ctx, tx, audit.Record{
		Workspace: found.WorkspaceID, Action: "instance.migration_failed", Kind: "instance", Resource: found.ID,
		Scope: found.scope, Environment: &found.environment, Outcome: audit.Failed, Code: code,
		Details: map[string]any{"kind": found.Kind, "instanceId": found.InstanceID},
	}); err != nil {
		return err
	}

	return nil
}

// GetMovedDataRetention returns the rule for data that relocations left on old machines.
func (handler *Handler) GetMovedDataRetention(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
) {
	ctx := r.Context()

	if err := access.Anywhere(ctx, handler.pool, workspaceID, access.InstanceRead); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	rule, err := readMovedRetention(ctx, handler.pool, workspaceID)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, rule)
}

func readMovedRetention(ctx context.Context, source database.Source, workspace uuid.UUID) (generated.MovedDataRetention, error) {
	const statement = "SELECT days, updated_at FROM moved_data_retention WHERE workspace_id = $1"

	var rule generated.MovedDataRetention
	err := source.QueryRow(ctx, statement, workspace).Scan(&rule.Days, &rule.UpdatedAt)

	if errors.Is(err, pgx.ErrNoRows) {
		return generated.MovedDataRetention{UpdatedAt: time.Now().UTC()}, nil
	}

	if err != nil {
		return rule, fmt.Errorf("read moved data retention: %w", err)
	}

	return rule, nil
}

func (handler *Handler) PutMovedDataRetention(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
) {
	var body generated.MovedDataRetentionPut

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	ctx := r.Context()
	var rule generated.MovedDataRetention

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		request := access.Request{Workspace: workspaceID, Permission: access.PolicyManage}

		if err := access.Require(ctx, tx, request); err != nil {
			return err
		}

		now, err := handler.clock(ctx, tx)

		if err != nil {
			return err
		}

		if handler.policy != nil {
			if err := handler.policy.AdmitChange(ctx, tx, access.Change{
				Workspace: workspaceID, Action: "moved_data_retention.update", Places: []access.Place{{}},
				Content: map[string]any{"days": body.Days},
			}); err != nil {
				return err
			}
		}

		if body.Days == nil {
			if _, err := tx.Exec(ctx, "DELETE FROM moved_data_retention WHERE workspace_id = $1", workspaceID); err != nil {
				return fmt.Errorf("remove moved data retention: %w", err)
			}

			rule = generated.MovedDataRetention{UpdatedAt: now}
		} else {
			if *body.Days < 1 || *body.Days > 3650 {
				return fault.Invalid("The retention period must be between 1 and 3650 days.")
			}

			if _, err := tx.Exec(ctx, `
				INSERT INTO moved_data_retention (workspace_id, days, updated_at) VALUES ($1, $2, $3)
				ON CONFLICT (workspace_id) DO UPDATE SET days = excluded.days, updated_at = excluded.updated_at`,
				workspaceID, *body.Days, now); err != nil {
				return fmt.Errorf("save moved data retention: %w", err)
			}

			rule = generated.MovedDataRetention{Days: body.Days, UpdatedAt: now}
		}

		return audit.Write(ctx, tx, audit.Record{
			Workspace: workspaceID, Action: "retention.updated", Kind: "workspace", Resource: workspaceID,
			Details: map[string]any{"days": body.Days, "scope": "movedData"},
		})
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, rule)
}

func (handler *Handler) PreviewMovedDataRetention(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	params generated.PreviewMovedDataRetentionParams,
) {
	ctx := r.Context()

	if err := access.Anywhere(ctx, handler.pool, workspaceID, access.InstanceRead); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	now, err := handler.clock(ctx, handler.pool)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items, err := handler.dueMovedData(ctx, handler.pool, workspaceID, params.Days, now)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	preview := generated.MovedDataRetentionPreview{Days: params.Days, Items: items, Count: len(items)}

	for _, item := range items {
		preview.Bytes += movedBytes(item)
	}

	httpapi.Respond(w, r, http.StatusOK, preview)
}

func movedBytes(item generated.MovedData) int64 {
	total := int64(0)

	if item.FilesBytes != nil {
		total += *item.FilesBytes
	}

	for _, volume := range item.Volumes {
		if volume.Bytes != nil {
			total += *volume.Bytes
		}
	}

	return total
}

const movedColumns = `
	d.id, d.instance_id, i.name, i.application_id, i.environment_id, d.agent_id, d.placement, d.migration_id,
	d.files, d.volumes, d.files_bytes, d.measured_at, d.reported_at, d.accepted_at, d.created_at`

func scanMoved(row pgx.CollectableRow) (generated.MovedData, error) {
	var item generated.MovedData

	err := row.Scan(
		&item.ID, &item.InstanceID, &item.InstanceName, &item.ApplicationID, &item.EnvironmentID, &item.AgentID,
		&item.Placement, &item.MigrationID, &item.Files, &item.Volumes, &item.FilesBytes, &item.MeasuredAt,
		&item.ReportedAt, &item.AcceptedAt, &item.CreatedAt,
	)

	return item, err
}

func (handler *Handler) dueMovedData(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	days int,
	now time.Time,
) ([]generated.MovedData, error) {
	statement := `
		SELECT ` + movedColumns + `
		FROM moved_data d JOIN instances i ON i.id = d.instance_id
		WHERE d.workspace_id = $1 AND d.erased_at IS NULL AND d.accepted_at IS NOT NULL
			AND d.accepted_at <= $2::timestamptz - make_interval(days => $3::int)
		ORDER BY d.created_at, d.id`

	items, err := collectRows(ctx, source, scanMoved, "list due moved data", statement, workspace, now, days)

	if err != nil {
		return nil, err
	}

	return items, nil
}

// expireMovedData queues the deletion of data of accepted moves whose retention period has ended.
func (handler *Handler) expireMovedData(ctx context.Context) error {
	const rules = "SELECT workspace_id, days FROM moved_data_retention"

	type rule struct {
		workspace uuid.UUID

		days int
	}

	rows, err := handler.pool.Query(ctx, rules)

	if err != nil {
		return fmt.Errorf("list moved data retention: %w", err)
	}

	listed, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (rule, error) {
		var item rule
		err := row.Scan(&item.workspace, &item.days)

		return item, err
	})

	if err != nil {
		return fmt.Errorf("list moved data retention: %w", err)
	}

	for _, item := range listed {
		now, err := handler.clock(ctx, handler.pool)

		if err != nil {
			return err
		}

		due, err := handler.dueMovedData(ctx, handler.pool, item.workspace, item.days, now)

		if err != nil {
			return err
		}

		if len(due) == 0 {
			continue
		}

		err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
			for _, moved := range due {
				if _, err := handler.queueMovedErasure(ctx, tx, item.workspace, moved, access.System, now, false); err != nil {
					return err
				}
			}

			return nil
		})

		if err != nil {
			return err
		}
	}

	return nil
}

// deleteMovedData queues the deletion of data that a relocation left on its former machine.
func (handler *Handler) deleteMovedData(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	instanceID generated.InstancePath,
	params generated.DeleteRetainedDataParams,
) {
	if params.AgentID == nil || params.Placement == nil {
		httpapi.Fail(w, r, fault.Invalid("Name both the agent and the placement of the moved data."))

		return
	}

	ctx := r.Context()
	var operation generated.Operation

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		statement := `
			SELECT ` + movedColumns + `
			FROM moved_data d JOIN instances i ON i.id = d.instance_id
			WHERE d.workspace_id = $1 AND d.instance_id = $2 AND d.agent_id = $3 AND d.placement = $4
				AND d.erased_at IS NULL
			FOR UPDATE OF d`

		moved, err := collectOne(ctx, tx, scanMoved, "moved data", statement,
			workspaceID, instanceID, *params.AgentID, *params.Placement)

		if err != nil {
			return err
		}

		for _, permission := range []access.Permission{access.InstanceControl, access.FileWrite} {
			request := access.Request{
				Workspace: workspaceID, Permission: permission, Scope: moved.ApplicationID,
				Environment: &moved.EnvironmentID,
			}

			if err := requireResource(ctx, tx, request, "instance"); err != nil {
				return err
			}
		}

		if moved.AcceptedAt == nil && (params.Confirm == nil || !*params.Confirm) {
			return fault.Conflict(
				"move_not_accepted", "The move has not been accepted. Confirm that no way back is needed to delete its data.",
			)
		}

		now, err := handler.clock(ctx, tx)

		if err != nil {
			return err
		}

		operation, err = handler.queueMovedErasure(ctx, tx, workspaceID, moved, access.Current(ctx), now, true)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusAccepted, operation)
}

// queueMovedErasure adds the detached erasure of one moved-data entry, unless one is already open.
func (handler *Handler) queueMovedErasure(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	moved generated.MovedData,
	author access.Principal,
	now time.Time,
	auditRecord bool,
) (generated.Operation, error) {
	const open = `
		SELECT id FROM operations WHERE instance_id = $1 AND agent_id = $2 AND kind = 'erase'
			AND detached AND erase = jsonb_build_object('placement', $3::bigint) AND state IN ` + openStates

	existing, err := collectRows(ctx, tx, pgx.RowTo[uuid.UUID], "find moved erasure", open,
		moved.InstanceID, moved.AgentID, moved.Placement)

	if err != nil {
		return generated.Operation{}, err
	}

	if len(existing) > 0 {
		return readOperation(ctx, tx, workspace, existing[0])
	}

	object, err := uuid.NewV7()

	if err != nil {
		return generated.Operation{}, err
	}

	if err := runStatement(ctx, tx, "queue moved erasure", insertMovedErasure, object, workspace, moved.InstanceID,
		moved.AgentID, author.Kind, nullableID(author.ID), author.Name, now, moved.Placement); err != nil {
		return generated.Operation{}, err
	}

	if _, err := tx.Exec(ctx, "UPDATE moved_data SET erase_operation_id = $2 WHERE id = $1", moved.ID, object); err != nil {
		return generated.Operation{}, fmt.Errorf("mark moved data for erasure: %w", err)
	}

	if err := notifyWaiter(ctx, tx, moved.AgentID); err != nil {
		return generated.Operation{}, err
	}

	if auditRecord {
		if err := audit.Write(ctx, tx, audit.Record{
			Workspace: workspace, Action: "instance.data_erased", Kind: "instance", Resource: moved.InstanceID,
			Scope: moved.ApplicationID, Environment: &moved.EnvironmentID,
			Details: map[string]any{
				"operationId": object, "agentId": moved.AgentID, "placement": moved.Placement, "moved": true,
			},
		}); err != nil {
			return generated.Operation{}, err
		}
	}

	return readOperation(ctx, tx, workspace, object)
}
