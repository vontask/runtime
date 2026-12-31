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

	mutex sync.Mutex

	// size is absent until the source is open, and until a growing one is complete.
	size *int64

	digest string

	bound int64

	rendered bool

	// furthest is the end of the last part that was sent.
	furthest int64

	sending []int64

	failures int

	// moved is closed and replaced when a part has been sent.
	moved chan struct{}
}

func (runner *Runner) send(ctx context.Context, ends Ends, transfer protocol.Transfer) error {
	// A source may keep a copy of its content, which has to be found again after a restart.
	record := runner.journal.load(transfer)

	if err := runner.journal.save(record); err != nil {
		return err
	}

	sender := &sender{runner: runner, transfer: transfer, moved: make(chan struct{})}
	sender.hold = keep(ctx, runner.settings.Plane, transfer, sender.describe)

	defer sender.hold.release()

	// Copying a file or looking at a whole folder can take longer than a claim lasts.
	source, err := ends.Source(sender.hold.ctx, transfer)

	if err != nil {
		return sender.hold.reason(err)
	}

	defer source.Close()

	if stamp := source.Stamp(); stamp == "" || record.Stamp != stamp {
		record.Hashed, record.State, record.Stamp = 0, nil, stamp
	}

	if err := runner.journal.save(record); err != nil {
		return err
	}

	growing := sender.open(source)

	// If this fails, the next renewal repeats it.
	_ = sender.hold.renew(sender.hold.ctx)

	partSize, err := sender.measure()

	if err != nil {
		return sender.hold.reason(err)
	}

	sender.transfer.Size, sender.transfer.PartSize = sender.size, partSize

	var working sync.WaitGroup

	defer working.Wait()

	working.Go(sender.observe)
	working.Go(func() {
		var err error

		if growing != nil {
			err = sender.grow(growing)
		} else {
			err = sender.calculate(record)
		}

		if err != nil {
			sender.hold.cancel(err)
		}
	})

	if growing != nil {
		working.Go(func() { sender.shed(growing) })
	}

	err = sender.deliver(&working)

	sender.hold.cancel(err)

	return sender.hold.reason(err)
}

// open notes what the source says of itself, and returns it once more if it is still growing.
func (sender *sender) open(source Source) Growing {
	sender.mutex.Lock()

	defer sender.mutex.Unlock()

	sender.source = source

	if discreet, able := source.(Discreet); able {
		sender.rendered = discreet.Rendered()
	}

	growing, able := source.(Growing)

	if !able {
		sender.size = new(source.Size())

		return nil
	}

	sender.bound = growing.Bound()

	if size, digest, complete := growing.Result(); complete {
		sender.size, sender.digest = &size, digest
	}

	return growing
}

func (sender *sender) describe() protocol.TransferRenewal {
	sender.mutex.Lock()

	defer sender.mutex.Unlock()

	return protocol.TransferRenewal{
		Phase: protocol.TransferMoving, Size: sender.size, Digest: sender.digest, Bound: sender.bound,
		Rendered: sender.rendered,
	}
}

func (sender *sender) extent() *int64 {
	sender.mutex.Lock()

	defer sender.mutex.Unlock()

	return sender.size
}

// grow creates the content while it is sent, and reports what has become of it.
func (sender *sender) grow(growing Growing) error {
	if err := growing.Fill(sender.hold.ctx, int64(sender.transfer.Parts)*sender.transfer.PartSize); err != nil {
		return err
	}

	size, digest, _ := growing.Result()

	sender.mutex.Lock()

	sender.size, sender.digest = &size, digest

	if discreet, able := growing.(Discreet); able {
		sender.rendered = discreet.Rendered()
	}

	sender.mutex.Unlock()

	_ = sender.hold.renew(sender.hold.ctx)

	return nil
}

// shed deletes what the receiver will not ask for again.
func (sender *sender) shed(growing Growing) {
	passed := int64(0)

	for {
		directive, news := sender.hold.latest()

		if directive.Passed > passed {
			passed = directive.Passed

			if err := growing.Release(passed); err != nil {
				sender.runner.settings.Logger.Warn("Content that was sent cannot be deleted yet.", "error", err)
			}
		}

		select {
		case <-sender.hold.ctx.Done():
			return
		case <-news:
		}
	}
}

// measure waits until the control plane has decided how large the parts are.
func (sender *sender) measure() (int64, error) {
	for {
		directive, news := sender.hold.latest()

		if directive.PartSize > 0 && (directive.Size != nil || sender.bound > 0) {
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

		size := sender.extent()

		if directive.Digest != "" && size != nil && directive.Received == *size && !directive.Wanted {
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
	size := *sender.transfer.Size

	for position := record.Hashed; position < size; {
		if err := sender.await(position - window); err != nil {
			return err
		}

		count := min(bufferSize, size-position)
		section := io.NewSectionReader(sender.source, position, count)

		if copied, err := io.CopyBuffer(whole, &interrupted{ctx: ctx, Reader: section}, buffer); err != nil {
			return fmt.Errorf("read source: %w", err)
		} else if copied < count {
			return shortened()
		}

		position += count

		if position-saved < stride && position < size {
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
			size := sender.transfer.Size

			if offset < 0 || (size != nil && offset >= *size) || offset%sender.transfer.PartSize != 0 {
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

// gather waits until a part exists, and returns its size.
func (sender *sender) gather(ctx context.Context, offset int64) (int64, error) {
	growing, able := sender.source.(Growing)

	if !able {
		return partSize(sender.transfer, offset), nil
	}

	size, err := growing.Await(ctx, offset, sender.transfer.PartSize)

	if err != nil || size == sender.transfer.PartSize {
		return size, err
	}

	// The control plane accepts a shorter part only as the last one, and so has to know the size first.
	for {
		directive, news := sender.hold.latest()

		if directive.Size != nil {
			break
		}

		select {
		case <-ctx.Done():
			return 0, context.Cause(ctx)
		case <-news:
		}
	}

	if size == 0 {
		return 0, &Refusal{Code: codeUnwanted, Cause: errors.New("the content ends before this part")}
	}

	return size, nil
}

// dispatch sends one part. The content is checked afterwards, so that nobody keeps a part of two versions.
func (sender *sender) dispatch(ctx context.Context, offset int64) error {
	size, err := sender.gather(ctx, offset)

	if err != nil {
		return err
	}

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

	content := &paced{
		watched: watched, runner: sender.runner, content: io.NewSectionReader(sender.source, offset, size), remaining: size,
	}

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
		sender.furthest = max(sender.furthest, offset+sender.transfer.PartSize)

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

// paced reads no faster than the limit of the agent allows, and fails if the content ends early.
type paced struct {
	watched *watched

	runner *Runner

	content io.Reader

	remaining int64
}

func (paced *paced) Read(buffer []byte) (int, error) {
	count, err := paced.content.Read(buffer[:min(len(buffer), bufferSize)])

	if count > 0 {
		paced.watched.reset()

		if err := paced.runner.throttle(paced.watched.ctx, count); err != nil {
			return 0, err
		}
	}

	paced.remaining -= int64(count)

	// The file can be longer again a moment later. The HTTP client then takes what follows for the missing bytes without
	// sending them, and the receiver waits for them until the request is given up.
	if errors.Is(err, io.EOF) && paced.remaining > 0 {
		return count, shortened()
	}

	return count, err
}
