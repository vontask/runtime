package backups

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/fleet"
	"github.com/vontask/runtime/internal/control/schedule"
	"github.com/vontask/runtime/internal/control/transfers"
)

const scheduleRunColumns = `id, workspace_id, schedule_id, policy_id, instance_id, application_id, environment_id,
	scheduled_for, state, code, message, backup_id, author_kind, author_id, author_name, claimed_until, created_at,
	updated_at, finished_at`

type scheduleRunRow struct {
	ID uuid.UUID

	Workspace uuid.UUID

	Schedule uuid.UUID

	Policy uuid.UUID

	Instance uuid.UUID

	Application uuid.UUID

	Environment uuid.UUID

	ScheduledFor time.Time

	State string

	Code *string

	Message *string

	BackupID *uuid.UUID

	AuthorKind string

	AuthorID uuid.UUID

	AuthorName string

	ClaimedUntil *time.Time

	CreatedAt time.Time

	UpdatedAt time.Time

	FinishedAt *time.Time
}

func scanScheduleRun(row pgx.CollectableRow) (*scheduleRunRow, error) {
	found := &scheduleRunRow{}
	err := row.Scan(
		&found.ID, &found.Workspace, &found.Schedule, &found.Policy, &found.Instance, &found.Application,
		&found.Environment, &found.ScheduledFor, &found.State, &found.Code, &found.Message, &found.BackupID,
		&found.AuthorKind, &found.AuthorID, &found.AuthorName, &found.ClaimedUntil, &found.CreatedAt,
		&found.UpdatedAt, &found.FinishedAt,
	)

	return found, err
}

// processBackupSchedules claims due policy schedules and advances pending occurrence rows. It creates at most one
// occurrence decision per due schedule and processes a bounded number of pending rows each tick.
func (handler *Handler) processBackupSchedules(ctx context.Context) error {
	if err := handler.planDueSchedules(ctx); err != nil {
		return err
	}

	for range defaultOccurrenceBatch {
		claimed, err := handler.claimOccurrence(ctx)

		if err != nil {
			return err
		}

		if claimed == nil {
			return nil
		}

		if err := handler.processOccurrence(ctx, claimed); err != nil {
			handler.logger.WarnContext(
				ctx, "A scheduled backup occurrence could not be processed.", "occurrence", claimed.ID, "error", err,
			)
		}
	}

	return nil
}

func (handler *Handler) planDueSchedules(ctx context.Context) error {
	now := handler.now().UTC()

	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		const selectDue = `
			SELECT ` + scheduleColumns + ` FROM backup_schedules s
			WHERE s.enabled AND s.next_run_at IS NOT NULL AND s.next_run_at <= $1
			ORDER BY s.next_run_at, s.id LIMIT $2 FOR UPDATE OF s SKIP LOCKED`

		due, err := collect(ctx, tx, scanSchedule, selectDue, now, defaultScheduleBatch)

		if err != nil {
			return fmt.Errorf("find due backup schedules: %w", err)
		}

		for _, item := range due {
			if item == nil {
				continue
			}

			if err := handler.fireSchedule(ctx, tx, item, now); err != nil {
				return err
			}
		}

		return nil
	})
}

