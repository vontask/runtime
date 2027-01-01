package transfer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"maps"
	"sync"
	"time"

	"github.com/vontask/runtime/internal/protocol"
)

// stall is how long a part may stand still, which is longer than a request for one is held.
const stall = time.Minute

// receiver fills a target from the parts that arrive.
type receiver struct {
	runner *Runner

	transfer protocol.Transfer

	target Target

	hold *hold

	size int64

	// offsets holds the parts to ask for, each at most once.
	offsets chan int64

	// arrived has a value when there may be something to add to the digest.
	arrived chan struct{}

	saving sync.Mutex

	mutex sync.Mutex

	record *record

	phase protocol.TransferPhase

	digest string
}

func (runner *Runner) receive(ctx context.Context, ends Ends, transfer protocol.Transfer) error {
	if transfer.Size == nil || transfer.PartSize <= 0 || transfer.Parts <= 0 {
		return &Fault{Code: "transfer_unsupported", Cause: errors.New("the parts are not described")}
	}

	record := runner.journal.load(transfer)
	size := *transfer.Size

	receiver := &receiver{
		runner: runner, transfer: transfer, size: size, record: record, phase: protocol.TransferMoving,
		offsets: make(chan int64, size/transfer.PartSize+1), arrived: make(chan struct{}, 1),
	}

	target, err := ends.Target(ctx, transfer)

	if errors.Is(err, ErrAbsent) && record.Digest != "" {
		receiver.hold = keep(ctx, runner.settings.Plane, transfer, receiver.describe)

		defer receiver.hold.release()

		return receiver.recover(ctx, ends, record.Digest)
	}

	if errors.Is(err, ErrAbsent) {
		record.Hashed, record.State, record.Pending = 0, nil, map[int64]string{}

		// The record comes first. Only it leads to the file after an interruption, and it must not claim content that a
		// new file does not have.
		if err := runner.journal.save(record); err != nil {
			return err
		}

		target, err = ends.Begin(ctx, transfer, runner.reserve(transfer, size))
	}

	if err != nil {
		return err
	}

	defer target.Close()

	whole := record.resume()

	runner.reserve(transfer, record.missing())

	receiver.target = target
	receiver.hold = keep(ctx, runner.settings.Plane, transfer, receiver.describe)

	defer receiver.hold.release()

	if err := receiver.collect(whole); err != nil {
		return receiver.hold.reason(err)
	}

	if err := receiver.verify(); err != nil {
		return receiver.hold.reason(err)
	}

	if err := receiver.place(); err != nil {
		return receiver.hold.reason(err)
	}

	return receiver.succeed(ctx, receiver.digest)
}

// recover ends a transfer that was interrupted after its content had left the name it was received under.
func (receiver *receiver) recover(ctx context.Context, ends Ends, digest string) error {
	placed, err := ends.Placed(receiver.hold.ctx, receiver.transfer, digest)

	if err != nil {
		return receiver.hold.reason(err)
	}

	if !placed {
		return &Fault{Code: "outcome_unknown", Cause: errors.New("the content is neither waiting nor in place")}
	}

	return receiver.succeed(ctx, digest)
}

func (receiver *receiver) succeed(ctx context.Context, digest string) error {
	result := protocol.TransferResult{Attempt: receiver.transfer.Attempt, Digest: digest}

	if summarised, able := receiver.target.(interface {
		Summary() (string, int64, int64)
	}); able {
		result.ListDigest, result.Entries, result.Bytes = summarised.Summary()
	}

	if receiver.runner.conclude(ctx, receiver.transfer, result) {
		return nil
	}

	return errReleased
}

func (receiver *receiver) describe() protocol.TransferRenewal {
	receiver.mutex.Lock()

	defer receiver.mutex.Unlock()

	return protocol.TransferRenewal{
		Phase: receiver.phase, Digest: receiver.digest, Received: receiver.record.spans(),
	}
}

// save writes the record as it is now. Whoever comes second writes the newer state.
func (receiver *receiver) save() error {
	receiver.saving.Lock()

	defer receiver.saving.Unlock()

	receiver.mutex.Lock()

	current := *receiver.record
	current.Pending = maps.Clone(current.Pending)

	receiver.mutex.Unlock()

	return receiver.runner.journal.save(&current)
}

