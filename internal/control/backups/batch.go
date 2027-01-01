package backups

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
)

type Batch struct {
	ID uuid.UUID `json:"id"`

	Action string `json:"action"`

	BackupID *uuid.UUID `json:"backupId,omitempty"`

	State string `json:"state"`

	AllOrNothing bool `json:"allOrNothing"`

	AuthorKind string `json:"authorKind"`

	AuthorID uuid.UUID `json:"authorId"`

	AuthorName string `json:"authorName"`

	CreatedAt time.Time `json:"createdAt"`

	FinishedAt *time.Time `json:"finishedAt,omitempty"`

	Items []BatchItem `json:"items"`
}

type BatchItem struct {
	InstanceID uuid.UUID `json:"instanceId"`

	Application uuid.UUID `json:"applicationId"`

	Environment uuid.UUID `json:"environmentId"`

	Position int `json:"position"`

	State string `json:"state"`

	Code *string `json:"code,omitempty"`

	Message *string `json:"message,omitempty"`

	BackupID *uuid.UUID `json:"backupId,omitempty"`

	RestoreID *uuid.UUID `json:"restoreId,omitempty"`
}

type BatchInput struct {
	Action string `json:"action"`

	BackupID *uuid.UUID `json:"backupId,omitempty"`

	InstanceIDs []uuid.UUID `json:"instanceIds,omitempty"`

	ScopeID *uuid.UUID `json:"scopeId,omitempty"`

	AllOrNothing bool `json:"allOrNothing"`
}

func (handler *Handler) createBatch(ctx context.Context, workspace uuid.UUID, input BatchInput) (*Batch, error) {
	if input.Action != "backup" && input.Action != "restore" {
		return nil, fault.Invalid("The action must be backup or restore.").Detailed(map[string]any{"field": "action"})
	}

	permission := access.BackupCreate

	if input.Action == "restore" {
		permission = access.BackupRestore
	}

	if err := access.Anywhere(ctx, handler.pool, workspace, permission); err != nil {
		return nil, err
	}

	refs := map[uuid.UUID]InstanceRef{}

	if len(input.InstanceIDs) > 0 {
		for _, id := range input.InstanceIDs {
			info, err := loadInstance(ctx, handler.pool, workspace, id)

			if err != nil {
				return nil, err
			}

			refs[id] = InstanceRef{ID: id, Application: info.Application, Environment: info.Environment, Name: info.Name}
		}
	}

	if input.ScopeID != nil || len(input.InstanceIDs) == 0 {
		var scope uuid.UUID

		if input.ScopeID != nil {
			normalised, err := normaliseScope(ctx, handler.pool, workspace, input.ScopeID)

			if err != nil {
				return nil, err
			}

			scope = normalised
		} else {
			root, err := handler.rootScope(ctx, handler.pool, workspace)

			if err != nil {
				return nil, err
			}

			scope = root
		}

		found, err := handler.resolver.Instances(ctx, handler.pool, workspace, scope)

		if err != nil {
			return nil, err
		}

		for _, item := range found {
			refs[item.ID] = item
		}
	}

	if len(refs) == 0 {
		return nil, fault.Invalid("The batch has no target instances.").Detailed(map[string]any{"field": "instanceIds"})
	}

	if len(refs) > 5000 {
		return nil, fault.Invalid("A batch may target at most 5000 instances.").Detailed(map[string]any{"field": "instanceIds"})
	}

	var backup *backupRow

	if input.Action == "restore" {
		if input.BackupID == nil {
			return nil, fault.Invalid("A restore batch needs a backup.").Detailed(map[string]any{"field": "backupId"})
		}

		found, err := findBackup(ctx, handler.pool, workspace, *input.BackupID, false)

		if err != nil {
			return nil, err
		}

		if err := requireBackup(ctx, handler.pool, found, access.BackupRead); err != nil {
			return nil, err
		}

		switch found.State {
		case "missing":
			return nil, fault.Conflict("backup_missing", "The original archive of this external backup is not available.")
		case "archived":
			return nil, fault.Conflict("backup_archived", "The original archive is in a storage class that has to be requested first.")
		}

		if found.State != "available" {
			return nil, fault.Conflict("backup_unavailable", "Only a verified backup can be restored.")
		}

		backup = found
	}

	sorted := make([]InstanceRef, 0, len(refs))
	seen := map[uuid.UUID]bool{}

	for _, item := range refs {
		if !seen[item.ID] {
			seen[item.ID] = true
			sorted = append(sorted, item)
		}
	}

	// Stable order by name and ID.
	for i := 0; i < len(sorted); i++ {
		for j := i + 1; j < len(sorted); j++ {
			if sorted[j].Name < sorted[i].Name || (sorted[j].Name == sorted[i].Name && sorted[j].ID.String() < sorted[i].ID.String()) {
				sorted[i], sorted[j] = sorted[j], sorted[i]
			}
		}
	}

	allowed := 0
	var refusal error

	for _, item := range sorted {
		if err := handler.preflightTarget(ctx, workspace, item, input.Action, backup); err != nil {
			if refusal == nil {
				refusal = err
			}

			if input.AllOrNothing {
				return nil, err
			}

			continue
		}

		allowed++
	}

	if allowed == 0 {
		if refusal != nil {
			return nil, refusal
		}

		return nil, fault.Forbidden("You need the " + string(permission) + " permission here.")
	}

	author := access.Current(ctx)
	var created *Batch

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		id, err := uuid.NewV7()

		if err != nil {
			return err
		}

		var backupID *uuid.UUID

		if backup != nil {
			backupID = &backup.ID
		}

		_, err = tx.Exec(ctx, `
			INSERT INTO backup_batches (id, workspace_id, action, backup_id, state, all_or_nothing, author_kind,
				author_id, author_name)
			VALUES ($1, $2, $3, $4, 'running', $5, $6, $7, $8)`,
			id, workspace, input.Action, backupID, input.AllOrNothing, author.Kind, author.ID, author.Name,
		)

		if err != nil {
			return err
		}

		for position, item := range sorted {
			_, err = tx.Exec(ctx, `
				INSERT INTO backup_batch_items (batch_id, instance_id, workspace_id, position, application_id,
					environment_id, state)
				VALUES ($1, $2, $3, $4, $5, $6, 'pending')`,
				id, item.ID, workspace, position, item.Application, item.Environment,
			)

			if err != nil {
				return err
			}
		}

		if err := audit.Write(ctx, tx, audit.Record{
			Workspace: workspace, Action: "backup.batch_created", Kind: "backup", Resource: id,
			Details: map[string]any{
				"action": input.Action, "targets": len(sorted), "allOrNothing": input.AllOrNothing,
				"backupId": backupID,
			},
		}); err != nil {
			return err
		}

		created, err = handler.loadBatch(ctx, tx, workspace, id)

		return err
	})

	if err != nil {
		return nil, err
	}

	handler.wake()

	return created, nil
}

