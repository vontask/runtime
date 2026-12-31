package transfers

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/protocol"
)

const (
	cleanInterval = 5 * time.Minute

	sweepInterval = 24 * time.Hour

	// abandoned is the age after which an upload that no record names is ended.
	abandoned = 7 * 24 * time.Hour

	retention = 30 * 24 * time.Hour

	batchSize = 200
)

// reference names a transfer that needs attention.
type reference struct {
	id uuid.UUID

	workspace uuid.UUID
}

func scanReference(row pgx.CollectableRow) (reference, error) {
	var found reference

	err := row.Scan(&found.id, &found.workspace)

	return found, err
}

// settle shows a transfer as waiting once an end it needs has stopped renewing its claim.
func (handler *Handler) settle(ctx context.Context) error {
	const statement = `
		SELECT t.id, t.workspace_id FROM transfers t
		WHERE t.finished_at IS NULL AND t.state IN ('running', 'verifying') AND EXISTS (
			SELECT 1 FROM transfer_ends e WHERE e.transfer_id = t.id AND e.kind <> 'object'
				AND (e.claimed_until IS NULL OR e.claimed_until < now()))
		LIMIT $1`

	return handler.each(ctx, statement, []any{batchSize}, func(tx pgx.Tx, transfer *Transfer) error {
		if transfer.State != stateRunning && transfer.State != stateVerifying {
			return nil
		}

		for _, side := range []protocol.TransferSide{protocol.TransferSource, protocol.TransferTarget} {
			if transfer.needs(side) && !transfer.end(side).live() && !transfer.delivered() {
				return move(ctx, tx, transfer, stateWaiting, reasonAway)
			}
		}

		return nil
	})
}

// retire ends downloads whose client has been sent everything and has asked for nothing since.
func (handler *Handler) retire(ctx context.Context) error {
	const statement = `
		SELECT t.id, t.workspace_id FROM transfers t
		JOIN transfer_ends e ON e.transfer_id = t.id AND e.side = 'target' AND e.kind = 'client'
		WHERE t.finished_at IS NULL AND t.state <> 'paused' AND t.received = t.size AND t.digest IS NOT NULL
			AND (e.claimed_until IS NULL OR e.claimed_until < now())
		LIMIT $1`

	return handler.each(ctx, statement, []any{batchSize}, func(tx pgx.Tx, transfer *Transfer) error {
		if transfer.Ended() || transfer.State == statePaused || transfer.Target.claimed || !transfer.delivered() {
			return nil
		}

		return finish(access.Attach(ctx, transfer.Author), tx, transfer, stateSucceeded, "")
	})
}

// each changes every transfer that a statement finds, in a transaction of its own.
func (handler *Handler) each(
	ctx context.Context,
	statement string,
	arguments []any,
	change func(tx pgx.Tx, transfer *Transfer) error,
) error {
	found, err := collect(ctx, handler.pool, scanReference, statement, arguments...)

	if err != nil {
		return err
	}

	var failures []error

	for _, item := range found {
		err := handler.alter(ctx, item.workspace, item.id, change)

		// Another server may have been quicker.
		if err != nil && !isCode(err, "not_found") {
			failures = append(failures, fmt.Errorf("transfer %s: %w", item.id, err))
		}
	}

	return errors.Join(failures...)
}

// Clean expires transfers without progress, deletes the objects of those that ended, and forgets old records.
func (handler *Handler) Clean(ctx context.Context) error {
	const remove = "DELETE FROM transfers WHERE finished_at < now() - $1::interval AND object_key IS NULL"

	failures := []error{handler.expire(ctx), handler.discard(ctx)}

	if _, err := handler.pool.Exec(ctx, remove, retention); err != nil {
		failures = append(failures, fmt.Errorf("remove finished transfers: %w", err))
	}

	return errors.Join(failures...)
}

