package recoveries

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/events"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

const runColumns = `id, backup_id, destination, cause, state, code, message, reference, version, total_bytes, sent_bytes,
	asset_count, sent_count, repaired_count, author_kind, author_id, author_name, created_at, started_at, finished_at`

func scanRun(row pgx.CollectableRow) (generated.RecoveryRun, error) {
	var run generated.RecoveryRun

	err := row.Scan(
		&run.ID, &run.BackupID, &run.Destination, &run.Cause, &run.State, &run.Code, &run.Message, &run.Reference,
		&run.Version, &run.TotalBytes, &run.SentBytes, &run.Assets, &run.SentAssets, &run.RepairedAssets,
		&run.Author.Kind, &run.Author.ID, &run.Author.Name, &run.CreatedAt, &run.StartedAt, &run.FinishedAt,
	)

	return run, err
}

func listRuns(ctx context.Context, source database.Source, rest string, values ...any) ([]generated.RecoveryRun, error) {
	rows, err := source.Query(ctx, "SELECT "+runColumns+" FROM recovery_runs "+rest, values...)

	if err != nil {
		return nil, fmt.Errorf("read backups of Runtime: %w", err)
	}

	runs, err := pgx.CollectRows(rows, scanRun)

	if err != nil {
		return nil, fmt.Errorf("read backups of Runtime: %w", err)
	}

	return runs, nil
}

// findLast returns the newest attempt that has ended or is running, or nil.
func findLast(ctx context.Context, source database.Source, destination string) (*generated.RecoveryRun, error) {
	runs, err := listRuns(ctx, source, "WHERE destination = $1 ORDER BY created_at DESC, id DESC LIMIT 1", destination)

	if err != nil || len(runs) == 0 {
		return nil, err
	}

	return &runs[0], nil
}

// findSuccesses returns when the last success of every place ended.
func findSuccesses(ctx context.Context, source database.Source) (map[string]*time.Time, error) {
	const statement = `
		SELECT destination, max(finished_at) FROM recovery_runs WHERE state = 'succeeded' GROUP BY destination`

	rows, err := source.Query(ctx, statement)

	if err != nil {
		return nil, fmt.Errorf("read backups of Runtime: %w", err)
	}

	successes := map[string]*time.Time{}

	var name string
	var at time.Time

	_, err = pgx.ForEachRow(rows, []any{&name, &at}, func() error {
		successes[name] = new(at)

		return nil
	})

	if err != nil {
		return nil, fmt.Errorf("read backups of Runtime: %w", err)
	}

	return successes, nil
}

// ListRecoveryBackups returns the attempts of this installation, newest first.
func (handler *Handler) ListRecoveryBackups(
	w http.ResponseWriter,
	r *http.Request,
	params generated.ListRecoveryBackupsParams,
) {
	type place struct {
		At time.Time `json:"at"`

		ID uuid.UUID `json:"id"`
	}

	administer(w, r, http.StatusOK, func(ctx context.Context) (generated.RecoveryRunPage, error) {
		limit := httpapi.Limit(params.Limit)
		after, err := httpapi.Position[place](params.Cursor)

		if err != nil {
			return generated.RecoveryRunPage{}, err
		}

		var at *time.Time
		var id *uuid.UUID

		if after != nil {
			at, id = &after.At, &after.ID
		}

		runs, err := listRuns(ctx, handler.pool, `
			WHERE $1::timestamptz IS NULL OR (created_at, id) < ($1, $2::uuid)
			ORDER BY created_at DESC, id DESC LIMIT $3`, at, id, limit+1)

		if err != nil {
			return generated.RecoveryRunPage{}, err
		}

		items, next, err := httpapi.Paginate(runs, limit, func(run generated.RecoveryRun) place {
			return place{At: run.CreatedAt, ID: run.ID}
		})

		return generated.RecoveryRunPage{Items: items, NextCursor: next}, err
	})
}

// StartRecoveryBackup queues a backup to every destination.
func (handler *Handler) StartRecoveryBackup(w http.ResponseWriter, r *http.Request) {
	administer(w, r, http.StatusAccepted, func(ctx context.Context) (generated.RecoveryRunPage, error) {
		if err := handler.ready(); err != nil {
			return generated.RecoveryRunPage{}, err
		}

		var queued []uuid.UUID

		err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
			queued, err = enqueue(ctx, tx, handler.options.Settings.Destinations(), generated.RecoveryCauseManual)

			if err != nil {
				return err
			}

			if len(queued) == 0 {
				return fault.Conflict("recovery_active", "Every destination already has a backup that waits or runs.")
			}

			return record(ctx, tx, audit.Record{Action: "recovery.requested", Resource: queued[0]})
		})

		if err != nil {
			return generated.RecoveryRunPage{}, err
		}

		handler.stir()

		runs, err := listRuns(ctx, handler.pool, "WHERE id = ANY ($1) ORDER BY created_at DESC, id DESC", queued)

		return generated.RecoveryRunPage{Items: runs}, err
	})
}