func (handler *Handler) preflightTarget(
	ctx context.Context,
	workspace uuid.UUID,
	item InstanceRef,
	action string,
	backup *backupRow,
) error {
	if action == "restore" && backup != nil {
		if err := requireBackup(ctx, handler.pool, backup, access.BackupRead); err != nil {
			return err
		}
	}

	permission := access.BackupCreate

	if action == "restore" {
		permission = access.BackupRestore
	}

	return access.Require(ctx, handler.pool, access.Request{
		Workspace: workspace, Permission: permission, Scope: item.Application, Environment: &item.Environment,
		Instance: item.ID,
	})
}

const batchColumns = `
	b.id, b.workspace_id, b.action, b.backup_id, b.state, b.all_or_nothing, b.author_kind, b.author_id,
	b.author_name, b.created_at, b.finished_at, b.claimed_until`

func (handler *Handler) loadBatch(
	ctx context.Context,
	source database.Source,
	workspace, id uuid.UUID,
) (*Batch, error) {
	var found Batch
	var claimed *time.Time
	var backupID *uuid.UUID
	err := source.QueryRow(ctx,
		"SELECT "+batchColumns+" FROM backup_batches b WHERE b.workspace_id = $1 AND b.id = $2",
		workspace, id,
	).Scan(
		&found.ID, new(uuid.UUID), &found.Action, &backupID, &found.State, &found.AllOrNothing, &found.AuthorKind,
		&found.AuthorID, &found.AuthorName, &found.CreatedAt, &found.FinishedAt, &claimed,
	)

	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fault.Missing("backup batch")
	}

	if err != nil {
		return nil, err
	}

	found.BackupID = backupID

	rows, err := source.Query(ctx, `
		SELECT instance_id, application_id, environment_id, position, state, code, message, backup_id, restore_id
		FROM backup_batch_items WHERE workspace_id = $1 AND batch_id = $2 ORDER BY position`, workspace, id)

	if err != nil {
		return nil, err
	}

	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (BatchItem, error) {
		var item BatchItem
		err := row.Scan(
			&item.InstanceID, &item.Application, &item.Environment, &item.Position, &item.State, &item.Code,
			&item.Message, &item.BackupID, &item.RestoreID,
		)

		return item, err
	})

	if err != nil {
		return nil, err
	}

	found.Items = items

	return &found, nil
}

