package backups

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/schedule"
)

type scheduleRow struct {
	ID uuid.UUID

	Workspace uuid.UUID

	Policy uuid.UUID

	Cron string

	TimeZone string

	Enabled bool

	MissedRun string

	Overlap string

	NextRunAt *time.Time

	LastRunAt *time.Time

	LastBackupID *uuid.UUID

	AuthorKind string

	AuthorID uuid.UUID

	AuthorName string

	CreatedAt time.Time

	UpdatedAt time.Time
}

const scheduleColumns = `s.id, s.workspace_id, s.policy_id, s.cron, s.time_zone, s.enabled, s.missed_run, s.overlap,
	s.next_run_at, s.last_run_at, s.last_backup_id, s.author_kind, s.author_id, s.author_name, s.created_at,
	s.updated_at`

func scanSchedule(row pgx.CollectableRow) (*scheduleRow, error) {
	found := &scheduleRow{}
	err := row.Scan(
		&found.ID, &found.Workspace, &found.Policy, &found.Cron, &found.TimeZone, &found.Enabled, &found.MissedRun,
		&found.Overlap, &found.NextRunAt, &found.LastRunAt, &found.LastBackupID, &found.AuthorKind, &found.AuthorID,
		&found.AuthorName, &found.CreatedAt, &found.UpdatedAt,
	)

	return found, err
}

func (schedule *scheduleRow) present() generated.BackupSchedule {
	shown := generated.BackupSchedule{
		ID: schedule.ID, PolicyID: schedule.Policy, Cron: schedule.Cron, TimeZone: schedule.TimeZone,
		Enabled: schedule.Enabled, MissedRun: generated.BackupMissedRun(schedule.MissedRun),
		Overlap: generated.BackupOverlap(schedule.Overlap), NextRunAt: schedule.NextRunAt,
		LastRunAt: schedule.LastRunAt, LastBackupID: schedule.LastBackupID,
		Author:    presentActor(schedule.AuthorKind, schedule.AuthorID, schedule.AuthorName),
		CreatedAt: schedule.CreatedAt, UpdatedAt: schedule.UpdatedAt,
	}

	return shown
}

func findScheduleByPolicy(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	policy uuid.UUID,
) (*scheduleRow, error) {
	const statement = "SELECT " + scheduleColumns +
		` FROM backup_schedules s WHERE s.workspace_id = $1 AND s.policy_id = $2`

	rows, err := source.Query(ctx, statement, workspace, policy)

	if err != nil {
		return nil, err
	}

	found, err := pgx.CollectRows(rows, scanSchedule)

	if err != nil {
		return nil, err
	}

	if len(found) == 0 {
		return nil, nil
	}

	return found[0], nil
}

// attachSchedules loads the schedules of several policies in one query and attaches them to the rows.
func attachSchedules(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	policies []*policyRow,
) error {
	if len(policies) == 0 {
		return nil
	}

	const statement = "SELECT " + scheduleColumns + " FROM backup_schedules s WHERE s.workspace_id = $1"

	found, err := collect(ctx, source, scanSchedule, statement, workspace)

	if err != nil {
		return err
	}

	byPolicy := make(map[uuid.UUID]*scheduleRow, len(found))

	for _, item := range found {
		byPolicy[item.Policy] = item
	}

	for _, policy := range policies {
		policy.Schedule = byPolicy[policy.ID]
	}

	return nil
}

func requirePolicyRead(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	policy *policyRow,
) error {
	return requirePolicyTarget(ctx, source, workspace, policy.Scope, policy.Instance, access.BackupRead)
}

func (handler *Handler) GetBackupPolicySchedule(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	policyID openapi_types.UUID,
) {
	ctx := r.Context()
	policy, err := findPolicy(ctx, handler.pool, workspace, uuid.UUID(policyID))

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if err := requirePolicyRead(ctx, handler.pool, workspace, policy); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	found, err := findScheduleByPolicy(ctx, handler.pool, workspace, policy.ID)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if found == nil {
		httpapi.Fail(w, r, fault.Missing("schedule"))

		return
	}

	httpapi.Respond(w, r, http.StatusOK, found.present())
}

