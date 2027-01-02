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
	"github.com/vontask/runtime/internal/control/quotas"
)

// describeTargets selects targets with their instance counts. The first parameter is the result of freshAfter.
func describeTargets() string {
	return `
		SELECT t.id, t.application_id, t.environment_id, t.replicas, t.provider, t.labels, t.max_unavailable,
			t.active_release_id, t.updated_at, counts.pending, counts.running, counts.ready, counts.unknown,
			CASE WHEN l.target_id IS NOT NULL THEN json_strip_nulls(json_build_object('state', l.state,
				'revision', l.revision, 'code', l.code, 'message', l.message, 'path', l.path,
				'deploymentId', l.deployment_id, 'updatedAt', l.updated_at)) END
		FROM targets t
		LEFT JOIN live_applications l ON l.target_id = t.id
		CROSS JOIN LATERAL (
			SELECT count(*) FILTER (WHERE i.agent_id IS NULL) AS pending,
				count(*) FILTER (WHERE ` + trustCondition(1) + ` AND o.state IN ('running', 'managed')) AS running,
				count(*) FILTER (WHERE ` + readyCondition(1) + `) AS ready,
				count(*) FILTER (WHERE i.agent_id IS NOT NULL AND NOT ` + trustCondition(1) + `) AS unknown
			FROM instances i` + observationJoins + `
			WHERE i.application_id = t.application_id AND i.environment_id = t.environment_id AND i.removed_at IS NULL
		) counts`
}

func (handler *Handler) ListTargets(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	params generated.ListTargetsParams,
) {
	ctx := r.Context()
	statement := describeTargets() + `
		WHERE t.workspace_id = $2 AND ($3::uuid IS NULL OR t.id > $3)
			AND ($4::uuid IS NULL OR t.application_id = $4) AND ($5::uuid IS NULL OR t.environment_id = $5)
			AND ($4 IS NOT NULL OR EXISTS (SELECT 1 FROM scopes s WHERE s.id = t.application_id AND s.archived_at IS NULL))
			AND ` + access.ScopedClause(ctx, "t.application_id", "t.environment_id", 6) + `
		ORDER BY t.id LIMIT $8`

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
	principal := access.Subject(ctx)
	roles := access.Allowed(ctx, access.InstanceRead)

	targets, err := collectRows(
		ctx, handler.pool, scanTarget, "list targets", statement,
		freshAfter(now), workspaceID, after, params.ApplicationID, params.EnvironmentID, principal, roles, limit+1,
	)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items, next, err := httpapi.Paginate(targets, limit, func(target generated.Target) uuid.UUID { return target.ID })

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.TargetPage{Items: items, NextCursor: next})
}

func (handler *Handler) GetTarget(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	scopeID generated.ScopeID,
	environmentID generated.EnvironmentPath,
) {
	ctx := r.Context()

	request := access.Request{
		Workspace: workspaceID, Permission: access.InstanceRead, Scope: scopeID, Environment: &environmentID,
	}

	if err := requireResource(ctx, handler.pool, request, "target"); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	target, err := handler.readTarget(ctx, workspaceID, scopeID, environmentID)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, target)
}

func (handler *Handler) PutTarget(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	scopeID generated.ScopeID,
	environmentID generated.EnvironmentPath,
) {
	ctx := r.Context()

	var body generated.TargetPut

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if body.Labels == nil {
		body.Labels = &map[string]string{}
	}

	if err := CheckLabels(*body.Labels); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var id uuid.UUID

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		id, err = handler.storeTarget(ctx, tx, workspaceID, scopeID, environmentID, body)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	handler.settleTarget(ctx, id)

	target, err := handler.readTarget(ctx, workspaceID, scopeID, environmentID)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, target)
}

