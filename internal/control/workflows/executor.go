package workflows

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/idempotency"
)

var (
	errLost = errors.New("another server owns the workflow run")

	errCancelled = errors.New("the workflow run was cancelled")
)

type runClaim struct {
	id uuid.UUID

	workspace uuid.UUID

	workflow uuid.UUID

	scope uuid.UUID

	trigger generated.WorkflowTrigger

	author authorRecord

	attempt int64

	batchSize int

	failureLimit int

	total int
}

// processSchedules claims due schedules and creates the runs they call for. Each schedule row is locked, so two
// servers never fire the same occurrence.
func (handler *Handler) processSchedules(ctx context.Context) error {
	now := handler.now()

	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		const selectDue = `
			SELECT ` + scheduleColumns + ` FROM workflow_schedules s
			WHERE s.enabled AND s.next_run_at IS NOT NULL AND s.next_run_at <= $1
			ORDER BY s.next_run_at, s.id LIMIT 20 FOR UPDATE OF s SKIP LOCKED`

		rows, err := tx.Query(ctx, selectDue, now)

		if err != nil {
			return fmt.Errorf("find due schedules: %w", err)
		}

		due, err := pgx.CollectRows(rows, scanSchedule)

		if err != nil {
			return fmt.Errorf("find due schedules: %w", err)
		}

		for _, schedule := range due {
			if err := handler.fireSchedule(ctx, tx, schedule, now); err != nil {
				return err
			}
		}

		return nil
	})
}

func (handler *Handler) fireSchedule(
	ctx context.Context,
	tx pgx.Tx,
	schedule scheduleRow,
	now time.Time,
) error {
	if schedule.nextRunAt == nil {
		return nil
	}

	outcome, err := evaluateDue(
		schedule.cron, schedule.timeZone, *schedule.nextRunAt, now, handler.scheduleGrace, string(schedule.missedRun),
	)

	if err != nil {
		return fmt.Errorf("evaluate schedule %s: %w", schedule.id, err)
	}

	if _, err := tx.Exec(
		ctx, "UPDATE workflow_schedules SET next_run_at = $2 WHERE id = $1", schedule.id, outcome.Next,
	); err != nil {
		return fmt.Errorf("advance schedule: %w", err)
	}

	if !outcome.Fire {
		return nil
	}

	workflow, err := loadWorkflow(ctx, tx, schedule.workspace, schedule.workflow)

	if err != nil {
		return err
	}

	if !workflow.enabled {
		return nil
	}

	// The schedule's author may run the workflow. Whoever wrote its steps may hold more or less than that.
	authCtx := access.Attach(ctx, schedule.author.principal(schedule.workspace))

	scheduledFor := outcome.ScheduledFor
	spec := runSpec{
		trigger: generated.WorkflowTriggerSchedule, batchSize: workflow.batchSize,
		failureLimit: workflow.failureLimit, scheduleID: &schedule.id, scheduledFor: &scheduledFor,
	}

	active, err := listActiveRuns(ctx, tx, schedule.workspace, schedule.workflow)

	if err != nil {
		return err
	}

	if len(active) > 0 && schedule.overlap == generated.WorkflowOverlapSkip {
		return handler.skipOverlap(authCtx, ctx, tx, schedule, workflow, spec)
	}

	if len(active) > 0 {
		for _, runID := range active {
			if err := handler.cancelActive(ctx, tx, schedule.workspace, workflow.scope, runID, authCtx); err != nil {
				return err
			}
		}
	}

	runID, err := handler.createRun(authCtx, tx, schedule.workspace, workflow, spec, idempotency.Claim{
		Action: "workflow.schedule.run",
	})

	if err != nil {
		return err
	}

	if _, err := tx.Exec(
		ctx,
		"UPDATE workflow_schedules SET last_run_at = $2, last_run_id = $3 WHERE id = $1",
		schedule.id, now, runID,
	); err != nil {
		return fmt.Errorf("record schedule run: %w", err)
	}

	return nil
}

func listActiveRuns(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, workflow uuid.UUID) ([]uuid.UUID, error) {
	const statement = `
		SELECT id FROM workflow_runs
		WHERE workspace_id = $1 AND workflow_id = $2 AND state IN ('queued', 'running')
		ORDER BY created_at, id FOR UPDATE`

	rows, err := tx.Query(ctx, statement, workspace, workflow)

	if err != nil {
		return nil, fmt.Errorf("read active runs: %w", err)
	}

	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])

	if err != nil {
		return nil, fmt.Errorf("read active runs: %w", err)
	}

	return ids, nil
}

func (handler *Handler) cancelActive(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	scope uuid.UUID,
	runID uuid.UUID,
	authCtx context.Context,
) error {
	var state string

	var cancelling bool

	err := tx.QueryRow(
		ctx, "SELECT state, cancelling FROM workflow_runs WHERE workspace_id = $1 AND id = $2", workspace, runID,
	).Scan(&state, &cancelling)

	if err != nil {
		return fmt.Errorf("read active run: %w", err)
	}

	if state == string(generated.WorkflowRunStateQueued) {
		now, err := readNow(ctx, tx)

		if err != nil {
			return err
		}

		return cancelQueued(ctx, tx, authCtx, workspace, scope, runID, now, "A newer scheduled run replaced this one.")
	}

	if state == string(generated.WorkflowRunStateRunning) && !cancelling {
		if _, err := tx.Exec(
			ctx, "UPDATE workflow_runs SET cancelling = true WHERE workspace_id = $1 AND id = $2", workspace, runID,
		); err != nil {
			return fmt.Errorf("request run cancellation: %w", err)
		}

		return audit.Write(authCtx, tx, audit.Record{
			Workspace: workspace, Action: "workflow.run.cancel_requested", Kind: "workflow_run", Resource: runID,
			Scope: scope, Details: map[string]any{"reason": "overlap_replace"},
		})
	}

	return nil
}