func (handler *Handler) fireSchedule(
	ctx context.Context,
	tx pgx.Tx,
	item *scheduleRow,
	now time.Time,
) error {
	if item.NextRunAt == nil {
		return nil
	}

	outcome, err := schedule.EvaluateDue(
		item.Cron, item.TimeZone, *item.NextRunAt, now, handler.scheduleGrace, item.MissedRun,
	)

	if err != nil {
		return fmt.Errorf("evaluate backup schedule %s: %w", item.ID, err)
	}

	if _, err := tx.Exec(
		ctx, "UPDATE backup_schedules SET next_run_at = $2 WHERE workspace_id = $1 AND id = $3",
		item.Workspace, outcome.Next, item.ID,
	); err != nil {
		return fmt.Errorf("advance backup schedule: %w", err)
	}

	if !outcome.Fire {
		return nil
	}

	policy, err := findPolicy(ctx, tx, item.Workspace, item.Policy)

	if err != nil {
		if isCode(err, "not_found") {
			return nil
		}

		return err
	}

	if !policy.Enabled {
		return handler.auditOccurrence(ctx, tx, item, policy, nil, "backup.schedule_skipped", "policy_disabled", "")
	}

	targets, err := handler.scheduleTargets(ctx, tx, policy)

	if err != nil {
		return err
	}

	author := access.Principal{
		Kind: item.AuthorKind, ID: item.AuthorID, Name: item.AuthorName,
	}

	if item.AuthorKind == access.KindToken || item.AuthorKind == access.KindPlugin {
		author.Workspace = item.Workspace
	}

	if item.AuthorKind == access.KindPlugin {
		author.Activation = author.ID
	}

	for _, target := range targets {
		if err := handler.planOccurrence(
			ctx, tx, item, policy, target, outcome.ScheduledFor, now, author,
		); err != nil {
			return err
		}
	}

	_, err = tx.Exec(
		ctx, "UPDATE backup_schedules SET last_run_at = $2 WHERE workspace_id = $1 AND id = $3",
		item.Workspace, now, item.ID,
	)

	return err
}

func (handler *Handler) scheduleTargets(
	ctx context.Context,
	tx pgx.Tx,
	policy *policyRow,
) ([]InstanceRef, error) {
	if policy.Instance != nil {
		info, err := loadInstance(ctx, tx, policy.Workspace, *policy.Instance)

		if err != nil {
			if isCode(err, "not_found") {
				return nil, nil
			}

			return nil, err
		}

		return []InstanceRef{{
			ID: info.ID, Application: info.Application, Environment: info.Environment, Name: info.Name,
		}}, nil
	}

	scope := uuid.Nil

	if policy.Scope != nil {
		scope = *policy.Scope
	}

	if scope == uuid.Nil {
		root, err := (&Handler{}).rootScope(ctx, tx, policy.Workspace)

		if err != nil {
			return nil, err
		}

		scope = root
	}

	return handler.resolver.Instances(ctx, tx, policy.Workspace, scope)
}

func (handler *Handler) planOccurrence(
	ctx context.Context,
	tx pgx.Tx,
	item *scheduleRow,
	policy *policyRow,
	target InstanceRef,
	scheduledFor time.Time,
	now time.Time,
	author access.Principal,
) error {
	exempt, err := occurrenceExempt(ctx, tx, policy.Workspace, policy.ID, target.ID, now)

	if err != nil {
		return err
	}

	if exempt {
		return handler.recordPlannedOccurrence(
			ctx, tx, item, target, scheduledFor, author, "skipped", "exempted", "The instance is exempt from the policy.",
		)
	}

	held, err := fleet.Held(ctx, tx, policy.Workspace, target.ID, now)
	if err != nil {
		return err
	}

	if held {
		if err := handler.recordPlannedOccurrence(
			ctx, tx, item, target, scheduledFor, author, "skipped", "instance_held",
			"The instance is on administrative hold.",
		); err != nil {
			return err
		}

		return handler.auditInstanceOccurrence(
			ctx, tx, item, policy, target, scheduledFor, "backup.schedule_skipped", "instance_held",
		)
	}

	active, err := activeScheduledBackups(ctx, tx, policy.Workspace, policy.ID, target.ID)

	if err != nil {
		return err
	}

	pending, err := earlierPendingOccurrences(ctx, tx, item.ID, target.ID, scheduledFor)

	if err != nil {
		return err
	}

	if len(active) > 0 || pending {
		if item.Overlap == "skip" {
			if err := handler.recordPlannedOccurrence(
				ctx, tx, item, target, scheduledFor, author, "skipped", "overlap_skipped",
				"An earlier scheduled backup of this policy is still unfinished.",
			); err != nil {
				return err
			}

			return handler.auditInstanceOccurrence(
				ctx, tx, item, policy, target, scheduledFor, "backup.schedule_skipped", "overlap_skipped",
			)
		}

		if err := handler.cancelOverlap(ctx, tx, item, policy, target, active); err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, `
			UPDATE backup_schedule_runs SET state = 'cancelled', code = 'overlap_cancelled',
				message = 'A newer scheduled occurrence replaced this one.', finished_at = now(), updated_at = now(),
				claimed_until = NULL
			WHERE workspace_id = $1 AND schedule_id = $2 AND instance_id = $3 AND scheduled_for < $4
				AND state IN ('pending', 'running')`,
			policy.Workspace, item.ID, target.ID, scheduledFor,
		); err != nil {
			return err
		}
	}

	return handler.recordPlannedOccurrence(
		ctx, tx, item, target, scheduledFor, author, "pending", "", "",
	)
}

