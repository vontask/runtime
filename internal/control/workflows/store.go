package workflows

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

const (
	defaultStepTimeout = 300

	defaultBatchSize = 50

	defaultFailureLimit = 1

	workflowNameLimit = 200

	descriptionLimit = 2000

	commandLimit = 4096

	labelLimit = 200
)

// authorRecord is the principal that owns or runs something, copied so that renames do not rewrite history.
type authorRecord struct {
	kind string

	id *uuid.UUID

	name string

	ownerID *uuid.UUID

	ownerName *string
}

func currentAuthor(ctx context.Context) authorRecord {
	principal := access.Author(ctx)
	author := authorRecord{kind: principal.Kind, id: principal.Identifier(), name: principal.Name}

	if principal.Owner != uuid.Nil {
		owner := principal.Owner
		author.ownerID = &owner
	}

	if principal.OwnerName != "" {
		name := principal.OwnerName
		author.ownerName = &name
	}

	return author
}

func (author authorRecord) principal(workspace uuid.UUID) access.Principal {
	principal := access.Principal{Kind: author.kind, Name: author.name}

	if author.id != nil {
		principal.ID = *author.id
	}

	if author.ownerID != nil {
		principal.Owner = *author.ownerID
	}

	if author.ownerName != nil {
		principal.OwnerName = *author.ownerName
	}

	if author.kind == access.KindToken || author.kind == access.KindPlugin {
		principal.Workspace = workspace
	}

	if author.kind == access.KindPlugin {
		principal.Activation = principal.ID
	}

	return principal
}

func (author authorRecord) actor() generated.Actor {
	actor := generated.Actor{Kind: generated.ActorKind(author.kind), Name: author.name}

	if author.id != nil {
		actor.ID = author.id
	}

	return actor
}

// stepRecord is one stored workflow step.
type stepRecord struct {
	position int

	kind generated.WorkflowStepKind

	action *string

	command *string

	label *string

	releaseID *uuid.UUID

	seconds *int

	timeoutSeconds int

	retries int
}

func (step stepRecord) describe() generated.WorkflowStep {
	described := generated.WorkflowStep{Kind: step.kind}

	if step.action != nil {
		action := generated.WorkflowPowerAction(*step.action)
		described.Action = &action
	}

	described.Command = step.command
	described.Label = step.label
	described.ReleaseID = step.releaseID
	described.Seconds = step.seconds

	timeout := step.timeoutSeconds
	retries := step.retries

	described.TimeoutSeconds = &timeout
	described.Retries = &retries

	return described
}

// targetRecord is one stored target of a workflow.
type targetRecord struct {
	position int

	kind generated.WorkflowTargetKind

	targetID uuid.UUID

	name string
}

// workflowRecord is one stored definition with its steps and targets.
type workflowRecord struct {
	id uuid.UUID

	workspace uuid.UUID

	scope uuid.UUID

	name string

	description string

	enabled bool

	batchSize int

	failureLimit int

	author authorRecord

	createdAt time.Time

	updatedAt time.Time

	steps []stepRecord

	targets []targetRecord
}

func (workflow workflowRecord) describe() generated.Workflow {
	described := generated.Workflow{
		ID: workflow.id, ScopeID: workflow.scope, Name: workflow.name, Description: &workflow.description,
		Enabled: workflow.enabled, BatchSize: workflow.batchSize, FailureLimit: workflow.failureLimit,
		Author: workflow.author.actor(), CreatedAt: workflow.createdAt, UpdatedAt: workflow.updatedAt,
	}

	described.Steps = make([]generated.WorkflowStep, len(workflow.steps))

	for index, step := range workflow.steps {
		described.Steps[index] = step.describe()
	}

	described.Targets = make([]generated.WorkflowTarget, len(workflow.targets))

	for index, target := range workflow.targets {
		described.Targets[index] = generated.WorkflowTarget{Kind: target.kind, ID: target.targetID}

		if target.name != "" {
			name := target.name
			described.Targets[index].Name = &name
		}
	}

	return described
}