func cancelQueued(
	ctx context.Context,
	tx pgx.Tx,
	authCtx context.Context,
	workspace uuid.UUID,
	scope uuid.UUID,
	runID uuid.UUID,
	now time.Time,
	message string,
) error {
	if _, err := tx.Exec(
		ctx,
		`UPDATE workflow_runs SET state = 'cancelled', cancelling = true, code = 'cancelled', message = $3,
			finished_at = $4 WHERE workspace_id = $1 AND id = $2`,
		workspace, runID, message, now,
	); err != nil {
		return fmt.Errorf("cancel workflow run: %w", err)
	}

	if _, err := tx.Exec(
		ctx,
		`UPDATE workflow_run_steps SET state = 'cancelled', code = 'cancelled', message = $2, finished_at = $3
		 WHERE run_id = $1 AND state IN ('pending', 'running')`,
		runID, message, now,
	); err != nil {
		return fmt.Errorf("cancel run steps: %w", err)
	}

	if _, err := tx.Exec(
		ctx,
		`UPDATE workflow_instance_results SET state = 'cancelled', code = 'cancelled', message = $2,
			finished_at = $3 WHERE run_id = $1 AND state IN ('pending', 'running')`,
		runID, message, now,
	); err != nil {
		return fmt.Errorf("cancel run results: %w", err)
	}

	return audit.Write(authCtx, tx, audit.Record{
		Workspace: workspace, Action: "workflow.run.cancelled", Kind: "workflow_run", Resource: runID, Scope: scope,
		Details: map[string]any{"reason": "overlap_replace"},
	})
}

func (handler *Handler) skipOverlap(
	authCtx context.Context,
	ctx context.Context,
	tx pgx.Tx,
	schedule scheduleRow,
	workflow workflowRecord,
	spec runSpec,
) error {
	id, err := uuid.NewV7()

	if err != nil {
		return fmt.Errorf("create skipped run ID: %w", err)
	}

	now, err := readNow(ctx, tx)

	if err != nil {
		return err
	}

	author := schedule.author

	const insert = `
		INSERT INTO workflow_runs (id, workspace_id, workflow_id, trigger, state, code, message, author_kind,
			author_id, author_name, author_owner_id, author_owner_name, batch_size, failure_limit, total,
			schedule_id, scheduled_for, created_at, finished_at)
		VALUES ($1, $2, $3, 'schedule', 'skipped', 'overlap_skipped',
			'An earlier run of this workflow is still active.', $4, $5, $6, $7, $8, $9, $10, 0, $11, $12, $13, $13)`

	if _, err := tx.Exec(
		ctx, insert, id, schedule.workspace, schedule.workflow, author.kind, author.id, author.name, author.ownerID,
		author.ownerName, spec.batchSize, spec.failureLimit, schedule.id, *spec.scheduledFor, now,
	); err != nil {
		return fmt.Errorf("record skipped run: %w", err)
	}

	if _, err := tx.Exec(
		ctx,
		"UPDATE workflow_schedules SET last_run_at = $2, last_run_id = $3 WHERE id = $1",
		schedule.id, now, id,
	); err != nil {
		return fmt.Errorf("record skipped schedule run: %w", err)
	}

	return audit.Write(authCtx, tx, audit.Record{
		Workspace: schedule.workspace, Action: "workflow.run.skipped", Kind: "workflow_run", Resource: id,
		Scope: workflow.scope, Outcome: audit.Failed, Code: "overlap_skipped",
		Details: map[string]any{
			"workflowId": schedule.workflow, "scheduleId": schedule.id, "trigger": "schedule",
		},
	})
}

func (handler *Handler) claimRun(ctx context.Context) (*runClaim, error) {
	var claimed *runClaim

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		const find = `
			SELECT id, workspace_id, state FROM workflow_runs
			WHERE state = 'queued' OR (state = 'running' AND claimed_until < clock_timestamp())
			ORDER BY created_at, id LIMIT 1 FOR UPDATE SKIP LOCKED`

		var id, workspace uuid.UUID
		var previous string

		err := tx.QueryRow(ctx, find).Scan(&id, &workspace, &previous)

		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}

		if err != nil {
			return fmt.Errorf("find workflow run: %w", err)
		}

		const take = `
			UPDATE workflow_runs SET state = 'running', attempt = attempt + 1,
				claimed_until = clock_timestamp() + $2::interval,
				started_at = coalesce(started_at, clock_timestamp())
			WHERE id = $1 RETURNING attempt`

		var attempt int64

		if err := tx.QueryRow(ctx, take, id, handler.claimDuration).Scan(&attempt); err != nil {
			return fmt.Errorf("claim workflow run: %w", err)
		}

		run, err := loadRun(ctx, tx, workspace, id)

		if err != nil {
			return err
		}

		scope, err := readWorkflowScope(ctx, tx, run.workspace, run.workflow)

		if err != nil {
			return err
		}

		claimed = &runClaim{
			id: run.id, workspace: run.workspace, workflow: run.workflow, scope: scope, trigger: run.trigger,
			author: run.author, attempt: attempt, batchSize: run.batchSize, failureLimit: run.failureLimit,
			total: run.total,
		}

		if previous == string(generated.WorkflowRunStateQueued) {
			authCtx := access.Attach(ctx, run.author.principal(run.workspace))

			if err := audit.Write(authCtx, tx, audit.Record{
				Workspace: run.workspace, Action: "workflow.run.started", Kind: "workflow_run", Resource: run.id,
				Scope: scope, Details: map[string]any{"workflowId": run.workflow, "trigger": run.trigger},
			}); err != nil {
				return err
			}
		}

		return nil
	})

	return claimed, err
}

