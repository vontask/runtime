package transfer

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/vontask/runtime/internal/protocol"
)

// reportInterval separates renewals that only tell the control plane about progress.
const reportInterval = 2 * time.Second

// hold keeps a claim for as long as its context lives, and ends the context when the claim does.
type hold struct {
	plane Plane

	transfer protocol.Transfer

	ctx context.Context

	cancel context.CancelCauseFunc

	// describe returns what the next renewal reports.
	describe func() protocol.TransferRenewal

	// renewing allows one renewal at a time.
	renewing sync.Mutex

	mutex sync.Mutex

	directive protocol.TransferDirective

	until time.Time

	// news is closed and replaced with every answer.
	news chan struct{}

	nudge chan struct{}

	working sync.WaitGroup
}

// keep starts renewing a claim. The caller calls release at the end.
func keep(
	ctx context.Context,
	plane Plane,
	transfer protocol.Transfer,
	describe func() protocol.TransferRenewal,
) *hold {
	scope, cancel := context.WithCancelCause(ctx)

	hold := &hold{
		plane: plane, transfer: transfer, ctx: scope, cancel: cancel, describe: describe,
		until: time.Now().Add(protocol.LeaseDuration), news: make(chan struct{}), nudge: make(chan struct{}, 1),
		directive: protocol.TransferDirective{Size: transfer.Size, PartSize: transfer.PartSize},
	}

	hold.working.Go(hold.run)

	return hold
}

func (hold *hold) release() {
	hold.cancel(nil)
	hold.working.Wait()
}

func (hold *hold) run() {
	next := time.NewTimer(0)

	defer next.Stop()

	for {
		select {
		case <-hold.ctx.Done():
			return
		case <-next.C:
		}

		interval := protocol.RenewInterval

		if err := hold.renew(hold.ctx); err != nil {
			interval = reportInterval
		}

		next.Reset(reportInterval)

		select {
		case <-hold.ctx.Done():
			return
		case <-next.C:
		}

		// Progress is worth a renewal of its own. Without any, the claim needs one only now and then.
		next.Reset(max(interval-reportInterval, 0))

		select {
		case <-hold.ctx.Done():
			return
		case <-hold.nudge:
			next.Reset(0)
		case <-next.C:
			next.Reset(0)
		}
	}
}

// report asks for a renewal soon.
func (hold *hold) report() {
	select {
	case hold.nudge <- struct{}{}:
	default:
	}
}

// renew makes one renewal. An answer that ends the claim ends the context.
func (hold *hold) renew(ctx context.Context) error {
	hold.renewing.Lock()

	defer hold.renewing.Unlock()

	limited, cancel := context.WithTimeout(ctx, 7*time.Second)

	defer cancel()

	began := time.Now()
	renewal := hold.describe()
	renewal.Attempt = hold.transfer.Attempt

	directive, err := hold.plane.Renew(limited, hold.transfer.ID, renewal)

	hold.mutex.Lock()

	defer hold.mutex.Unlock()

	switch {
	case final(err):
		hold.cancel(err)
	case err != nil && time.Now().After(hold.until):
		hold.cancel(errLapsed)
	case err != nil:
	case directive.Released:
		hold.cancel(errReleased)

		return errReleased
	default:
		hold.until = began.Add(protocol.LeaseDuration)
		hold.directive = directive

		close(hold.news)

		hold.news = make(chan struct{})
	}

	return err
}

// latest returns the last answer, and what is closed when there is a newer one.
func (hold *hold) latest() (protocol.TransferDirective, <-chan struct{}) {
	hold.mutex.Lock()

	defer hold.mutex.Unlock()

	return hold.directive, hold.news
}

// valid reports whether the claim is certain to last at present.
func (hold *hold) valid() bool {
	hold.mutex.Lock()

	defer hold.mutex.Unlock()

	return hold.ctx.Err() == nil && time.Now().Before(hold.until)
}

// reason explains why the claim ended, or returns the error that has another cause.
func (hold *hold) reason(err error) error {
	if cause := context.Cause(hold.ctx); cause != nil && !errors.Is(cause, context.Canceled) {
		return cause
	}

	return err
}
