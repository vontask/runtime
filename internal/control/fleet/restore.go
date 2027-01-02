package fleet

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/protocol"
)

// Permits decides whether the author of a restore operation may still change the instance.
type Permits func(ctx context.Context, tx pgx.Tx, operation uuid.UUID) (protocol.Permit, error)

// QueueRestore records a restore operation for one instance. The caller has already checked backup.restore and holds
// the transaction. The instance is not stopped here; the agent stops it only after the archive is staged and verified.
func (handler *Handler) QueueRestore(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	instance uuid.UUID,
	payload protocol.Restore,
	running bool,
) (uuid.UUID, error) {
	const insert = `
		INSERT INTO operations (id, workspace_id, instance_id, agent_id, kind, running, author_kind, author_id,
			author_name, created_at, placement, restore)
		SELECT $1, $2, i.id, i.agent_id, 'restore', $4, $5, $6, $7, $8, i.placement, $9
		FROM instances i WHERE i.workspace_id = $2 AND i.id = $3 AND i.agent_id IS NOT NULL AND i.removed_at IS NULL
		RETURNING id`

	found, err := findSubject(ctx, tx, workspace, instance)

	if err != nil {
		return uuid.Nil, err
	}

	if found.removed {
		return uuid.Nil, fault.Conflict("instance_removing", "The instance is being removed.")
	}

	if found.agent == nil {
		return uuid.Nil, fault.Conflict("instance_pending", "The instance has not been placed on a machine yet.")
	}

	if found.severed {
		return uuid.Nil, fault.Conflict("agent_revoked", "The machine's agent was revoked, so nothing can reach it.")
	}

	if _, err := lockTarget(ctx, tx, found.target, false); err != nil {
		return uuid.Nil, err
	}

	// A restore would start the source again while its data is being copied for the last time.
	if err := CheckMoving(ctx, tx, instance); err != nil {
		return uuid.Nil, err
	}

	now, err := handler.clock(ctx, tx)
	if err != nil {
		return uuid.Nil, err
	}

	held, err := heldAt(ctx, tx, workspace, instance, now)
	if err != nil {
		return uuid.Nil, err
	}
	if held {
		return uuid.Nil, fault.Conflict("instance_held", holdMessage)
	}

	if !payload.Accept && !slices.Contains(found.abilities, string(protocol.CapabilityRestoreUndo)) {
		return uuid.Nil, restoreUnsupported()
	}

	id, err := uuid.NewV7()

	if err != nil {
		return uuid.Nil, fmt.Errorf("create restore operation ID: %w", err)
	}

	encoded, err := json.Marshal(payload)

	if err != nil {
		return uuid.Nil, fmt.Errorf("encode restore: %w", err)
	}

	author := access.Current(ctx)

	var created uuid.UUID

	row := tx.QueryRow(
		ctx, insert, id, workspace, instance, running, author.Kind, author.Identifier(), author.Name, now, encoded,
	)

	if err := row.Scan(&created); err != nil {
		return uuid.Nil, err
	}

	if err := notifyWaiter(ctx, tx, *found.agent); err != nil {
		return uuid.Nil, err
	}

	return created, nil
}

// CheckRestore refuses a restore on an agent that would finish it even after its author lost the right to it, and that
// could not undo it.
func CheckRestore(ctx context.Context, source database.Source, workspace uuid.UUID, instance uuid.UUID) error {
	found, err := findSubject(ctx, source, workspace, instance)

	if err != nil {
		return err
	}

	if !slices.Contains(found.abilities, string(protocol.CapabilityRestoreUndo)) {
		return restoreUnsupported()
	}

	return nil
}

func restoreUnsupported() error {
	return fault.Unprocessable(
		"agent_unsupported", "The instance's agent is too old to restore data safely. Update it first.",
	)
}