func readWorkflowScope(ctx context.Context, source database.Source, workspace uuid.UUID, workflow uuid.UUID) (uuid.UUID, error) {
	var scope uuid.UUID

	err := source.QueryRow(
		ctx, "SELECT scope_id FROM workflows WHERE workspace_id = $1 AND id = $2", workspace, workflow,
	).Scan(&scope)

	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, fault.Missing("workflow")
	}

	if err != nil {
		return uuid.Nil, fmt.Errorf("read workflow scope: %w", err)
	}

	return scope, nil
}

func (handler *Handler) executeRun(workerCtx context.Context, claim *runClaim) {
	runCtx, cancel := context.WithCancelCause(workerCtx)
	done := make(chan struct{})

	go handler.watchRun(workerCtx, runCtx, cancel, claim, done)

	err := handler.runSteps(workerCtx, runCtx, claim)
	cause := context.Cause(runCtx)

	cancel(nil)
	<-done

	if workerCtx.Err() != nil {
		return
	}

	if errors.Is(err, errLost) {
		return
	}

	if errors.Is(cause, errCancelled) {
		if failure := handler.cancelRun(workerCtx, claim); failure != nil && !errors.Is(failure, errLost) {
			handler.logger.WarnContext(workerCtx, "A cancelled workflow run could not be recorded.", "run", claim.id, "error", failure)
		}

		return
	}

	if err != nil {
		handler.logger.WarnContext(workerCtx, "A workflow run stopped unexpectedly.", "run", claim.id, "error", err)

		if failure := handler.failRun(workerCtx, claim); failure != nil && !errors.Is(failure, errLost) {
			handler.logger.WarnContext(workerCtx, "A failed workflow run could not be recorded.", "run", claim.id, "error", failure)
		}

		return
	}

	if failure := handler.finishRun(workerCtx, claim); failure != nil && !errors.Is(failure, errLost) {
		handler.logger.WarnContext(workerCtx, "A finished workflow run could not be recorded.", "run", claim.id, "error", failure)
	}
}

func (handler *Handler) watchRun(
	workerCtx context.Context,
	runCtx context.Context,
	cancel context.CancelCauseFunc,
	claim *runClaim,
	done chan<- struct{},
) {
	defer close(done)

	renewEvery := handler.claimDuration / 3

	if renewEvery < 10*time.Millisecond {
		renewEvery = 10 * time.Millisecond
	}

	tick := min(handler.pollInterval, renewEvery)

	if tick < 5*time.Millisecond {
		tick = 5 * time.Millisecond
	}

	ticker := time.NewTicker(tick)
	defer ticker.Stop()

	lastPoll := time.Now()
	lastRenew := time.Now()

	for {
		select {
		case <-runCtx.Done():
			return
		case <-ticker.C:
		}

		if time.Since(lastRenew) >= renewEvery {
			lastRenew = time.Now()

			if err := handler.renewClaim(workerCtx, claim); err != nil {
				if workerCtx.Err() == nil {
					cancel(err)
				}

				return
			}
		}

		if time.Since(lastPoll) >= handler.pollInterval {
			lastPoll = time.Now()

			cancelling, lost, err := handler.checkRun(workerCtx, claim)

			if err != nil {
				if workerCtx.Err() == nil {
					cancel(err)
				}

				return
			}

			if lost {
				cancel(errLost)

				return
			}

			if cancelling {
				cancel(errCancelled)

				return
			}
		}
	}
}

func (handler *Handler) renewClaim(ctx context.Context, claim *runClaim) error {
	const statement = `
		UPDATE workflow_runs SET claimed_until = clock_timestamp() + $3::interval
		WHERE workspace_id = $1 AND id = $2 AND attempt = $4 AND state = 'running'`

	tag, err := handler.pool.Exec(
		ctx, statement, claim.workspace, claim.id, handler.claimDuration, claim.attempt,
	)

	if err != nil {
		return fmt.Errorf("renew workflow run: %w", err)
	}

	if tag.RowsAffected() == 0 {
		return errLost
	}

	return nil
}

func (handler *Handler) checkRun(ctx context.Context, claim *runClaim) (bool, bool, error) {
	const statement = "SELECT state, cancelling, attempt FROM workflow_runs WHERE workspace_id = $1 AND id = $2"

	var state string

	var cancelling bool

	var attempt int64

	err := handler.pool.QueryRow(ctx, statement, claim.workspace, claim.id).Scan(&state, &cancelling, &attempt)

	if errors.Is(err, pgx.ErrNoRows) {
		return false, true, nil
	}

	if err != nil {
		return false, false, fmt.Errorf("read workflow run: %w", err)
	}

	if attempt != claim.attempt || state != string(generated.WorkflowRunStateRunning) {
		return false, true, nil
	}

	return cancelling, false, nil
}

func (handler *Handler) withRun(
	ctx context.Context,
	claim *runClaim,
	work func(tx pgx.Tx) error,
) error {
	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		const lock = `
			SELECT attempt FROM workflow_runs
			WHERE workspace_id = $1 AND id = $2 AND state = 'running' FOR UPDATE`

		var attempt int64

		err := tx.QueryRow(ctx, lock, claim.workspace, claim.id).Scan(&attempt)

		if errors.Is(err, pgx.ErrNoRows) {
			return errLost
		}

		if err != nil {
			return fmt.Errorf("lock workflow run: %w", err)
		}

		if attempt != claim.attempt {
			return errLost
		}

		return work(tx)
	})
}

func (handler *Handler) authContext(ctx context.Context, claim *runClaim) context.Context {
	return access.Attach(ctx, claim.author.principal(claim.workspace))
}