func occurrenceExempt(
	ctx context.Context,
	source database.Source,
	workspace, policy, instance uuid.UUID,
	at time.Time,
) (bool, error) {
	const query = `
		SELECT EXISTS (
			SELECT 1 FROM backup_policy_exemptions e
			WHERE e.workspace_id = $1 AND e.policy_id = $2 AND e.instance_id = $3
				AND (e.ends_at IS NULL OR e.ends_at > $4))`

	var exempt bool

	if err := source.QueryRow(ctx, query, workspace, policy, instance, at).Scan(&exempt); err != nil {
		return false, err
	}

	return exempt, nil
}

type activeBackup struct {
	id uuid.UUID

	archive *uuid.UUID

	manifest *uuid.UUID
}

func activeScheduledBackups(
	ctx context.Context,
	source database.Source,
	workspace, policy, instance uuid.UUID,
) ([]activeBackup, error) {
	const query = `
		SELECT id, archive_transfer_id, manifest_transfer_id FROM backups
		WHERE workspace_id = $1 AND policy_id = $2 AND instance_id = $3 AND source = 'policy'
			AND state IN ('creating', 'uploading', 'verifying')
		FOR UPDATE`

	rows, err := source.Query(ctx, query, workspace, policy, instance)

	if err != nil {
		return nil, err
	}

	defer rows.Close()

	var found []activeBackup

	for rows.Next() {
		var item activeBackup

		if err := rows.Scan(&item.id, &item.archive, &item.manifest); err != nil {
			return nil, err
		}

		found = append(found, item)
	}

	return found, rows.Err()
}

func earlierPendingOccurrences(
	ctx context.Context,
	source database.Source,
	scheduleID, instance uuid.UUID,
	scheduledFor time.Time,
) (bool, error) {
	const query = `
		SELECT EXISTS (
			SELECT 1 FROM backup_schedule_runs
			WHERE schedule_id = $1 AND instance_id = $2 AND scheduled_for < $3
				AND state IN ('pending', 'running'))`

	var exists bool

	if err := source.QueryRow(ctx, query, scheduleID, instance, scheduledFor).Scan(&exists); err != nil {
		return false, err
	}

	return exists, nil
}

func (handler *Handler) recordPlannedOccurrence(
	ctx context.Context,
	tx pgx.Tx,
	item *scheduleRow,
	target InstanceRef,
	scheduledFor time.Time,
	author access.Principal,
	state string,
	code string,
	message string,
) error {
	id, err := uuid.NewV7()

	if err != nil {
		return err
	}

	finished := state != "pending"

	const insert = `
		INSERT INTO backup_schedule_runs (id, workspace_id, schedule_id, policy_id, instance_id, application_id,
			environment_id, scheduled_for, state, code, message, author_kind, author_id, author_name, finished_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, nullif($10, ''), nullif($11, ''), $12, $13, $14,
			CASE WHEN $15 THEN now() END)
		ON CONFLICT (schedule_id, instance_id, scheduled_for) DO NOTHING`

	_, err = tx.Exec(
		ctx, insert, id, item.Workspace, item.ID, item.Policy, target.ID, target.Application, target.Environment,
		scheduledFor.UTC(), state, code, message, author.Kind, author.ID, author.Name, finished,
	)

	return err
}

func (handler *Handler) auditOccurrence(
	ctx context.Context,
	tx pgx.Tx,
	item *scheduleRow,
	policy *policyRow,
	instance *InstanceRef,
	action string,
	code string,
	message string,
) error {
	record := audit.Record{
		Workspace: item.Workspace, Action: action, Kind: "backup_schedule", Resource: item.ID,
		Outcome: audit.Failed, Code: code,
		Details: map[string]any{
			"policyId": item.Policy, "scheduleId": item.ID, "code": code,
		},
	}

	if message != "" {
		record.Details["message"] = message
	}

	if instance != nil {
		record.Scope = instance.Application
		environment := instance.Environment
		record.Environment = &environment
		record.Details["instanceId"] = instance.ID
	} else if policy.Scope != nil {
		record.Scope = *policy.Scope
	}

	return audit.Write(ctx, tx, record)
}

