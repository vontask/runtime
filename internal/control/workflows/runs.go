package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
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
)

// originRecord is one reason an instance was targeted by a run.
type originRecord struct {
	Kind generated.WorkflowTargetKind `json:"kind"`

	ID uuid.UUID `json:"id"`

	Name *string `json:"name,omitempty"`
}

// resolvedTarget is one instance chosen for a run, with every target that produced it.
type resolvedTarget struct {
	instance uuid.UUID

	application uuid.UUID

	environment uuid.UUID

	name string

	ordinal int

	origins []originRecord
}

type runSpec struct {
	trigger generated.WorkflowTrigger

	batchSize int

	failureLimit int

	scheduleID *uuid.UUID

	scheduledFor *time.Time

	retryOf *uuid.UUID

	// targets fixes the instances instead of resolving the workflow's targets again.
	targets []resolvedTarget
}

func (handler *Handler) resolveTargets(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	workflow workflowRecord,
) ([]resolvedTarget, error) {
	type chosen struct {
		member Member

		origins []originRecord
	}

	byInstance := map[uuid.UUID]*chosen{}
	order := []uuid.UUID{}

	add := func(member Member, origin originRecord) {
		existing, ok := byInstance[member.Instance]

		if !ok {
			existing = &chosen{member: member}
			byInstance[member.Instance] = existing
			order = append(order, member.Instance)
		}

		for _, known := range existing.origins {
			if known.Kind == origin.Kind && known.ID == origin.ID {
				return
			}
		}

		existing.origins = append(existing.origins, origin)
	}

	for _, target := range workflow.targets {
		name := target.name
		origin := originRecord{Kind: target.kind, ID: target.targetID}

		if name != "" {
			origin.Name = &name
		}

		if target.kind == generated.WorkflowTargetKindScope {
			members, err := handler.membership.Instances(ctx, source, workspace, target.targetID)

			if err != nil {
				return nil, err
			}

			for _, member := range members {
				add(member, origin)
			}

			continue
		}

		member, found, err := readTargetInstance(ctx, source, workspace, target.targetID)

		if err != nil {
			return nil, err
		}

		if !found {
			continue
		}

		instanceOrigin := origin

		if instanceOrigin.Name == nil {
			value := member.Name
			instanceOrigin.Name = &value
		}

		add(member, instanceOrigin)
	}

	resolved := make([]resolvedTarget, 0, len(order))

	for _, instance := range order {
		item := byInstance[instance]
		resolved = append(resolved, resolvedTarget{
			instance: item.member.Instance, application: item.member.Application,
			environment: item.member.Environment, name: item.member.Name, ordinal: item.member.Ordinal,
			origins: item.origins,
		})
	}

	slices.SortFunc(resolved, func(first resolvedTarget, second resolvedTarget) int {
		if first.ordinal != second.ordinal {
			return first.ordinal - second.ordinal
		}

		return compareUUID(first.instance, second.instance)
	})

	return resolved, nil
}

func compareUUID(first uuid.UUID, second uuid.UUID) int {
	for index := range first {
		if first[index] != second[index] {
			if first[index] < second[index] {
				return -1
			}

			return 1
		}
	}

	return 0
}

func readTargetInstance(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	instance uuid.UUID,
) (Member, bool, error) {
	const statement = `
		SELECT i.id, i.application_id, i.environment_id, i.name, i.ordinal
		FROM instances i WHERE i.workspace_id = $1 AND i.id = $2 AND i.removed_at IS NULL`

	var member Member

	err := source.QueryRow(ctx, statement, workspace, instance).Scan(
		&member.Instance, &member.Application, &member.Environment, &member.Name, &member.Ordinal,
	)

	if errors.Is(err, pgx.ErrNoRows) {
		return Member{}, false, nil
	}

	if err != nil {
		return Member{}, false, fmt.Errorf("read workflow target instance: %w", err)
	}

	return member, true, nil
}

const runColumns = `r.id, r.workspace_id, r.workflow_id, r.trigger, r.state, r.cancelling, r.code, r.message,
	r.author_kind, r.author_id, r.author_name, r.author_owner_id, r.author_owner_name, r.batch_size, r.failure_limit,
	r.total, r.schedule_id, r.scheduled_for, r.retry_of, r.created_at, r.started_at, r.finished_at`

