package transfer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"slices"
	"sync"

	"github.com/vontask/runtime/internal/protocol"
)

// stride is how much a source hashes between two saved states.
const stride = 128 << 20

// sender delivers the parts of a source that the receiver asks for.
type sender struct {
	runner *Runner

	transfer protocol.Transfer

	source Source

	hold *hold

	size int64

	mutex sync.Mutex

	digest string

	// furthest is the end of the last part that was sent.
	furthest int64

	sending []int64

	failures int

	// moved is closed and replaced when a part has been sent.
	moved chan struct{}
}

func (runner *Runner) send(ctx context.Context, ends Ends, transfer protocol.Transfer) error {
	source, err := ends.Source(ctx, transfer)

	if err != nil {
		return err
	}

	defer source.Close()

	record := runner.journal.load(transfer)

	if stamp := source.Stamp(); stamp == "" || record.Stamp != stamp {
		record.Hashed, record.State, record.Stamp = 0, nil, stamp
	}

	if err := runner.journal.save(record); err != nil {
		return err
	}

	sender := &sender{
		runner: runner, transfer: transfer, source: source, size: source.Size(), moved: make(chan struct{}),
	}

	sender.hold = keep(ctx, runner.settings.Plane, transfer, sender.describe)

	defer sender.hold.release()

	partSize, err := sender.measure()

	if err != nil {
		return sender.hold.reason(err)
	}

	sender.transfer.Size, sender.transfer.PartSize = &sender.size, partSize

	var working sync.WaitGroup

	defer working.Wait()

	working.Go(sender.observe)
	working.Go(func() {
		if err := sender.calculate(record); err != nil {
			sender.hold.cancel(err)
		}
	})

	err = sender.deliver(&working)

	sender.hold.cancel(err)

	return sender.hold.reason(err)
}

func (sender *sender) describe() protocol.TransferRenewal {
	sender.mutex.Lock()

	defer sender.mutex.Unlock()

	return protocol.TransferRenewal{Phase: protocol.TransferMoving, Size: &sender.size, Digest: sender.digest}
}

// measure reports the size, and returns how large the parts are.
func (sender *sender) measure() (int64, error) {
	for {
		directive, news := sender.hold.latest()

		if directive.Size != nil && directive.PartSize > 0 {
			return directive.PartSize, nil
		}

		select {
		case <-sender.hold.ctx.Done():
			return 0, context.Cause(sender.hold.ctx)
		case <-news:
		}
	}
}

// observe ends the work once the receiver has everything it needs from this end.
func (sender *sender) observe() {
	for {
		directive, news := sender.hold.latest()

		if directive.Digest != "" && directive.Received == sender.size {
			sender.hold.cancel(errReleased)

			return
		}

		select {
		case <-sender.hold.ctx.Done():
			return
		case <-news:
		}
	}
}

// calculate finds the digest of the whole content. It stays close to the parts that are sent, whose content the
// machine still has in memory.
func (sender *sender) calculate(record *record) error {
	ctx := sender.hold.ctx
	whole := record.resume()
	window := int64(sender.transfer.Parts) * sender.transfer.PartSize * 2
	buffer := make([]byte, bufferSize)
	saved := record.Hashed

	for position := record.Hashed; position < sender.size; {
		if err := sender.await(position - window); err != nil {
			return err
		}

		count := min(bufferSize, sender.size-position)
		section := io.NewSectionReader(sender.source, position, count)

		if copied, err := io.CopyBuffer(whole, &interrupted{ctx: ctx, Reader: section}, buffer); err != nil {
			return fmt.Errorf("read source: %w", err)
		} else if copied < count {
			return shortened()
		}

		position += count

		if position-saved < stride && position < sender.size {
			continue
		}

		if err := sender.preserve(record, whole, position); err != nil {
			return err
		}

		saved = position
	}

	if err := sender.source.Check(); err != nil {
		return err
	}

	sender.mutex.Lock()

	sender.digest = hex.EncodeToString(whole.Sum(nil))

	sender.mutex.Unlock()

	// The receiver may be waiting for nothing else. If this fails, the next renewal repeats it.
	_ = sender.hold.renew(ctx)

	return nil
}

func (sender *sender) preserve(record *record, whole hash.Hash, position int64) error {
	// A state must never cover content that has changed since.
	if err := sender.source.Check(); err != nil {
		return err
	}

	if err := record.keep(whole, position); err != nil {
		return err
	}

	return sender.runner.journal.save(record)
}

