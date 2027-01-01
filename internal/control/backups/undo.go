package backups

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/fleet"
	"github.com/vontask/runtime/internal/control/transfers"
	"github.com/vontask/runtime/internal/protocol"
)

const (
	codeForbidden = "forbidden"

	stateRestored = "restored"

	stateAccepted = "accepted"

	stateFailed = "failed"

	stateUndoing = "undoing"

	stateUndone = "undone"

	deletionRequested = "requested"

	deletionExpired = "expired"

	// defaultUndoWindow is how long an accepted restore can be undone.
	defaultUndoWindow = 7 * 24 * time.Hour

	// deletionRetryDelay separates attempts to delete data that a hold, a move, or a failure kept on the machine.
	deletionRetryDelay = 5 * time.Minute

	undoReasonLimit = 500

	expiredRestoreBatch = 20
)

// Permit decides whether the author of a leased restore operation may still change the instance. The agent asks
// immediately before the first step that the instance would notice. It returns an error only when the check itself
// failed, in which case the agent asks again.
func (handler *Handler) Permit(ctx context.Context, tx pgx.Tx, operation uuid.UUID) (protocol.Permit, error) {
	const find = `
		SELECT workspace_id, instance_id, author_kind, author_id, author_name, restore FROM operations WHERE id = $1`

	var workspace, instance uuid.UUID
	var author access.Principal
	var identifier *uuid.UUID
	var payload protocol.Restore

	err := tx.QueryRow(ctx, find, operation).Scan(
		&workspace, &instance, &author.Kind, &identifier, &author.Name, &payload,
	)

	if err != nil {
		return protocol.Permit{}, fmt.Errorf("read restore operation: %w", err)
	}

	author.ID = value(identifier)
	author.Workspace = workspace

	restore, err := uuid.Parse(payload.RestoreID)

	if err != nil {
		return protocol.Permit{}, fmt.Errorf("read restore of operation: %w", err)
	}

	replaces := !payload.Accept && !payload.Undo
	refusal := handler.judge(access.Attach(ctx, author), tx, workspace, instance, restore, replaces)

	if refusal != nil {
		code, refused := refusalCode(refusal)

		if !refused {
			return protocol.Permit{}, refusal
		}

		// An attempt that had replaced data would not ask again, so the machine keeps nothing.
		if replaces {
			_, err = tx.Exec(ctx, `
				UPDATE backup_restores SET permitted_at = NULL, kept = false, undoable = false
				WHERE workspace_id = $1 AND id = $2 AND state IN ('queued', 'restoring')`, workspace, restore)
		}

		return protocol.Permit{Code: code}, err
	}

	// From here on the machine may hold replaced data, whatever becomes of the operation.
	if replaces {
		_, err = tx.Exec(ctx, `
			UPDATE backup_restores r SET permitted_at = now(), kept = true, undoable = true, agent_id = o.agent_id,
				placement = o.placement
			FROM operations o WHERE r.workspace_id = $1 AND r.id = $2 AND o.id = $3`, workspace, restore, operation)
	}

	return protocol.Permit{Granted: err == nil}, err
}

// judge requires the author from ctx to hold every right that the operation needed when it was requested.
func (handler *Handler) judge(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	instance uuid.UUID,
	id uuid.UUID,
	replaces bool,
) error {
	restore, err := findRestore(ctx, tx, workspace, id, false)

	if err != nil {
		return err
	}

	author := access.Current(ctx)

	if author.Kind != access.KindSystem {
		if err := transfers.Usable(ctx, tx, author); err != nil {
			return err
		}

		info, err := loadInstance(ctx, tx, workspace, instance)

		if err != nil {
			return err
		}

		if err := requireInstance(ctx, tx, workspace, info, access.BackupRestore); err != nil {
			return err
		}

		if replaces {
			backup, err := findBackup(ctx, tx, workspace, restore.BackupID, false)

			if err != nil {
				return err
			}

			if err := requireBackup(ctx, tx, backup, access.BackupRead); err != nil {
				return err
			}
		}
	}

	if err := fleet.CheckHeld(ctx, tx, workspace, instance, handler.now()); err != nil {
		return err
	}

	return fleet.CheckMoving(ctx, tx, instance)
}

