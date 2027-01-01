package command

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/client"
	"github.com/vontask/runtime/internal/protocol"
)

const (
	// partsAtOnce matches how many parts a server handles for one transfer by default.
	partsAtOnce = 4

	// stagnation is how long a transfer may make no progress before the command gives up. The transfer stays.
	stagnation = 10 * time.Minute

	// oversight is how long the instance may take to report a part before it is offered again.
	oversight = time.Minute

	codeUnsupported = "transfer_unsupported"
)

// exchange moves the parts of one transfer between this machine and the server.
type exchange struct {
	cli *console

	space uuid.UUID

	mutex sync.Mutex

	transfer record[client.Transfer]

	// held is what an earlier run had moved. Moved counts the bytes of this one, which began at since.
	held  int64
	moved int64
	since time.Time

	// advanced is when something last arrived, and reported when the user was told.
	advanced time.Time
	reported time.Time

	// asking allows one request for the state at a time. It protects paused.
	asking sync.Mutex
	paused bool
}

func (cli *console) exchange(space uuid.UUID, transfer record[client.Transfer]) *exchange {
	now := time.Now()

	return &exchange{cli: cli, space: space, transfer: transfer, since: now, advanced: now, reported: now}
}

func (exchange *exchange) current() client.Transfer {
	exchange.mutex.Lock()

	defer exchange.mutex.Unlock()

	return exchange.transfer.value
}

// adopt replaces what is known of the transfer with a newer answer.
func (exchange *exchange) adopt(answer record[client.Transfer]) {
	exchange.mutex.Lock()

	defer exchange.mutex.Unlock()

	if answer.value.Received > exchange.transfer.value.Received || answer.value.State != exchange.transfer.value.State {
		exchange.advanced = time.Now()
	}

	exchange.transfer = answer
}

// refresh reads the transfer and fails when it has ended without success.
func (exchange *exchange) refresh(ctx context.Context) (client.Transfer, error) {
	exchange.asking.Lock()

	defer exchange.asking.Unlock()

	id := exchange.current().ID
	answer, err := fetch[client.Transfer](exchange.cli.api.GetTransfer(ctx, exchange.space, id))

	if err != nil {
		return client.Transfer{}, err
	}

	exchange.adopt(answer)

	paused := answer.value.State == client.TransferStatePaused

	if paused && !exchange.paused {
		exchange.cli.note("The transfer is paused. Continue it with: runtime transfer resume %s", id)
	}

	exchange.paused = paused

	return answer.value, unsuccessful(answer.value)
}

func unsuccessful(transfer client.Transfer) error {
	switch transfer.State {
	case client.TransferStateFailed, client.TransferStateCancelled, client.TransferStateExpired:
		code := first(optional(transfer.Code), string(transfer.State))

		return &failure{Code: code, Message: fmt.Sprintf("The transfer has ended: %s.", code), exit: exitFailed}
	default:
		return nil
	}
}

// count reports progress now and then.
func (exchange *exchange) count(size int) {
	exchange.mutex.Lock()

	defer exchange.mutex.Unlock()

	now := time.Now()

	exchange.moved += int64(size)
	exchange.advanced = now

	if now.Sub(exchange.reported) < progressInterval {
		return
	}

	exchange.reported = now

	speed := float64(exchange.moved) / now.Sub(exchange.since).Seconds() / (1 << 20)
	total := ""

	if exchange.transfer.value.Size != nil {
		total = fmt.Sprintf(" of %d", *exchange.transfer.value.Size>>20)
	}

	exchange.cli.note("Moved %d%s MiB at %.1f MiB/s.", (exchange.held+exchange.moved)>>20, total, speed)
}

// stagnant reports whether nothing has moved for so long that waiting is no use.
func (exchange *exchange) stagnant() bool {
	exchange.mutex.Lock()

	defer exchange.mutex.Unlock()

	if exchange.transfer.value.State == client.TransferStatePaused {
		exchange.advanced = time.Now()
	}

	return time.Since(exchange.advanced) > stagnation
}

// persist repeats a request for as long as the transfer lives and something still moves.
func (exchange *exchange) persist(ctx context.Context, request func() error) error {
	for failures := 0; ; failures++ {
		err := request()

		if err == nil || !exchange.repairable(err) {
			return err
		}

		if failure := pause(ctx, exchange.cli.streams.Interval<<min(failures, 4)); failure != nil {
			return failure
		}

		if _, failure := exchange.refresh(ctx); failure != nil && !exchange.repairable(failure) {
			return failure
		}

		if exchange.stagnant() {
			return err
		}
	}
}

func (exchange *exchange) repairable(err error) bool {
	var fault *failure

	if !errors.As(err, &fault) {
		return !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded)
	}

	switch fault.Code {
	case "transfer_busy", "transfer_incomplete", "transfer_paused", "part_mismatch", "part_unwanted":
		return true
	default:
		return isRepairable(err)
	}
}