// await returns when parts up to a position have been sent or were received earlier.
func (sender *sender) await(position int64) error {
	for {
		sender.mutex.Lock()

		furthest, moved := sender.furthest, sender.moved

		sender.mutex.Unlock()

		directive, news := sender.hold.latest()

		if position <= max(furthest, directive.Received) {
			return nil
		}

		select {
		case <-sender.hold.ctx.Done():
			return context.Cause(sender.hold.ctx)
		case <-moved:
		case <-news:
		}
	}
}

// deliver asks which parts are wanted and sends them side by side, until the claim ends.
func (sender *sender) deliver(working *sync.WaitGroup) error {
	ctx := sender.hold.ctx
	places := make(chan struct{}, sender.transfer.Parts)
	failures := 0

	for {
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case places <- struct{}{}:
			<-places
		}

		sender.mutex.Lock()

		wanted := protocol.TransferWanted{
			Attempt: sender.transfer.Attempt, WaitSeconds: 25, Sending: slices.Clone(sender.sending),
		}

		sender.mutex.Unlock()

		offsets, err := sender.runner.settings.Plane.Wanted(ctx, sender.transfer.ID, wanted)

		if final(err) {
			return err
		}

		if err != nil {
			failures++

			if !pause(ctx, delay(failures)) {
				return context.Cause(ctx)
			}

			continue
		}

		failures = 0

		for _, offset := range offsets {
			if offset < 0 || offset >= sender.size || offset%sender.transfer.PartSize != 0 {
				return fmt.Errorf("a part at %d does not exist", offset)
			}

			select {
			case <-ctx.Done():
				return context.Cause(ctx)
			case places <- struct{}{}:
			}

			sender.mutex.Lock()

			sender.sending = append(sender.sending, offset)

			sender.mutex.Unlock()
			working.Go(func() {
				defer func() { <-places }()

				err := sender.dispatch(ctx, offset)

				sender.settle(ctx, offset, err)
			})
		}
	}
}

// dispatch sends one part. The content is checked afterwards, so that nobody keeps a part of two versions.
func (sender *sender) dispatch(ctx context.Context, offset int64) error {
	size := partSize(sender.transfer, offset)
	section := io.NewSectionReader(sender.source, offset, size)
	calculated := sha256.New()

	count, err := io.CopyBuffer(calculated, &interrupted{ctx: ctx, Reader: section}, make([]byte, bufferSize))

	if err != nil {
		return &writeError{cause: fmt.Errorf("read source: %w", err)}
	}

	if count < size {
		return shortened()
	}

	watched := watch(ctx)

	defer watched.stop()

	content := &paced{watched: watched, runner: sender.runner, content: io.NewSectionReader(sender.source, offset, size)}
	part := Part{Offset: offset, Size: size, Digest: hex.EncodeToString(calculated.Sum(nil))}
	err = sender.runner.settings.Plane.Send(watched.ctx, sender.transfer.ID, sender.transfer.Attempt, part, content)

	if changed := sender.source.Check(); changed != nil {
		return changed
	}

	return err
}

// settle decides what the end of one part means for the others.
func (sender *sender) settle(ctx context.Context, offset int64, err error) {
	var fault *Fault
	var broken *writeError

	unwanted := refused(err, codeUnwanted)

	// The receiver asks for the part again if it still needs it.
	if err != nil && ctx.Err() == nil {
		pause(ctx, delay(1))
	}

	sender.mutex.Lock()

	sender.sending = slices.DeleteFunc(sender.sending, func(other int64) bool { return other == offset })

	switch {
	case err == nil:
		sender.failures = 0
		sender.furthest = max(sender.furthest, offset+partSize(sender.transfer, offset))

		close(sender.moved)

		sender.moved = make(chan struct{})
	case !unwanted && ctx.Err() == nil:
		sender.failures++
	}

	tired := sender.failures >= tries*sender.transfer.Parts

	sender.mutex.Unlock()

	switch {
	case err == nil:
		sender.hold.report()
	case errors.As(err, &broken):
		sender.hold.cancel(broken.cause)
	case errors.As(err, &fault), final(err):
		sender.hold.cancel(err)
	case tired:
		sender.hold.cancel(fmt.Errorf("%w: %w", errTired, err))
	case !unwanted:
		sender.runner.settings.Logger.Debug("A part was not delivered.", "offset", offset, "error", err)
	}
}

func shortened() error {
	return &Fault{Code: CodeChanged, Cause: errors.New("the source became shorter while it was being read")}
}

// paced reads no faster than the limit of the agent allows.
type paced struct {
	watched *watched

	runner *Runner

	content io.Reader
}

func (paced *paced) Read(buffer []byte) (int, error) {
	count, err := paced.content.Read(buffer[:min(len(buffer), bufferSize)])

	if count > 0 {
		paced.watched.reset()

		if err := paced.runner.throttle(paced.watched.ctx, count); err != nil {
			return 0, err
		}
	}

	return count, err
}