// enqueue adds a run for each destination that has none waiting or running.
func enqueue(
	ctx context.Context,
	tx pgx.Tx,
	destinations []string,
	cause generated.RecoveryRunCause,
) ([]uuid.UUID, error) {
	const statement = `
		INSERT INTO recovery_runs (id, destination, cause, state, author_kind, author_id, author_name)
		VALUES ($1, $2, $3, 'queued', $4, $5, $6) ON CONFLICT DO NOTHING`

	var queued []uuid.UUID

	author := access.Current(ctx)

	for _, destination := range destinations {
		id, err := uuid.NewV7()

		if err != nil {
			return nil, err
		}

		tag, err := tx.Exec(ctx, statement, id, destination, cause, author.Kind, author.Identifier(), author.Name)

		if err != nil {
			return nil, fmt.Errorf("queue a backup: %w", err)
		}

		if tag.RowsAffected() > 0 {
			queued = append(queued, id)
		}
	}

	return queued, nil
}

// ReportRecoveryBackup records what another tool did.
func (handler *Handler) ReportRecoveryBackup(w http.ResponseWriter, r *http.Request) {
	administer(w, r, http.StatusCreated, func(ctx context.Context) (generated.RecoveryRun, error) {
		var body generated.RecoveryReport

		if err := httpapi.Decode(r, &body); err != nil {
			return generated.RecoveryRun{}, err
		}

		run, err := Report(ctx, handler.pool, body)

		handler.stir()

		return run, err
	})
}

// Report records the outcome of a backup that Runtime neither made nor can verify.
func Report(ctx context.Context, pool *pgxpool.Pool, body generated.RecoveryReport) (generated.RecoveryRun, error) {
	const statement = `
		INSERT INTO recovery_runs (id, destination, cause, state, code, message, reference, total_bytes, author_kind,
			author_id, author_name, finished_at)
		VALUES ($1, 'external', 'report', $2, $3, $4, $5, $6, $7, $8, $9, least($10::timestamptz, clock_timestamp()))`

	id, err := uuid.NewV7()

	if err != nil {
		return generated.RecoveryRun{}, err
	}

	if body.FinishedAt != nil && time.Until(*body.FinishedAt) > 5*time.Minute {
		return generated.RecoveryRun{}, fault.Invalid("The end of a reported backup cannot lie in the future.")
	}

	var code *string

	event := "runtime.backup_succeeded"
	outcome := audit.Record{Action: "recovery.reported", Resource: id, Details: map[string]any{"outcome": body.Outcome}}

	if body.Reference != nil {
		outcome.Details["reference"] = *body.Reference
	}

	if body.Outcome == generated.RecoveryReportFailed {
		code = new("external_failed")
		event = "runtime.backup_failed"
	}

	author := access.Current(ctx)

	err = database.Transact(ctx, pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(
			ctx, statement, id, body.Outcome, code, body.Message, body.Reference, body.SizeBytes, author.Kind,
			author.Identifier(), author.Name, body.FinishedAt,
		)

		if err != nil {
			return fmt.Errorf("record a reported backup: %w", err)
		}

		if err := record(ctx, tx, outcome); err != nil {
			return err
		}

		return events.Broadcast(ctx, tx, event, id)
	})

	if err != nil {
		return generated.RecoveryRun{}, err
	}

	runs, err := listRuns(ctx, pool, "WHERE id = $1", id)

	if err != nil || len(runs) == 0 {
		return generated.RecoveryRun{}, errors.Join(err, errors.New("read a reported backup"))
	}

	return runs[0], nil
}

// expire removes attempts that are old enough to be of no interest, but never the last success of a destination.
func expire(ctx context.Context, pool *pgxpool.Pool) error {
	const statement = `
		DELETE FROM recovery_runs r WHERE finished_at < now() - interval '400 days' AND EXISTS (
			SELECT FROM recovery_runs later WHERE later.destination = r.destination AND later.state = 'succeeded'
				AND later.finished_at > r.finished_at
		)`

	_, err := pool.Exec(ctx, statement)

	return err
}

// summarise turns an error into what may be stored and shown.
func summarise(err error) (string, string) {
	var known *fault.Error

	if errors.As(err, &known) {
		return known.Code, known.Message
	}

	return "backup_failed", "The backup failed for an unexpected reason. The log of the server has the details."
}

// retriable lists the failures that a later attempt can overcome by itself.
func retriable(code string) bool {
	return slices.Contains([]string{"destination_unavailable", "backup_interrupted"}, code)
}