func (handler *Handler) runSteps(workerCtx context.Context, runCtx context.Context, claim *runClaim) error {
	steps, err := loadRunSteps(workerCtx, handler.pool, claim.id)

	if err != nil {
		return err
	}

	if claim.total == 0 {
		return nil
	}

	for _, step := range steps {
		if runCtx.Err() != nil {
			return runCtx.Err()
		}

		if step.state == generated.WorkflowStepStateSucceeded || step.state == generated.WorkflowStepStateSkipped {
			continue
		}

		if step.state == generated.WorkflowStepStateFailed || step.state == generated.WorkflowStepStateCancelled {
			break
		}

		if err := handler.prepareStep(workerCtx, claim, step); err != nil {
			return err
		}

		if step.kind == generated.WorkflowStepKindWait {
			err = handler.runWaitStep(workerCtx, runCtx, claim, step)
		} else {
			err = handler.runStep(workerCtx, runCtx, claim, step)
		}

		if err != nil {
			return err
		}

		if runCtx.Err() != nil {
			return runCtx.Err()
		}

		failed, err := handler.finishStep(workerCtx, claim, step)

		if err != nil {
			return err
		}

		if failed {
			break
		}
	}

	return nil
}

func (handler *Handler) prepareStep(ctx context.Context, claim *runClaim, step runStepRecord) error {
	return handler.withRun(ctx, claim, func(tx pgx.Tx) error {
		const begin = `
			UPDATE workflow_run_steps SET state = 'running', started_at = coalesce(started_at, clock_timestamp()),
				finished_at = NULL
			WHERE run_id = $1 AND position = $2 AND state IN ('pending', 'running')`

		if _, err := tx.Exec(ctx, begin, claim.id, step.position); err != nil {
			return fmt.Errorf("start run step: %w", err)
		}

		// A console command has no key an agent could recognise, so sending it again might run it twice.
		if step.kind == generated.WorkflowStepKindCommand {
			const settle = `
				UPDATE workflow_instance_results SET state = 'failed', code = 'command_unconfirmed',
					message = 'The server stopped while sending the command, so it may or may not have run.',
					finished_at = clock_timestamp()
				WHERE run_id = $1 AND position = $2 AND state = 'running'`

			if _, err := tx.Exec(ctx, settle, claim.id, step.position); err != nil {
				return fmt.Errorf("settle interrupted commands: %w", err)
			}

			return nil
		}

		// A server that died mid-attempt left results running; the next attempt adopts the same work by key.
		const reset = `
			UPDATE workflow_instance_results SET state = 'pending', code = NULL, message = NULL
			WHERE run_id = $1 AND position = $2 AND state = 'running'`

		if _, err := tx.Exec(ctx, reset, claim.id, step.position); err != nil {
			return fmt.Errorf("reset interrupted results: %w", err)
		}

		return nil
	})
}

type pendingItem struct {
	instance uuid.UUID

	application uuid.UUID

	environment uuid.UUID

	name string

	ordinal int
}

func (handler *Handler) pendingItems(
	ctx context.Context,
	claim *runClaim,
	position int,
) ([]pendingItem, error) {
	const statement = `
		SELECT r.instance_id, t.application_id, t.environment_id, t.instance_name, t.ordinal
		FROM workflow_instance_results r
		JOIN workflow_run_targets t ON t.run_id = r.run_id AND t.instance_id = r.instance_id
		WHERE r.run_id = $1 AND r.position = $2 AND r.state = 'pending'
		ORDER BY t.ordinal, r.instance_id`

	rows, err := handler.pool.Query(ctx, statement, claim.id, position)

	if err != nil {
		return nil, fmt.Errorf("read pending results: %w", err)
	}

	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (pendingItem, error) {
		var item pendingItem

		err := row.Scan(&item.instance, &item.application, &item.environment, &item.name, &item.ordinal)

		return item, err
	})

	if err != nil {
		return nil, fmt.Errorf("read pending results: %w", err)
	}

	return items, nil
}

func (handler *Handler) runWaitStep(
	workerCtx context.Context,
	runCtx context.Context,
	claim *runClaim,
	step runStepRecord,
) error {
	if step.seconds == nil {
		return nil
	}

	duration := time.Duration(*step.seconds) * time.Second
	limit := time.Duration(step.timeoutSeconds) * time.Second

	// One timer, because two that end together would let chance decide whether a wait as long as its limit succeeds.
	timer := time.NewTimer(min(duration, limit))
	defer timer.Stop()

	select {
	case <-runCtx.Done():
		return nil
	case <-timer.C:
	}

	if duration > limit {
		return handler.withRun(workerCtx, claim, func(tx pgx.Tx) error {
			_, err := tx.Exec(
				workerCtx,
				`UPDATE workflow_instance_results SET state = 'failed', code = 'timeout',
					message = 'The step exceeded its time limit.', finished_at = clock_timestamp()
				 WHERE run_id = $1 AND position = $2 AND state IN ('pending', 'running')`,
				claim.id, step.position,
			)

			return err
		})
	}

	return handler.withRun(workerCtx, claim, func(tx pgx.Tx) error {
		_, err := tx.Exec(
			workerCtx,
			`UPDATE workflow_instance_results SET state = 'succeeded', started_at = clock_timestamp(),
				finished_at = clock_timestamp()
			 WHERE run_id = $1 AND position = $2 AND state IN ('pending', 'running')`,
			claim.id, step.position,
		)

		return err
	})
}