// spread moves parts side by side until next has none left or one fails for good.
func (exchange *exchange) spread(
	ctx context.Context,
	workers int,
	next func() (int64, bool),
	move func(ctx context.Context, offset int64) error,
) error {
	ctx, cancel := context.WithCancelCause(ctx)

	defer cancel(nil)

	var working sync.WaitGroup

	for range workers {
		working.Go(func() {
			for ctx.Err() == nil {
				offset, more := next()

				if !more {
					return
				}

				if err := exchange.persist(ctx, func() error { return move(ctx, offset) }); err != nil {
					cancel(err)
				}
			}
		})
	}

	working.Wait()

	return context.Cause(ctx)
}

// until asks for the state of the transfer until a condition holds.
func (exchange *exchange) until(ctx context.Context, done func(transfer client.Transfer) bool) (client.Transfer, error) {
	for failures := 0; ; failures++ {
		transfer, err := exchange.refresh(ctx)

		if err != nil && !exchange.repairable(err) {
			return transfer, err
		}

		if err == nil && done(transfer) {
			return transfer, nil
		}

		if exchange.stagnant() {
			return transfer, errors.Join(err, errors.New("the transfer makes no progress, but it can be continued later"))
		}

		if err := pause(ctx, exchange.cli.streams.Interval<<min(failures, 2)); err != nil {
			return transfer, err
		}
	}
}

// complete declares the digest of the whole content.
func (exchange *exchange) complete(ctx context.Context, digest string) error {
	id := exchange.current().ID

	return exchange.persist(ctx, func() error {
		answer, err := fetch[client.Transfer](
			exchange.cli.api.CompleteTransfer(ctx, exchange.space, id, client.TransferComplete{Digest: &digest}),
		)

		if err == nil {
			exchange.adopt(answer)
		}

		return err
	})
}

// upload sends every part that the instance does not have, and returns when the file is in place.
func (exchange *exchange) upload(ctx context.Context, source io.ReaderAt) error {
	for resumed := false; ; resumed = true {
		transfer, err := exchange.until(ctx, func(transfer client.Transfer) bool { return transfer.PartSize != nil })

		if err != nil || transfer.State == client.TransferStateSucceeded {
			return err
		}

		missing, err := exchange.missing(ctx)

		if err != nil {
			return err
		}

		if !resumed {
			for _, offset := range missing {
				exchange.held -= min(*transfer.PartSize, *transfer.Size-offset)
			}

			if exchange.held += *transfer.Size; exchange.held > 0 {
				exchange.cli.note("Continuing after %d MiB.", exchange.held>>20)
			}
		}

		if err := exchange.send(ctx, source, missing); err != nil {
			return err
		}

		sent := time.Now()

		// The instance may find that it has to receive a part again, for example after its disk damaged one.
		transfer, err = exchange.until(ctx, func(transfer client.Transfer) bool {
			return transfer.State == client.TransferStateSucceeded ||
				(transfer.Received < *transfer.Size && time.Since(sent) > oversight)
		})

		if err != nil || transfer.State == client.TransferStateSucceeded {
			return err
		}
	}
}

// missing returns the offsets of the parts that the instance does not have.
func (exchange *exchange) missing(ctx context.Context) ([]int64, error) {
	var answer record[client.TransferParts]

	id := exchange.current().ID

	err := exchange.persist(ctx, func() error {
		var err error

		answer, err = fetch[client.TransferParts](exchange.cli.api.ListTransferParts(ctx, exchange.space, id))

		return err
	})

	if err != nil {
		return nil, err
	}

	transfer := exchange.current()
	runs := answer.value.Received

	var offsets []int64

	for offset := int64(0); offset < *transfer.Size; offset += *transfer.PartSize {
		for len(runs) > 0 && runs[0].Offset+runs[0].Size <= offset {
			runs = runs[1:]
		}

		if len(runs) == 0 || runs[0].Offset > offset {
			offsets = append(offsets, offset)
		}
	}

	return offsets, nil
}

// send offers the parts in order. The instance waits for a few of them at a time, lowest first, and loses those that it
// had not stored when it restarted. A part that it does not want therefore makes way for the first ones it lacks now.
// Otherwise every worker could hold a later part while the instance waits for an earlier one.
func (exchange *exchange) send(ctx context.Context, source io.ReaderAt, offsets []int64) error {
	transfer := exchange.current()
	flying := make(map[int64]bool, partsAtOnce)

	var mutex sync.Mutex

	next := func() (int64, bool) {
		mutex.Lock()

		defer mutex.Unlock()

		if len(offsets) == 0 {
			return 0, false
		}

		offset := offsets[0]
		offsets = offsets[1:]
		flying[offset] = true

		return offset, true
	}

	yield := func(ctx context.Context, offset int64) error {
		if err := pause(ctx, exchange.cli.streams.Interval); err != nil {
			return err
		}

		missing, err := exchange.missing(ctx)

		if err != nil {
			return err
		}

		mutex.Lock()

		defer mutex.Unlock()

		delete(flying, offset)

		offsets = slices.DeleteFunc(missing, func(offset int64) bool { return flying[offset] })

		return nil
	}

	return exchange.spread(ctx, partsAtOnce, next, func(ctx context.Context, offset int64) error {
		content := make([]byte, min(*transfer.PartSize, *transfer.Size-offset))

		if count, err := source.ReadAt(content, offset); count < len(content) {
			return usage("Could not read the input: " + errors.Join(err, io.ErrUnexpectedEOF).Error())
		}

		digest := sha256.Sum256(content)

		params := &client.WriteTransferParams{
			Offset: offset, ContentDigest: protocol.FormatDigest(hex.EncodeToString(digest[:])),
		}

		answer, err := fetch[client.Transfer](exchange.cli.api.WriteTransferWithBody(
			ctx, exchange.space, transfer.ID, params, "application/octet-stream", bytes.NewReader(content),
		))

		var fault *failure

		if errors.As(err, &fault) && fault.Code == "part_unwanted" && !exchange.stagnant() {
			return yield(ctx, offset)
		}

		if err != nil {
			return err
		}

		exchange.adopt(answer)
		exchange.count(len(content))

		mutex.Lock()

		defer mutex.Unlock()

		delete(flying, offset)

		return nil
	})
}