func validateSteps(steps []generated.WorkflowStep) ([]stepRecord, error) {
	if len(steps) == 0 || len(steps) > 50 {
		return nil, fault.Invalid("A workflow needs between one and 50 steps.")
	}

	records := make([]stepRecord, len(steps))

	for index, step := range steps {
		if !step.Kind.Valid() {
			return nil, fault.Invalid("Every step needs a kind of power, command, backup, deploy, or wait.")
		}

		record := stepRecord{position: index, kind: step.Kind, timeoutSeconds: defaultStepTimeout}

		if step.TimeoutSeconds != nil {
			if *step.TimeoutSeconds < 1 || *step.TimeoutSeconds > 86400 {
				return nil, fault.Invalid("A step timeout must be between 1 and 86400 seconds.")
			}

			record.timeoutSeconds = *step.TimeoutSeconds
		}

		if step.Retries != nil {
			if *step.Retries < 0 || *step.Retries > 10 {
				return nil, fault.Invalid("A step may retry between 0 and 10 times.")
			}

			record.retries = *step.Retries
		}

		if err := validateStep(step, &record); err != nil {
			return nil, err
		}

		records[index] = record
	}

	return records, nil
}

func validateStep(step generated.WorkflowStep, record *stepRecord) error {
	switch step.Kind {
	case generated.WorkflowStepKindPower:
		if step.Action == nil || !step.Action.Valid() {
			return fault.Invalid("A power step needs an action of start, stop, or restart.")
		}

		if step.Command != nil || step.Label != nil || step.ReleaseID != nil || step.Seconds != nil {
			return fault.Invalid("A power step takes only action, timeoutSeconds, and retries.")
		}

		action := string(*step.Action)
		record.action = &action
	case generated.WorkflowStepKindCommand:
		if step.Command == nil || step.Command != nil && (len(*step.Command) == 0 || len(*step.Command) > commandLimit) {
			return fault.Invalid("A command step needs one line of at most 4096 bytes.")
		}

		if strings.ContainsAny(*step.Command, "\r\n\x00") {
			return fault.Invalid("A command step's command must be one line without control line breaks.")
		}

		if step.Action != nil || step.Label != nil || step.ReleaseID != nil || step.Seconds != nil {
			return fault.Invalid("A command step takes only command, timeoutSeconds, and retries.")
		}

		record.command = step.Command
	case generated.WorkflowStepKindBackup:
		if step.Action != nil || step.Command != nil || step.ReleaseID != nil || step.Seconds != nil {
			return fault.Invalid("A backup step takes only label, timeoutSeconds, and retries.")
		}

		if step.Label != nil && (len(*step.Label) > labelLimit || !utf8.ValidString(*step.Label)) {
			return fault.Invalid("A backup label can have at most 200 characters.")
		}

		record.label = step.Label
	case generated.WorkflowStepKindDeploy:
		if step.ReleaseID == nil {
			return fault.Invalid("A deploy step needs a releaseId.")
		}

		if step.Action != nil || step.Command != nil || step.Label != nil || step.Seconds != nil {
			return fault.Invalid("A deploy step takes only releaseId, timeoutSeconds, and retries.")
		}

		release := *step.ReleaseID
		record.releaseID = &release
	case generated.WorkflowStepKindWait:
		if step.Seconds == nil || *step.Seconds < 1 || *step.Seconds > 86400 {
			return fault.Invalid("A wait step needs seconds between 1 and 86400.")
		}

		if step.Action != nil || step.Command != nil || step.Label != nil || step.ReleaseID != nil {
			return fault.Invalid("A wait step takes only seconds and timeoutSeconds.")
		}

		record.seconds = step.Seconds
	default:
		return fault.Invalid("Every step needs a kind of power, command, backup, deploy, or wait.")
	}

	return nil
}

func validateTargets(targets []generated.WorkflowTarget) ([]targetRecord, error) {
	if len(targets) == 0 || len(targets) > 100 {
		return nil, fault.Invalid("A workflow needs between one and 100 targets.")
	}

	seen := map[string]bool{}
	records := make([]targetRecord, len(targets))

	for index, target := range targets {
		if !target.Kind.Valid() {
			return nil, fault.Invalid("A target kind must be scope or instance.")
		}

		if target.ID == uuid.Nil {
			return nil, fault.Invalid("Every target needs an ID.")
		}

		key := string(target.Kind) + ":" + target.ID.String()

		if seen[key] {
			return nil, fault.Invalid("A target is listed more than once.")
		}

		seen[key] = true
		records[index] = targetRecord{position: index, kind: target.Kind, targetID: target.ID}
	}

	return records, nil
}