func (handler *Handler) runStep(
	workerCtx context.Context,
	runCtx context.Context,
	claim *runClaim,
	step runStepRecord,
) error {
	if step.kind == generated.WorkflowStepKindDeploy && step.releaseID != nil {
		missing, err := handler.skipIneligible(workerCtx, claim, step)

		if err != nil {
			return err
		}

		if missing {
			return nil
		}
	}

	items, err := handler.pendingItems(workerCtx, claim, step.position)

	if err != nil {
		return err
	}

	batchSize := claim.batchSize

	if batchSize < 1 {
		batchSize = defaultBatchSize
	}

	for offset := 0; offset < len(items); offset += batchSize {
		if workerCtx.Err() != nil {
			return workerCtx.Err()
		}

		if runCtx.Err() != nil {
			return runCtx.Err()
		}

		batch := items[offset:min(offset+batchSize, len(items))]

		var group sync.WaitGroup
		var mutex sync.Mutex
		var failure error

		for _, item := range batch {
			group.Add(1)

			go func(item pendingItem) {
				defer group.Done()

				if err := handler.runInstance(workerCtx, runCtx, claim, step, item); err != nil {
					mutex.Lock()

					if failure == nil {
						failure = err
					}

					mutex.Unlock()
				}
			}(item)
		}

		group.Wait()

		if failure != nil {
			return failure
		}

		if workerCtx.Err() != nil {
			return workerCtx.Err()
		}

		if runCtx.Err() != nil {
			return runCtx.Err()
		}

		failed, err := handler.countFailed(workerCtx, claim, step.position)

		if err != nil {
			return err
		}

		if claim.failureLimit > 0 && failed >= claim.failureLimit {
			return handler.skipPending(workerCtx, claim, step.position, "failure_limit",
				fmt.Sprintf("The failure limit of %d was reached.", claim.failureLimit))
		}
	}

	return nil
}

// skipIneligible marks instances that the release does not belong to as skipped. It reports whether the release
// itself is missing, in which case every pending result fails.
func (handler *Handler) skipIneligible(
	ctx context.Context,
	claim *runClaim,
	step runStepRecord,
) (bool, error) {
	const find = "SELECT application_id, environment_id FROM releases WHERE workspace_id = $1 AND id = $2"

	var application, environment uuid.UUID

	err := handler.pool.QueryRow(ctx, find, claim.workspace, *step.releaseID).Scan(&application, &environment)

	if errors.Is(err, pgx.ErrNoRows) {
		return true, handler.withRun(ctx, claim, func(tx pgx.Tx) error {
			_, err := tx.Exec(
				ctx,
				`UPDATE workflow_instance_results SET state = 'failed', code = 'release_not_found',
					message = 'The deployment step names a release that does not exist in this workspace.',
					finished_at = clock_timestamp()
				 WHERE run_id = $1 AND position = $2 AND state = 'pending'`,
				claim.id, step.position,
			)

			return err
		})
	}

	if err != nil {
		return false, fmt.Errorf("read workflow release: %w", err)
	}

	return false, handler.withRun(ctx, claim, func(tx pgx.Tx) error {
		const skip = `
			UPDATE workflow_instance_results r SET state = 'skipped', code = 'not_in_release',
				message = 'The instance is not part of the release''s application and environment.',
				finished_at = clock_timestamp()
			FROM workflow_run_targets t
			WHERE r.run_id = $1 AND r.position = $2 AND r.state = 'pending'
				AND t.run_id = r.run_id AND t.instance_id = r.instance_id
				AND (t.application_id <> $3 OR t.environment_id <> $4)`

		_, err := tx.Exec(ctx, skip, claim.id, step.position, application, environment)

		return err
	})
}

func (handler *Handler) countFailed(ctx context.Context, claim *runClaim, position int) (int, error) {
	const statement = `
		SELECT count(*) FROM workflow_instance_results
		WHERE run_id = $1 AND position = $2 AND state IN ('failed', 'refused')`

	var failed int

	if err := handler.pool.QueryRow(ctx, statement, claim.id, position).Scan(&failed); err != nil {
		return 0, fmt.Errorf("count failed results: %w", err)
	}

	return failed, nil
}

func (handler *Handler) skipPending(
	ctx context.Context,
	claim *runClaim,
	position int,
	code string,
	message string,
) error {
	return handler.withRun(ctx, claim, func(tx pgx.Tx) error {
		_, err := tx.Exec(
			ctx,
			`UPDATE workflow_instance_results SET state = 'skipped', code = $3, message = $4,
				finished_at = clock_timestamp()
			 WHERE run_id = $1 AND position = $2 AND state = 'pending'`,
			claim.id, position, code, message,
		)

		if err != nil {
			return fmt.Errorf("skip pending results: %w", err)
		}

		return nil
	})
}

func (handler *Handler) runInstance(
	workerCtx context.Context,
	runCtx context.Context,
	claim *runClaim,
	step runStepRecord,
	item pendingItem,
) error {
	config := step.config()
	total := config.retries + 1

	for attempt := 1; attempt <= total; attempt++ {
		if workerCtx.Err() != nil {
			return workerCtx.Err()
		}

		if runCtx.Err() != nil {
			return runCtx.Err()
		}

		if err := handler.markResult(workerCtx, claim, step.position, item.instance, "running", attempt, "", ""); err != nil {
			return err
		}

		if err := handler.authorizeInstance(workerCtx, claim, step.kind, item); err != nil {
			code, message := describeFailure(err)

			return handler.markResult(workerCtx, claim, step.position, item.instance, "refused", attempt, code, message)
		}

		attemptCtx, cancel := context.WithTimeout(runCtx, time.Duration(step.timeoutSeconds)*time.Second)
		err := handler.performInstance(workerCtx, attemptCtx, claim, step, item, attempt)
		timedOut := errors.Is(attemptCtx.Err(), context.DeadlineExceeded) && runCtx.Err() == nil
		cancel()

		if workerCtx.Err() != nil {
			return workerCtx.Err()
		}

		if runCtx.Err() != nil {
			return runCtx.Err()
		}

		if err == nil {
			return handler.markResult(workerCtx, claim, step.position, item.instance, "succeeded", attempt, "", "")
		}

		if timedOut {
			err = fault.New(http.StatusGatewayTimeout, "timeout", "The step exceeded its time limit.")
		}

		code, message, retryable := describeOutcome(err)

		if retryable && attempt < total {
			if err := handler.pause(runCtx, workerCtx); err != nil {
				return err
			}

			continue
		}

		return handler.markResult(workerCtx, claim, step.position, item.instance, "failed", attempt, code, message)
	}

	return nil
}