// collect returns once every part has arrived and is part of the digest.
func (receiver *receiver) collect(whole hash.Hash) error {
	record := receiver.record

	for offset := record.Hashed; offset < receiver.size; offset += receiver.transfer.PartSize {
		if _, exists := record.Pending[offset]; !exists {
			receiver.offsets <- offset
		}
	}

	ctx, finish := context.WithCancel(receiver.hold.ctx)

	var working sync.WaitGroup

	defer working.Wait()
	defer finish()

	for range receiver.transfer.Parts {
		working.Go(func() {
			for {
				select {
				case <-ctx.Done():
					return
				case offset := <-receiver.offsets:
					if err := receiver.gather(ctx, offset); err != nil && ctx.Err() == nil {
						receiver.hold.cancel(err)

						return
					}
				}
			}
		})
	}

	return receiver.absorb(ctx, whole)
}

// gather asks for one part until it has arrived.
func (receiver *receiver) gather(ctx context.Context, offset int64) error {
	failures := 0

	for {
		began := time.Now()
		digest, err := receiver.fetch(ctx, offset)

		if err == nil && digest != "" {
			return receiver.note(offset, digest)
		}

		if ctx.Err() != nil {
			return context.Cause(ctx)
		}

		var broken *writeError

		if errors.As(err, &broken) {
			return broken.cause
		}

		if final(err) {
			return err
		}

		if err != nil {
			failures++

			receiver.runner.settings.Logger.Debug("A part did not arrive.", "offset", offset, "error", err)
		}

		if failures == tries {
			return fmt.Errorf("%w: %w", errTired, err)
		}

		// A server that is stopping answers at once that nothing has arrived.
		if (err != nil || time.Since(began) < time.Second) && !pause(ctx, delay(max(failures, 1))) {
			return context.Cause(ctx)
		}
	}
}

// writeError is a failure of this machine, which asking for the part again does not solve.
type writeError struct {
	cause error
}

func (failure *writeError) Error() string {
	return failure.cause.Error()
}

// fetch receives one part and returns its digest, or an empty one if the wait ended without the part.
func (receiver *receiver) fetch(ctx context.Context, offset int64) (string, error) {
	watched := watch(ctx)

	defer watched.stop()

	arrival, err := receiver.runner.settings.Plane.Fetch(
		watched.ctx, receiver.transfer.ID, receiver.transfer.Attempt, offset,
	)

	if err != nil || arrival == nil {
		return "", err
	}

	defer arrival.Close()

	size := partSize(receiver.transfer, offset)
	buffer := make([]byte, min(bufferSize, size))
	content := io.LimitReader(arrival, size)
	calculated := sha256.New()

	for position := int64(0); position < size; {
		count, err := io.ReadFull(content, buffer[:min(int64(len(buffer)), size-position)])

		if err != nil {
			return "", fmt.Errorf("receive part: %w", err)
		}

		watched.reset()

		if err := receiver.runner.throttle(watched.ctx, count); err != nil {
			return "", err
		}

		calculated.Write(buffer[:count])

		if _, err := receiver.target.WriteAt(buffer[:count], offset+position); err != nil {
			return "", &writeError{cause: err}
		}

		position += int64(count)
	}

	digest := hex.EncodeToString(calculated.Sum(nil))

	if digest != arrival.Digest {
		return "", errors.New("the part is damaged")
	}

	if err := receiver.target.Sync(); err != nil {
		return "", &writeError{cause: err}
	}

	return digest, nil
}

// note remembers a part that is safely stored.
func (receiver *receiver) note(offset int64, digest string) error {
	receiver.mutex.Lock()

	receiver.record.Pending[offset] = digest
	remaining := receiver.record.missing()

	receiver.mutex.Unlock()
	receiver.runner.reserve(receiver.transfer, remaining)

	if err := receiver.save(); err != nil {
		return err
	}

	receiver.hold.report()

	select {
	case receiver.arrived <- struct{}{}:
	default:
	}

	return nil
}