// runRecord is one stored run without its details.
type runRecord struct {
	id uuid.UUID

	workspace uuid.UUID

	workflow uuid.UUID

	trigger generated.WorkflowTrigger

	state generated.WorkflowRunState

	cancelling bool

	code *string

	message *string

	author authorRecord

	batchSize int

	failureLimit int

	total int

	scheduleID *uuid.UUID

	scheduledFor *time.Time

	retryOf *uuid.UUID

	createdAt time.Time

	startedAt *time.Time

	finishedAt *time.Time
}

func scanRun(row pgx.CollectableRow) (runRecord, error) {
	var run runRecord
	author := &run.author

	err := row.Scan(
		&run.id, &run.workspace, &run.workflow, &run.trigger, &run.state, &run.cancelling, &run.code, &run.message,
		&author.kind, &author.id, &author.name, &author.ownerID, &author.ownerName, &run.batchSize,
		&run.failureLimit, &run.total, &run.scheduleID, &run.scheduledFor, &run.retryOf, &run.createdAt,
		&run.startedAt, &run.finishedAt,
	)

	return run, err
}

func (run runRecord) describe() generated.WorkflowRun {
	return generated.WorkflowRun{
		ID: run.id, WorkflowID: run.workflow, Trigger: run.trigger, State: run.state, Cancelling: run.cancelling,
		Code: run.code, Message: run.message, ScheduleID: run.scheduleID, ScheduledFor: run.scheduledFor,
		RetryOf: run.retryOf, Author: run.author.actor(), Total: run.total, BatchSize: run.batchSize,
		FailureLimit: run.failureLimit, CreatedAt: run.createdAt, StartedAt: run.startedAt, FinishedAt: run.finishedAt,
	}
}

func loadRun(ctx context.Context, source database.Source, workspace uuid.UUID, id uuid.UUID) (runRecord, error) {
	const statement = "SELECT " + runColumns + " FROM workflow_runs r WHERE r.workspace_id = $1 AND r.id = $2"

	rows, err := source.Query(ctx, statement, workspace, id)

	if err != nil {
		return runRecord{}, fmt.Errorf("read workflow run: %w", err)
	}

	run, err := pgx.CollectExactlyOneRow(rows, scanRun)

	if errors.Is(err, pgx.ErrNoRows) {
		return runRecord{}, fault.Missing("workflow run")
	}

	if err != nil {
		return runRecord{}, fmt.Errorf("read workflow run: %w", err)
	}

	return run, nil
}

type runStepRecord struct {
	runID uuid.UUID

	workspace uuid.UUID

	position int

	kind generated.WorkflowStepKind

	action *string

	command *string

	label *string

	releaseID *uuid.UUID

	seconds *int

	timeoutSeconds int

	retries int

	state generated.WorkflowStepState

	attempt int

	code *string

	message *string

	startedAt *time.Time

	finishedAt *time.Time
}

func (step runStepRecord) config() stepRecord {
	return stepRecord{
		position: step.position, kind: step.kind, action: step.action, command: step.command, label: step.label,
		releaseID: step.releaseID, seconds: step.seconds, timeoutSeconds: step.timeoutSeconds, retries: step.retries,
	}
}

func loadRunSteps(ctx context.Context, source database.Source, run uuid.UUID) ([]runStepRecord, error) {
	const statement = `
		SELECT run_id, workspace_id, position, kind, action, command, label, release_id, seconds, timeout_seconds,
			retries, state, attempt, code, message, started_at, finished_at
		FROM workflow_run_steps WHERE run_id = $1 ORDER BY position`

	rows, err := source.Query(ctx, statement, run)

	if err != nil {
		return nil, fmt.Errorf("read run steps: %w", err)
	}

	steps, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (runStepRecord, error) {
		var step runStepRecord
		var kind, state string

		err := row.Scan(
			&step.runID, &step.workspace, &step.position, &kind, &step.action, &step.command, &step.label,
			&step.releaseID, &step.seconds, &step.timeoutSeconds, &step.retries, &state, &step.attempt, &step.code,
			&step.message, &step.startedAt, &step.finishedAt,
		)

		step.kind = generated.WorkflowStepKind(kind)
		step.state = generated.WorkflowStepState(state)

		return step, err
	})

	if err != nil {
		return nil, fmt.Errorf("read run steps: %w", err)
	}

	return steps, nil
}