func describeFailure(err error) (string, string) {
	code, message, _ := describeOutcome(err)

	return code, message
}

func describeOutcome(err error) (string, string, bool) {
	var failure *fault.Error

	if errors.As(err, &failure) {
		switch failure.Status {
		case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound,
			http.StatusConflict, http.StatusUnprocessableEntity, http.StatusBadRequest:
			return failure.Code, failure.Message, false
		case http.StatusGatewayTimeout:
			return failure.Code, failure.Message, true
		}

		if failure.Status >= 500 {
			return failure.Code, failure.Message, true
		}

		return failure.Code, failure.Message, false
	}

	return "action_failed", "The step action failed.", true
}

func (handler *Handler) pause(runCtx context.Context, workerCtx context.Context) error {
	if handler.retryDelay <= 0 {
		return nil
	}

	timer := time.NewTimer(handler.retryDelay)
	defer timer.Stop()

	select {
	case <-runCtx.Done():
		return runCtx.Err()
	case <-workerCtx.Done():
		return workerCtx.Err()
	case <-timer.C:
		return nil
	}
}

func (handler *Handler) markResult(
	ctx context.Context,
	claim *runClaim,
	position int,
	instance uuid.UUID,
	state string,
	attempt int,
	code string,
	message string,
) error {
	return handler.withRun(ctx, claim, func(tx pgx.Tx) error {
		const update = `
			UPDATE workflow_instance_results SET state = $4, attempt = $5, code = nullif($6, ''),
				message = nullif($7, ''), started_at = coalesce(started_at, clock_timestamp()),
				finished_at = CASE WHEN $4 IN ('succeeded', 'failed', 'refused', 'skipped', 'cancelled')
					THEN clock_timestamp() ELSE NULL END
			WHERE run_id = $1 AND position = $2 AND instance_id = $3`

		if _, err := tx.Exec(ctx, update, claim.id, position, instance, state, attempt, code, message); err != nil {
			return fmt.Errorf("record step result: %w", err)
		}

		if state == "running" || state == "succeeded" || state == "failed" || state == "refused" || state == "cancelled" {
			if _, err := tx.Exec(
				ctx,
				`UPDATE workflow_run_steps SET attempt = GREATEST(attempt, $3), state = 'running'
				 WHERE run_id = $1 AND position = $2 AND state IN ('pending', 'running')`,
				claim.id, position, attempt,
			); err != nil {
				return fmt.Errorf("record step attempt: %w", err)
			}
		}

		return nil
	})
}

func (handler *Handler) setReference(
	ctx context.Context,
	claim *runClaim,
	position int,
	instance uuid.UUID,
	column string,
	reference uuid.UUID,
) error {
	if reference == uuid.Nil {
		return nil
	}

	statement := "UPDATE workflow_instance_results SET " + column + " = $4 WHERE run_id = $1 AND position = $2 AND instance_id = $3"

	return handler.withRun(ctx, claim, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, statement, claim.id, position, instance, reference)

		return err
	})
}

func (handler *Handler) authorizeInstance(
	ctx context.Context,
	claim *runClaim,
	kind generated.WorkflowStepKind,
	item pendingItem,
) error {
	principal := claim.author.principal(claim.workspace)

	if principal.Kind == access.KindToken {
		const active = `
			SELECT EXISTS (SELECT 1 FROM tokens
				WHERE id = $1 AND workspace_id = $2 AND revoked_at IS NULL
					AND (expires_at IS NULL OR expires_at > clock_timestamp()))`

		var valid bool

		if err := handler.pool.QueryRow(ctx, active, principal.ID, claim.workspace).Scan(&valid); err != nil {
			return fmt.Errorf("check workflow token: %w", err)
		}

		if !valid {
			return fault.Forbidden("The workflow author's token has been revoked or has expired.")
		}
	}

	var permission access.Permission

	switch kind {
	case generated.WorkflowStepKindPower:
		permission = access.InstanceControl
	case generated.WorkflowStepKindCommand:
		permission = access.ConsoleWrite
	case generated.WorkflowStepKindBackup:
		permission = access.BackupCreate
	case generated.WorkflowStepKindDeploy:
		permission = access.DeploymentCreate
	default:
		return nil
	}

	environment := item.environment

	err := access.Require(access.Attach(ctx, principal), handler.pool, access.Request{
		Workspace: claim.workspace, Permission: permission, Scope: item.application, Environment: &environment,
		Instance: item.instance,
	})

	var failure *fault.Error

	if errors.As(err, &failure) && failure.Code == "not_found" {
		return fault.Forbidden("The workflow author may not act on this instance.")
	}

	return err
}

