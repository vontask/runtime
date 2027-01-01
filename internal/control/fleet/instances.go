package fleet

import (
	"fmt"
	"net/http"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/release"
)

// describeInstances selects instances. The first parameter is the result of freshAfter, and holdNow is the parameter
// holding the current time.
func describeInstances(holdNow int) string {
	return fmt.Sprintf(`
		SELECT i.id, i.name, i.application_id, i.environment_id, i.agent_id, i.desired_running, i.desired_removed,
			i.desired_release_id, i.created_at, i.labels, coalesce(i.server_uuid, i.id), i.server_uuid IS NOT NULL,
			i.server_uuid_changed_at IS NOT NULL,
			CASE WHEN i.agent_id IS NULL THEN 'pending' WHEN `+trustCondition(1)+` THEN o.state ELSE 'unknown' END,
			coalesce(o.ready AND `+trustCondition(1)+`, false), o.release_id, o.message, o.started_at,
			o.reported_at, coalesce(o.ports, '[]'), coalesce(o.drifted, '{}'),
			CASE WHEN `+trustCondition(1)+` THEN coalesce(o.pending_hooks, '[]') ELSE '[]' END, `+instanceHoldsColumn, holdNow) + `,
			(SELECT w.id FROM operations w WHERE w.instance_id = i.id AND w.state IN ` + openStates + `
				ORDER BY w.state = 'leased' DESC, w.created_at, w.id LIMIT 1), ` + deviationColumn + `
		FROM instances i` + observationJoins
}

func (handler *Handler) ListInstances(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	params generated.ListInstancesParams,
) {
	ctx := r.Context()
	statement := describeInstances(10) + `
		WHERE i.workspace_id = $2 AND i.removed_at IS NULL AND ($3::uuid IS NULL OR i.id > $3)
			AND ($4::uuid IS NULL OR i.application_id = $4) AND ($5::uuid IS NULL OR i.environment_id = $5)
			AND ($6::uuid IS NULL OR i.agent_id = $6)
			AND ` + access.ScopedInstanceClause(ctx, "i.id", "i.application_id", "i.environment_id", 7) + `
		ORDER BY i.id LIMIT $9`

	if err := access.Reachable(ctx, handler.pool, workspaceID, access.InstanceRead); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	after, err := httpapi.Position[uuid.UUID](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	now, err := handler.clock(ctx, handler.pool)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit(params.Limit)
	principal := access.Subject(ctx)
	roles := access.Allowed(ctx, access.InstanceRead)

	instances, err := collectRows(
		ctx, handler.pool, scanInstance, "list instances", statement,
		freshAfter(now), workspaceID, after, params.ApplicationID, params.EnvironmentID, params.AgentID,
		principal, roles, limit+1, now,
	)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items, next, err := httpapi.Paginate(instances, limit, func(instance generated.Instance) uuid.UUID {
		return instance.ID
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if err := handler.flagUnenforced(ctx, workspaceID, items); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.InstancePage{Items: items, NextCursor: next})
}

func (handler *Handler) GetInstance(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	instanceID uuid.UUID,
) {
	statement := describeInstances(4) + " WHERE i.workspace_id = $2 AND i.id = $3"

	ctx := r.Context()
	now, err := handler.clock(ctx, handler.pool)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	instance, err := collectOne(
		ctx, handler.pool, scanInstance, "instance", statement, freshAfter(now), workspaceID, instanceID, now,
	)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	request := access.Request{
		Workspace:   workspaceID,
		Permission:  access.InstanceRead,
		Scope:       instance.ApplicationID,
		Environment: &instance.EnvironmentID,
		Instance:    instance.ID,
	}

	if err := requireResource(ctx, handler.pool, request, "instance"); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	held, err := access.Held(ctx, handler.pool, request)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	held = slices.DeleteFunc(held, func(permission access.Permission) bool {
		return !access.Shared(permission)
	})

	instance.Permissions = &held

	single := []generated.Instance{instance}

	if err := handler.flagUnenforced(ctx, workspaceID, single); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, single[0])
}

// SetInstanceLabels replaces the labels, which can bring the instance into a group or take it out. The database then
// ends the access that depended on them, in the same transaction.
func (handler *Handler) SetInstanceLabels(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	instanceID uuid.UUID,
) {
	const find = `
		SELECT application_id, environment_id, labels FROM instances
		WHERE workspace_id = $1 AND id = $2 AND removed_at IS NULL FOR NO KEY UPDATE`

	const update = "UPDATE instances SET labels = $2 WHERE id = $1"

	ctx := r.Context()

	var body generated.InstanceLabels

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if err := CheckLabels(body.Labels); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	type holder struct {
		Scope uuid.UUID

		Environment uuid.UUID

		Labels map[string]string
	}

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		// Taken first, as for every change that can give somebody access.
		if err := access.LockGroups(ctx, tx, workspaceID); err != nil {
			return err
		}

		found, err := collectOne(
			ctx, tx, pgx.RowToStructByPos[holder], "instance", find, workspaceID, instanceID,
		)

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

		if err := runStatement(ctx, tx, "update labels", update, instanceID, body.Labels); err != nil {
			return err
		}

		if handler.settle != nil {
			if err := handler.settle(ctx, tx, workspaceID); err != nil {
				return err
			}
		}

		return audit.Write(ctx, tx, audit.Record{
			Workspace:   workspaceID,
			Action:      "instance.labelled",
			Kind:        "instance",
			Resource:    instanceID,
			Scope:       found.Scope,
			Environment: &found.Environment,
			Details:     map[string]any{"labels": body.Labels, "previous": found.Labels},
		})
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	handler.GetInstance(w, r, workspaceID, instanceID)
}

func (handler *Handler) CommandInstance(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	instanceID uuid.UUID,
	params generated.CommandInstanceParams,
) {
	ctx := r.Context()

	var body generated.InstanceCommand

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var operation generated.Operation

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		operation, err = handler.queueCommand(
			ctx, tx, workspaceID, instanceID, body.Action, body.Hooks, params.IdempotencyKey,
		)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusAccepted, operation)
}

