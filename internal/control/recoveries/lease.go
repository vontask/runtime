package recoveries

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/events"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

const (
	// lease is how long a run survives the loss of the process that works on it.
	lease = 2 * time.Minute

	heartbeat = 30 * time.Second

	// attempts is how often a run is begun before it counts as failed.
	attempts = 3

	// farewell is how long recording a result may take after everything else was told to stop.
	farewell = 30 * time.Second
)

// claimed is a run that a process works on.
type claimed struct {
	id uuid.UUID

	lease uuid.UUID

	backup uuid.UUID

	attempt int

	destination string
}

// lost reports that another process may have taken the run over, or that this one has to stop.
func lost() error {
	return fault.Unavailable("backup_interrupted", "The backup was interrupted.", nil)
}

// reclaim takes runs from processes that no longer report. They are repeated unless they were interrupted too often.
func reclaim(ctx context.Context, pool *pgxpool.Pool) error {
	const find = `
		SELECT id, lease_id, backup_id, attempt, destination FROM recovery_runs
		WHERE state = 'running' AND leased_until < clock_timestamp() FOR UPDATE SKIP LOCKED`

	return database.Transact(ctx, pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, find)

		if err != nil {
			return fmt.Errorf("find interrupted backups: %w", err)
		}

		runs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (claimed, error) {
			var run claimed

			err := row.Scan(&run.id, &run.lease, &run.backup, &run.attempt, &run.destination)

			return run, err
		})

		if err != nil {
			return fmt.Errorf("find interrupted backups: %w", err)
		}

		for _, run := range runs {
			if err := settle(ctx, tx, run, Tally{}, lost()); err != nil {
				return err
			}
		}

		return nil
	})
}

// claim starts the oldest waiting run. Only one runs at a time, because they share the live storage and its bandwidth.
// An interrupted run waits a while first, so that a destination has time to return.
func claim(ctx context.Context, pool *pgxpool.Pool) (*claimed, error) {
	const statement = `
		UPDATE recovery_runs SET state = 'running', attempt = attempt + 1, lease_id = $1, backup_id = $2,
			leased_until = clock_timestamp() + make_interval(secs => $3), started_at = clock_timestamp(), code = NULL,
			message = NULL
		WHERE id = (
			SELECT id FROM recovery_runs
			WHERE state = 'queued' AND NOT EXISTS (SELECT FROM recovery_runs WHERE state = 'running')
				AND (started_at IS NULL OR started_at < clock_timestamp() - attempt * interval '5 minutes')
			ORDER BY created_at, id LIMIT 1 FOR UPDATE SKIP LOCKED
		) RETURNING id, attempt, destination`

	backup, err := uuid.NewV7()

	if err != nil {
		return nil, fmt.Errorf("create backup ID: %w", err)
	}

	run := claimed{lease: uuid.New(), backup: backup}

	err = pool.QueryRow(ctx, statement, run.lease, run.backup, lease.Seconds()).Scan(
		&run.id, &run.attempt, &run.destination,
	)

	// Another server may have started a run at the same moment.
	if errors.Is(err, pgx.ErrNoRows) || database.Constraint(err) == "recovery_runs_running" {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("start a backup: %w", err)
	}

	return &run, nil
}

// Accompany registers work of the command line as a run, so that it cannot overlap with another backup and no asset is
// deleted meanwhile.
func Accompany(
	ctx context.Context,
	pool *pgxpool.Pool,
	work func(ctx context.Context, backup uuid.UUID) (Tally, error),
) (Tally, error) {
	const statement = `
		INSERT INTO recovery_runs (id, destination, cause, state, attempt, backup_id, lease_id, leased_until, author_kind,
			author_name, started_at)
		VALUES ($1, 'command', 'command', 'running', 1, $2, $3, clock_timestamp() + make_interval(secs => $4), $5, $6,
			clock_timestamp())`

	ctx = access.Attach(ctx, access.System)

	if err := reclaim(ctx, pool); err != nil {
		return Tally{}, err
	}

	backup, err := uuid.NewV7()

	if err != nil {
		return Tally{}, fmt.Errorf("create backup ID: %w", err)
	}

	run := claimed{
		id: backup, lease: uuid.New(), backup: backup, attempt: 1, destination: string(generated.RecoveryPlaceCommand),
	}

	_, err = pool.Exec(
		ctx, statement, run.id, run.backup, run.lease, lease.Seconds(), access.System.Kind, access.System.Name,
	)

	if database.Constraint(err) != "" {
		return Tally{}, errors.New("another backup is running, so try again when it has ended")
	}

	if err != nil {
		return Tally{}, fmt.Errorf("register the backup: %w", err)
	}

	tally, failure := hold(ctx, pool, run, func(ctx context.Context) (Tally, error) {
		return work(ctx, run.backup)
	})

	return tally, errors.Join(failure, finish(ctx, pool, run, tally, failure))
}