func validateWorkflowFields(name string, description string, batchSize int, failureLimit int) error {
	if strings.TrimSpace(name) == "" || len(name) > workflowNameLimit || !utf8.ValidString(name) {
		return fault.Invalid("A workflow name is required and can have at most 200 characters.")
	}

	if len(description) > descriptionLimit || !utf8.ValidString(description) {
		return fault.Invalid("A workflow description can have at most 2000 characters.")
	}

	if batchSize < 1 || batchSize > 1000 {
		return fault.Invalid("A batch size must be between 1 and 1000.")
	}

	if failureLimit < 0 || failureLimit > 100000 {
		return fault.Invalid("A failure limit must be between 0 and 100000.")
	}

	return nil
}

// validateTargetsExist checks that every scope or live instance target belongs to the workspace.
func validateTargetsExist(ctx context.Context, source database.Source, workspace uuid.UUID, targets []targetRecord) error {
	for _, target := range targets {
		var exists bool

		var err error

		if target.kind == generated.WorkflowTargetKindScope {
			err = source.QueryRow(
				ctx, "SELECT EXISTS (SELECT 1 FROM scopes WHERE workspace_id = $1 AND id = $2)", workspace, target.targetID,
			).Scan(&exists)
		} else {
			err = source.QueryRow(
				ctx,
				"SELECT EXISTS (SELECT 1 FROM instances WHERE workspace_id = $1 AND id = $2 AND removed_at IS NULL)",
				workspace, target.targetID,
			).Scan(&exists)
		}

		if err != nil {
			return fmt.Errorf("check workflow target: %w", err)
		}

		if !exists {
			return fault.Invalid("A workflow target does not exist in this workspace or has been removed.")
		}
	}

	return nil
}

const workflowColumns = `w.id, w.workspace_id, w.scope_id, w.name, w.description, w.enabled, w.batch_size,
	w.failure_limit, w.author_kind, w.author_id, w.author_name, w.author_owner_id, w.author_owner_name,
	w.created_at, w.updated_at`

func scanWorkflow(row pgx.CollectableRow) (workflowRecord, error) {
	var workflow workflowRecord
	author := &workflow.author

	err := row.Scan(
		&workflow.id, &workflow.workspace, &workflow.scope, &workflow.name, &workflow.description,
		&workflow.enabled, &workflow.batchSize, &workflow.failureLimit, &author.kind, &author.id, &author.name,
		&author.ownerID, &author.ownerName, &workflow.createdAt, &workflow.updatedAt,
	)

	return workflow, err
}

func insertWorkflow(
	ctx context.Context,
	tx pgx.Tx,
	workflow workflowRecord,
	now time.Time,
) error {
	const statement = `
		INSERT INTO workflows (id, workspace_id, scope_id, name, description, enabled, batch_size, failure_limit,
			author_kind, author_id, author_name, author_owner_id, author_owner_name, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)`

	if _, err := tx.Exec(
		ctx, statement, workflow.id, workflow.workspace, workflow.scope, workflow.name, workflow.description,
		workflow.enabled, workflow.batchSize, workflow.failureLimit, workflow.author.kind, workflow.author.id,
		workflow.author.name, workflow.author.ownerID, workflow.author.ownerName, now, now,
	); err != nil {
		return fmt.Errorf("create workflow: %w", err)
	}

	return insertWorkflowParts(ctx, tx, workflow.id, workflow.steps, workflow.targets)
}

