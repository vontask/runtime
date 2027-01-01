package fleet

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/idempotency"
	"github.com/vontask/runtime/internal/protocol"
)

// batchLimit is how many instances one request may command.
const batchLimit = 100

func (handler *Handler) RestartTarget(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	scopeID generated.ScopeID,
	environmentID generated.EnvironmentPath,
	params generated.RestartTargetParams,
) {
	ctx := r.Context()

	var id, target uuid.UUID

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		id, target, err = handler.createRestart(ctx, tx, workspaceID, scopeID, environmentID, params.IdempotencyKey)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if target != uuid.Nil {
		handler.settleTarget(ctx, target)
	}

	deployment, err := handler.readDeployment(ctx, workspaceID, id)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusCreated, deployment)
}

// createRestart returns the deployment and the target to reconcile, which is zero when a repeated key created nothing.
func (handler *Handler) createRestart(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	application uuid.UUID,
	environment uuid.UUID,
	key *string,
) (uuid.UUID, uuid.UUID, error) {
	const find = "SELECT id FROM targets WHERE workspace_id = $1 AND application_id = $2 AND environment_id = $3"

	// The digest is the one the gate judged when the release was last deployed.
	const judged = `
		SELECT release_digest FROM deployments
		WHERE workspace_id = $1 AND application_id = $2 AND environment_id = $3 AND release_id = $4
			AND kind = 'release' AND state <> 'awaiting_approval'
		ORDER BY id DESC LIMIT 1`

	const enlist = `
		INSERT INTO deployment_steps (workspace_id, deployment_id, instance_id)
		SELECT i.workspace_id, $2, i.id FROM instances i
		JOIN targets t ON t.application_id = i.application_id AND t.environment_id = i.environment_id
		JOIN agents a ON a.id = i.agent_id AND a.revoked_at IS NULL
		JOIN agent_providers p ON p.agent_id = i.agent_id AND p.name = i.provider
		WHERE t.id = $1 AND i.removed_at IS NULL AND NOT i.desired_removed AND i.desired_running
			AND i.desired_release_id IS NOT NULL AND $3::text = ANY (p.capabilities)
		RETURNING instance_id`

	request := access.Request{
		Workspace: workspace, Permission: access.InstanceControl, Scope: application, Environment: &environment,
	}

	if err := requireResource(ctx, tx, request, "target"); err != nil {
		return uuid.Nil, uuid.Nil, err
	}

	target, err := collectOne(ctx, tx, pgx.RowTo[uuid.UUID], "target", find, workspace, application, environment)

	if err != nil {
		return uuid.Nil, uuid.Nil, err
	}

	id, err := uuid.NewV7()

	if err != nil {
		return uuid.Nil, uuid.Nil, fmt.Errorf("create deployment ID: %w", err)
	}

	id, created, err := idempotency.Reserve(ctx, tx, idempotency.Claim{
		Workspace: workspace,
		Action:    "application.restart",
		Key:       key,
		Body:      map[string]any{"target": target},
		Resource:  id,
	})

	if err != nil || !created {
		return id, uuid.Nil, err
	}

	owner, err := lockTarget(ctx, tx, target, false)

	if err != nil {
		return uuid.Nil, uuid.Nil, err
	}

	if owner == nil {
		return uuid.Nil, uuid.Nil, fault.Missing("target")
	}

	now, err := handler.clock(ctx, tx)
	if err != nil {
		return uuid.Nil, uuid.Nil, err
	}

	held, err := targetHeld(ctx, tx, workspace, application, environment, now)
	if err != nil {
		return uuid.Nil, uuid.Nil, err
	}
	if held {
		return uuid.Nil, uuid.Nil, fault.Conflict("instance_held", "An instance of this target is on administrative hold.")
	}

	if owner.active == nil {
		return uuid.Nil, uuid.Nil, fault.Conflict("not_deployed", "Deploy a release before restarting the application.")
	}

	current, err := loadRollout(ctx, tx, owner)

	if err != nil {
		return uuid.Nil, uuid.Nil, err
	}

	if current != nil {
		return uuid.Nil, uuid.Nil, fault.Conflict(
			"deployment_active", "Another deployment of the application is unfinished. Wait for it or cancel it first.",
		)
	}

	digest, err := collectOne(
		ctx, tx, pgx.RowTo[string], "deployment", judged, workspace, application, environment, *owner.active,
	)

	if err != nil {
		return uuid.Nil, uuid.Nil, err
	}

	err = handler.insertDeployment(ctx, tx, owner, draft{
		id:      id,
		kind:    generated.DeploymentKindRestart,
		release: *owner.active,
		digest:  digest,
		author:  access.Current(ctx),
	})

	if err != nil {
		return uuid.Nil, uuid.Nil, err
	}

	lifecycle := string(protocol.CapabilityLifecycle)
	steps, err := collectRows(ctx, tx, pgx.RowTo[uuid.UUID], "create deployment steps", enlist, target, id, lifecycle)

	if err != nil {
		return uuid.Nil, uuid.Nil, err
	}

	if len(steps) == 0 {
		return uuid.Nil, uuid.Nil, fault.Conflict(
			"nothing_to_restart", "No instance is meant to be running on an agent whose provider can restart it.",
		)
	}

	return id, target, notifyWaiter(ctx, tx, uuid.Nil)
}

