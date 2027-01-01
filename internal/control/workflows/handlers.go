package workflows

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
)

func readNow(ctx context.Context, source database.Source) (time.Time, error) {
	var now time.Time

	if err := source.QueryRow(ctx, "SELECT clock_timestamp()").Scan(&now); err != nil {
		return time.Time{}, fmt.Errorf("read database clock: %w", err)
	}

	return now, nil
}

func (handler *Handler) ListWorkflows(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID uuid.UUID,
	params generated.ListWorkflowsParams,
) {
	ctx := r.Context()
	statement := `
		SELECT ` + workflowColumns + ` FROM workflows w
		WHERE w.workspace_id = $1 AND ($2::uuid IS NULL OR w.id < $2)
			AND ($3::uuid IS NULL OR EXISTS (
				SELECT 1 FROM scopes s WHERE s.workspace_id = $1 AND s.id = w.scope_id AND $3 = ANY (s.lineage)))
			AND ($4::bool IS NULL OR w.enabled = $4)
			AND ` + access.ScopedClause(ctx, "w.scope_id", "NULL::uuid", 5) + `
		ORDER BY w.id DESC LIMIT $7`

	if err := access.Anywhere(ctx, handler.pool, workspaceID, access.ScheduleManage); err != nil {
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
	roles := access.Allowed(ctx, access.ScheduleManage)

	rows, err := handler.pool.Query(
		ctx, statement, workspaceID, before, params.ScopeID, params.Enabled, principal, roles, limit+1,
	)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list workflows: %w", err))

		return
	}

	found, err := pgx.CollectRows(rows, scanWorkflow)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list workflows: %w", err))

		return
	}

	if err := handler.fillWorkflowParts(ctx, workspaceID, found); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items, next, err := httpapi.Paginate(found, limit, func(item workflowRecord) uuid.UUID { return item.id })

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	described := make([]generated.Workflow, len(items))

	for index, item := range items {
		described[index] = item.describe()
	}

	httpapi.Respond(w, r, http.StatusOK, generated.WorkflowPage{Items: described, NextCursor: next})
}

func (handler *Handler) fillWorkflowParts(
	ctx context.Context,
	workspace uuid.UUID,
	found []workflowRecord,
) error {
	for index := range found {
		steps, err := loadSteps(ctx, handler.pool, found[index].id)

		if err != nil {
			return err
		}

		targets, err := loadTargets(ctx, handler.pool, workspace, found[index].id)

		if err != nil {
			return err
		}

		found[index].steps = steps
		found[index].targets = targets
	}

	return nil
}

func (handler *Handler) GetWorkflow(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID uuid.UUID,
	workflowID uuid.UUID,
) {
	ctx := r.Context()
	workflow, err := loadWorkflow(ctx, handler.pool, workspaceID, workflowID)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if err := requireWorkflowPermission(ctx, handler.pool, workspaceID, workflow, access.ScheduleManage); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, workflow.describe())
}