func insertWorkflowParts(
	ctx context.Context,
	tx pgx.Tx,
	workflow uuid.UUID,
	steps []stepRecord,
	targets []targetRecord,
) error {
	const stepStatement = `
		INSERT INTO workflow_steps (workflow_id, position, kind, action, command, label, release_id, seconds,
			timeout_seconds, retries)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`

	for _, step := range steps {
		if _, err := tx.Exec(
			ctx, stepStatement, workflow, step.position, string(step.kind), step.action, step.command, step.label,
			step.releaseID, step.seconds, step.timeoutSeconds, step.retries,
		); err != nil {
			return fmt.Errorf("create workflow step: %w", err)
		}
	}

	const targetStatement = `
		INSERT INTO workflow_targets (workflow_id, position, kind, target_id) VALUES ($1, $2, $3, $4)`

	for _, target := range targets {
		if _, err := tx.Exec(
			ctx, targetStatement, workflow, target.position, string(target.kind), target.targetID,
		); err != nil {
			return fmt.Errorf("create workflow target: %w", err)
		}
	}

	return nil
}

func loadWorkflow(ctx context.Context, source database.Source, workspace uuid.UUID, id uuid.UUID) (workflowRecord, error) {
	const statement = "SELECT " + workflowColumns + " FROM workflows w WHERE w.workspace_id = $1 AND w.id = $2"

	rows, err := source.Query(ctx, statement, workspace, id)

	if err != nil {
		return workflowRecord{}, fmt.Errorf("read workflow: %w", err)
	}

	workflow, err := pgx.CollectExactlyOneRow(rows, scanWorkflow)

	if errors.Is(err, pgx.ErrNoRows) {
		return workflowRecord{}, fault.Missing("workflow")
	}

	if err != nil {
		return workflowRecord{}, fmt.Errorf("read workflow: %w", err)
	}

	steps, err := loadSteps(ctx, source, id)

	if err != nil {
		return workflowRecord{}, err
	}

	targets, err := loadTargets(ctx, source, workspace, id)

	if err != nil {
		return workflowRecord{}, err
	}

	workflow.steps = steps
	workflow.targets = targets

	return workflow, nil
}

func loadSteps(ctx context.Context, source database.Source, workflow uuid.UUID) ([]stepRecord, error) {
	const statement = `
		SELECT position, kind, action, command, label, release_id, seconds, timeout_seconds, retries
		FROM workflow_steps WHERE workflow_id = $1 ORDER BY position`

	rows, err := source.Query(ctx, statement, workflow)

	if err != nil {
		return nil, fmt.Errorf("read workflow steps: %w", err)
	}

	steps, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (stepRecord, error) {
		var step stepRecord
		var kind string

		err := row.Scan(
			&step.position, &kind, &step.action, &step.command, &step.label, &step.releaseID, &step.seconds,
			&step.timeoutSeconds, &step.retries,
		)

		step.kind = generated.WorkflowStepKind(kind)

		return step, err
	})

	if err != nil {
		return nil, fmt.Errorf("read workflow steps: %w", err)
	}

	return steps, nil
}

func loadTargets(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	workflow uuid.UUID,
) ([]targetRecord, error) {
	const statement = `
		SELECT t.position, t.kind, t.target_id, coalesce(
			CASE WHEN t.kind = 'scope' THEN (
				SELECT scope_path(s.lineage) FROM scopes s
				WHERE s.workspace_id = $2 AND s.id = t.target_id)
			ELSE (
				SELECT i.name FROM instances i
				WHERE i.workspace_id = $2 AND i.id = t.target_id)
			END, '')
		FROM workflow_targets t WHERE t.workflow_id = $1 ORDER BY t.position`

	rows, err := source.Query(ctx, statement, workflow, workspace)

	if err != nil {
		return nil, fmt.Errorf("read workflow targets: %w", err)
	}

	targets, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (targetRecord, error) {
		var target targetRecord
		var kind string

		err := row.Scan(&target.position, &kind, &target.targetID, &target.name)

		target.kind = generated.WorkflowTargetKind(kind)

		return target, err
	})

	if err != nil {
		return nil, fmt.Errorf("read workflow targets: %w", err)
	}

	return targets, nil
}

// requireWorkflowPermission checks a permission at the workflow's scope and hides the workflow when the caller
// cannot see the scope.
func requireWorkflowPermission(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	workflow workflowRecord,
	permission access.Permission,
) error {
	err := access.Require(ctx, source, access.Request{
		Workspace: workspace, Permission: permission, Scope: workflow.scope,
	})

	var failure *fault.Error

	if errors.As(err, &failure) && failure.Code == "not_found" {
		return fault.Missing("workflow")
	}

	return err
}
