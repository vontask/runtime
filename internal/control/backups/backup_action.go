package backups

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/workflows"
)

const backupStepPoll = 250 * time.Millisecond

// Backup implements workflows.BackupAction with the ordinary backup creation path. A repeated workflow key adopts the
// backup created first, so a resumed run never starts a second backup.
func (handler *Handler) Backup(ctx context.Context, request workflows.BackupRequest) (workflows.Work, error) {
	key := request.Key
	input := CreateBackupInput{Source: "workflow", idempotencyKey: &key}

	if request.Label != "" {
		label := request.Label
		input.Label = &label
	}

	created, err := handler.createBackup(ctx, request.Workspace, request.Instance, input)

	if err != nil {
		return nil, err
	}

	return &backupWork{handler: handler, workspace: request.Workspace, id: created.ID}, nil
}

type backupWork struct {
	handler *Handler

	workspace uuid.UUID

	id uuid.UUID
}

func (work *backupWork) Reference() uuid.UUID {
	return work.id
}

func (work *backupWork) Wait(ctx context.Context) error {
	ticker := time.NewTicker(backupStepPoll)
	defer ticker.Stop()

	const statement = "SELECT state, coalesce(code, '') FROM backups WHERE workspace_id = $1 AND id = $2"

	for {
		var state, code string

		err := work.handler.pool.QueryRow(ctx, statement, work.workspace, work.id).Scan(&state, &code)

		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}

			if errors.Is(err, pgx.ErrNoRows) {
				return fault.New(http.StatusBadGateway, "backup_missing", "The workflow backup no longer exists.")
			}

			return err
		}

		switch state {
		case "available":
			return nil
		case "failed":
			if code == "" {
				code = "backup_failed"
			}

			return fault.New(http.StatusBadGateway, code, "The workflow backup failed.")
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

var _ workflows.BackupAction = (*Handler)(nil)