func (handler *Handler) CreateWorkflow(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID uuid.UUID,
	params generated.CreateWorkflowParams,
) {
	ctx := r.Context()

	var body generated.WorkflowCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	enabled := true

	if body.Enabled != nil {
		enabled = *body.Enabled
	}

	description := ""

	if body.Description != nil {
		description = *body.Description
	}

	batchSize := defaultBatchSize

	if body.BatchSize != nil {
		batchSize = *body.BatchSize
	}

	failureLimit := defaultFailureLimit

	if body.FailureLimit != nil {
		failureLimit = *body.FailureLimit
	}

	steps, err := validateSteps(body.Steps)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	targets, err := validateTargets(body.Targets)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if err := validateWorkflowFields(body.Name, description, batchSize, failureLimit); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	id, err := uuid.NewV7()

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("create workflow ID: %w", err))

		return
	}

	var created workflowRecord

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		request := access.Request{
			Workspace: workspaceID, Permission: access.ScheduleManage, Scope: body.ScopeID,
		}

		if err := access.Require(ctx, tx, request); err != nil {
			return err
		}

		if err := validateTargetsExist(ctx, tx, workspaceID, targets); err != nil {
			return err
		}

		reserved, fresh, err := idempotency.Reserve(ctx, tx, idempotency.Claim{
			Workspace: workspaceID, Action: "workflow.create", Key: params.IdempotencyKey, Body: body, Resource: id,
		})

		if err != nil {
			return err
		}

		if !fresh {
			existing, err := loadWorkflow(ctx, tx, workspaceID, reserved)

			if err != nil {
				return err
			}

			created = existing

			return nil
		}

		if err := quotas.Check(ctx, tx, quotas.Request{
			Workspace: workspaceID, Resource: quotas.ResourceWorkflows, Scope: body.ScopeID, Amount: 1,
		}); err != nil {
			return err
		}

		now, err := readNow(ctx, tx)

		if err != nil {
			return err
		}

		workflow := workflowRecord{
			id: reserved, workspace: workspaceID, scope: body.ScopeID, name: body.Name,
			description: description, enabled: enabled, batchSize: batchSize, failureLimit: failureLimit,
			author: currentAuthor(ctx), createdAt: now, updatedAt: now, steps: steps, targets: targets,
		}

		if err := insertWorkflow(ctx, tx, workflow, now); err != nil {
			return err
		}

		if err := audit.Write(ctx, tx, audit.Record{
			Workspace: workspaceID, Action: "workflow.created", Kind: "workflow", Resource: workflow.id,
			Scope: workflow.scope,
			Details: map[string]any{
				"name": workflow.name, "scopeId": workflow.scope, "enabled": workflow.enabled,
				"steps": len(steps), "targets": len(targets),
			},
		}); err != nil {
			return err
		}

		created, err = loadWorkflow(ctx, tx, workspaceID, workflow.id)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusCreated, created.describe())
}

func (handler *Handler) UpdateWorkflow(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID uuid.UUID,
	workflowID uuid.UUID,
) {
	ctx := r.Context()

	var body generated.WorkflowUpdate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	enabled := true

	if body.Enabled != nil {
		enabled = *body.Enabled
	}

	description := ""

	if body.Description != nil {
		description = *body.Description
	}

	batchSize := defaultBatchSize

	if body.BatchSize != nil {
		batchSize = *body.BatchSize
	}

	failureLimit := defaultFailureLimit

	if body.FailureLimit != nil {
		failureLimit = *body.FailureLimit
	}

	steps, err := validateSteps(body.Steps)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	targets, err := validateTargets(body.Targets)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if err := validateWorkflowFields(body.Name, description, batchSize, failureLimit); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var updated workflowRecord

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		const lock = "SELECT scope_id FROM workflows WHERE workspace_id = $1 AND id = $2 FOR UPDATE"

		var scope uuid.UUID

		err := tx.QueryRow(ctx, lock, workspaceID, workflowID).Scan(&scope)

		if errors.Is(err, pgx.ErrNoRows) {
			return fault.Missing("workflow")
		}

		if err != nil {
			return fmt.Errorf("lock workflow: %w", err)
		}

		workflow := workflowRecord{id: workflowID, workspace: workspaceID, scope: scope}

		if err := requireWorkflowPermission(ctx, tx, workspaceID, workflow, access.ScheduleManage); err != nil {
			return err
		}

		if err := validateTargetsExist(ctx, tx, workspaceID, targets); err != nil {
			return err
		}

		now, err := readNow(ctx, tx)

		if err != nil {
			return err
		}

		const update = `
			UPDATE workflows SET name = $3, description = $4, enabled = $5, batch_size = $6, failure_limit = $7,
				updated_at = $8, author_kind = $9, author_id = $10, author_name = $11, author_owner_id = $12,
				author_owner_name = $13
			WHERE workspace_id = $1 AND id = $2`

		// Scheduled runs act as the schedule's author. They must not lend that authority to steps which somebody else
		// has written since.
		const adopt = `
			UPDATE workflow_schedules SET author_kind = $3, author_id = $4, author_name = $5, author_owner_id = $6,
				author_owner_name = $7
			WHERE workspace_id = $1 AND workflow_id = $2`

		author := currentAuthor(ctx)

		if _, err := tx.Exec(
			ctx, update, workspaceID, workflowID, body.Name, description, enabled, batchSize, failureLimit, now,
			author.kind, author.id, author.name, author.ownerID, author.ownerName,
		); err != nil {
			return fmt.Errorf("update workflow: %w", err)
		}

		if _, err := tx.Exec(
			ctx, adopt, workspaceID, workflowID, author.kind, author.id, author.name, author.ownerID, author.ownerName,
		); err != nil {
			return fmt.Errorf("adopt workflow schedules: %w", err)
		}

		if _, err := tx.Exec(ctx, "DELETE FROM workflow_steps WHERE workflow_id = $1", workflowID); err != nil {
			return fmt.Errorf("replace workflow steps: %w", err)
		}

		if _, err := tx.Exec(ctx, "DELETE FROM workflow_targets WHERE workflow_id = $1", workflowID); err != nil {
			return fmt.Errorf("replace workflow targets: %w", err)
		}

		if err := insertWorkflowParts(ctx, tx, workflowID, steps, targets); err != nil {
			return err
		}

		if err := audit.Write(ctx, tx, audit.Record{
			Workspace: workspaceID, Action: "workflow.updated", Kind: "workflow", Resource: workflowID,
			Scope: scope,
			Details: map[string]any{
				"name": body.Name, "enabled": enabled, "steps": len(steps), "targets": len(targets),
			},
		}); err != nil {
			return err
		}

		updated, err = loadWorkflow(ctx, tx, workspaceID, workflowID)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, updated.describe())
}

