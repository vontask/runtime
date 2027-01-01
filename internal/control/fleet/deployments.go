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
)

const describeDeployments = `
	SELECT d.id, d.application_id, d.environment_id, d.release_id, d.previous_release_id, d.state, d.cancelling,
		d.message, d.author_kind, d.author_id, d.author_name, d.created_at, d.finished_at, d.kind,
		d.failure_threshold, d.automatic_rollback, d.rollback_of, d.live, d.change_hooks, counts.total, counts.succeeded, counts.failed
	FROM deployments d
	CROSS JOIN LATERAL (
		SELECT count(*) AS total, count(*) FILTER (WHERE s.state = 'succeeded') AS succeeded,
			count(*) FILTER (WHERE s.state = 'failed') AS failed
		FROM deployment_steps s WHERE s.deployment_id = d.id
	) counts`

func (handler *Handler) ListDeployments(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	params generated.ListDeploymentsParams,
) {
	ctx := r.Context()
	statement := describeDeployments + `
		WHERE d.workspace_id = $1 AND ($2::uuid IS NULL OR d.id < $2)
			AND ($3::uuid IS NULL OR d.application_id = $3) AND ($4::uuid IS NULL OR d.environment_id = $4)
			AND ($5::text IS NULL OR d.state = $5)
			AND ` + access.ScopedClause(ctx, "d.application_id", "d.environment_id", 6) + `
		ORDER BY d.id DESC LIMIT $8`

	if err := access.Anywhere(ctx, handler.pool, workspaceID, access.OperationRead); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	before, err := httpapi.Position[uuid.UUID](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit(params.Limit)
	principal := access.Subject(ctx)
	roles := access.Allowed(ctx, access.OperationRead)

	deployments, err := collectRows(
		ctx, handler.pool, scanDeployment, "list deployments", statement,
		workspaceID, before, params.ApplicationID, params.EnvironmentID, params.State, principal, roles, limit+1,
	)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items, next, err := httpapi.Paginate(deployments, limit, func(deployment generated.Deployment) uuid.UUID {
		return deployment.ID
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.DeploymentPage{Items: items, NextCursor: next})
}

func (handler *Handler) GetDeployment(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	deploymentID uuid.UUID,
) {
	ctx := r.Context()
	deployment, err := handler.readDeployment(ctx, workspaceID, deploymentID)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	request := access.Request{
		Workspace:   workspaceID,
		Permission:  access.OperationRead,
		Scope:       deployment.ApplicationID,
		Environment: &deployment.EnvironmentID,
	}

	if err := requireResource(ctx, handler.pool, request, "deployment"); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, deployment)
}

func (handler *Handler) CreateDeployment(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	params generated.CreateDeploymentParams,
) {
	ctx := r.Context()

	var body generated.DeploymentCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var id, target uuid.UUID

	choice := deploymentChoice{live: body.Live != nil && *body.Live, hooks: body.ChangeHooks}

	if choice.hooks != nil && !choice.hooks.Valid() {
		httpapi.Fail(w, r, fault.Invalid("changeHooks must be skip, automatic, or deferred."))

		return
	}

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		id, target, err = handler.createDeployment(ctx, tx, workspaceID, body.ReleaseID, choice, params.IdempotencyKey)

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

func (handler *Handler) CancelDeployment(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	deploymentID uuid.UUID,
) {
	ctx := r.Context()

	var target uuid.UUID

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		target, err = handler.stopDeployment(ctx, tx, workspaceID, deploymentID)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	handler.settleTarget(ctx, target)

	deployment, err := handler.readDeployment(ctx, workspaceID, deploymentID)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusAccepted, deployment)
}

func (handler *Handler) ResumeDeployment(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	deploymentID generated.DeploymentPath,
) {
	ctx := r.Context()

	var target uuid.UUID

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		candidate, _, err := DescribeCandidate(ctx, tx, workspaceID, deploymentID)

		if err != nil {
			return err
		}

		request := access.Request{
			Workspace:   workspaceID,
			Permission:  access.DeploymentCreate,
			Scope:       candidate.Application,
			Environment: &candidate.Environment,
		}

		if err := requireResource(ctx, tx, request, "deployment"); err != nil {
			return err
		}

		target = candidate.Target

		return handler.LaunchDeployment(ctx, tx, workspaceID, deploymentID)
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	handler.settleTarget(ctx, target)

	deployment, err := handler.readDeployment(ctx, workspaceID, deploymentID)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusAccepted, deployment)
}

// DeclineDeployment ends a deployment that waits for approval. The caller authorises the current principal, who needs
// no permission to deploy.
func (handler *Handler) DeclineDeployment(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, id uuid.UUID) error {
	const end = `
		UPDATE deployments SET cancelling = true, state = 'cancelled', finished_at = $2,
			message = 'The deployment was rejected.'
		WHERE id = $1`

	_, _, state, err := loadCandidate(ctx, tx, workspace, id)

	if err != nil {
		return err
	}

	if state != awaiting {
		return fault.Conflict("deployment_started", "The deployment has already started or finished.")
	}

	now, err := handler.clock(ctx, tx)

	if err != nil {
		return err
	}

	// A deployment held part of the way may still have work in progress.
	if _, err := haltDeployment(ctx, tx, id, true, now); err != nil {
		return err
	}

	return runStatement(ctx, tx, "reject deployment", end, id, now)
}

