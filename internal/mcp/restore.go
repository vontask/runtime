package mcp

import (
	"context"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/client"
)

const reviewing = "The data was replaced, and the previous data is kept. Once the instance works, call manage_backup with " +
	"action accept. To put the previous data back, call it with action undo and a reason."

// reverse puts the data that a restore replaced back, or deletes what the restore put aside.
func (link *bridge) reverse(ctx context.Context, space uuid.UUID, input backupInput) (report, error) {
	result := report{Record: map[string]any{}, Notice: notice}

	id, err := identifier("restore", input.Restore)

	if err != nil {
		return result, err
	}

	if input.Action == "delete-replaced" {
		result.Record, err = record(link.api.DeleteRestoreData(ctx, space, id))

		if err == nil {
			result.Next = "The machine deletes the data. The restore reports dataKept as false once it has done so."
		}

		return result, err
	}

	if input.Reason == "" {
		return result, invalid("An undo needs a reason, which the audit log keeps.")
	}

	result.Record, err = record(link.api.UndoRestore(ctx, space, id, client.BackupRestoreUndo{Reason: input.Reason}))

	if err == nil {
		result.Next = "Call follow with kind restore. The state undone means that the previous data is back."
	}

	return result, err
}