func scanInstance(row pgx.CollectableRow) (generated.Instance, error) {
	var instance generated.Instance
	var ports []release.Port
	var holdsJSON []byte
	var pending []generated.PendingHook

	desired := &instance.Desired
	observed := &instance.Observed

	err := row.Scan(
		&instance.ID,
		&instance.Name,
		&instance.ApplicationID,
		&instance.EnvironmentID,
		&instance.AgentID,
		&desired.Running,
		&desired.Removed,
		&desired.ReleaseID,
		&instance.CreatedAt,
		&instance.Labels,
		&instance.ServerUUID.Value,
		&instance.ServerUUID.Chosen,
		&instance.ServerUUID.Pending,
		&observed.State,
		&observed.Ready,
		&observed.ReleaseID,
		&observed.Message,
		&observed.StartedAt,
		&observed.ReportedAt,
		&ports,
		&observed.Drifted,
		&pending,
		&holdsJSON,
		&instance.OperationID,
		&instance.Deviation,
	)

	if err == nil {
		holds, decodeErr := decodeHolds(holdsJSON)
		if decodeErr != nil {
			return instance, decodeErr
		}
		instance.Holds = &holds
	}

	if len(pending) > 0 {
		observed.PendingHooks = &pending
	}

	observed.Ports = make([]generated.Port, len(ports))

	for index, port := range ports {
		described := generated.Port{Name: port.Name, Container: port.Container, Protocol: optionalText(port.Protocol)}

		if port.Host != 0 {
			described.Host = &port.Host
		}

		described.Address = optionalText(port.Address)

		observed.Ports[index] = described
	}

	return instance, err
}
