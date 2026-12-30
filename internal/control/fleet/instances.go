package fleet

import (
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/release"
)

// describeInstances selects instances. The first parameter is the result of freshAfter.
func describeInstances() string {
	return `
		SELECT i.id, i.name, i.application_id, i.environment_id, i.agent_id, i.desired_running, i.desired_removed,
			i.desired_release_id, i.created_at,
			CASE WHEN i.agent_id IS NULL THEN 'pending' WHEN ` + trustCondition(1) + ` THEN o.state ELSE 'unknown' END,
			coalesce(o.ready AND ` + trustCondition(1) + `, false), o.release_id, o.message, o.started_at, o.reported_at,
			coalesce(o.ports, '[]'), coalesce(o.drifted, '{}'),
			(SELECT w.id FROM operations w WHERE w.instance_id = i.id AND w.state IN ` + openStates + `
				ORDER BY w.state = 'leased' DESC, w.created_at, w.id LIMIT 1)
		FROM instances i` + observationJoins
}

func (handler *Handler) ListInstances(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	params generated.ListInstancesParams,
) {
	statement := describeInstances() + `
		WHERE i.workspace_id = $2 AND i.removed_at IS NULL AND ($3::uuid IS NULL OR i.id > $3)
			AND ($4::uuid IS NULL OR i.application_id = $4) AND ($5::uuid IS NULL OR i.environment_id = $5)
			AND ($6::uuid IS NULL OR i.agent_id = $6)
			AND ` + access.Clause("i.application_id", "i.environment_id", 7) + `
		ORDER BY i.id LIMIT $9`

	ctx := r.Context()

	if err := access.Anywhere(ctx, handler.pool, workspaceID, access.InstanceRead); err != nil {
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
	principal := access.Current(ctx).ID
	roles := access.Roles(access.InstanceRead)

	instances, err := collectRows(
		ctx, handler.pool, scanInstance, "list instances", statement,
		freshAfter(now), workspaceID, after, params.ApplicationID, params.EnvironmentID, params.AgentID, principal, roles,
		limit+1,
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

	httpapi.Respond(w, r, http.StatusOK, generated.InstancePage{Items: items, NextCursor: next})
}

func (handler *Handler) GetInstance(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	instanceID uuid.UUID,
) {
	statement := describeInstances() + " WHERE i.workspace_id = $2 AND i.id = $3"

	ctx := r.Context()
	now, err := handler.clock(ctx, handler.pool)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	instance, err := collectOne(
		ctx, handler.pool, scanInstance, "instance", statement, freshAfter(now), workspaceID, instanceID,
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
	}

	if err := requireResource(ctx, handler.pool, request, "instance"); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, instance)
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
		operation, err = handler.queueCommand(ctx, tx, workspaceID, instanceID, body.Action, params.IdempotencyKey)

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
		&observed.State,
		&observed.Ready,
		&observed.ReleaseID,
		&observed.Message,
		&observed.StartedAt,
		&observed.ReportedAt,
		&ports,
		&observed.Drifted,
		&instance.OperationID,
	)

	observed.Ports = make([]generated.Port, len(ports))

	for index, port := range ports {
		described := generated.Port{Name: port.Name, Container: port.Container, Protocol: optionalText(port.Protocol)}

		if port.Host != 0 {
			described.Host = &port.Host
		}

		observed.Ports[index] = described
	}

	return instance, err
}