// absorb adds the stored parts to the digest in order. It reads them back, so that the digest describes the file.
func (receiver *receiver) absorb(ctx context.Context, whole hash.Hash) error {
	buffer := make([]byte, bufferSize)
	record := receiver.record
	failures := 0

	for {
		receiver.mutex.Lock()

		offset := record.Hashed
		expected, exists := record.Pending[offset]

		receiver.mutex.Unlock()

		if offset == receiver.size {
			receiver.mutex.Lock()

			receiver.digest = hex.EncodeToString(whole.Sum(nil))

			receiver.mutex.Unlock()

			return nil
		}

		if !exists {
			select {
			case <-ctx.Done():
				return context.Cause(ctx)
			case <-receiver.arrived:
			}

			continue
		}

		size := partSize(receiver.transfer, offset)
		single := sha256.New()
		section := io.NewSectionReader(receiver.target, offset, size)

		count, err := io.CopyBuffer(io.MultiWriter(whole, single), &interrupted{ctx: ctx, Reader: section}, buffer)

		if err != nil {
			return fmt.Errorf("read received part: %w", err)
		}

		sound := count == size && hex.EncodeToString(single.Sum(nil)) == expected

		receiver.mutex.Lock()

		delete(record.Pending, offset)

		if sound {
			err = record.keep(whole, offset+size)
		} else {
			// The saved state is still that from before this part.
			whole = record.resume()
		}

		// An unusable state begins again with the first byte, and what is no longer covered has to arrive again.
		restart := record.Hashed < offset

		receiver.mutex.Unlock()

		if err != nil {
			return err
		}

		if !sound {
			failures++
		}

		if failures == tries || restart {
			return errors.New("the received content cannot be read back as it was written")
		}

		if err := receiver.save(); err != nil {
			return err
		}

		if !sound {
			receiver.offsets <- offset
		}
	}
}

// interrupted stops a long read when nobody needs it any more.
type interrupted struct {
	io.Reader

	ctx context.Context
}

func (reader *interrupted) Read(buffer []byte) (int, error) {
	if reader.ctx.Err() != nil {
		return 0, context.Cause(reader.ctx)
	}

	return reader.Reader.Read(buffer)
}

func (receiver *receiver) enter(phase protocol.TransferPhase) {
	receiver.mutex.Lock()

	defer receiver.mutex.Unlock()

	receiver.phase = phase
}

// verify waits until the source has declared the same digest. The control plane ends the transfer if it is another one.
func (receiver *receiver) verify() error {
	receiver.enter(protocol.TransferVerifying)

	for {
		err := receiver.hold.renew(receiver.hold.ctx)
		directive, _ := receiver.hold.latest()

		if err == nil && directive.Digest == receiver.digest {
			return nil
		}

		if !pause(receiver.hold.ctx, reportInterval) {
			return context.Cause(receiver.hold.ctx)
		}
	}
}

func (receiver *receiver) place() error {
	for failures := 1; ; failures++ {
		err := receiver.target.Place(receiver.hold.ctx, receiver.permit)

		if !errors.Is(err, ErrBusy) {
			return err
		}

		if !pause(receiver.hold.ctx, delay(failures)) {
			return context.Cause(receiver.hold.ctx)
		}
	}
}

// permit obtains the right to finish, after which nobody can cancel. It first records what is about to happen.
func (receiver *receiver) permit(ctx context.Context) error {
	receiver.mutex.Lock()

	receiver.record.Digest = receiver.digest

	receiver.mutex.Unlock()

	if err := receiver.save(); err != nil {
		return err
	}

	receiver.enter(protocol.TransferPlacing)

	for failures := 1; ; failures++ {
		err := receiver.hold.renew(ctx)
		directive, _ := receiver.hold.latest()

		if err == nil && directive.Placing && receiver.hold.valid() {
			return nil
		}

		if final(err) {
			return err
		}

		if ctx.Err() != nil {
			return context.Cause(ctx)
		}

		// The instance is occupied meanwhile, so a deployment should not wait for a control plane that is away.
		if failures == tries {
			return ErrBusy
		}

		if !pause(ctx, delay(failures)) {
			return context.Cause(ctx)
		}
	}
}

// watched ends a request that stands still.
type watched struct {
	ctx context.Context

	timer *time.Timer

	cancel context.CancelFunc
}

func watch(ctx context.Context) *watched {
	scope, cancel := context.WithCancel(ctx)

	return &watched{ctx: scope, cancel: cancel, timer: time.AfterFunc(stall, cancel)}
}

func (watched *watched) reset() {
	watched.timer.Reset(stall)
}

func (watched *watched) stop() {
	watched.timer.Stop()
	watched.cancel()
}
