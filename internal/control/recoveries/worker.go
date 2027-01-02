package recoveries

import (
	"context"
	"errors"
	"fmt"
	"io"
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
	"github.com/vontask/runtime/internal/control/schedule"
	"github.com/vontask/runtime/internal/recovery"
)

const (
	// duration ends a backup that no longer makes progress.
	duration = 24 * time.Hour

	// grace is how late a scheduled backup still counts as on time. Older ones are made up for once.
	grace = time.Minute
)

// Run makes the backups that are due or requested, one at a time, until ctx ends.
func (handler *Handler) Run(ctx context.Context) {
	ctx = access.Attach(ctx, access.System)

	ticker := time.NewTicker(handler.options.Interval)

	defer ticker.Stop()

	for {
		if err := handler.advance(ctx); err != nil && ctx.Err() == nil {
			handler.options.Logger.ErrorContext(ctx, "The backups of Runtime could not be continued.", "error", err)
		}

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-handler.wake:
		}
	}
}

func (handler *Handler) advance(ctx context.Context) error {
	if err := handler.plan(ctx); err != nil {
		return err
	}

	if err := reclaim(ctx, handler.pool); err != nil {
		return err
	}

	if err := handler.watch(ctx); err != nil {
		return err
	}

	for ctx.Err() == nil {
		run, err := claim(ctx, handler.pool)

		if err != nil {
			return err
		}

		if run == nil {
			break
		}

		handler.work(ctx, *run)

		if err := handler.watch(ctx); err != nil {
			return err
		}
	}

	return expire(ctx, handler.pool)
}

// plan queues scheduled backups. Occurrences that were missed while no server ran become one.
func (handler *Handler) plan(ctx context.Context) error {
	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		found, err := loadState(ctx, tx, " FOR UPDATE")

		if err != nil || found.NextRunAt == nil || found.NextRunAt.After(found.now) {
			return err
		}

		due, err := schedule.EvaluateDue(
			found.Schedule, found.TimeZone, *found.NextRunAt, found.now, grace, "run_once",
		)

		if err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, "UPDATE recovery_settings SET next_run_at = $1", due.Next); err != nil {
			return fmt.Errorf("plan the next backup: %w", err)
		}

		if !due.Fire {
			return nil
		}

		_, err = enqueue(ctx, tx, handler.options.Settings.Destinations(), generated.RecoveryCauseSchedule)

		return err
	})
}

// watch announces once that a backup is overdue, and notices when that has ended.
func (handler *Handler) watch(ctx context.Context) error {
	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		found, err := loadState(ctx, tx, " FOR UPDATE")

		if err != nil {
			return err
		}

		successes, err := findSuccesses(ctx, tx)

		if err != nil {
			return err
		}

		var late string

		for _, name := range found.watched(handler.options.Settings) {
			if found.late(successes[name]) {
				late = name
			}
		}

		if (late != "") == (found.overdue != nil) {
			return nil
		}

		if late == "" {
			_, err := tx.Exec(ctx, "UPDATE recovery_settings SET overdue_since = NULL")

			return err
		}

		if _, err := tx.Exec(ctx, "UPDATE recovery_settings SET overdue_since = clock_timestamp()"); err != nil {
			return fmt.Errorf("record an overdue backup: %w", err)
		}

		handler.options.Logger.WarnContext(ctx, "A backup of Runtime is overdue.", "destination", late)

		err = record(ctx, tx, audit.Record{
			Action: "recovery.overdue", Outcome: audit.Failed, Code: "backup_overdue",
			Details: map[string]any{"destination": late, "hours": found.OverdueHours},
		})

		if err != nil {
			return err
		}

		return events.Broadcast(ctx, tx, "runtime.backup_overdue", uuid.Nil)
	})
}

// work makes one backup and records how it ended.
func (handler *Handler) work(ctx context.Context, run claimed) {
	logger := handler.options.Logger.With("backup", run.backup, "destination", run.destination)

	logger.InfoContext(ctx, "A backup of Runtime started.")

	tally, failure := handler.produce(ctx, run)

	if failure != nil {
		logger.ErrorContext(ctx, "A backup of Runtime did not end as intended.", "error", failure)
	}

	if err := finish(ctx, handler.pool, run, tally, failure); err != nil {
		logger.ErrorContext(ctx, "The result of a backup of Runtime could not be recorded.", "error", err)
	}
}