type runTargetRecord struct {
	instance uuid.UUID

	application uuid.UUID

	environment uuid.UUID

	name string

	ordinal int

	provenance []originRecord
}

func loadRunTargets(ctx context.Context, source database.Source, run uuid.UUID) ([]runTargetRecord, error) {
	const statement = `
		SELECT instance_id, application_id, environment_id, instance_name, ordinal, provenance
		FROM workflow_run_targets WHERE run_id = $1 ORDER BY ordinal, instance_id`

	rows, err := source.Query(ctx, statement, run)

	if err != nil {
		return nil, fmt.Errorf("read run targets: %w", err)
	}

	targets, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (runTargetRecord, error) {
		var target runTargetRecord
		var provenance []byte

		err := row.Scan(
			&target.instance, &target.application, &target.environment, &target.name, &target.ordinal, &provenance,
		)

		if err == nil {
			err = json.Unmarshal(provenance, &target.provenance)
		}

		return target, err
	})

	if err != nil {
		return nil, fmt.Errorf("read run targets: %w", err)
	}

	return targets, nil
}

type resultRecord struct {
	position int

	instance uuid.UUID

	state generated.WorkflowResultState

	attempt int

	code *string

	message *string

	operationID *uuid.UUID

	deploymentID *uuid.UUID

	backupID *uuid.UUID

	startedAt *time.Time

	finishedAt *time.Time
}

func loadResults(ctx context.Context, source database.Source, run uuid.UUID) ([]resultRecord, error) {
	const statement = `
		SELECT r.position, r.instance_id, r.state, r.attempt, r.code, r.message, r.operation_id, r.deployment_id,
			r.backup_id, r.started_at, r.finished_at
		FROM workflow_instance_results r
		JOIN workflow_run_targets t ON t.run_id = r.run_id AND t.instance_id = r.instance_id
		WHERE r.run_id = $1 ORDER BY r.position, t.ordinal, r.instance_id`

	rows, err := source.Query(ctx, statement, run)

	if err != nil {
		return nil, fmt.Errorf("read run results: %w", err)
	}

	results, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (resultRecord, error) {
		var result resultRecord
		var state string

		err := row.Scan(
			&result.position, &result.instance, &state, &result.attempt, &result.code, &result.message,
			&result.operationID, &result.deploymentID, &result.backupID, &result.startedAt, &result.finishedAt,
		)

		result.state = generated.WorkflowResultState(state)

		return result, err
	})

	if err != nil {
		return nil, fmt.Errorf("read run results: %w", err)
	}

	return results, nil
}

func (handler *Handler) CreateWorkflowRun(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID uuid.UUID,
	workflowID uuid.UUID,
	params generated.CreateWorkflowRunParams,
) {
	ctx := r.Context()

	var body generated.WorkflowRunCreate

	if r.ContentLength != 0 {
		if err := httpapi.Decode(r, &body); err != nil {
			httpapi.Fail(w, r, err)

			return
		}
	}

	if body.BatchSize != nil && (*body.BatchSize < 1 || *body.BatchSize > 1000) {
		httpapi.Fail(w, r, fault.Invalid("A batch size must be between 1 and 1000."))

		return
	}

	if body.FailureLimit != nil && (*body.FailureLimit < 0 || *body.FailureLimit > 100000) {
		httpapi.Fail(w, r, fault.Invalid("A failure limit must be between 0 and 100000."))

		return
	}

	var id uuid.UUID

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		workflow, err := loadWorkflow(ctx, tx, workspaceID, workflowID)

		if err != nil {
			return err
		}

		if err := requireWorkflowPermission(ctx, tx, workspaceID, workflow, access.ScheduleManage); err != nil {
			return err
		}

		if !workflow.enabled {
			return fault.Conflict("workflow_disabled", "Enable the workflow before running it.")
		}

		batchSize := workflow.batchSize
		failureLimit := workflow.failureLimit

		if body.BatchSize != nil {
			batchSize = *body.BatchSize
		}

		if body.FailureLimit != nil {
			failureLimit = *body.FailureLimit
		}

		id, err = handler.createRun(ctx, tx, workspaceID, workflow, runSpec{
			trigger: generated.WorkflowTriggerManual, batchSize: batchSize, failureLimit: failureLimit,
		}, idempotency.Claim{
			Action: "workflow.run.create", Key: params.IdempotencyKey,
			Body: map[string]any{"workflowId": workflowID, "options": body},
		})

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	run, err := loadRun(ctx, handler.pool, workspaceID, id)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	handler.Wake()

	httpapi.Respond(w, r, http.StatusAccepted, run.describe())
}