func (handler *Handler) DeleteWorkflow(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID uuid.UUID,
	workflowID uuid.UUID,
) {
	ctx := r.Context()

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		const lock = "SELECT scope_id, name FROM workflows WHERE workspace_id = $1 AND id = $2 FOR UPDATE"

		var scope uuid.UUID
		var name string

		err := tx.QueryRow(ctx, lock, workspaceID, workflowID).Scan(&scope, &name)

		if errors.Is(err, pgx.ErrNoRows) {
			return fault.Missing("workflow")
		}

		if err != nil {
			return fmt.Errorf("lock workflow: %w", err)
		}

		workflow := workflowRecord{id: workflowID, workspace: workspaceID, scope: scope}

		if err := requireWorkflowPermission(ctx, tx, workspaceID, workflow, access.ScheduleManage); err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, "DELETE FROM workflows WHERE workspace_id = $1 AND id = $2", workspaceID, workflowID); err != nil {
			return fmt.Errorf("delete workflow: %w", err)
		}

		return audit.Write(ctx, tx, audit.Record{
			Workspace: workspaceID, Action: "workflow.deleted", Kind: "workflow", Resource: workflowID, Scope: scope,
			Details: map[string]any{"name": name},
		})
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusNoContent, nil)
}

// scheduleRow is one stored schedule.
type scheduleRow struct {
	id uuid.UUID

	workspace uuid.UUID

	workflow uuid.UUID

	cron string

	timeZone string

	enabled bool

	missedRun generated.WorkflowMissedRun

	overlap generated.WorkflowOverlap

	nextRunAt *time.Time

	lastRunAt *time.Time

	lastRunID *uuid.UUID

	author authorRecord

	createdAt time.Time

	updatedAt time.Time
}

func (schedule scheduleRow) describe() generated.WorkflowSchedule {
	return generated.WorkflowSchedule{
		ID: schedule.id, WorkflowID: schedule.workflow, Cron: schedule.cron, TimeZone: schedule.timeZone,
		Enabled: schedule.enabled, MissedRun: schedule.missedRun, Overlap: schedule.overlap,
		NextRunAt: schedule.nextRunAt, LastRunAt: schedule.lastRunAt, LastRunID: schedule.lastRunID,
		Author: schedule.author.actor(), CreatedAt: schedule.createdAt, UpdatedAt: schedule.updatedAt,
	}
}

const scheduleColumns = `s.id, s.workspace_id, s.workflow_id, s.cron, s.time_zone, s.enabled, s.missed_run,
	s.overlap, s.next_run_at, s.last_run_at, s.last_run_id, s.author_kind, s.author_id, s.author_name,
	s.author_owner_id, s.author_owner_name, s.created_at, s.updated_at`

