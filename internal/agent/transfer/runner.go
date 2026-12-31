package transfer

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"os"
	"slices"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"github.com/vontask/runtime/internal/protocol"
)

const (
	bufferSize = 256 << 10

	polling = 25 * time.Second

	// tries is how often one part may fail in a row before the transfer waits.
	tries = 5

	// abandoned is the age after which files are deleted without asking.
	abandoned = 7 * 24 * time.Hour

	tidyInterval = time.Hour
)

// Settings configures a Runner.
type Settings struct {
	// Directory holds the records. It must exist.
	Directory string

	Store Store

	Plane Plane

	// Active limits the transfers at once, of which one place is kept for urgent ones.
	Active int

	// Rate limits the bytes for each second in both directions together. Zero means no limit.
	Rate int64

	Logger *slog.Logger
}

// Runner takes part in transfers until it is stopped. Create it with New, and call Register before Run.
type Runner struct {
	settings Settings

	journal *journal

	ends map[string]Ends

	limiter *rate.Limiter

	mutex sync.Mutex

	// active holds how much is still to come for every end at work, by its record.
	active map[string]int64
}

func New(settings Settings) *Runner {
	runner := &Runner{
		settings: settings, journal: &journal{directory: settings.Directory, store: settings.Store},
		ends: map[string]Ends{}, active: map[string]int64{},
	}

	if settings.Rate > 0 {
		runner.limiter = rate.NewLimiter(rate.Limit(settings.Rate), int(max(settings.Rate/4, bufferSize)))
	}

	return runner
}

// Register names what transfers of a purpose read from and write to.
func (runner *Runner) Register(purpose string, ends Ends) {
	runner.ends[purpose] = ends
}

// Run claims and carries out transfers until the context ends. What it received stays for the next start.
func (runner *Runner) Run(ctx context.Context) {
	var working sync.WaitGroup

	defer working.Wait()

	// Nothing is at work yet, so a claim that this agent still holds belongs to its previous life.
	fresh := true
	ready := make(chan struct{})

	working.Go(func() {
		runner.serve(ctx, &working, max(1, runner.settings.Active-1), false, func(query *protocol.TransferQuery) func() {
			query.Fresh = fresh

			return func() {
				if fresh {
					fresh = false

					close(ready)
				}
			}
		})
	})

	if runner.settings.Active > 1 {
		working.Go(func() {
			select {
			case <-ctx.Done():
				return
			case <-ready:
			}

			runner.serve(ctx, &working, 1, true, func(*protocol.TransferQuery) func() { return func() {} })
		})
	}

	for {
		runner.tidy()

		if !pause(ctx, tidyInterval) {
			return
		}
	}
}

// serve claims one transfer after the other while it has a place for it.
func (runner *Runner) serve(
	ctx context.Context,
	working *sync.WaitGroup,
	count int,
	urgent bool,
	prepare func(query *protocol.TransferQuery) func(),
) {
	places := make(chan struct{}, count)
	failures := 0

	for {
		select {
		case <-ctx.Done():
			return
		case places <- struct{}{}:
		}

		query := protocol.TransferQuery{WaitSeconds: int(polling / time.Second), Urgent: urgent, Held: runner.held()}
		succeeded := prepare(&query)
		offer, err := runner.settings.Plane.Claim(ctx, query)

		if err != nil {
			<-places

			failures++

			// A control plane from before transfers has no such endpoint.
			if !refused(err, codeMissing) && failures == tries {
				runner.settings.Logger.Debug("Transfers cannot be claimed at present.", "error", err)
			}

			if !pause(ctx, delay(failures)) {
				return
			}

			continue
		}

		succeeded()

		failures = 0

		runner.discard(offer.Ended)

		if offer.Transfer == nil {
			<-places

			continue
		}

		transfer := *offer.Transfer

		working.Go(func() {
			defer func() { <-places }()

			runner.work(ctx, transfer)
		})
	}
}

// held lists the transfers with files here that nothing works on.
func (runner *Runner) held() []string {
	records, err := runner.journal.list()

	if err != nil {
		runner.settings.Logger.Error("The records of transfers cannot be read.", "error", err)

		return nil
	}

	runner.mutex.Lock()

	defer runner.mutex.Unlock()

	var held []string

	for _, record := range records {
		if _, busy := runner.active[key(record.Transfer)]; !busy && !slices.Contains(held, record.Transfer.ID) {
			held = append(held, record.Transfer.ID)
		}
	}

	return held
}

// discard deletes what belongs to transfers that have ended.
func (runner *Runner) discard(ended []string) {
	if len(ended) == 0 {
		return
	}

	records, err := runner.journal.list()

	if err != nil {
		return
	}

	for _, record := range records {
		if slices.Contains(ended, record.Transfer.ID) {
			runner.remove(record.Transfer)
		}
	}
}

// tidy deletes what has not been touched for so long that the control plane must have given it up as well.
func (runner *Runner) tidy() {
	records, err := runner.journal.list()

	if err != nil {
		return
	}

	for _, record := range records {
		if time.Since(record.Touched) > abandoned {
			runner.remove(record.Transfer)
		}
	}
}

