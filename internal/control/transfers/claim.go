package transfers

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/protocol"
)

const codeBusy = "transfer_busy"

// claim is the only right to touch the object of a transfer. It lapses unless the request that holds it renews it.
type claim struct {
	transfer *Transfer

	attempt int64

	// until is judged by this server's monotonic clock, and never later than the time in the database.
	until atomic.Pointer[time.Time]
}

// claimHold renews something for as long as a request works on it.
type claimHold struct {
	interval time.Duration

	renew func(ctx context.Context) error
}

// anywhere claims an object whatever has been received of it.
const anywhere = -1

// reserve claims the object at a known offset, and shows the transfer as running.
func (handler *Handler) reserve(ctx context.Context, found *Transfer, offset int64) (*claim, error) {
	const statement = `
		UPDATE transfer_ends SET attempt = attempt + 1, claimed_at = clock_timestamp(),
			claimed_until = clock_timestamp() + $2::interval
		WHERE transfer_id = $1 AND side = 'target' RETURNING attempt`

	held := &claim{}
	until := time.Now().Add(protocol.LeaseDuration)

	err := handler.alter(ctx, found.Workspace, found.ID, func(tx pgx.Tx, transfer *Transfer) error {
		if err := ended(transfer); err != nil {
			return err
		}

		if transfer.Target.claimed {
			return contested()
		}

		if offset != anywhere && transfer.Received != offset {
			return errors.Join(contested(), incomplete(transfer.Received))
		}

		if err := tx.QueryRow(ctx, statement, transfer.ID, protocol.LeaseDuration).Scan(&held.attempt); err != nil {
			return fmt.Errorf("claim transfer: %w", err)
		}

		if err := attend(ctx, tx, transfer); err != nil {
			return err
		}

		held.transfer = transfer

		return enliven(ctx, tx, transfer)
	})

	if err != nil {
		return nil, err
	}

	held.until.Store(&until)

	return held, nil
}

// valid fails once the claim may have lapsed.
func (claim *claim) valid() error {
	if time.Now().Before(*claim.until.Load()) {
		return nil
	}

	return contested()
}

// check compares the claim with a transfer that is locked.
func (claim *claim) check(transfer *Transfer) error {
	if transfer.Ended() {
		return ended(transfer)
	}

	if transfer.Target.attempt != claim.attempt {
		return contested()
	}

	return nil
}

func (claim *claim) hold(handler *Handler) claimHold {
	const statement = `
		UPDATE transfer_ends SET claimed_until = clock_timestamp() + $2::interval WHERE transfer_id = $1 AND side = 'target'`

	found := claim.transfer

	return claimHold{interval: protocol.RenewInterval, renew: func(ctx context.Context) error {
		until := time.Now().Add(protocol.LeaseDuration)

		err := handler.alter(ctx, found.Workspace, found.ID, func(tx pgx.Tx, transfer *Transfer) error {
			if err := claim.check(transfer); err != nil {
				return err
			}

			if _, err := tx.Exec(ctx, statement, transfer.ID, protocol.LeaseDuration); err != nil {
				return fmt.Errorf("renew claim: %w", err)
			}

			return attend(ctx, tx, transfer)
		})

		if err == nil {
			claim.until.Store(&until)
		}

		return err
	}}
}

// keep renews until the caller stops it, and ends the returned context when somebody else took over or the transfer
// ended. A renewal that merely fails is repeated.
func (handler *Handler) keep(ctx context.Context, hold claimHold) (context.Context, func()) {
	kept, cancel := context.WithCancelCause(ctx)

	var renewing sync.WaitGroup

	renewing.Go(func() {
		ticker := time.NewTicker(hold.interval)

		defer ticker.Stop()

		for {
			select {
			case <-kept.Done():
				return
			case <-ticker.C:
			}

			limited, stop := context.WithTimeout(kept, hold.interval)
			err := hold.renew(limited)

			stop()

			var refused *fault.Error

			if errors.As(err, &refused) && refused.Code != "transfer_paused" {
				cancel(refused)

				return
			}
		}
	})

	return kept, func() {
		cancel(nil)

		renewing.Wait()
	}
}

// unclaim gives the object back in the transaction that records what was done with it.
func unclaim(ctx context.Context, tx pgx.Tx, claim *claim) error {
	const statement = `
		UPDATE transfer_ends SET claimed_until = NULL WHERE transfer_id = $1 AND side = 'target' AND attempt = $2`

	if _, err := tx.Exec(ctx, statement, claim.transfer.ID, claim.attempt); err != nil {
		return fmt.Errorf("release claim: %w", err)
	}

	return nil
}

func (handler *Handler) release(ctx context.Context, claim *claim) {
	// The request may have been cancelled. A claim that cannot be released lapses.
	limited, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)

	defer cancel()

	err := pgx.BeginFunc(limited, handler.pool, func(tx pgx.Tx) error {
		return errors.Join(unclaim(limited, tx, claim), notify(limited, tx, claim.transfer.ID))
	})

	if err != nil {
		handler.logger.WarnContext(limited, "A claim on a transfer could not be released.", "error", err)
	}
}

func contested() error {
	return fault.Conflict(codeBusy, "Another request is working on this transfer. Try again.")
}