func (handler *Handler) performInstance(
	workerCtx context.Context,
	attemptCtx context.Context,
	claim *runClaim,
	step runStepRecord,
	item pendingItem,
	attempt int,
) error {
	config := step.config()
	// Steps act in the author's name, so their ordinary handlers check the same permissions and record the same actor.
	attemptCtx = access.Attach(attemptCtx, claim.author.principal(claim.workspace))

	switch step.kind {
	case generated.WorkflowStepKindPower:
		if config.action == nil {
			return fault.Invalid("The power step has no action.")
		}

		key := fmt.Sprintf("workflow:%s:%d:%s:%d", claim.id, step.position, item.instance, attempt)
		work, err := handler.actions.Power(attemptCtx, PowerRequest{
			Workspace: claim.workspace, Instance: item.instance, Application: item.application,
			Environment: item.environment, Action: *config.action, Key: key,
		})

		if err != nil {
			return err
		}

		if err := handler.setReference(workerCtx, claim, step.position, item.instance, "operation_id", work.Reference()); err != nil {
			return err
		}

		return work.Wait(attemptCtx)
	case generated.WorkflowStepKindCommand:
		if config.command == nil {
			return fault.Invalid("The command step has no command.")
		}

		key := fmt.Sprintf("workflow:%s:%d:%s:%d", claim.id, step.position, item.instance, attempt)

		return handler.actions.Command(attemptCtx, CommandRequest{
			Workspace: claim.workspace, Instance: item.instance, Application: item.application,
			Environment: item.environment, Line: *config.command, Key: key,
		})
	case generated.WorkflowStepKindBackup:
		label := ""

		if config.label != nil {
			label = *config.label
		}

		key := fmt.Sprintf("workflow:%s:%d:%s:%d", claim.id, step.position, item.instance, attempt)
		work, err := handler.actions.Backup(attemptCtx, BackupRequest{
			Workspace: claim.workspace, Instance: item.instance, Application: item.application,
			Environment: item.environment, Label: label, Key: key,
		})

		if err != nil {
			return err
		}

		if err := handler.setReference(workerCtx, claim, step.position, item.instance, "backup_id", work.Reference()); err != nil {
			return err
		}

		return work.Wait(attemptCtx)
	case generated.WorkflowStepKindDeploy:
		if config.releaseID == nil {
			return fault.Invalid("The deploy step has no release.")
		}

		key := fmt.Sprintf(
			"workflow:%s:%d:%s:%s:%s:%d", claim.id, step.position, item.application, item.environment,
			*config.releaseID, attempt,
		)
		work, err := handler.actions.Deploy(attemptCtx, DeployRequest{
			Workspace: claim.workspace, Application: item.application, Environment: item.environment,
			Release: *config.releaseID, Key: key,
		})

		if err != nil {
			return err
		}

		if err := handler.setReference(workerCtx, claim, step.position, item.instance, "deployment_id", work.Reference()); err != nil {
			return err
		}

		return work.Wait(attemptCtx)
	default:
		return fault.Invalid("The step kind cannot act on an instance.")
	}
}

func (handler *Handler) finishStep(ctx context.Context, claim *runClaim, step runStepRecord) (bool, error) {
	failed := false

	err := handler.withRun(ctx, claim, func(tx pgx.Tx) error {
		const counts = `
			SELECT count(*) FILTER (WHERE state IN ('failed', 'refused')),
				count(*) FILTER (WHERE state IN ('pending', 'running'))
			FROM workflow_instance_results WHERE run_id = $1 AND position = $2`

		var failures, unfinished int

		if err := tx.QueryRow(ctx, counts, claim.id, step.position).Scan(&failures, &unfinished); err != nil {
			return fmt.Errorf("count step results: %w", err)
		}

		state := "succeeded"
		var code *string
		var message *string

		if failures > 0 {
			state = "failed"
			failed = true

			failureCode := "step_failed"
			failureMessage := fmt.Sprintf("%d instances did not succeed.", failures)

			if claim.failureLimit > 0 && failures >= claim.failureLimit {
				failureCode = "failure_limit"
				failureMessage = fmt.Sprintf("The failure limit of %d was reached.", claim.failureLimit)
			}

			code = &failureCode
			message = &failureMessage
		}

		const update = `
			UPDATE workflow_run_steps SET state = $3, code = $4, message = $5, finished_at = clock_timestamp()
			WHERE run_id = $1 AND position = $2`

		if _, err := tx.Exec(ctx, update, claim.id, step.position, state, code, message); err != nil {
			return fmt.Errorf("finish run step: %w", err)
		}

		return nil
	})

	return failed, err
}