func (handler *Handler) storeTarget(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	application uuid.UUID,
	environment uuid.UUID,
	body generated.TargetPut,
) (uuid.UUID, error) {
	const check = `
		SELECT s.kind = 'application', e.archived_at IS NOT NULL, s.archived_at IS NOT NULL
		FROM scopes s JOIN environments e ON e.workspace_id = s.workspace_id
		WHERE s.workspace_id = $1 AND s.id = $2 AND e.id = $3 FOR SHARE OF e, s`

	const insert = `
		INSERT INTO targets (id, workspace_id, application_id, environment_id, replicas, provider, created_at)
		VALUES ($1, $2, $3, $4, 0, $5, $6) ON CONFLICT DO NOTHING`

	const find = "SELECT id FROM targets WHERE workspace_id = $1 AND application_id = $2 AND environment_id = $3"

	const occupied = `
		SELECT EXISTS (SELECT 1 FROM instances
			WHERE application_id = $1 AND environment_id = $2 AND removed_at IS NULL)`

	const update = `
		UPDATE targets SET replicas = $2, provider = $3, labels = $4, max_unavailable = $5,
			updated_at = $6,
			replicas_author_kind = CASE WHEN replicas <> $2 THEN $7 ELSE replicas_author_kind END,
			replicas_author_id = CASE WHEN replicas <> $2 THEN $8 ELSE replicas_author_id END
		WHERE id = $1`

	request := access.Request{
		Workspace: workspace, Permission: access.TargetWrite, Scope: application, Environment: &environment,
	}

	if err := access.Require(ctx, tx, request); err != nil {
		return uuid.Nil, err
	}

	var deployable, archived, frozen bool

	// Holding the environment and the application stops them from being archived while instances are added.
	err := tx.QueryRow(ctx, check, workspace, application, environment).Scan(&deployable, &archived, &frozen)

	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, fault.Missing("environment")
	}

	if err != nil {
		return uuid.Nil, fmt.Errorf("read application: %w", err)
	}

	if !deployable {
		return uuid.Nil, fault.Unprocessable("not_application", "Only an application can have a deployment target.")
	}

	if frozen {
		return uuid.Nil, access.RefuseScope("Restore the application before changing its deployment targets.")
	}

	if archived {
		return uuid.Nil, fault.Conflict("environment_archived", "Restore the environment before changing its deployment targets.")
	}

	id, err := uuid.NewV7()

	if err != nil {
		return uuid.Nil, fmt.Errorf("create target ID: %w", err)
	}

	now, err := handler.clock(ctx, tx)

	if err != nil {
		return uuid.Nil, err
	}

	err = runStatement(ctx, tx, "create target", insert, id, workspace, application, environment, body.Provider, now)

	if err != nil {
		return uuid.Nil, err
	}

	id, err = collectOne(ctx, tx, pgx.RowTo[uuid.UUID], "target", find, workspace, application, environment)

	if err != nil {
		return uuid.Nil, err
	}

	current, err := lockTarget(ctx, tx, id, false)

	if err != nil {
		return uuid.Nil, err
	}

	if current == nil {
		return uuid.Nil, fault.Missing("target")
	}

	if current.provider != body.Provider {
		var used bool

		if err := tx.QueryRow(ctx, occupied, application, environment).Scan(&used); err != nil {
			return uuid.Nil, fmt.Errorf("read target use: %w", err)
		}

		if used {
			return uuid.Nil, fault.Conflict(
				"provider_in_use",
				"Scale to zero and wait for every instance to be removed before changing what instances run with.",
			)
		}
	}

	allowance := 1

	if body.MaxUnavailable != nil {
		allowance = *body.MaxUnavailable
	}

	var present int
	if err := tx.QueryRow(ctx, `
		SELECT count(*) FROM instances
		WHERE workspace_id = $1 AND application_id = $2 AND environment_id = $3 AND removed_at IS NULL`,
		workspace, application, environment,
	).Scan(&present); err != nil {
		return uuid.Nil, fmt.Errorf("read target instances: %w", err)
	}

	currentCount := max(current.replicas, present)
	if body.Replicas > currentCount {
		if err := quotas.Check(ctx, tx, quotas.Request{
			Workspace: workspace, Resource: quotas.ResourceInstances, Scope: application,
			Amount: int64(body.Replicas - currentCount),
		}); err != nil {
			return uuid.Nil, err
		}
	}

	author := access.Author(ctx)
	err = runStatement(
		ctx, tx, "update target", update, id, body.Replicas, body.Provider, *body.Labels, allowance, now,
		author.Kind, author.Identifier(),
	)

	if err != nil {
		return uuid.Nil, err
	}

	return id, audit.Write(ctx, tx, audit.Record{
		Workspace:   workspace,
		Action:      "target.updated",
		Kind:        "target",
		Resource:    id,
		Scope:       application,
		Environment: &environment,
		Details: map[string]any{
			"replicas":         body.Replicas,
			"previousReplicas": current.replicas,
			"provider":         body.Provider,
			"labels":           *body.Labels,
			"maxUnavailable":   allowance,
		},
	})
}

func (handler *Handler) readTarget(
	ctx context.Context,
	workspace uuid.UUID,
	application uuid.UUID,
	environment uuid.UUID,
) (generated.Target, error) {
	statement := describeTargets() + `
		WHERE t.workspace_id = $2 AND t.application_id = $3 AND t.environment_id = $4`

	now, err := handler.clock(ctx, handler.pool)

	if err != nil {
		return generated.Target{}, err
	}

	return collectOne(
		ctx, handler.pool, scanTarget, "target", statement, freshAfter(now), workspace, application, environment,
	)
}

func scanTarget(row pgx.CollectableRow) (generated.Target, error) {
	var target generated.Target

	status := &target.Status

	err := row.Scan(
		&target.ID,
		&target.ApplicationID,
		&target.EnvironmentID,
		&target.Replicas,
		&target.Provider,
		&target.Labels,
		&target.MaxUnavailable,
		&target.ActiveReleaseID,
		&target.UpdatedAt,
		&status.Pending,
		&status.Running,
		&status.Ready,
		&status.Unknown,
		&target.Live,
	)

	return target, err
}