// sink takes the parts of a download, of which several may arrive at once.
type sink interface {
	// next returns the offset of a part that is missing, or false when nothing is left to ask for.
	next(size *int64, part int64) (int64, bool)

	take(offset int64, content []byte) error

	// digest returns the digest of the whole content.
	digest() (string, error)
}

// download receives every part that the sink lacks, and has the server compare the digest of the whole.
func (exchange *exchange) download(ctx context.Context, target sink, workers int) error {
	transfer, err := exchange.until(ctx, func(transfer client.Transfer) bool { return transfer.PartSize != nil })

	if err != nil || transfer.State == client.TransferStateSucceeded {
		return err
	}

	var mutex sync.Mutex

	// An archive has no size until it is complete.
	size := transfer.Size
	part := *transfer.PartSize

	learn := func(found int64) {
		mutex.Lock()

		defer mutex.Unlock()

		size = &found
	}

	next := func() (int64, bool) {
		mutex.Lock()

		defer mutex.Unlock()

		return target.next(size, part)
	}

	err = exchange.spread(ctx, workers, next, func(ctx context.Context, offset int64) error {
		content, total, err := exchange.receive(ctx, offset, part)

		if total >= 0 {
			learn(total)
		}

		if err != nil || content == nil {
			return err
		}

		if err := target.take(offset, content); err != nil {
			return usage("Could not write the file: " + err.Error())
		}

		exchange.count(len(content))

		return nil
	})

	if err != nil {
		return err
	}

	digest, err := target.digest()

	if err != nil {
		return usage("Could not read the file: " + err.Error())
	}

	return exchange.complete(ctx, digest)
}

// receive fetches one part and the size of the whole, or -1 while nobody knows it. It returns no content for a part
// after the end.
func (exchange *exchange) receive(ctx context.Context, offset int64, part int64) ([]byte, int64, error) {
	id := exchange.current().ID
	wanted := fmt.Sprintf("bytes=%d-%d", offset, offset+part-1)
	response, err := exchange.cli.api.ReadTransfer(ctx, exchange.space, id, &client.ReadTransferParams{Range: &wanted})

	if err != nil {
		return nil, -1, err
	}

	total := int64(-1)
	_, last, _ := strings.Cut(response.Header.Get("Content-Range"), "/")

	if size, err := strconv.ParseInt(last, 10, 64); err == nil {
		total = size
	}

	if response.StatusCode == http.StatusRequestedRangeNotSatisfiable && total >= 0 && offset >= total {
		return nil, total, response.Body.Close()
	}

	if response.StatusCode != http.StatusPartialContent {
		return nil, -1, discard(response, nil)
	}

	defer response.Body.Close()

	if response.ContentLength < 0 || response.ContentLength > part {
		return nil, total, &failure{
			Code: "unexpected_response", Message: "The server sent a part of the wrong size.", exit: exitUnavailable,
		}
	}

	content := make([]byte, response.ContentLength)

	if _, err := io.ReadFull(response.Body, content); err != nil {
		return nil, total, fmt.Errorf("download the file: %w", err)
	}

	digest := sha256.Sum256(content)
	expected, err := protocol.ParseDigest(response.Header.Get(protocol.HeaderDigest))

	if err != nil || expected != hex.EncodeToString(digest[:]) {
		return nil, total, &failure{
			Code: "part_mismatch", Message: "A part was damaged on its way.", exit: exitUnavailable,
		}
	}

	return content, total, nil
}

// stream writes the content in order, so only one part may be asked for at a time.
type stream struct {
	target io.Writer

	position int64

	whole hash.Hash
}

func (stream *stream) next(size *int64, _ int64) (int64, bool) {
	return stream.position, size == nil || stream.position < *size
}

func (stream *stream) take(_ int64, content []byte) error {
	stream.position += int64(len(content))

	_, _ = stream.whole.Write(content)
	_, err := stream.target.Write(content)

	return err
}

func (stream *stream) digest() (string, error) {
	return hex.EncodeToString(stream.whole.Sum(nil)), nil
}