func (handler *Handler) finishRun(ctx context.Context, claim *runClaim) error {
	return handler.withRun(ctx, claim, func(tx pgx.Tx) error {
		run, err := loadRun(ctx, tx, claim.workspace, claim.id)

		if err != nil {
			return err
		}

		if run.cancelling {
			return applyCancel(ctx, tx, handler.authContext(ctx, claim), claim)
		}

		authCtx := handler.authContext(ctx, claim)

		if claim.total == 0 {
			if _, err := tx.Exec(
				ctx,
				`UPDATE workflow_run_steps SET state = 'skipped', code = 'no_targets',
					message = 'No instances matched the workflow targets when the run started.',
					finished_at = clock_timestamp()
				 WHERE run_id = $1 AND state IN ('pending', 'running')`,
				claim.id,
			); err != nil {
				return err
			}

			const finishEmpty = `
				UPDATE workflow_runs SET state = 'succeeded', code = 'no_targets',
					message = 'No instances matched the workflow targets when the run started.',
					finished_at = clock_timestamp()
				WHERE workspace_id = $1 AND id = $2`

			if _, err := tx.Exec(ctx, finishEmpty, claim.workspace, claim.id); err != nil {
				return err
			}

			return audit.Write(authCtx, tx, audit.Record{
				Workspace: claim.workspace, Action: "workflow.run.completed", Kind: "workflow_run",
				Resource: claim.id, Scope: claim.scope,
				Details: map[string]any{"workflowId": claim.workflow, "trigger": claim.trigger, "state": "succeeded", "total": 0},
			})
		}

		steps, err := loadRunSteps(ctx, tx, claim.id)

		if err != nil {
			return err
		}

		failedStep := -1
		failureCode := ""
		failureMessage := ""

		for _, step := range steps {
			if step.state == generated.WorkflowStepStateFailed || step.state == generated.WorkflowStepStateCancelled {
				if failedStep == -1 {
					failedStep = step.position

					if step.code != nil {
						failureCode = *step.code
					}

					if step.message != nil {
						failureMessage = *step.message
					}
				}
			}
		}

		state := "succeeded"
		var code *string
		var message *string

		if failedStep >= 0 {
			state = "failed"

			if failureCode == "" {
				failureCode = "step_failed"
			}

			if failureMessage == "" {
				failureMessage = "A workflow step failed."
			}

			code = &failureCode
			message = &failureMessage

			if _, err := tx.Exec(
				ctx,
				`UPDATE workflow_run_steps SET state = 'skipped', code = 'previous_step_failed',
					message = 'An earlier step failed.', finished_at = clock_timestamp()
				 WHERE run_id = $1 AND position > $2 AND state IN ('pending', 'running')`,
				claim.id, failedStep,
			); err != nil {
				return err
			}

			if _, err := tx.Exec(
				ctx,
				`UPDATE workflow_instance_results SET state = 'skipped', code = 'previous_step_failed',
					message = 'An earlier step failed.', finished_at = clock_timestamp()
				 WHERE run_id = $1 AND position > $2 AND state IN ('pending', 'running')`,
				claim.id, failedStep,
			); err != nil {
				return err
			}
		}

		const finish = `
			UPDATE workflow_runs SET state = $3, code = $4, message = $5, finished_at = clock_timestamp()
			WHERE workspace_id = $1 AND id = $2`

		if _, err := tx.Exec(ctx, finish, claim.workspace, claim.id, state, code, message); err != nil {
			return fmt.Errorf("finish workflow run: %w", err)
		}

		record := audit.Record{
			Workspace: claim.workspace, Action: "workflow.run.completed", Kind: "workflow_run",
			Resource: claim.id, Scope: claim.scope,
			Details: map[string]any{
				"workflowId": claim.workflow, "trigger": claim.trigger, "state": state, "total": claim.total,
			},
		}

		if state == "failed" {
			record.Outcome = audit.Failed

			if failureCode != "" {
				record.Code = failureCode
			}
		}

		return audit.Write(authCtx, tx, record)
	})
}

func (handler *Handler) cancelRun(ctx context.Context, claim *runClaim) error {
	return handler.withRun(ctx, claim, func(tx pgx.Tx) error {
		return applyCancel(ctx, tx, handler.authContext(ctx, claim), claim)
	})
}

func applyCancel(ctx context.Context, tx pgx.Tx, authCtx context.Context, claim *runClaim) error {
	const steps = `
		UPDATE workflow_run_steps SET state = 'cancelled', code = 'cancelled', message = 'The run was cancelled.',
			finished_at = clock_timestamp()
		WHERE run_id = $1 AND state IN ('pending', 'running')`

	if _, err := tx.Exec(ctx, steps, claim.id); err != nil {
		return fmt.Errorf("cancel run steps: %w", err)
	}

	const results = `
		UPDATE workflow_instance_results SET state = 'cancelled', code = 'cancelled',
			message = 'The run was cancelled.', finished_at = clock_timestamp()
		WHERE run_id = $1 AND state IN ('pending', 'running')`

	if _, err := tx.Exec(ctx, results, claim.id); err != nil {
		return fmt.Errorf("cancel run results: %w", err)
	}

	const finish = `
		UPDATE workflow_runs SET state = 'cancelled', cancelling = true, code = 'cancelled',
			message = 'The run was cancelled.', finished_at = clock_timestamp()
		WHERE workspace_id = $1 AND id = $2`

	if _, err := tx.Exec(ctx, finish, claim.workspace, claim.id); err != nil {
		return fmt.Errorf("cancel run: %w", err)
	}

	record := audit.Record{
		Workspace: claim.workspace, Action: "workflow.run.cancelled", Kind: "workflow_run", Resource: claim.id,
		Scope:   claim.scope,
		Details: map[string]any{"workflowId": claim.workflow, "trigger": claim.trigger},
	}

	if err := audit.Write(authCtx, tx, record); err != nil {
		return err
	}

	return nil
}

func (handler *Handler) failRun(ctx context.Context, claim *runClaim) error {
	return handler.withRun(ctx, claim, func(tx pgx.Tx) error {
		if _, err := tx.Exec(
			ctx,
			`UPDATE workflow_run_steps SET state = 'failed', code = 'internal', message = 'The server could not continue the run.',
				finished_at = clock_timestamp() WHERE run_id = $1 AND state IN ('pending', 'running')`,
			claim.id,
		); err != nil {
			return err
		}

		if _, err := tx.Exec(
			ctx,
			`UPDATE workflow_instance_results SET state = 'failed', code = 'internal',
				message = 'The server could not continue the run.', finished_at = clock_timestamp()
			 WHERE run_id = $1 AND state IN ('pending', 'running')`,
			claim.id,
		); err != nil {
			return err
		}

		if _, err := tx.Exec(
			ctx,
			`UPDATE workflow_runs SET state = 'failed', code = 'internal',
				message = 'The server could not continue the run.', finished_at = clock_timestamp()
			 WHERE workspace_id = $1 AND id = $2`,
			claim.workspace, claim.id,
		); err != nil {
			return err
		}

		return audit.Write(handler.authContext(ctx, claim), tx, audit.Record{
			Workspace: claim.workspace, Action: "workflow.run.completed", Kind: "workflow_run", Resource: claim.id,
			Scope: claim.scope, Outcome: audit.Failed, Code: "internal",
			Details: map[string]any{"workflowId": claim.workflow, "trigger": claim.trigger, "state": "failed"},
		})
	})
}