func (handler *Handler) PutBackupPolicySchedule(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	policyID openapi_types.UUID,
) {
	var body generated.BackupScheduleInput

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	enabled := true

	if body.Enabled != nil {
		enabled = *body.Enabled
	}

	missedRun := generated.BackupMissedRunSkip

	if body.MissedRun != nil {
		if !body.MissedRun.Valid() {
			httpapi.Fail(w, r, fault.Invalid("The missed-run rule must be skip or run_once."))

			return
		}

		missedRun = *body.MissedRun
	}

	overlap := generated.BackupOverlapSkip

	if body.Overlap != nil {
		if !body.Overlap.Valid() {
			httpapi.Fail(w, r, fault.Invalid("The overlap rule must be skip or cancel."))

			return
		}

		overlap = *body.Overlap
	}

	next, err := schedule.NextRun(body.Cron, body.TimeZone, handler.now(), enabled)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	ctx := r.Context()
	policy := uuid.UUID(policyID)
	var saved *scheduleRow

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		const lock = "SELECT id FROM backup_policies WHERE workspace_id = $1 AND id = $2 FOR UPDATE"

		var held uuid.UUID

		err := tx.QueryRow(ctx, lock, workspace, policy).Scan(&held)

		if errors.Is(err, pgx.ErrNoRows) {
			return fault.Missing("backup policy")
		}

		if err != nil {
			return err
		}

		current, err := findPolicy(ctx, tx, workspace, policy)

		if err != nil {
			return err
		}

		if err := requirePolicyTarget(ctx, tx, workspace, current.Scope, current.Instance, access.ScheduleManage); err != nil {
			return err
		}

		existing, err := findScheduleByPolicy(ctx, tx, workspace, policy)

		if err != nil {
			return err
		}

		now := handler.now().UTC()
		action := "backup.schedule_created"
		var id uuid.UUID

		if existing == nil {
			id, err = uuid.NewV7()

			if err != nil {
				return err
			}

			author := access.Current(ctx)
			const insert = `
				INSERT INTO backup_schedules (id, workspace_id, policy_id, cron, time_zone, enabled, missed_run,
					overlap, next_run_at, author_kind, author_id, author_name, created_at, updated_at)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $13)`

			if _, err := tx.Exec(
				ctx, insert, id, workspace, policy, body.Cron, body.TimeZone, enabled, string(missedRun),
				string(overlap), next, author.Kind, author.ID, author.Name, now,
			); err != nil {
				return err
			}
		} else {
			id = existing.ID
			action = "backup.schedule_updated"
			author := access.Current(ctx)
			const update = `
				UPDATE backup_schedules SET cron = $3, time_zone = $4, enabled = $5, missed_run = $6, overlap = $7,
					next_run_at = $8, updated_at = $9, author_kind = $10, author_id = $11, author_name = $12
				WHERE workspace_id = $1 AND id = $2`

			if _, err := tx.Exec(
				ctx, update, workspace, id, body.Cron, body.TimeZone, enabled, string(missedRun), string(overlap),
				next, now, author.Kind, author.ID, author.Name,
			); err != nil {
				return err
			}
		}

		record := audit.Record{
			Workspace: workspace, Action: action, Kind: "backup_schedule", Resource: id,
			Details: map[string]any{
				"policyId": policy, "cron": body.Cron, "timeZone": body.TimeZone, "enabled": enabled,
				"missedRun": missedRun, "overlap": overlap,
			},
		}

		if current.Scope != nil {
			record.Scope = *current.Scope
		}

		if current.Instance != nil {
			record.Details["instanceId"] = *current.Instance
		}

		if err := audit.Write(ctx, tx, record); err != nil {
			return err
		}

		saved, err = findScheduleByPolicy(ctx, tx, workspace, policy)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, saved.present())
}

func (handler *Handler) DeleteBackupPolicySchedule(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	policyID openapi_types.UUID,
) {
	ctx := r.Context()
	policy := uuid.UUID(policyID)

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		const lock = "SELECT id FROM backup_policies WHERE workspace_id = $1 AND id = $2 FOR UPDATE"

		var held uuid.UUID

		err := tx.QueryRow(ctx, lock, workspace, policy).Scan(&held)

		if errors.Is(err, pgx.ErrNoRows) {
			return fault.Missing("backup policy")
		}

		if err != nil {
			return err
		}

		current, err := findPolicy(ctx, tx, workspace, policy)

		if err != nil {
			return err
		}

		if err := requirePolicyTarget(ctx, tx, workspace, current.Scope, current.Instance, access.ScheduleManage); err != nil {
			return err
		}

		existing, err := findScheduleByPolicy(ctx, tx, workspace, policy)

		if err != nil {
			return err
		}

		if existing == nil {
			return fault.Missing("schedule")
		}

		if _, err := tx.Exec(
			ctx, "DELETE FROM backup_schedules WHERE workspace_id = $1 AND id = $2", workspace, existing.ID,
		); err != nil {
			return err
		}

		record := audit.Record{
			Workspace: workspace, Action: "backup.schedule_deleted", Kind: "backup_schedule",
			Resource: existing.ID, Details: map[string]any{"policyId": policy},
		}

		if current.Scope != nil {
			record.Scope = *current.Scope
		}

		if current.Instance != nil {
			record.Details["instanceId"] = *current.Instance
		}

		return audit.Write(ctx, tx, record)
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusNoContent, nil)
}

func (handler *Handler) PreviewBackupPolicySchedule(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	policyID openapi_types.UUID,
	params generated.PreviewBackupPolicyScheduleParams,
) {
	ctx := r.Context()
	policy, err := findPolicy(ctx, handler.pool, workspace, uuid.UUID(policyID))

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if err := requirePolicyRead(ctx, handler.pool, workspace, policy); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	found, err := findScheduleByPolicy(ctx, handler.pool, workspace, policy.ID)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if found == nil {
		httpapi.Fail(w, r, fault.Missing("schedule"))

		return
	}

	count := 5

	if params.Count != nil {
		count = *params.Count
	}

	if count < 1 || count > 20 {
		httpapi.Fail(w, r, fault.Invalid("The preview count must be between 1 and 20."))

		return
	}

	items, err := schedule.NextRuns(found.Cron, found.TimeZone, handler.now(), count)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.BackupNextRuns{Items: items})
}