// refusalCode returns the code of a deliberate refusal. Something that the author may no longer see counts as withdrawn.
func refusalCode(err error) (string, bool) {
	var failure *fault.Error

	if !errors.As(err, &failure) || failure.Status >= http.StatusInternalServerError {
		return "", false
	}

	if failure.Status == http.StatusNotFound {
		return codeForbidden, true
	}

	return failure.Code, true
}

func refusalOutcome(code string) audit.Outcome {
	if code == codeForbidden {
		return audit.Denied
	}

	return audit.Failed
}

// lockRestore locks the target of a restore's instance and then the restore, in the order in which operations are queued.
// The caller needs backup.restore at the instance.
func (handler *Handler) lockRestore(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	id uuid.UUID,
) (*restoreRow, instanceInfo, error) {
	found, err := findRestore(ctx, tx, workspace, id, false)

	if err != nil {
		return nil, instanceInfo{}, err
	}

	info, err := loadInstance(ctx, tx, workspace, found.Instance)

	if err != nil {
		return nil, instanceInfo{}, err
	}

	if err := requireInstance(ctx, tx, workspace, info, access.BackupRestore); err != nil {
		return nil, instanceInfo{}, err
	}

	if err := lockInstanceTarget(ctx, tx, found.Instance); err != nil {
		return nil, instanceInfo{}, err
	}

	// Another transaction may have moved or removed the instance while it held the target.
	info, err = loadInstance(ctx, tx, workspace, found.Instance)

	if err != nil {
		return nil, instanceInfo{}, err
	}

	found, err = findRestore(ctx, tx, workspace, id, true)

	return found, info, err
}

// acceptRestore ends the review of a restore and begins its undo window.
func (handler *Handler) acceptRestore(ctx context.Context, workspace, id uuid.UUID) (*restoreRow, error) {
	var updated *restoreRow

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		restore, _, err := handler.lockRestore(ctx, tx, workspace, id)

		if err != nil {
			return err
		}

		if restore.State == stateAccepted {
			updated = restore

			return nil
		}

		if restore.State != stateRestored && (restore.State != stateFailed || !restore.Kept) {
			return fault.Conflict("restore_not_ready", "Only a completed restore can be accepted.")
		}

		// Data that cannot be put back is deleted at once.
		_, err = tx.Exec(ctx, `
			UPDATE backup_restores SET state = 'accepted', code = NULL, accepted_at = now(), accepted_by_name = $3,
				kept_until = CASE WHEN kept AND undoable THEN now() + $4::interval WHEN kept THEN now() END,
				updated_at = now()
			WHERE workspace_id = $1 AND id = $2`, workspace, id, access.Current(ctx).Name, handler.undoWindow)

		if err != nil {
			return err
		}

		updated, err = findRestore(ctx, tx, workspace, id, false)

		if err != nil {
			return err
		}

		details := map[string]any{}

		if updated.KeptUntil != nil {
			details["undoUntil"] = updated.KeptUntil.UTC()
		}

		return handler.recordRestore(ctx, tx, updated, restoreEntry{action: "backup.restore_accepted", details: details})
	})

	return updated, err
}

// undoRestore queues the exchange of the current data for what the restore replaced.
func (handler *Handler) undoRestore(
	ctx context.Context,
	workspace uuid.UUID,
	id uuid.UUID,
	reason string,
) (*restoreRow, error) {
	reason = strings.TrimSpace(reason)

	if reason == "" || utf8.RuneCountInString(reason) > undoReasonLimit {
		return nil, fault.Invalid("The reason must have between 1 and 500 characters.")
	}

	if handler.queueRestore == nil {
		return nil, fault.Unavailable("restore_unavailable", "Restores are not available.", nil)
	}

	var updated *restoreRow

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		restore, info, err := handler.lockRestore(ctx, tx, workspace, id)

		if err != nil {
			return err
		}

		if err := checkUndo(ctx, tx, restore, info); err != nil {
			return err
		}

		payload := protocol.Restore{RestoreID: restore.ID.String(), Undo: true}
		operation, err := handler.queueRestore(ctx, tx, workspace, restore.Instance, payload, info.DesiredRunning)

		if err != nil {
			return err
		}

		_, err = tx.Exec(ctx, `
			UPDATE backup_restores SET state = 'undoing', undo_from = state, undo_reason = $3, undone_by_name = $4,
				operation_id = $5, code = NULL, updated_at = now()
			WHERE workspace_id = $1 AND id = $2`, workspace, id, reason, access.Current(ctx).Name, operation)

		if err != nil {
			return err
		}

		updated, err = findRestore(ctx, tx, workspace, id, false)

		if err != nil {
			return err
		}

		return handler.recordRestore(ctx, tx, updated, restoreEntry{
			action:  "backup.restore_undo_requested",
			details: map[string]any{"reason": reason, "operationId": operation},
		})
	})

	return updated, err
}