func (handler *Handler) CommandInstances(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	params generated.CommandInstancesParams,
) {
	ctx := r.Context()

	var body generated.InstanceBatch

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if count := len(body.InstanceIds); count == 0 || count > batchLimit {
		httpapi.Fail(w, r, fault.Invalid(fmt.Sprintf("Name between 1 and %d instances.", batchLimit)))

		return
	}

	// A caller who may command nothing gets one refusal and not one for each instance.
	if err := access.Reachable(ctx, handler.pool, workspaceID, access.InstanceControl); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items := make([]generated.InstanceOutcome, 0, len(body.InstanceIds))
	action := generated.InstanceCommandAction(body.Action)

	if _, err := CheckSelection(action, body.Hooks); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	for _, instance := range body.InstanceIds {
		item, err := handler.CommandMember(ctx, workspaceID, instance, action, body.Hooks, params.IdempotencyKey)

		if err != nil {
			httpapi.Fail(w, r, err)

			return
		}

		items = append(items, item)
	}

	httpapi.Respond(w, r, http.StatusOK, generated.InstanceBatchResult{Items: items})
}

// CommandMember commands one instance of a batch in its own transaction, as the context's principal. It returns an error
// only when the caller has gone, because every other failure belongs to that instance alone.
func (handler *Handler) CommandMember(
	ctx context.Context,
	workspace uuid.UUID,
	instance uuid.UUID,
	action generated.InstanceCommandAction,
	hooks *generated.HookSelection,
	key *string,
) (generated.InstanceOutcome, error) {
	if key != nil {
		derived := *key + "/" + instance.String()
		key = &derived
	}

	var operation generated.Operation

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		operation, err = handler.queueCommand(ctx, tx, workspace, instance, action, hooks, key)

		return err
	})

	if err == nil {
		return generated.InstanceOutcome{InstanceID: instance, Operation: &operation}, nil
	}

	if ctx.Err() != nil {
		return generated.InstanceOutcome{}, err
	}

	var failure *fault.Error

	if !errors.As(err, &failure) {
		slog.ErrorContext(ctx, "An instance could not be commanded.", "instance", instance, "error", err)

		failure = fault.New(http.StatusInternalServerError, "internal", "Runtime could not queue the command.")
	}

	result := audit.Failed

	switch failure.Status {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusTooManyRequests:
		result = audit.Denied
	}

	// The request as a whole succeeds, so nothing else audits this refusal.
	handler.reportRefusal(ctx, audit.Record{
		Workspace: workspace,
		Action:    "instance.commanded",
		Kind:      "instance",
		Resource:  instance,
		Outcome:   result,
		Code:      failure.Code,
	})

	refusal := &generated.InstanceRefusal{Code: failure.Code, Message: failure.Message}

	return generated.InstanceOutcome{InstanceID: instance, Error: refusal}, nil
}