// expire leaves a transfer alone while the server verifies it, and while its content is put in place, unless the agent
// has been away for too long to ever say how that ended.
func (handler *Handler) expire(ctx context.Context) error {
	const statement = `
		SELECT id, workspace_id FROM transfers
		WHERE finished_at IS NULL AND expires_at <= now() AND verified IS NULL
			AND (state <> 'placing' OR expires_at <= now() - $1::interval)
		ORDER BY expires_at LIMIT $2`

	ctx = access.Attach(ctx, access.System)

	return handler.each(ctx, statement, []any{abandoned, batchSize}, func(tx pgx.Tx, transfer *Transfer) error {
		if transfer.Ended() || transfer.Verifying() || time.Now().Before(transfer.expires) {
			return nil
		}

		if transfer.State == statePlacing {
			return finish(ctx, tx, transfer, stateFailed, "outcome_unknown")
		}

		return finish(ctx, tx, transfer, stateExpired, "expired")
	})
}

// discard deletes what a transfer left in storage. The claim keeps other servers away, and a request that still writes
// a part holds one until it has given up.
func (handler *Handler) discard(ctx context.Context) error {
	const statement = `
		SELECT t.id, t.workspace_id FROM transfers t JOIN transfer_ends e ON e.transfer_id = t.id AND e.side = 'target'
		WHERE t.finished_at IS NOT NULL AND t.object_key IS NOT NULL
			AND (e.claimed_until IS NULL OR e.claimed_until < now())
		ORDER BY t.finished_at LIMIT $1`

	const claim = `
		UPDATE transfer_ends SET attempt = attempt + 1, claimed_until = clock_timestamp() + $2::interval
		WHERE transfer_id = $1 AND side = 'target'`

	// A part that was on its way during the deletion can survive it. While an address works, the deletion is repeated.
	const forget = `
		UPDATE transfers SET object_key = NULL WHERE id = $1 AND (addressed_until IS NULL OR addressed_until < now())`

	const retry = "UPDATE transfer_ends SET claimed_until = NULL WHERE transfer_id = $1 AND side = 'target'"

	var taken []*Transfer

	err := handler.each(ctx, statement, []any{batchSize}, func(tx pgx.Tx, transfer *Transfer) error {
		if transfer.Target.claimed || transfer.key == nil {
			return nil
		}

		if _, err := tx.Exec(ctx, claim, transfer.ID, time.Hour); err != nil {
			return fmt.Errorf("claim object: %w", err)
		}

		taken = append(taken, transfer)

		return nil
	})

	failures := []error{err}

	for _, transfer := range taken {
		err := handler.erase(ctx, transfer)

		var forgotten pgconn.CommandTag

		if err == nil {
			forgotten, err = handler.pool.Exec(ctx, forget, transfer.ID)
		}

		if forgotten.RowsAffected() > 0 {
			continue
		}

		_, failure := handler.pool.Exec(ctx, retry, transfer.ID)

		if err := errors.Join(err, failure); err != nil {
			failures = append(failures, fmt.Errorf("transfer %s: %w", transfer.ID, err))
		}
	}

	return errors.Join(failures...)
}

func (handler *Handler) erase(ctx context.Context, transfer *Transfer) error {
	limited, cancel := context.WithTimeout(ctx, storeLimit)

	defer cancel()

	_, store, err := handler.locate(limited, transfer)

	if err != nil {
		return err
	}

	return store.Discard(limited, *transfer.key)
}

// Sweep ends old uploads in storage that no record names, which can remain after a database has been restored.
func (handler *Handler) Sweep(ctx context.Context) error {
	const statement = "SELECT EXISTS (SELECT 1 FROM transfers WHERE id = $1 AND object_key IS NOT NULL)"

	owned := func(ctx context.Context, name string) (bool, error) {
		id, err := uuid.Parse(name)

		if err != nil {
			return true, nil //nolint:nilerr // Something else gave the upload its name.
		}

		var known bool

		if err := handler.pool.QueryRow(ctx, statement, id).Scan(&known); err != nil {
			return false, fmt.Errorf("read transfer of upload: %w", err)
		}

		return known, nil
	}

	var failures []error

	for purpose, publisher := range handler.publishers {
		store, err := publisher.Store(ctx, "")

		// Without storage there is nothing to sweep.
		if err != nil {
			continue
		}

		count, err := store.Sweep(ctx, "", time.Now().Add(-abandoned), owned)

		if err != nil {
			failures = append(failures, err)
		}

		if count > 0 {
			handler.logger.InfoContext(ctx, "Forgotten uploads in storage were ended.", "purpose", purpose, "count", count)
		}
	}

	return errors.Join(failures...)
}
