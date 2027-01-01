package fleet

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// settleServer records that a deployment delivered the server UUID. One that the agent received before the last change
// delivered the former value.
const settleServer = `
	UPDATE instances SET server_uuid_changed_at = NULL
	WHERE id = $1 AND server_uuid_changed_at < (
		SELECT max(started_at) FROM operation_attempts WHERE operation_id = $2)`

// claimServer stores a UUID unless another present instance of the workspace has it, chosen or as its own ID.
func (handler *Handler) claimServer(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	instance uuid.UUID,
	server *uuid.UUID,
) error {
	const taken = `
		SELECT EXISTS (SELECT 1 FROM instances WHERE workspace_id = $1 AND id <> $2 AND removed_at IS NULL
			AND (id = $3 OR server_uuid = $3))`

	const update = `
		UPDATE instances SET server_uuid = $2,
			server_uuid_changed_at = CASE WHEN desired_release_id IS NOT NULL THEN $3::timestamptz END
		WHERE id = $1 AND server_uuid IS DISTINCT FROM $2`

	failure := fault.Conflict("server_uuid_taken", "Another instance of this workspace already has this server UUID.")

	if server != nil {
		var exists bool

		if err := tx.QueryRow(ctx, taken, workspace, instance, server).Scan(&exists); err != nil {
			return fmt.Errorf("find server UUID: %w", err)
		}

		if exists {
			return failure
		}
	}

	now, err := handler.clock(ctx, tx)

	if err != nil {
		return err
	}

	if _, err := tx.Exec(ctx, update, instance, server, now); err != nil {
		if isUniqueViolation(err) {
			return failure
		}

		return fmt.Errorf("store server UUID: %w", err)
	}

	return nil
}

// KeepServer gives a new instance the UUID of the server that it was imported from. It returns false when another
// instance already has the UUID, because two of them must never claim one identity by accident.
func (handler *Handler) KeepServer(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	instance uuid.UUID,
	server uuid.UUID,
) (bool, error) {
	const lock = "SELECT 1 FROM workspaces WHERE id = $1 FOR NO KEY UPDATE"

	// Two imports that run at once would otherwise both find the UUID free, and the index would abort the second.
	if err := runStatement(ctx, tx, "lock server UUIDs", lock, workspace); err != nil {
		return false, err
	}

	err := handler.claimServer(ctx, tx, workspace, instance, &server)

	var failure *fault.Error

	if errors.As(err, &failure) {
		return false, nil
	}

	return err == nil, err
}

// SetInstanceServerUUID changes what the application sees from its next deployment on.
func (handler *Handler) SetInstanceServerUUID(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	instanceID uuid.UUID,
) {
	const find = `
		SELECT i.application_id, i.environment_id, t.id, i.server_uuid FROM instances i
		JOIN targets t ON t.application_id = i.application_id AND t.environment_id = i.environment_id
		WHERE i.workspace_id = $1 AND i.id = $2 AND i.removed_at IS NULL`

	ctx := r.Context()

	var body generated.InstanceServerUUIDPut

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	chosen := body.ServerUUID

	if chosen != nil && *chosen == uuid.Nil {
		httpapi.Fail(w, r, fault.Invalid("The server UUID must not be empty."))

		return
	}

	if chosen != nil && *chosen == instanceID {
		chosen = nil
	}

	type holder struct {
		Scope uuid.UUID

		Environment uuid.UUID

		Target uuid.UUID

		Server *uuid.UUID
	}

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		found, err := collectOne(ctx, tx, pgx.RowToStructByPos[holder], "instance", find, workspaceID, instanceID)

		if err != nil {
			return err
		}

		for _, permission := range []access.Permission{access.InstanceRead, access.TargetWrite} {
			request := access.Request{
				Workspace: workspaceID, Permission: permission, Scope: found.Scope, Environment: &found.Environment,
				Instance: instanceID,
			}

			if err := requireResource(ctx, tx, request, "instance"); err != nil {
				return err
			}
		}

		// A claim takes the same lock, so it is clear whether an operation carried the former value.
		if _, err := lockTarget(ctx, tx, found.Target, false); err != nil {
			return err
		}

		found, err = collectOne(ctx, tx, pgx.RowToStructByPos[holder], "instance", find, workspaceID, instanceID)

		if err != nil {
			return err
		}

		same := found.Server == nil && chosen == nil

		if found.Server != nil && chosen != nil {
			same = *found.Server == *chosen
		}

		if same {
			return nil
		}

		if err := handler.claimServer(ctx, tx, workspaceID, instanceID, chosen); err != nil {
			return err
		}

		return audit.Write(ctx, tx, audit.Record{
			Workspace:   workspaceID,
			Action:      "instance.server_uuid_changed",
			Kind:        "instance",
			Resource:    instanceID,
			Scope:       found.Scope,
			Environment: &found.Environment,
			Details:     map[string]any{"serverUuid": chosen, "previous": found.Server},
		})
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	handler.GetInstance(w, r, workspaceID, instanceID)
}