func scanSchedule(row pgx.CollectableRow) (scheduleRow, error) {
	var schedule scheduleRow
	author := &schedule.author

	err := row.Scan(
		&schedule.id, &schedule.workspace, &schedule.workflow, &schedule.cron, &schedule.timeZone, &schedule.enabled,
		&schedule.missedRun, &schedule.overlap, &schedule.nextRunAt, &schedule.lastRunAt, &schedule.lastRunID,
		&author.kind, &author.id, &author.name, &author.ownerID, &author.ownerName, &schedule.createdAt,
		&schedule.updatedAt,
	)

	return schedule, err
}

func loadSchedule(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	id uuid.UUID,
) (scheduleRow, error) {
	const statement = "SELECT " + scheduleColumns + " FROM workflow_schedules s WHERE s.workspace_id = $1 AND s.id = $2"

	rows, err := source.Query(ctx, statement, workspace, id)

	if err != nil {
		return scheduleRow{}, fmt.Errorf("read schedule: %w", err)
	}

	schedule, err := pgx.CollectExactlyOneRow(rows, scanSchedule)

	if errors.Is(err, pgx.ErrNoRows) {
		return scheduleRow{}, fault.Missing("schedule")
	}

	if err != nil {
		return scheduleRow{}, fmt.Errorf("read schedule: %w", err)
	}

	return schedule, nil
}

func (handler *Handler) ListWorkflowSchedules(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID uuid.UUID,
	workflowID uuid.UUID,
) {
	ctx := r.Context()
	workflow, err := loadWorkflow(ctx, handler.pool, workspaceID, workflowID)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if err := requireWorkflowPermission(ctx, handler.pool, workspaceID, workflow, access.ScheduleManage); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	const statement = "SELECT " + scheduleColumns + " FROM workflow_schedules s WHERE s.workspace_id = $1 AND s.workflow_id = $2 ORDER BY s.id"

	rows, err := handler.pool.Query(ctx, statement, workspaceID, workflowID)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list schedules: %w", err))

		return
	}

	found, err := pgx.CollectRows(rows, scanSchedule)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list schedules: %w", err))

		return
	}

	items := make([]generated.WorkflowSchedule, len(found))

	for index, schedule := range found {
		items[index] = schedule.describe()
	}

	httpapi.Respond(w, r, http.StatusOK, generated.WorkflowSchedulePage{Items: items})
}

func scheduleRules(
	enabled *bool,
	missedRun *generated.WorkflowMissedRun,
	overlap *generated.WorkflowOverlap,
	current scheduleRow,
) (bool, generated.WorkflowMissedRun, generated.WorkflowOverlap, error) {
	active := true
	missed := generated.WorkflowMissedRunSkip
	shared := generated.WorkflowOverlapSkip

	if current.id != uuid.Nil {
		active = current.enabled
		missed = current.missedRun
		shared = current.overlap
	}

	if enabled != nil {
		active = *enabled
	}

	if missedRun != nil {
		if !missedRun.Valid() {
			return false, "", "", fault.Invalid("The missed-run rule must be skip or run_once.")
		}

		missed = *missedRun
	}

	if overlap != nil {
		if !overlap.Valid() {
			return false, "", "", fault.Invalid("The overlap rule must be skip or cancel.")
		}

		shared = *overlap
	}

	return active, missed, shared, nil
}