// hold renews the lease while work makes a backup, and ends the work when the lease is lost.
func hold(
	ctx context.Context,
	pool *pgxpool.Pool,
	run claimed,
	work func(context.Context) (Tally, error),
) (Tally, error) {
	limited, stop := context.WithTimeout(ctx, duration)

	defer stop()

	held, cancel := context.WithCancelCause(limited)
	done := make(chan struct{})

	go func() {
		defer close(done)

		if !renew(held, pool, run) {
			cancel(lost())
		}
	}()

	tally, err := work(held)

	// A cancelled request can look like a fault of the destination.
	if cause := context.Cause(held); err != nil && cause != nil {
		err = errors.Join(lost(), cause, err)
	}

	cancel(nil)

	<-done

	return tally, err
}

// renew returns false when the lease was lost, and true when ctx ended.
func renew(ctx context.Context, pool *pgxpool.Pool, run claimed) bool {
	const statement = `
		UPDATE recovery_runs SET leased_until = clock_timestamp() + make_interval(secs => $3)
		WHERE id = $1 AND lease_id = $2 AND leased_until > clock_timestamp()`

	ticker := time.NewTicker(heartbeat)

	defer ticker.Stop()

	expires := time.Now().Add(lease)

	for {
		select {
		case <-ctx.Done():
			return true
		case <-ticker.C:
		}

		began := time.Now()
		limited, cancel := context.WithTimeout(ctx, heartbeat/2)
		tag, err := pool.Exec(limited, statement, run.id, run.lease, lease.Seconds())

		cancel()

		switch {
		case ctx.Err() != nil:
			return true
		case err == nil && tag.RowsAffected() == 0:
			return false
		case err == nil:
			expires = began.Add(lease)
		case time.Until(expires) < heartbeat:
			// The database may be away for a moment, but not for so long that another process could take over.
			return false
		}
	}
}

// finish records a result even while the process shuts down.
func finish(ctx context.Context, pool *pgxpool.Pool, run claimed, tally Tally, failure error) error {
	limited, cancel := context.WithTimeout(context.WithoutCancel(ctx), farewell)

	defer cancel()

	return database.Transact(limited, pool, func(tx pgx.Tx) error {
		return settle(limited, tx, run, tally, failure)
	})
}

// settle records how a run ended, or queues it again. It does nothing when another process has taken the run over.
func settle(ctx context.Context, tx pgx.Tx, run claimed, tally Tally, failure error) error {
	const repeat = `
		UPDATE recovery_runs SET state = 'queued', lease_id = NULL, leased_until = NULL, code = $3, message = $4
		WHERE id = $1 AND lease_id = $2`

	const fail = `
		UPDATE recovery_runs SET state = 'failed', lease_id = NULL, leased_until = NULL, code = $3, message = $4,
			finished_at = clock_timestamp()
		WHERE id = $1 AND lease_id = $2`

	var partial *retained

	if failure == nil || errors.As(failure, &partial) {
		return succeed(ctx, tx, run, tally, partial != nil)
	}

	code, message := summarise(failure)

	// A command reports to the person who started it, who can repeat it.
	if retriable(code) && run.attempt < attempts && run.destination != string(generated.RecoveryPlaceCommand) {
		_, err := tx.Exec(ctx, repeat, run.id, run.lease, code, message)

		return err
	}

	tag, err := tx.Exec(ctx, fail, run.id, run.lease, code, message)

	if err != nil {
		return fmt.Errorf("record a failed backup: %w", err)
	}

	if tag.RowsAffected() == 0 {
		return nil
	}

	err = record(ctx, tx, audit.Record{
		Action: "recovery.finished", Resource: run.id, Outcome: audit.Failed, Code: code,
		Details: map[string]any{"backup": run.backup, "destination": run.destination},
	})

	if err != nil {
		return err
	}

	return events.Broadcast(ctx, tx, "runtime.backup_failed", run.id)
}

// succeed records a complete backup. Partial says that older ones could not be removed.
func succeed(ctx context.Context, tx pgx.Tx, run claimed, tally Tally, partial bool) error {
	const statement = `
		UPDATE recovery_runs SET state = 'succeeded', lease_id = NULL, leased_until = NULL,
			finished_at = clock_timestamp(), code = $3, message = $4, version = $5, total_bytes = $6, sent_bytes = $7,
			asset_count = $8, sent_count = $9, repaired_count = $10
		WHERE id = $1 AND lease_id = $2`

	var code, message *string

	details := map[string]any{"backup": run.backup, "destination": run.destination}

	if partial {
		code = new("retention_incomplete")
		message = new("The backup is complete, but not every old one could be removed. The log of the server has the cause.")

		details["warning"] = *code
	}

	tag, err := tx.Exec(
		ctx, statement, run.id, run.lease, code, message, tally.Manifest.Version, tally.Manifest.Size(), tally.Sent,
		tally.Assets, tally.Uploads, tally.Repairs,
	)

	if err != nil {
		return fmt.Errorf("record a backup: %w", err)
	}

	if tag.RowsAffected() == 0 {
		return nil
	}

	if _, err := tx.Exec(ctx, "DELETE FROM recovery_objects WHERE destination = $1", run.destination); err != nil {
		return fmt.Errorf("forget what was sent: %w", err)
	}

	err = record(ctx, tx, audit.Record{Action: "recovery.finished", Resource: run.id, Details: details})

	if err != nil {
		return err
	}

	return events.Broadcast(ctx, tx, "runtime.backup_succeeded", run.id)
}