func (handler *Handler) auditInstanceOccurrence(
	ctx context.Context,
	tx pgx.Tx,
	item *scheduleRow,
	policy *policyRow,
	target InstanceRef,
	scheduledFor time.Time,
	action string,
	code string,
) error {
	record := audit.Record{
		Workspace: item.Workspace, Action: action, Kind: "backup_schedule", Resource: item.ID,
		Scope: target.Application, Environment: &target.Environment, Outcome: audit.Failed, Code: code,
		Details: map[string]any{
			"policyId": item.Policy, "scheduleId": item.ID, "instanceId": target.ID,
			"scheduledFor": scheduledFor.UTC(),
		},
	}

	return audit.Write(ctx, tx, record)
}

func (handler *Handler) cancelOverlap(
	ctx context.Context,
	tx pgx.Tx,
	item *scheduleRow,
	policy *policyRow,
	target InstanceRef,
	active []activeBackup,
) error {
	for _, backup := range active {
		for _, transfer := range []*uuid.UUID{backup.archive, backup.manifest} {
			if transfer == nil {
				continue
			}

			current, err := transfers.Lock(ctx, tx, item.Workspace, *transfer)

			if err != nil {
				if isCode(err, "not_found") {
					continue
				}

				return err
			}

			if !current.Ended() && !current.Succeeded() {
				if err := transfers.Cancel(ctx, tx, current); err != nil {
					return err
				}
			}
		}

		if _, err := tx.Exec(ctx, `
			UPDATE backups SET state = 'failed', code = 'overlap_cancelled', updated_at = now()
			WHERE workspace_id = $1 AND id = $2 AND state IN ('creating', 'uploading', 'verifying')`,
			item.Workspace, backup.id,
		); err != nil {
			return err
		}

		if err := audit.Write(ctx, tx, audit.Record{
			Workspace: item.Workspace, Action: "backup.failed", Kind: "backup", Resource: backup.id,
			Scope: target.Application, Environment: &target.Environment, Outcome: audit.Failed,
			Code: "overlap_cancelled",
			Details: map[string]any{
				"instanceId": target.ID, "policyId": policy.ID, "scheduleId": item.ID,
				"reason": "overlap_cancelled",
			},
		}); err != nil {
			return err
		}

		if err := handler.appendChanged(
			ctx, tx, item.Workspace, "backup.changed", backup.id, target.Application, &target.Environment,
		); err != nil {
			return err
		}
	}

	return nil
}

func (handler *Handler) claimOccurrence(ctx context.Context) (*scheduleRunRow, error) {
	var claimed *scheduleRunRow

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		const claim = `
			UPDATE backup_schedule_runs SET state = 'running',
				claimed_until = clock_timestamp() + interval '30 seconds', updated_at = now()
			WHERE id = (
				SELECT id FROM backup_schedule_runs
				WHERE state = 'pending' OR (state = 'running' AND claimed_until < clock_timestamp())
				ORDER BY scheduled_for, id LIMIT 1 FOR UPDATE SKIP LOCKED
			)
			RETURNING ` + scheduleRunColumns

		found, err := collect(ctx, tx, scanScheduleRun, claim)

		if err != nil {
			return fmt.Errorf("claim backup occurrence: %w", err)
		}

		if len(found) > 0 {
			claimed = found[0]
		}

		return nil
	})

	return claimed, err
}