func (handler *Handler) getBatch(ctx context.Context, workspace, id uuid.UUID) (*Batch, error) {
	batch, err := handler.loadBatch(ctx, handler.pool, workspace, id)

	if err != nil {
		return nil, err
	}

	// A caller sees the targets they may read, and no others.
	visible := make([]BatchItem, 0, len(batch.Items))
	readable := map[[2]uuid.UUID]bool{}

	for _, item := range batch.Items {
		place := [2]uuid.UUID{item.Application, item.Environment}
		allowed, known := readable[place]

		if !known {
			if allowed, err = handler.readsItem(ctx, workspace, item, uuid.Nil); err != nil {
				return nil, err
			}

			readable[place] = allowed
		}

		if !allowed {
			if allowed, err = handler.readsItem(ctx, workspace, item, item.InstanceID); err != nil {
				return nil, err
			}
		}

		if allowed {
			visible = append(visible, item)
		}
	}

	if len(visible) == 0 {
		return nil, fault.Missing("backup batch")
	}

	batch.Items = visible

	return batch, nil
}

// readsItem reports whether the caller may read one target, through its application or, when an instance is named,
// through that instance alone.
func (handler *Handler) readsItem(
	ctx context.Context,
	workspace uuid.UUID,
	item BatchItem,
	instance uuid.UUID,
) (bool, error) {
	err := access.Require(ctx, handler.pool, access.Request{
		Workspace: workspace, Permission: access.BackupRead, Scope: item.Application,
		Environment: &item.Environment, Instance: instance,
	})

	if isCode(err, "forbidden") || isCode(err, "not_found") {
		return false, nil
	}

	return err == nil, err
}

func (handler *Handler) listBatches(ctx context.Context, workspace uuid.UUID) ([]*Batch, error) {
	if err := access.Anywhere(ctx, handler.pool, workspace, access.BackupRead); err != nil {
		return nil, err
	}

	rows, err := collect(ctx, handler.pool, func(row pgx.CollectableRow) (uuid.UUID, error) {
		var id uuid.UUID
		err := row.Scan(&id)

		return id, err
	}, "SELECT id FROM backup_batches WHERE workspace_id = $1 ORDER BY id DESC LIMIT 100", workspace)

	if err != nil {
		return nil, err
	}

	out := make([]*Batch, 0, len(rows))

	for _, id := range rows {
		batch, err := handler.getBatch(ctx, workspace, id)

		if err == nil {
			out = append(out, batch)
		}
	}

	return out, nil
}