// checkUndo refuses an undo that could not put the instance back to what it was before the restore. The caller holds the
// target, so no operation can be queued in between.
func checkUndo(ctx context.Context, tx pgx.Tx, restore *restoreRow, info instanceInfo) error {
	switch {
	case restore.State == stateUndoing:
		return fault.Conflict("restore_undoing", "The restore is already being undone.")
	case restore.State == stateUndone:
		return fault.Conflict("restore_undone", "The restore has already been undone.")
	case restore.State != stateRestored && restore.State != stateAccepted && restore.State != stateFailed,
		restore.State == stateFailed && restore.PermittedAt == nil:
		return fault.Conflict("restore_not_ready", "Only a completed restore can be undone.")
	case info.Removed:
		return fault.Conflict("instance_removing", "The instance is being removed.")
	case restore.DeletedAt != nil || restore.Deletion != nil:
		return fault.Conflict("restore_data_deleted", "The data that the restore replaced has been deleted.")
	case restore.moved(info):
		return fault.Conflict("restore_moved", "The instance has moved, and the replaced data stayed on the former machine.")
	case !restore.Kept || !restore.Undoable:
		return fault.Conflict("undo_unavailable", "The restore was carried out before Runtime could undo one.")
	case restore.KeptUntil != nil && !restore.KeptUntil.After(time.Now()):
		return fault.Conflict("undo_expired", "The time in which the restore could be undone has ended.")
	}

	if err := checkSuperseded(ctx, tx, restore); err != nil {
		return err
	}

	if err := fleet.CheckMoving(ctx, tx, restore.Instance); err != nil {
		return err
	}

	var busy bool

	err := tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM operations WHERE instance_id = $1 AND state IN ('queued', 'leased'))
			OR EXISTS (SELECT 1 FROM backup_restores WHERE workspace_id = $2 AND instance_id = $1 AND id <> $3
				AND state IN ('staging', 'manifest', 'queued', 'restoring', 'accepting', 'undoing'))`,
		restore.Instance, restore.Workspace, restore.ID,
	).Scan(&busy)

	if err != nil {
		return fmt.Errorf("read open operations: %w", err)
	}

	if busy {
		return fault.Conflict("instance_busy", "The instance has an unfinished operation. Let it finish first.")
	}

	return nil
}

// checkSuperseded refuses an undo after something else replaced or converted the data. An ordinary deployment does not
// count, because the agent keeps the files of the current release and exchanges only the rest. An installation or upgrade
// procedure may have converted data that the current release could then not read in its earlier form.
func checkSuperseded(ctx context.Context, tx pgx.Tx, restore *restoreRow) error {
	const statement = `
		SELECT EXISTS (
			SELECT 1 FROM backup_restores later
			WHERE later.workspace_id = $1 AND later.instance_id = $2 AND later.id <> $3 AND later.permitted_at > $4
				AND (later.state IN ('restored', 'accepted', 'undoing') OR (later.state = 'failed' AND later.kept))
		) OR EXISTS (
			SELECT 1 FROM operations o
			WHERE o.workspace_id = $1 AND o.started_at >= COALESCE($5, $4)
				AND ((o.instance_id = $2 AND o.kind IN ('reinstall', 'takeover'))
					OR (o.kind = 'takeover' AND (o.takeover ->> 'instanceId')::uuid = $2)
					OR (o.instance_id = $2 AND o.kind = 'deploy' AND EXISTS (
						SELECT 1 FROM operation_events e WHERE e.operation_id = o.id AND e.procedure IS NOT NULL)))
		)`

	var superseded bool

	err := tx.QueryRow(
		ctx, statement, restore.Workspace, restore.Instance, restore.ID, restore.PermittedAt, restore.SwappedAt,
	).Scan(&superseded)

	if err != nil {
		return fmt.Errorf("read later changes: %w", err)
	}

	if superseded {
		return fault.Conflict(
			"restore_superseded",
			"A later restore, takeover, installation, or upgrade has changed the same data, so the undo would be wrong.",
		)
	}

	return nil
}

// deleteData queues the early deletion of what a restore and its undo put aside.
func (handler *Handler) deleteData(ctx context.Context, workspace, id uuid.UUID) (*restoreRow, error) {
	if handler.queueRestore == nil {
		return nil, fault.Unavailable("restore_unavailable", "Restores are not available.", nil)
	}

	var updated *restoreRow

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		restore, info, err := handler.lockRestore(ctx, tx, workspace, id)

		if err != nil {
			return err
		}

		if restore.Kept && restore.Deletion != nil {
			updated = restore

			return nil
		}

		if restore.DeletedAt != nil {
			return fault.Conflict("restore_data_deleted", "The data that the restore replaced has been deleted.")
		}

		if !restore.disposable() {
			return fault.Conflict(
				"restore_not_ready", "Accept or undo the restore first. Only then can its replaced data be deleted.",
			)
		}

		if restore.moved(info) {
			return fault.Conflict(
				"restore_moved", "The instance has moved, and the replaced data stayed on the former machine.",
			)
		}

		updated, err = handler.queueDeletion(ctx, tx, restore, deletionRequested)

		if err != nil {
			return err
		}

		return handler.recordRestore(ctx, tx, updated, restoreEntry{
			action: "backup.restore_deletion_requested", details: map[string]any{"operationId": updated.Deletion},
		})
	})

	return updated, err
}

func (handler *Handler) queueDeletion(
	ctx context.Context,
	tx pgx.Tx,
	restore *restoreRow,
	reason string,
) (*restoreRow, error) {
	payload := protocol.Restore{RestoreID: restore.ID.String(), Accept: true}
	operation, err := handler.queueRestore(ctx, tx, restore.Workspace, restore.Instance, payload, false)

	if err != nil {
		return nil, err
	}

	_, err = tx.Exec(ctx, `
		UPDATE backup_restores SET deletion_id = $3, deletion_reason = $4, deletion_after = NULL, updated_at = now()
		WHERE workspace_id = $1 AND id = $2`, restore.Workspace, restore.ID, operation, reason)

	if err != nil {
		return nil, err
	}

	return findRestore(ctx, tx, restore.Workspace, restore.ID, false)
}

// settleKept follows data that restores put aside until nothing of it is left. Every server may run it.
func (handler *Handler) settleKept(ctx context.Context) error {
	if handler.queueRestore == nil {
		return nil
	}

	const departed = `
		SELECT ` + restoreColumns + ` FROM backup_restores r JOIN instances i ON i.id = r.instance_id
		WHERE r.kept AND r.state NOT IN ('queued', 'restoring', 'accepting', 'undoing')
			AND (i.removed_at IS NOT NULL OR i.agent_id IS DISTINCT FROM r.agent_id
				OR i.placement IS DISTINCT FROM r.placement)
		ORDER BY r.id LIMIT 50 FOR UPDATE OF r SKIP LOCKED`

	const deleted = `
		SELECT ` + restoreColumns + ` FROM backup_restores r
		WHERE r.kept AND r.deletion_id IS NOT NULL AND NOT EXISTS (
			SELECT 1 FROM operations o WHERE o.id = r.deletion_id AND o.state IN ('queued', 'leased'))
		ORDER BY r.id LIMIT 50 FOR UPDATE OF r SKIP LOCKED`

	if err := handler.settleRows(ctx, departed, handler.releaseData); err != nil {
		return err
	}

	if err := handler.settleRows(ctx, deleted, handler.settleDeletion); err != nil {
		return err
	}

	return handler.expireData(ctx)
}

func (handler *Handler) settleRows(
	ctx context.Context,
	statement string,
	settle func(context.Context, pgx.Tx, *restoreRow) error,
) error {
	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		found, err := collect(ctx, tx, scanRestore, statement)

		if err != nil {
			return err
		}

		for _, restore := range found {
			if err := settle(access.Attach(ctx, access.System), tx, restore); err != nil {
				return err
			}
		}

		return nil
	})
}

// releaseData stops tracking data that went with a removed instance or stayed with the former copy of a moved one. The
// agent deletes it together with them.
func (handler *Handler) releaseData(ctx context.Context, tx pgx.Tx, restore *restoreRow) error {
	_, err := tx.Exec(ctx, `
		UPDATE backup_restores SET kept = false, kept_until = NULL, deletion_id = NULL, updated_at = now()
		WHERE workspace_id = $1 AND id = $2`, restore.Workspace, restore.ID)

	if err != nil {
		return err
	}

	return handler.announceRestore(ctx, tx, restore)
}

// settleDeletion records how a queued deletion ended. One that failed is tried again later.
func (handler *Handler) settleDeletion(ctx context.Context, tx pgx.Tx, restore *restoreRow) error {
	var state string
	var code *string

	err := tx.QueryRow(
		ctx, "SELECT state, code FROM operations WHERE id = $1", *restore.Deletion,
	).Scan(&state, &code)

	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("read deletion: %w", err)
	}

	details := map[string]any{"reason": value(restore.DeletionReason), "operationId": *restore.Deletion}

	if state == "succeeded" {
		_, err := tx.Exec(ctx, `
			UPDATE backup_restores SET kept = false, kept_until = NULL, deletion_id = NULL, deleted_at = now(),
				updated_at = now()
			WHERE workspace_id = $1 AND id = $2`, restore.Workspace, restore.ID)

		if err != nil {
			return err
		}

		return handler.recordRestore(
			ctx, tx, restore, restoreEntry{action: "backup.restore_data_deleted", details: details},
		)
	}

	failure := value(code)

	if failure == "" {
		failure = "operation_missing"
	}

	_, err = tx.Exec(ctx, `
		UPDATE backup_restores SET deletion_id = NULL, deletion_after = now() + $3::interval, updated_at = now()
		WHERE workspace_id = $1 AND id = $2`, restore.Workspace, restore.ID, deletionRetryDelay)

	if err != nil {
		return err
	}

	return handler.recordRestore(ctx, tx, restore, restoreEntry{
		action: "backup.restore_deletion_failed", outcome: refusalOutcome(failure), code: failure, details: details,
	})
}

// expireData queues the deletion of data whose window has ended. The operation waits for an agent that is away.
func (handler *Handler) expireData(ctx context.Context) error {
	const statement = `
		SELECT ` + restoreColumns + ` FROM backup_restores r
		WHERE r.kept AND r.kept_until <= now() AND r.state IN ('accepted', 'undone', 'failed') AND r.deletion_id IS NULL
			AND (r.deletion_after IS NULL OR r.deletion_after <= now())
		ORDER BY r.kept_until, r.id LIMIT $1`

	due, err := collect(ctx, handler.pool, scanRestore, statement, expiredRestoreBatch)

	if err != nil {
		return err
	}

	for _, restore := range due {
		cause := handler.expireRestore(access.Attach(ctx, access.System), restore)

		if cause == nil {
			continue
		}

		handler.logger.WarnContext(ctx, "Replaced data could not be deleted yet.", "restore", restore.ID, "error", cause)

		_, err := handler.pool.Exec(ctx, `
			UPDATE backup_restores SET deletion_after = now() + $3::interval
			WHERE workspace_id = $1 AND id = $2 AND deletion_id IS NULL`,
			restore.Workspace, restore.ID, deletionRetryDelay,
		)

		if err != nil {
			return err
		}
	}

	return nil
}

func (handler *Handler) expireRestore(ctx context.Context, due *restoreRow) error {
	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if err := lockInstanceTarget(ctx, tx, due.Instance); err != nil {
			return err
		}

		restore, err := findRestore(ctx, tx, due.Workspace, due.ID, true)

		if err != nil {
			return err
		}

		// Another server may have queued the deletion, or a person may have begun an undo.
		if !restore.disposable() || restore.Deletion != nil || restore.KeptUntil == nil ||
			restore.KeptUntil.After(time.Now()) {
			return nil
		}

		if _, err := handler.queueDeletion(ctx, tx, restore, deletionExpired); err != nil {
			return err
		}

		return handler.announceRestore(ctx, tx, restore)
	})
}

// settleUndo records how an undo ended. One that failed leaves the restore as it was before the request.
func (handler *Handler) settleUndo(ctx context.Context, tx pgx.Tx, restore *restoreRow, state, code string) error {
	switch state {
	case "succeeded":
		_, err := tx.Exec(ctx, `
			UPDATE backup_restores SET state = 'undone', undone_at = now(), kept_until = now() + $3::interval, code = NULL,
				operation_id = NULL, undo_from = NULL, updated_at = now()
			WHERE workspace_id = $1 AND id = $2`, restore.Workspace, restore.ID, handler.undoWindow)

		if err != nil {
			return err
		}

		return handler.restoreEvent(ctx, tx, restore, "backup.restore_undone", audit.Succeeded, "")
	case "failed", "cancelled":
		if code == "" {
			code = "undo_failed"
		}

		_, err := tx.Exec(ctx, `
			UPDATE backup_restores SET state = undo_from, undo_from = NULL, undo_reason = NULL, undone_by_name = NULL,
				code = $3, operation_id = NULL, updated_at = now()
			WHERE workspace_id = $1 AND id = $2`, restore.Workspace, restore.ID, code)

		if err != nil {
			return err
		}

		return handler.restoreEvent(ctx, tx, restore, "backup.restore_undo_failed", refusalOutcome(code), code)
	default:
		return nil
	}
}

// restoreEntry is what the audit log says about one step of a restore. Without an outcome, the step succeeded.
type restoreEntry struct {
	action string

	outcome audit.Outcome

	code string

	details map[string]any
}

// recordRestore writes an audit record in the name of the principal in ctx, and the event of the restore.
func (handler *Handler) recordRestore(ctx context.Context, tx pgx.Tx, restore *restoreRow, entry restoreEntry) error {
	details := map[string]any{"restoreId": restore.ID, "instanceId": restore.Instance}
	maps.Copy(details, entry.details)

	err := audit.Write(ctx, tx, audit.Record{
		Workspace: restore.Workspace, Action: entry.action, Kind: "backup", Resource: restore.BackupID,
		Scope: restore.Application, Environment: &restore.Environment, Outcome: entry.outcome, Code: entry.code,
		Details: details,
	})

	if err != nil {
		return err
	}

	return handler.announceRestore(ctx, tx, restore)
}

func (handler *Handler) announceRestore(ctx context.Context, tx pgx.Tx, restore *restoreRow) error {
	return handler.appendChanged(
		ctx, tx, restore.Workspace, "backup.restore_changed", restore.ID, restore.Application, &restore.Environment,
	)
}

// moved reports whether the instance has left the machine or the placement that holds the data.
func (restore *restoreRow) moved(info instanceInfo) bool {
	if restore.Agent == nil || info.Agent == nil {
		return restore.Undoable
	}

	return *restore.Agent != *info.Agent || value(restore.Placement) != info.Placement
}

// disposable reports whether nobody is still deciding about the data that was put aside.
func (restore *restoreRow) disposable() bool {
	return restore.Kept &&
		(restore.State == stateAccepted || restore.State == stateUndone || restore.State == stateFailed)
}

// reversible reports whether the restore's own record allows an undo.
func (restore *restoreRow) reversible() bool {
	if !restore.Kept || !restore.Undoable || restore.Deletion != nil {
		return false
	}

	switch restore.State {
	case stateRestored, stateFailed:
		return true
	case stateAccepted:
		return restore.KeptUntil != nil && restore.KeptUntil.After(time.Now())
	default:
		return false
	}
}