// createRun records one queued run and its fixed targets, steps, and result rows. The caller has authorised.
func (handler *Handler) createRun(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	workflow workflowRecord,
	spec runSpec,
	claim idempotency.Claim,
) (uuid.UUID, error) {
	id, err := uuid.NewV7()

	if err != nil {
		return uuid.Nil, fmt.Errorf("create run ID: %w", err)
	}

	claim.Workspace = workspace
	claim.Resource = id

	reserved, fresh, err := idempotency.Reserve(ctx, tx, claim)

	if err != nil {
		return uuid.Nil, err
	}

	if !fresh {
		return reserved, nil
	}

	targets := spec.targets

	if targets == nil {
		targets, err = handler.resolveTargets(ctx, tx, workspace, workflow)

		if err != nil {
			return uuid.Nil, err
		}
	}

	now, err := readNow(ctx, tx)

	if err != nil {
		return uuid.Nil, err
	}

	author := currentAuthor(ctx)

	if err := insertRun(ctx, tx, workspace, reserved, workflow, spec, targets, author, now); err != nil {
		return uuid.Nil, err
	}

	action := "workflow.run.created"

	if spec.trigger == generated.WorkflowTriggerRetry {
		action = "workflow.run.retried"
	}

	details := map[string]any{
		"workflowId": workflow.id, "trigger": spec.trigger, "total": len(targets),
		"batchSize": spec.batchSize, "failureLimit": spec.failureLimit,
	}

	if spec.scheduleID != nil {
		details["scheduleId"] = *spec.scheduleID
	}

	if spec.retryOf != nil {
		details["retryOf"] = *spec.retryOf
	}

	if err := audit.Write(ctx, tx, audit.Record{
		Workspace: workspace, Action: action, Kind: "workflow_run", Resource: reserved, Scope: workflow.scope,
		Details: details,
	}); err != nil {
		return uuid.Nil, err
	}

	return reserved, nil
}