func (handler *Handler) produce(ctx context.Context, run claimed) (Tally, error) {
	backend, err := handler.options.Settings.Open(run.destination)

	if err != nil {
		return Tally{}, fault.Unavailable(
			"destination_missing", "The destination does not exist. Check whether its disk is mounted.", err,
		)
	}

	found, err := loadState(ctx, handler.pool, "")

	if err != nil {
		return Tally{}, err
	}

	return hold(ctx, handler.pool, run, func(ctx context.Context) (Tally, error) {
		return handler.options.Creator.Fill(
			ctx, run.backup, recovery.Vault{Backend: backend}, run.destination, found.Keep,
		)
	})
}

// Fill adds a backup to a directory or bucket and applies the retention, unless keep is zero. With a label, it remembers
// what arrived before an interruption.
func (creator Creator) Fill(
	ctx context.Context,
	backup uuid.UUID,
	vault recovery.Vault,
	label string,
	keep int,
) (Tally, error) {
	var installation uuid.UUID

	if err := creator.Pool.QueryRow(ctx, "SELECT id FROM installation").Scan(&installation); err != nil {
		return Tally{}, fmt.Errorf("read the installation: %w", err)
	}

	signer, err := openSigner(ctx, creator.Pool, creator.Vault)

	if err != nil {
		return Tally{}, err
	}

	listing, err := recovery.List(ctx, vault, installation.String()+"/backups", signer.Public())

	if err != nil {
		return Tally{}, unavailable(err)
	}

	job := order{id: backup, target: vault, source: vault, known: listing.Known()}

	if label != "" {
		if err := recall(ctx, creator.Pool, label, job.known); err != nil {
			return Tally{}, err
		}

		job.remember = func(ctx context.Context, object recovery.Object) error {
			return remember(ctx, creator.Pool, label, object)
		}
	}

	tally, err := creator.create(ctx, job)

	if err != nil || keep == 0 {
		return tally, err
	}

	pruning, err := vault.Prune(ctx, installation, signer.Public(), keep)

	if err == nil && pruning.Withheld {
		err = errors.New("a manifest at the destination is damaged or was signed by another key")
	}

	if err != nil {
		return tally, &retained{cause: err}
	}

	return tally, nil
}

// Stream writes one complete backup as a tar file. It is not verified, because nobody can read a stream back.
func (creator Creator) Stream(ctx context.Context, backup uuid.UUID, target io.Writer) (Tally, error) {
	recorder := recovery.NewRecorder(target)
	tally, err := creator.create(ctx, order{id: backup, target: recorder})

	if err != nil {
		return Tally{}, err
	}

	return tally, recorder.Close()
}

// retained reports a backup that succeeded although older ones could not be removed.
type retained struct {
	cause error
}

func (retained *retained) Error() string {
	return "apply the retention: " + retained.cause.Error()
}

func (retained *retained) Unwrap() error {
	return retained.cause
}

// recall adds what earlier attempts sent. Every object is read back before it is reused.
func recall(ctx context.Context, pool *pgxpool.Pool, destination string, known map[string]recovery.Object) error {
	rows, err := pool.Query(ctx, "SELECT key, size, digest FROM recovery_objects WHERE destination = $1", destination)

	if err != nil {
		return fmt.Errorf("read what earlier attempts sent: %w", err)
	}

	object := recovery.Object{Kind: recovery.KindAsset}

	_, err = pgx.ForEachRow(rows, []any{&object.Key, &object.Size, &object.Digest}, func() error {
		known[recovery.NameOf(object.Key)] = object

		return nil
	})

	if err != nil {
		return fmt.Errorf("read what earlier attempts sent: %w", err)
	}

	return nil
}

func remember(ctx context.Context, pool *pgxpool.Pool, destination string, object recovery.Object) error {
	const statement = `
		INSERT INTO recovery_objects (destination, key, size, digest) VALUES ($1, $2, $3, $4) ON CONFLICT DO NOTHING`

	if _, err := pool.Exec(ctx, statement, destination, object.Key, object.Size, object.Digest); err != nil {
		return fmt.Errorf("remember what was sent: %w", err)
	}

	return nil
}