// retryBatch runs the unfinished targets again in the caller's name, so the caller needs the permission at each of them.
func (handler *Handler) retryBatch(ctx context.Context, workspace, id uuid.UUID) (*Batch, error) {
	if _, err := handler.getBatch(ctx, workspace, id); err != nil {
		return nil, err
	}

	batch, err := handler.loadBatch(ctx, handler.pool, workspace, id)

	if err != nil {
		return nil, err
	}

	permission := access.BackupCreate

	if batch.Action == "restore" {
		permission = access.BackupRestore
	}

	for _, item := range batch.Items {
		if item.State == "succeeded" || item.State == "skipped" {
			continue
		}

		if err := access.Require(ctx, handler.pool, access.Request{
			Workspace: workspace, Permission: permission, Scope: item.Application, Environment: &item.Environment,
			Instance: item.InstanceID,
		}); err != nil {
			return nil, err
		}
	}

	author := access.Current(ctx)

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
			UPDATE backup_batch_items SET state = 'pending', code = NULL, message = NULL, backup_id = NULL,
				restore_id = NULL, updated_at = now()
			WHERE workspace_id = $1 AND batch_id = $2 AND state IN ('failed', 'refused', 'cancelled')`,
			workspace, id); err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, `
			UPDATE backup_batches SET state = 'running', finished_at = NULL, claimed_until = NULL,
				author_kind = $3, author_id = $4, author_name = $5
			WHERE workspace_id = $1 AND id = $2`, workspace, id, author.Kind, author.ID, author.Name); err != nil {
			return err
		}

		return audit.Write(ctx, tx, audit.Record{
			Workspace: workspace, Action: "backup.batch_retried", Kind: "backup", Resource: id,
		})
	})

	if err != nil {
		return nil, err
	}

	handler.wake()

	return handler.getBatch(ctx, workspace, id)
}

func (handler *Handler) progressBatches(ctx context.Context) error {
	for range 2 {
		var claimed *Batch

		err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
			const claim = `
				UPDATE backup_batches b SET claimed_until = clock_timestamp() + $1::interval
				WHERE b.id = (
					SELECT id FROM backup_batches WHERE state = 'running'
						AND (claimed_until IS NULL OR claimed_until < clock_timestamp())
					ORDER BY claimed_until NULLS FIRST, created_at LIMIT 1 FOR UPDATE SKIP LOCKED
				)
				RETURNING b.id, b.workspace_id`

			var id, workspace uuid.UUID
			err := tx.QueryRow(ctx, claim, batchClaim).Scan(&id, &workspace)

			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}

			if err != nil {
				return err
			}

			claimed, err = handler.loadBatch(ctx, tx, workspace, id)

			return err
		})

		if err != nil {
			return err
		}

		if claimed == nil {
			return nil
		}

		if err := handler.processBatch(ctx, claimed); err != nil {
			return err
		}
	}

	return nil
}

func (handler *Handler) processBatch(ctx context.Context, batch *Batch) error {
	workspace := uuid.Nil

	// The workspace comes from the batch's own row.
	if err := handler.pool.QueryRow(ctx, "SELECT workspace_id FROM backup_batches WHERE id = $1", batch.ID).Scan(&workspace); err != nil {
		return err
	}

	author := access.Attach(ctx, access.Principal{
		Kind: batch.AuthorKind, ID: batch.AuthorID, Name: batch.AuthorName, Workspace: workspace,
	})

	// A long batch gives up its claim well before the claim expires, and continues after the others have had a turn.
	deadline := time.Now().Add(batchClaim / 2)

	for _, item := range batch.Items {
		if time.Now().After(deadline) {
			break
		}

		switch {
		case item.State == "running" && (item.BackupID != nil || item.RestoreID != nil):
			if err := handler.refreshBatchItem(ctx, workspace, batch, item); err != nil {
				return err
			}
		case item.State == "pending" || item.State == "running":
			if err := handler.startBatchItem(ctx, author, workspace, batch, item); err != nil {
				return err
			}
		}
	}

	// Reload and finish when nothing is left open.
	updated, err := handler.loadBatch(ctx, handler.pool, workspace, batch.ID)

	if err != nil {
		return err
	}

	open := 0
	failed := 0

	for _, item := range updated.Items {
		if item.State == "pending" || item.State == "running" {
			open++
		}

		if item.State == "failed" || item.State == "refused" {
			failed++
		}
	}

	if open > 0 {
		// The claim ends now and keeps its time, so the batch that waited longest is claimed next.
		_, err = handler.pool.Exec(
			ctx, "UPDATE backup_batches SET claimed_until = clock_timestamp() WHERE id = $1", batch.ID,
		)

		return err
	}

	final := "succeeded"

	if failed > 0 {
		final = "failed"
	}

	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			UPDATE backup_batches SET state = $2, finished_at = now(), claimed_until = NULL
			WHERE workspace_id = $1 AND id = $3`, workspace, final, batch.ID)

		if err != nil {
			return err
		}

		return audit.Write(access.Attach(ctx, access.System), tx, audit.Record{
			Workspace: workspace, Action: "backup.batch_finished", Kind: "backup", Resource: batch.ID,
			Details: map[string]any{"state": final, "targets": len(updated.Items), "failed": failed},
		})
	})
}