// remove deletes the content before the record that remembers it.
func (runner *Runner) remove(transfer protocol.Transfer) {
	if !runner.enter(transfer, 0) {
		return
	}

	defer runner.leave(transfer)

	ends := runner.ends[transfer.Purpose]

	var err error

	if transfer.Side == protocol.TransferTarget && ends != nil {
		err = ends.Discard(transfer)
	}

	if err == nil {
		err = runner.journal.forget(transfer)
	}

	if err != nil {
		runner.settings.Logger.Error("What a transfer left behind cannot be deleted.", "transfer", transfer.ID, "error", err)
	}
}

func key(transfer protocol.Transfer) string {
	return transfer.ID + "-" + string(transfer.Side)
}

// enter makes sure that only one piece of work deals with an end.
func (runner *Runner) enter(transfer protocol.Transfer, needed int64) bool {
	runner.mutex.Lock()

	defer runner.mutex.Unlock()

	if _, busy := runner.active[key(transfer)]; busy {
		return false
	}

	runner.active[key(transfer)] = needed

	return true
}

func (runner *Runner) leave(transfer protocol.Transfer) {
	runner.mutex.Lock()

	defer runner.mutex.Unlock()

	delete(runner.active, key(transfer))
}

// reserve notes how much an end still needs, and returns how much all of them do.
func (runner *Runner) reserve(transfer protocol.Transfer, needed int64) int64 {
	runner.mutex.Lock()

	defer runner.mutex.Unlock()

	runner.active[key(transfer)] = needed

	total := int64(0)

	for _, needed := range runner.active {
		total += needed
	}

	return total
}

// throttle waits until the limit allows the next bytes, of which there are at most as many as a buffer holds.
func (runner *Runner) throttle(ctx context.Context, count int) error {
	if runner.limiter == nil {
		return nil
	}

	return runner.limiter.WaitN(ctx, count)
}

// work carries out one claim and decides what its end means for the transfer.
func (runner *Runner) work(ctx context.Context, transfer protocol.Transfer) {
	logger := runner.settings.Logger.With("transfer", transfer.ID, "side", transfer.Side)

	if !runner.enter(transfer, 0) {
		return
	}

	defer runner.leave(transfer)

	ends := runner.ends[transfer.Purpose]

	var err error

	if ends == nil || transfer.Route != "relay" {
		err = &Fault{Code: "transfer_unsupported", Cause: errors.New("this agent does not know such transfers")}
	} else if transfer.Side == protocol.TransferSource {
		err = runner.send(ctx, ends, transfer)
	} else {
		err = runner.receive(ctx, ends, transfer)
	}

	var fault *Fault

	switch {
	case ctx.Err() != nil:
		// The records say where to continue after the next start.
		return
	case err == nil || refused(err, codeEnded, codeMissing):
		runner.clear(ends, transfer, logger)
	case final(err), errors.Is(err, errReleased), errors.Is(err, errLapsed):
		logger.Debug("A transfer goes on later.", "reason", err)
	case errors.As(err, &fault):
		logger.Warn("A transfer failed.", "code", fault.Code, "error", fault.Cause)

		if runner.conclude(ctx, transfer, protocol.TransferResult{Attempt: transfer.Attempt, Code: fault.Code}) {
			runner.clear(ends, transfer, logger)
		}
	default:
		reason := protocol.TransferRetry

		if errors.Is(err, ErrSpace) {
			reason = protocol.TransferSpace
		}

		logger.Warn("A transfer has to wait.", "reason", reason, "error", err)

		_, _ = runner.settings.Plane.Renew(ctx, transfer.ID, protocol.TransferRenewal{
			Attempt: transfer.Attempt, Phase: protocol.TransferMoving, Yield: reason,
			Received: runner.received(transfer),
		})
	}
}

func (runner *Runner) received(transfer protocol.Transfer) []protocol.TransferSpan {
	if transfer.Side == protocol.TransferSource {
		return nil
	}

	return runner.journal.load(transfer).spans()
}

// conclude reports a result until the control plane has it. It returns false when the claim ended first.
func (runner *Runner) conclude(ctx context.Context, transfer protocol.Transfer, result protocol.TransferResult) bool {
	for failures := 1; ; failures++ {
		err := runner.settings.Plane.Finish(ctx, transfer.ID, result)

		if err == nil || refused(err, codeEnded, codeMissing) {
			return true
		}

		if final(err) || !pause(ctx, delay(failures)) {
			return false
		}
	}
}

// clear deletes the files of a transfer that has ended.
func (runner *Runner) clear(ends Ends, transfer protocol.Transfer, logger *slog.Logger) {
	var err error

	if transfer.Side == protocol.TransferTarget && ends != nil {
		err = ends.Discard(transfer)
	}

	if err == nil {
		err = runner.journal.forget(transfer)
	}

	if err != nil {
		logger.Error("What a transfer left behind cannot be deleted.", "error", err)
	}
}

// delay grows with every failure in a row, and differs between agents.
func delay(failures int) time.Duration {
	span := min(500*time.Millisecond<<min(failures-1, 10), 30*time.Second)

	return span/2 + rand.N(span/2+1)
}

// pause returns false when the context ends first.
func pause(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)

	defer timer.Stop()

	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// Prepare creates the directory for the records.
func Prepare(directory string) error {
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return fmt.Errorf("prepare for transfers: %w", err)
	}

	return nil
}