func (handler *Handler) CreateWorkflowSchedule(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID uuid.UUID,
	workflowID uuid.UUID,
	params generated.CreateWorkflowScheduleParams,
) {
	ctx := r.Context()

	var body generated.WorkflowScheduleCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	enabled, missedRun, overlap, err := scheduleRules(body.Enabled, body.MissedRun, body.Overlap, scheduleRow{})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	next, err := nextRun(body.Cron, body.TimeZone, handler.now(), enabled)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	id, err := uuid.NewV7()

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("create schedule ID: %w", err))

		return
	}

	var created scheduleRow

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		workflow, err := lockWorkflowScope(ctx, tx, workspaceID, workflowID)

		if err != nil {
			return err
		}

		if err := requireWorkflowPermission(ctx, tx, workspaceID, workflow, access.ScheduleManage); err != nil {
			return err
		}

		reserved, fresh, err := idempotency.Reserve(ctx, tx, idempotency.Claim{
			Workspace: workspaceID, Action: "workflow.schedule.create", Key: params.IdempotencyKey, Body: body,
			Resource: id,
		})

		if err != nil {
			return err
		}

		if !fresh {
			created, err = loadSchedule(ctx, tx, workspaceID, reserved)

			return err
		}

		now, err := readNow(ctx, tx)

		if err != nil {
			return err
		}

		const insert = `
			INSERT INTO workflow_schedules (id, workspace_id, workflow_id, cron, time_zone, enabled, missed_run,
				overlap, next_run_at, author_kind, author_id, author_name, author_owner_id, author_owner_name,
				created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $15)`

		author := currentAuthor(ctx)

		if _, err := tx.Exec(
			ctx, insert, reserved, workspaceID, workflowID, body.Cron, body.TimeZone, enabled, string(missedRun),
			string(overlap), next, author.kind, author.id, author.name, author.ownerID, author.ownerName, now,
		); err != nil {
			return fmt.Errorf("create schedule: %w", err)
		}

		if err := audit.Write(ctx, tx, audit.Record{
			Workspace: workspaceID, Action: "workflow.schedule.created", Kind: "workflow_schedule", Resource: reserved,
			Scope: workflow.scope,
			Details: map[string]any{
				"workflowId": workflowID, "cron": body.Cron, "timeZone": body.TimeZone, "enabled": enabled,
				"missedRun": missedRun, "overlap": overlap,
			},
		}); err != nil {
			return err
		}

		created, err = loadSchedule(ctx, tx, workspaceID, reserved)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusCreated, created.describe())
}

func lockWorkflowScope(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	id uuid.UUID,
) (workflowRecord, error) {
	const lock = "SELECT scope_id FROM workflows WHERE workspace_id = $1 AND id = $2 FOR SHARE"

	var scope uuid.UUID

	err := tx.QueryRow(ctx, lock, workspace, id).Scan(&scope)

	if errors.Is(err, pgx.ErrNoRows) {
		return workflowRecord{}, fault.Missing("workflow")
	}

	if err != nil {
		return workflowRecord{}, fmt.Errorf("lock workflow: %w", err)
	}

	return workflowRecord{id: id, workspace: workspace, scope: scope}, nil
}

func (handler *Handler) GetWorkflowSchedule(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID uuid.UUID,
	scheduleID uuid.UUID,
) {
	ctx := r.Context()
	schedule, err := loadSchedule(ctx, handler.pool, workspaceID, scheduleID)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	workflow := workflowRecord{id: schedule.workflow, workspace: workspaceID, scope: uuid.Nil}

	if err := handler.authorizeScheduleRead(ctx, workspaceID, schedule, &workflow, access.ScheduleManage); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, schedule.describe())
}

func (handler *Handler) authorizeScheduleRead(
	ctx context.Context,
	workspace uuid.UUID,
	schedule scheduleRow,
	workflow *workflowRecord,
	permission access.Permission,
) error {
	if workflow.scope == uuid.Nil {
		loaded, err := loadWorkflow(ctx, handler.pool, workspace, schedule.workflow)

		if err != nil {
			return err
		}

		*workflow = loaded
	}

	return requireWorkflowPermission(ctx, handler.pool, workspace, *workflow, permission)
}