func (handler *Handler) startBatchItem(
	ctx context.Context,
	author context.Context,
	workspace uuid.UUID,
	batch *Batch,
	item BatchItem,
) error {
	info, err := loadInstance(ctx, handler.pool, workspace, item.InstanceID)

	if err != nil {
		if isCode(err, "not_found") {
			return handler.markItem(ctx, workspace, batch.ID, item.InstanceID, "skipped", "instance_missing", "")
		}

		return err
	}

	if info.Removed {
		return handler.markItem(ctx, workspace, batch.ID, item.InstanceID, "skipped", "instance_removed", "")
	}

	if err := ensureAuthorActive(ctx, handler.pool, workspace, access.Current(author)); err != nil {
		return handler.refuseItem(ctx, workspace, batch.ID, item.InstanceID, err)
	}

	switch batch.Action {
	case "backup":
		_, err = handler.createBackup(author, workspace, item.InstanceID, CreateBackupInput{batchID: &batch.ID})
	case "restore":
		if batch.BackupID == nil {
			return handler.markItem(ctx, workspace, batch.ID, item.InstanceID, "failed", "backup_missing", "")
		}

		_, err = handler.createRestore(author, workspace, *batch.BackupID, &item.InstanceID, false, &batch.ID)
	default:
		return handler.markItem(ctx, workspace, batch.ID, item.InstanceID, "failed", "invalid_action", "")
	}

	if err != nil {
		return handler.refuseItem(ctx, workspace, batch.ID, item.InstanceID, err)
	}

	return nil
}

// linkItem records the work a batch item started, in the transaction that creates the work. A server that stops
// between the two can therefore neither lose the work nor start it twice.
func linkItem(
	ctx context.Context,
	tx pgx.Tx,
	workspace, batch, instance uuid.UUID,
	column string,
	work uuid.UUID,
) error {
	tag, err := tx.Exec(ctx, `
		UPDATE backup_batch_items SET state = 'running', `+column+` = $4, updated_at = now()
		WHERE workspace_id = $1 AND batch_id = $2 AND instance_id = $3 AND state IN ('pending', 'running')
			AND backup_id IS NULL AND restore_id IS NULL`, workspace, batch, instance, work)

	if err != nil {
		return err
	}

	if tag.RowsAffected() == 0 {
		return fault.Conflict("batch_item_started", "Another server already started this target.")
	}

	return nil
}

// refuseItem records why a target could not be started. A full workspace is no reason to fail, so the target waits.
func (handler *Handler) refuseItem(
	ctx context.Context,
	workspace, batch, instance uuid.UUID,
	cause error,
) error {
	if isCode(cause, "backup_limit") || isCode(cause, "batch_item_started") {
		return nil
	}

	state := "failed"

	if isCode(cause, "forbidden") || isCode(cause, "not_found") {
		state = "refused"
	}

	_, err := handler.pool.Exec(ctx, `
		UPDATE backup_batch_items SET state = $4, code = nullif($5, ''), message = NULL, updated_at = now()
		WHERE workspace_id = $1 AND batch_id = $2 AND instance_id = $3 AND state IN ('pending', 'running')
			AND backup_id IS NULL AND restore_id IS NULL`,
		workspace, batch, instance, state, codeOf(cause))

	return err
}

func (handler *Handler) refreshBatchItem(
	ctx context.Context,
	workspace uuid.UUID,
	batch *Batch,
	item BatchItem,
) error {
	if item.BackupID != nil {
		backup, err := findBackup(ctx, handler.pool, workspace, *item.BackupID, false)

		if err != nil {
			return handler.markItem(ctx, workspace, batch.ID, item.InstanceID, "failed", "backup_missing", "")
		}

		switch backup.State {
		case "available":
			return handler.markItem(ctx, workspace, batch.ID, item.InstanceID, "succeeded", "", "")
		case "failed":
			return handler.markItem(ctx, workspace, batch.ID, item.InstanceID, "failed", value(backup.Code), "")
		}

		return nil
	}

	if item.RestoreID != nil {
		restore, err := findRestore(ctx, handler.pool, workspace, *item.RestoreID, false)

		if err != nil {
			return handler.markItem(ctx, workspace, batch.ID, item.InstanceID, "failed", "restore_missing", "")
		}

		switch restore.State {
		case stateRestored, stateAccepted, stateUndoing, stateUndone:
			return handler.markItem(ctx, workspace, batch.ID, item.InstanceID, "succeeded", "", "")
		case "failed", "cancelled":
			return handler.markItem(ctx, workspace, batch.ID, item.InstanceID, "failed", value(restore.Code), "")
		}
	}

	return nil
}

func (handler *Handler) markItem(
	ctx context.Context,
	workspace, batchID, instanceID uuid.UUID,
	state, code, message string,
) error {
	_, err := handler.pool.Exec(ctx, `
		UPDATE backup_batch_items SET state = $4, code = nullif($5, ''), message = nullif($6, ''), updated_at = now()
		WHERE workspace_id = $1 AND batch_id = $2 AND instance_id = $3`,
		workspace, batchID, instanceID, state, code, message)

	return err
}

var _ = http.StatusOK
