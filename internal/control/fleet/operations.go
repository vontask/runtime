package fleet

import (
	"context"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

const (
	describeOperations = `
		SELECT o.id, o.kind, o.state, o.instance_id, i.application_id, i.environment_id, o.agent_id, o.deployment_id,
			o.release_id, o.attempt, o.max_attempts, o.cancelling, o.code, o.message, o.rolled_back, o.author_kind,
			o.author_id, o.author_name, o.created_at, o.started_at, o.finished_at, o.change_hooks
		FROM operations o JOIN instances i ON i.id = o.instance_id`

	recentEvents = 200
)

func (handler *Handler) ListOperations(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	params generated.ListOperationsParams,
) {
	ctx := r.Context()
	statement := describeOperations + `
		WHERE o.workspace_id = $1 AND ($2::uuid IS NULL OR o.id < $2)
			AND ($3::uuid IS NULL OR i.application_id = $3) AND ($4::uuid IS NULL OR i.environment_id = $4)
			AND ($5::uuid IS NULL OR o.agent_id = $5) AND ($6::uuid IS NULL OR o.instance_id = $6)
			AND ($7::uuid IS NULL OR o.deployment_id = $7) AND ($8::text IS NULL OR o.state = $8)
			AND ` + access.ScopedInstanceClause(ctx, "i.id", "i.application_id", "i.environment_id", 9) + `
		ORDER BY o.id DESC LIMIT $11`

	if err := access.Reachable(ctx, handler.pool, workspaceID, access.OperationRead); err != nil {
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

	operations, err := collectRows(
		ctx, handler.pool, scanOperation, "list operations", statement,
		workspaceID, before, params.ApplicationID, params.EnvironmentID, params.AgentID, params.InstanceID,
		params.DeploymentID, params.State, principal, roles, limit+1,
	)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if err := attachTakeovers(ctx, handler.pool, workspaceID, operations); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items, next, err := httpapi.Paginate(operations, limit, func(operation generated.Operation) uuid.UUID {
		return operation.ID
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.OperationPage{Items: items, NextCursor: next})
}

func (handler *Handler) GetOperation(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	operationID uuid.UUID,
) {
	const attempts = `
		SELECT attempt, agent_id, state, code, message, started_at, finished_at, coalesce(evidence_phase, ''),
			evidence_status, evidence_code, coalesce(evidence_at, started_at)
		FROM operation_attempts
		WHERE operation_id = $1 ORDER BY attempt`

	const history = `
		SELECT attempt, sequence, stage, message, at, hook, procedure FROM (
			SELECT * FROM operation_events WHERE operation_id = $1 ORDER BY attempt DESC, sequence DESC LIMIT $2
		) recent ORDER BY attempt, sequence`

	ctx := r.Context()
	operation, err := readOperation(ctx, handler.pool, workspaceID, operationID)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	request := access.Request{
		Workspace:   workspaceID,
		Permission:  access.OperationRead,
		Scope:       operation.ApplicationID,
		Environment: &operation.EnvironmentID,
		Instance:    operation.InstanceID,
	}

	if err := requireResource(ctx, handler.pool, request, "operation"); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	tries, err := collectRows(ctx, handler.pool, scanAttempt, "read operation attempts", attempts, operationID)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	events, err := collectRows(
		ctx, handler.pool, scanEvent, "read operation events", history, operationID, recentEvents,
	)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	operation.Attempts = &tries
	operation.Events = &events

	httpapi.Respond(w, r, http.StatusOK, operation)
}

// readOperation authorises nothing.
func readOperation(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	id uuid.UUID,
) (generated.Operation, error) {
	const statement = describeOperations + " WHERE o.workspace_id = $1 AND o.id = $2"

	operation, err := collectOne(ctx, source, scanOperation, "operation", statement, workspace, id)

	if err != nil {
		return generated.Operation{}, err
	}

	operations := []generated.Operation{operation}

	if err := attachTakeovers(ctx, source, workspace, operations); err != nil {
		return generated.Operation{}, err
	}

	return operations[0], nil
}

func scanOperation(row pgx.CollectableRow) (generated.Operation, error) {
	var operation generated.Operation

	author := &operation.Author

	var outcomes []generated.ChangeHookOutcome

	err := row.Scan(
		&operation.ID,
		&operation.Kind,
		&operation.State,
		&operation.InstanceID,
		&operation.ApplicationID,
		&operation.EnvironmentID,
		&operation.AgentID,
		&operation.DeploymentID,
		&operation.ReleaseID,
		&operation.Attempt,
		&operation.MaxAttempts,
		&operation.Cancelling,
		&operation.Code,
		&operation.Message,
		&operation.RolledBack,
		&author.Kind,
		&author.ID,
		&author.Name,
		&operation.CreatedAt,
		&operation.StartedAt,
		&operation.FinishedAt,
		&outcomes,
	)

	if len(outcomes) > 0 {
		operation.ChangeHooks = &outcomes
	}

	return operation, err
}

func scanAttempt(row pgx.CollectableRow) (generated.OperationAttempt, error) {
	var attempt generated.OperationAttempt
	var evidence generated.AttemptEvidence

	err := row.Scan(
		&attempt.Attempt,
		&attempt.AgentID,
		&attempt.State,
		&attempt.Code,
		&attempt.Message,
		&attempt.StartedAt,
		&attempt.FinishedAt,
		&evidence.Phase,
		&evidence.Status,
		&evidence.Code,
		&evidence.ReceivedAt,
	)

	attempt.Evidence = describeEvidence(attempt, evidence)

	return attempt, err
}

func scanEvent(row pgx.CollectableRow) (generated.OperationEvent, error) {
	var event generated.OperationEvent

	err := row.Scan(&event.Attempt, &event.Sequence, &event.Stage, &event.Message, &event.At, &event.Hook,
		&event.Procedure)

	return event, err
}