func (handler *Handler) UpdateWorkflowSchedule(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID uuid.UUID,
	scheduleID uuid.UUID,
) {
	ctx := r.Context()

	var body generated.WorkflowScheduleUpdate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var updated scheduleRow

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		const lock = "SELECT id FROM workflow_schedules WHERE workspace_id = $1 AND id = $2 FOR UPDATE"

		var held uuid.UUID

		err := tx.QueryRow(ctx, lock, workspaceID, scheduleID).Scan(&held)

		if errors.Is(err, pgx.ErrNoRows) {
			return fault.Missing("schedule")
		}

		if err != nil {
			return fmt.Errorf("lock schedule: %w", err)
		}

		current, err := loadSchedule(ctx, tx, workspaceID, scheduleID)

		if err != nil {
			return err
		}

		workflow, err := loadWorkflow(ctx, tx, workspaceID, current.workflow)

		if err != nil {
			return err
		}

		if err := requireWorkflowPermission(ctx, tx, workspaceID, workflow, access.ScheduleManage); err != nil {
			return err
		}

		enabled, missedRun, overlap, err := scheduleRules(body.Enabled, body.MissedRun, body.Overlap, current)

		if err != nil {
			return err
		}

		next, err := nextRun(body.Cron, body.TimeZone, handler.now(), enabled)

		if err != nil {
			return err
		}

		now, err := readNow(ctx, tx)

		if err != nil {
			return err
		}

		const update = `
			UPDATE workflow_schedules SET cron = $3, time_zone = $4, enabled = $5, missed_run = $6, overlap = $7,
				next_run_at = $8, updated_at = $9, author_kind = $10, author_id = $11, author_name = $12,
				author_owner_id = $13, author_owner_name = $14
			WHERE workspace_id = $1 AND id = $2`

		author := currentAuthor(ctx)

		if _, err := tx.Exec(
			ctx, update, workspaceID, scheduleID, body.Cron, body.TimeZone, enabled, string(missedRun),
			string(overlap), next, now, author.kind, author.id, author.name, author.ownerID, author.ownerName,
		); err != nil {
			return fmt.Errorf("update schedule: %w", err)
		}

		if err := audit.Write(ctx, tx, audit.Record{
			Workspace: workspaceID, Action: "workflow.schedule.updated", Kind: "workflow_schedule",
			Resource: scheduleID, Scope: workflow.scope,
			Details: map[string]any{
				"workflowId": current.workflow, "cron": body.Cron, "timeZone": body.TimeZone, "enabled": enabled,
				"missedRun": missedRun, "overlap": overlap,
			},
		}); err != nil {
			return err
		}

		updated, err = loadSchedule(ctx, tx, workspaceID, scheduleID)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, updated.describe())
}

func (handler *Handler) DeleteWorkflowSchedule(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID uuid.UUID,
	scheduleID uuid.UUID,
) {
	ctx := r.Context()

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		const lock = "SELECT workflow_id FROM workflow_schedules WHERE workspace_id = $1 AND id = $2 FOR UPDATE"

		var workflowID uuid.UUID

		err := tx.QueryRow(ctx, lock, workspaceID, scheduleID).Scan(&workflowID)

		if errors.Is(err, pgx.ErrNoRows) {
			return fault.Missing("schedule")
		}

		if err != nil {
			return fmt.Errorf("lock schedule: %w", err)
		}

		workflow, err := loadWorkflow(ctx, tx, workspaceID, workflowID)

		if err != nil {
			return err
		}

		if err := requireWorkflowPermission(ctx, tx, workspaceID, workflow, access.ScheduleManage); err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, "DELETE FROM workflow_schedules WHERE workspace_id = $1 AND id = $2", workspaceID, scheduleID); err != nil {
			return fmt.Errorf("delete schedule: %w", err)
		}

		return audit.Write(ctx, tx, audit.Record{
			Workspace: workspaceID, Action: "workflow.schedule.deleted", Kind: "workflow_schedule",
			Resource: scheduleID, Scope: workflow.scope, Details: map[string]any{"workflowId": workflowID},
		})
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusNoContent, nil)
}

func (handler *Handler) PreviewWorkflowSchedule(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID uuid.UUID,
	scheduleID uuid.UUID,
	params generated.PreviewWorkflowScheduleParams,
) {
	ctx := r.Context()
	schedule, err := loadSchedule(ctx, handler.pool, workspaceID, scheduleID)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	workflow := workflowRecord{id: schedule.workflow, workspace: workspaceID}

	if err := handler.authorizeScheduleRead(ctx, workspaceID, schedule, &workflow, access.ScheduleManage); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	count := 5

	if params.Count != nil {
		count = *params.Count
	}

	items, err := NextRuns(schedule.cron, schedule.timeZone, handler.now(), count)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.WorkflowNextRuns{Items: items})
}