// stopDeployment ends a held deployment at once and asks the reconciler to stop one that has started.
func (handler *Handler) stopDeployment(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	deployment uuid.UUID,
) (uuid.UUID, error) {
	const find = `
		SELECT d.application_id, d.environment_id, t.id, d.kind FROM deployments d
		JOIN targets t ON t.application_id = d.application_id AND t.environment_id = d.environment_id
		WHERE d.workspace_id = $1 AND d.id = $2`

	const read = "SELECT state FROM deployments WHERE id = $1"

	var application, environment, target uuid.UUID
	var kind generated.DeploymentKind

	err := tx.QueryRow(ctx, find, workspace, deployment).Scan(&application, &environment, &target, &kind)

	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, fault.Missing("deployment")
	}

	if err != nil {
		return uuid.Nil, fmt.Errorf("read deployment: %w", err)
	}

	permission := access.DeploymentCreate

	// Whoever may restart instances may stop doing so.
	if kind == generated.DeploymentKindRestart {
		permission = access.InstanceControl
	}

	request := access.Request{
		Workspace: workspace, Permission: permission, Scope: application, Environment: &environment,
	}

	if err := requireResource(ctx, tx, request, "deployment"); err != nil {
		return uuid.Nil, err
	}

	if _, err := lockTarget(ctx, tx, target, false); err != nil {
		return uuid.Nil, err
	}

	now, err := handler.clock(ctx, tx)

	if err != nil {
		return uuid.Nil, err
	}

	state, err := collectOne(ctx, tx, pgx.RowTo[string], "deployment", read, deployment)

	if err != nil {
		return uuid.Nil, err
	}

	if err := endDeployment(ctx, tx, deployment, state, now); err != nil {
		return uuid.Nil, err
	}

	return target, audit.Write(ctx, tx, audit.Record{
		Workspace:   workspace,
		Action:      "deployment.cancelled",
		Kind:        "deployment",
		Resource:    deployment,
		Scope:       application,
		Environment: &environment,
	})
}

// endDeployment cancels a deployment in this state. The caller holds its target.
func endDeployment(ctx context.Context, tx pgx.Tx, id uuid.UUID, state string, now time.Time) error {
	const flag = "UPDATE deployments SET cancelling = true WHERE id = $1"

	const end = `
		UPDATE deployments SET cancelling = true, state = 'cancelled', finished_at = $2,
			message = 'The deployment was cancelled while it waited for approval.'
		WHERE id = $1`

	switch state {
	case awaiting:
		// A deployment held part of the way may still have work in progress.
		if _, err := haltDeployment(ctx, tx, id, true, now); err != nil {
			return err
		}

		return runStatement(ctx, tx, "cancel deployment", end, id, now)
	case "pending", "running":
		return runStatement(ctx, tx, "cancel deployment", flag, id)
	default:
		return fault.Conflict("deployment_finished", "The deployment has already finished.")
	}
}

// readDeployment includes progress on each instance and authorises nothing.
func (handler *Handler) readDeployment(
	ctx context.Context,
	workspace uuid.UUID,
	id uuid.UUID,
) (generated.Deployment, error) {
	const find = describeDeployments + " WHERE d.workspace_id = $1 AND d.id = $2"

	const progress = `
		SELECT s.instance_id, s.operation_id, s.state, s.message
		FROM deployment_steps s JOIN instances i ON i.id = s.instance_id
		WHERE s.deployment_id = $1 ORDER BY i.ordinal, i.id`

	scan := func(row pgx.CollectableRow) (item generated.DeploymentStep, err error) {
		err = row.Scan(&item.InstanceID, &item.OperationID, &item.State, &item.Message)

		return item, err
	}

	deployment, err := collectOne(ctx, handler.pool, scanDeployment, "deployment", find, workspace, id)

	if err != nil {
		return generated.Deployment{}, err
	}

	steps, err := collectRows(ctx, handler.pool, scan, "read deployment steps", progress, id)

	if err != nil {
		return generated.Deployment{}, err
	}

	deployment.Steps = &steps

	return deployment, nil
}

func scanDeployment(row pgx.CollectableRow) (generated.Deployment, error) {
	var deployment generated.Deployment

	author := &deployment.Author
	progress := &deployment.Progress

	err := row.Scan(
		&deployment.ID,
		&deployment.ApplicationID,
		&deployment.EnvironmentID,
		&deployment.ReleaseID,
		&deployment.PreviousReleaseID,
		&deployment.State,
		&deployment.Cancelling,
		&deployment.Message,
		&author.Kind,
		&author.ID,
		&author.Name,
		&deployment.CreatedAt,
		&deployment.FinishedAt,
		&deployment.Kind,
		&deployment.FailureThreshold,
		&deployment.AutomaticRollback,
		&deployment.RollbackOf,
		&deployment.Live,
		&deployment.ChangeHooks,
		&progress.Total,
		&progress.Succeeded,
		&progress.Failed,
	)

	return deployment, err
}