func (handler *Handler) processOccurrence(ctx context.Context, run *scheduleRunRow) error {
	var state string

	if err := handler.pool.QueryRow(
		ctx, "SELECT state FROM backup_schedule_runs WHERE workspace_id = $1 AND id = $2",
		run.Workspace, run.ID,
	).Scan(&state); err != nil {
		return err
	}

	if state != "running" {
		return nil
	}

	author := access.Principal{Kind: run.AuthorKind, ID: run.AuthorID, Name: run.AuthorName}

	if run.AuthorKind == access.KindToken || run.AuthorKind == access.KindPlugin {
		author.Workspace = run.Workspace
	}

	if run.AuthorKind == access.KindPlugin {
		author.Activation = author.ID
	}

	if err := ensureAuthorActive(ctx, handler.pool, run.Workspace, author); err != nil {
		return handler.markOccurrence(ctx, run, "failed", failureCode(err), err.Error(), nil)
	}

	authCtx := access.Attach(ctx, author)
	policy := run.Policy
	scheduleID := run.Schedule
	scheduledFor := run.ScheduledFor.UTC()

	created, err := handler.createBackup(authCtx, run.Workspace, run.Instance, CreateBackupInput{
		Source: "policy", policyID: &policy, scheduleID: &scheduleID, scheduledFor: &scheduledFor,
	})

	if err != nil {
		code := failureCode(err)

		// The workspace has too many unfinished backups. The occurrence waits for its turn instead of being lost.
		if code == "backup_limit" {
			_, err := handler.pool.Exec(ctx, `
				UPDATE backup_schedule_runs SET claimed_until = clock_timestamp() + $3::interval, updated_at = now()
				WHERE workspace_id = $1 AND id = $2 AND state = 'running'`, run.Workspace, run.ID, batchClaim)

			return err
		}

		state := "failed"

		if code == "policy_inactive" || code == "instance_held" {
			state = "skipped"
		}

		return handler.markOccurrence(ctx, run, state, code, err.Error(), nil)
	}

	return handler.markOccurrence(ctx, run, "succeeded", "", "", &created.ID)
}

func ensureAuthorActive(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	author access.Principal,
) error {
	if author.Kind != access.KindToken {
		return nil
	}

	const query = `
		SELECT EXISTS (SELECT 1 FROM tokens
			WHERE id = $1 AND workspace_id = $2 AND revoked_at IS NULL
				AND (expires_at IS NULL OR expires_at > clock_timestamp()))`

	var active bool

	if err := source.QueryRow(ctx, query, author.ID, workspace).Scan(&active); err != nil {
		return err
	}

	if !active {
		return fault.Forbidden("The author's token has been revoked or has expired.")
	}

	return nil
}

func (handler *Handler) markOccurrence(
	ctx context.Context,
	run *scheduleRunRow,
	state string,
	code string,
	message string,
	backupID *uuid.UUID,
) error {
	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE backup_schedule_runs SET state = $3, code = nullif($4, ''), message = nullif($5, ''),
				backup_id = $6, finished_at = now(), claimed_until = NULL, updated_at = now()
			WHERE workspace_id = $1 AND id = $2 AND state = 'running'`,
			run.Workspace, run.ID, state, code, message, backupID,
		)

		if err != nil {
			return err
		}

		if tag.RowsAffected() == 0 {
			return nil
		}

		if state == "succeeded" && backupID != nil {
			if _, err := tx.Exec(ctx, `
				UPDATE backup_schedules SET last_backup_id = $3 WHERE workspace_id = $1 AND id = $2`,
				run.Workspace, run.Schedule, *backupID,
			); err != nil {
				return err
			}
		}

		if state == "failed" || state == "skipped" {
			action := "backup.schedule_failed"

			if state == "skipped" {
				action = "backup.schedule_skipped"
			}

			record := audit.Record{
				Workspace: run.Workspace, Action: action, Kind: "backup_schedule", Resource: run.Schedule,
				Scope: run.Application, Environment: &run.Environment, Outcome: audit.Failed, Code: code,
				Details: map[string]any{
					"policyId": run.Policy, "scheduleId": run.Schedule, "instanceId": run.Instance,
					"scheduledFor": run.ScheduledFor.UTC(), "occurrenceId": run.ID,
				},
			}

			if message != "" {
				record.Details["message"] = message
			}

			if err := audit.Write(ctx, tx, record); err != nil {
				return err
			}
		}

		return nil
	})
}

func failureCode(err error) string {
	var failure *fault.Error

	if errors.As(err, &failure) && failure.Code != "" {
		return failure.Code
	}

	return "schedule_failed"
}