func insertRun(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	id uuid.UUID,
	workflow workflowRecord,
	spec runSpec,
	targets []resolvedTarget,
	author authorRecord,
	now time.Time,
) error {
	const statement = `
		INSERT INTO workflow_runs (id, workspace_id, workflow_id, trigger, state, author_kind, author_id,
			author_name, author_owner_id, author_owner_name, batch_size, failure_limit, total, schedule_id,
			scheduled_for, retry_of, created_at)
		VALUES ($1, $2, $3, $4, 'queued', $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16)`

	if _, err := tx.Exec(
		ctx, statement, id, workspace, workflow.id, string(spec.trigger), author.kind, author.id, author.name,
		author.ownerID, author.ownerName, spec.batchSize, spec.failureLimit, len(targets), spec.scheduleID,
		spec.scheduledFor, spec.retryOf, now,
	); err != nil {
		return fmt.Errorf("create run: %w", err)
	}

	for index, target := range targets {
		provenance, err := json.Marshal(target.origins)

		if err != nil {
			return fmt.Errorf("encode target provenance: %w", err)
		}

		if _, err := tx.Exec(
			ctx,
			`INSERT INTO workflow_run_targets (run_id, instance_id, workspace_id, ordinal, application_id,
				environment_id, instance_name, provenance) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
			id, target.instance, workspace, index, target.application, target.environment, target.name, provenance,
		); err != nil {
			return fmt.Errorf("record run target: %w", err)
		}
	}

	const stepStatement = `
		INSERT INTO workflow_run_steps (run_id, workspace_id, position, kind, action, command, label, release_id,
			seconds, timeout_seconds, retries, state)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, 'pending')`

	for _, step := range workflow.steps {
		if _, err := tx.Exec(
			ctx, stepStatement, id, workspace, step.position, string(step.kind), step.action, step.command,
			step.label, step.releaseID, step.seconds, step.timeoutSeconds, step.retries,
		); err != nil {
			return fmt.Errorf("record run step: %w", err)
		}
	}

	positions := make([]int, len(workflow.steps))

	for index, step := range workflow.steps {
		positions[index] = step.position
	}

	instances := make([]uuid.UUID, len(targets))

	for index, target := range targets {
		instances[index] = target.instance
	}

	if len(positions) > 0 && len(instances) > 0 {
		if _, err := tx.Exec(
			ctx,
			`INSERT INTO workflow_instance_results (run_id, workspace_id, position, instance_id, state)
			 SELECT $1, $2, step.position, target.instance_id, 'pending'
			 FROM unnest($3::int[]) AS step (position) CROSS JOIN unnest($4::uuid[]) AS target (instance_id)`,
			id, workspace, positions, instances,
		); err != nil {
			return fmt.Errorf("record run results: %w", err)
		}
	}

	return nil
}

func (handler *Handler) ListWorkflowRuns(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID uuid.UUID,
	params generated.ListWorkflowRunsParams,
) {
	ctx := r.Context()
	statement := `
		SELECT ` + runColumns + ` FROM workflow_runs r
		JOIN workflows w ON w.id = r.workflow_id AND w.workspace_id = r.workspace_id
		WHERE r.workspace_id = $1 AND ($2::uuid IS NULL OR r.id < $2)
			AND ($3::uuid IS NULL OR r.workflow_id = $3)
			AND ($4::uuid IS NULL OR EXISTS (
				SELECT 1 FROM workflow_run_targets t WHERE t.run_id = r.id AND t.instance_id = $4))
			AND ($5::text IS NULL OR r.state = $5)
			AND (` + access.ScopedClause(ctx, "w.scope_id", "NULL::uuid", 6) + `
				OR EXISTS (SELECT 1 FROM workflow_run_targets t
					WHERE t.run_id = r.id AND ` + access.ScopedClause(ctx, "t.application_id", "t.environment_id", 6) + `))
		ORDER BY r.id DESC LIMIT $8`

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

	var state *string

	if params.State != nil {
		value := string(*params.State)
		state = &value
	}

	rows, err := handler.pool.Query(
		ctx, statement, workspaceID, before, params.WorkflowID, params.InstanceID, state, principal, roles, limit+1,
	)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list workflow runs: %w", err))

		return
	}

	found, err := pgx.CollectRows(rows, scanRun)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list workflow runs: %w", err))

		return
	}

	items, next, err := httpapi.Paginate(found, limit, func(item runRecord) uuid.UUID { return item.id })

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	described := make([]generated.WorkflowRun, len(items))

	for index, item := range items {
		described[index] = item.describe()
	}

	httpapi.Respond(w, r, http.StatusOK, generated.WorkflowRunPage{Items: described, NextCursor: next})
}

func (handler *Handler) GetWorkflowRun(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID uuid.UUID,
	runID uuid.UUID,
) {
	ctx := r.Context()
	run, err := loadRun(ctx, handler.pool, workspaceID, runID)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	workflow, err := loadWorkflow(ctx, handler.pool, workspaceID, run.workflow)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	targets, err := loadRunTargets(ctx, handler.pool, runID)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if err := authorizeRunRead(ctx, handler.pool, workspaceID, workflow.scope, targets); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	steps, err := loadRunSteps(ctx, handler.pool, runID)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	results, err := loadResults(ctx, handler.pool, runID)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	described := run.describe()
	stepItems := make([]generated.WorkflowStepResult, len(steps))

	for index, step := range steps {
		stepItems[index] = generated.WorkflowStepResult{
			Position: step.position, Kind: step.kind, State: step.state, Attempt: step.attempt,
			Code: step.code, Message: step.message, StartedAt: step.startedAt, FinishedAt: step.finishedAt,
		}
	}

	targetItems := make([]generated.WorkflowRunTarget, len(targets))

	for index, target := range targets {
		origins := make([]generated.WorkflowTargetOrigin, len(target.provenance))

		for position, origin := range target.provenance {
			origins[position] = generated.WorkflowTargetOrigin{Kind: origin.Kind, ID: origin.ID, Name: origin.Name}
		}

		targetItems[index] = generated.WorkflowRunTarget{
			InstanceID: target.instance, ApplicationID: target.application, EnvironmentID: target.environment,
			Name: target.name, Origins: origins,
		}
	}

	resultItems := make([]generated.WorkflowInstanceResult, len(results))

	for index, result := range results {
		resultItems[index] = generated.WorkflowInstanceResult{
			Position: result.position, InstanceID: result.instance, State: result.state, Attempt: result.attempt,
			Code: result.code, Message: result.message, OperationID: result.operationID,
			DeploymentID: result.deploymentID, BackupID: result.backupID, StartedAt: result.startedAt,
			FinishedAt: result.finishedAt,
		}
	}

	described.Steps = &stepItems
	described.Targets = &targetItems
	described.Results = &resultItems

	httpapi.Respond(w, r, http.StatusOK, described)
}

func authorizeRunRead(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	scope uuid.UUID,
	targets []runTargetRecord,
) error {
	err := access.Require(ctx, source, access.Request{
		Workspace: workspace, Permission: access.OperationRead, Scope: scope,
	})

	if err == nil {
		return nil
	}

	var failure *fault.Error

	if !errors.As(err, &failure) || failure.Status != http.StatusForbidden && failure.Status != http.StatusNotFound {
		return err
	}

	visible := false

	for _, target := range targets {
		environment := target.environment

		attempt := access.Require(ctx, source, access.Request{
			Workspace: workspace, Permission: access.OperationRead, Scope: target.application, Environment: &environment,
		})

		if attempt == nil {
			return nil
		}

		var denied *fault.Error

		if errors.As(attempt, &denied) && denied.Status == http.StatusForbidden {
			visible = true
		}
	}

	if visible {
		return fault.Forbidden("You need the operation.read permission here.")
	}

	return fault.Missing("workflow run")
}

func (handler *Handler) CancelWorkflowRun(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID uuid.UUID,
	runID uuid.UUID,
) {
	ctx := r.Context()

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		const lock = "SELECT id FROM workflow_runs WHERE workspace_id = $1 AND id = $2 FOR UPDATE"

		var held uuid.UUID

		err := tx.QueryRow(ctx, lock, workspaceID, runID).Scan(&held)

		if errors.Is(err, pgx.ErrNoRows) {
			return fault.Missing("workflow run")
		}

		if err != nil {
			return fmt.Errorf("lock workflow run: %w", err)
		}

		run, err := loadRun(ctx, tx, workspaceID, runID)

		if err != nil {
			return err
		}

		workflow, err := loadWorkflow(ctx, tx, workspaceID, run.workflow)

		if err != nil {
			return err
		}

		if err := requireWorkflowPermission(ctx, tx, workspaceID, workflow, access.ScheduleManage); err != nil {
			return err
		}

		now, err := readNow(ctx, tx)

		if err != nil {
			return err
		}

		switch run.state {
		case generated.WorkflowRunStateQueued:
			if _, err := tx.Exec(
				ctx,
				`UPDATE workflow_runs SET state = 'cancelled', cancelling = true, code = 'cancelled',
					message = 'The run was cancelled before it started.', finished_at = $3
				 WHERE workspace_id = $1 AND id = $2`,
				workspaceID, runID, now,
			); err != nil {
				return fmt.Errorf("cancel workflow run: %w", err)
			}

			if _, err := tx.Exec(
				ctx,
				`UPDATE workflow_run_steps SET state = 'cancelled', code = 'cancelled',
					message = 'The run was cancelled before this step ran.', finished_at = $2
				 WHERE run_id = $1 AND state IN ('pending', 'running')`,
				runID, now,
			); err != nil {
				return fmt.Errorf("cancel workflow steps: %w", err)
			}

			if _, err := tx.Exec(
				ctx,
				`UPDATE workflow_instance_results SET state = 'cancelled', code = 'cancelled',
					message = 'The run was cancelled before this step ran.', finished_at = $2
				 WHERE run_id = $1 AND state IN ('pending', 'running')`,
				runID, now,
			); err != nil {
				return fmt.Errorf("cancel workflow results: %w", err)
			}

			return audit.Write(ctx, tx, audit.Record{
				Workspace: workspaceID, Action: "workflow.run.cancelled", Kind: "workflow_run", Resource: runID,
				Scope: workflow.scope, Details: map[string]any{"workflowId": run.workflow, "state": "queued"},
			})
		case generated.WorkflowRunStateRunning:
			if run.cancelling {
				return nil
			}

			if _, err := tx.Exec(
				ctx, "UPDATE workflow_runs SET cancelling = true WHERE workspace_id = $1 AND id = $2", workspaceID, runID,
			); err != nil {
				return fmt.Errorf("request workflow cancellation: %w", err)
			}

			return audit.Write(ctx, tx, audit.Record{
				Workspace: workspaceID, Action: "workflow.run.cancel_requested", Kind: "workflow_run",
				Resource: runID, Scope: workflow.scope,
				Details: map[string]any{"workflowId": run.workflow, "state": run.state},
			})
		default:
			return fault.Conflict("workflow_run_finished", "The workflow run has already finished.")
		}
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	handler.Wake()

	run, err := loadRun(ctx, handler.pool, workspaceID, runID)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusAccepted, run.describe())
}

func (handler *Handler) RetryWorkflowRun(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID uuid.UUID,
	runID uuid.UUID,
	params generated.RetryWorkflowRunParams,
) {
	ctx := r.Context()

	var body generated.WorkflowRunCreate

	if r.ContentLength != 0 {
		if err := httpapi.Decode(r, &body); err != nil {
			httpapi.Fail(w, r, err)

			return
		}
	}

	if body.BatchSize != nil && (*body.BatchSize < 1 || *body.BatchSize > 1000) {
		httpapi.Fail(w, r, fault.Invalid("A batch size must be between 1 and 1000."))

		return
	}

	if body.FailureLimit != nil && (*body.FailureLimit < 0 || *body.FailureLimit > 100000) {
		httpapi.Fail(w, r, fault.Invalid("A failure limit must be between 0 and 100000."))

		return
	}

	var id uuid.UUID

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		original, err := loadRun(ctx, tx, workspaceID, runID)

		if err != nil {
			return err
		}

		workflow, err := loadWorkflow(ctx, tx, workspaceID, original.workflow)

		if err != nil {
			return err
		}

		if err := requireWorkflowPermission(ctx, tx, workspaceID, workflow, access.ScheduleManage); err != nil {
			return err
		}

		const failed = `
			SELECT DISTINCT instance_id FROM workflow_instance_results
			WHERE workspace_id = $1 AND run_id = $2 AND state IN ('failed', 'refused')
			ORDER BY instance_id`

		rows, err := tx.Query(ctx, failed, workspaceID, runID)

		if err != nil {
			return fmt.Errorf("read failed instances: %w", err)
		}

		chosen, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])

		if err != nil {
			return fmt.Errorf("read failed instances: %w", err)
		}

		if len(chosen) == 0 {
			return fault.Conflict("nothing_to_retry", "The workflow run has no failed or refused instances to retry.")
		}

		targets, err := loadRunTargets(ctx, tx, runID)

		if err != nil {
			return err
		}

		selected := make([]resolvedTarget, 0, len(chosen))

		for _, target := range targets {
			if !slices.Contains(chosen, target.instance) {
				continue
			}

			selected = append(selected, resolvedTarget{
				instance: target.instance, application: target.application, environment: target.environment,
				name: target.name, ordinal: target.ordinal, origins: target.provenance,
			})
		}

		batchSize := original.batchSize
		failureLimit := original.failureLimit

		if body.BatchSize != nil {
			batchSize = *body.BatchSize
		}

		if body.FailureLimit != nil {
			failureLimit = *body.FailureLimit
		}

		retryOf := runID

		id, err = handler.createRun(ctx, tx, workspaceID, workflow, runSpec{
			trigger: generated.WorkflowTriggerRetry, batchSize: batchSize, failureLimit: failureLimit,
			retryOf: &retryOf, targets: selected,
		}, idempotency.Claim{
			Action: "workflow.run.retry", Key: params.IdempotencyKey,
			Body: map[string]any{"runId": runID, "options": body},
		})

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	handler.Wake()

	run, err := loadRun(ctx, handler.pool, workspaceID, id)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusAccepted, run.describe())
}
