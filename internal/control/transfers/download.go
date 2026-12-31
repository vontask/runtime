package transfers

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
)

const (
	// noteInterval separates records of how much a client has received.
	noteInterval = 2 * time.Second

	// renewInterval keeps a request for a part from looking abandoned.
	renewInterval = 10 * time.Second

	// absence is how long a response that has begun waits for a source that went away.
	absence = 10 * time.Minute

	// lead is how long before the end of a part the next one is asked for.
	lead = 5 * time.Second
)

// span is the part of the content that a request asks for. A negative end stands for the end of the content.
type span struct {
	start int64

	end int64

	// partial means that the answer is a range.
	partial bool
}

// ReadTransfer sends the content of a download to its author.
func (handler *Handler) ReadTransfer(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.TransferPath,
	params generated.ReadTransferParams,
) {
	if err := handler.serveContent(w, r, workspace, id, params); err != nil {
		httpapi.Fail(w, r, err)
	}
}

func (handler *Handler) serveContent(
	w http.ResponseWriter,
	r *http.Request,
	workspace uuid.UUID,
	id uuid.UUID,
	params generated.ReadTransferParams,
) error {
	control := http.NewResponseController(w)

	// The server watches the connection from here on, and a deadline would look like a client that has left.
	_ = control.SetReadDeadline(time.Time{})
	_ = control.SetWriteDeadline(time.Time{})

	found, err := handler.possess(r.Context(), workspace, id)

	if err != nil {
		return err
	}

	if err := handler.confirm(r.Context(), found); err != nil {
		return err
	}

	if found.Target.Kind != KindClient {
		return fault.Conflict("transfer_unsupported", "This transfer does not send its content to a client.")
	}

	if err := handler.attend(r.Context(), found); err != nil {
		return err
	}

	ctx, stop := handler.keep(r.Context(), claimHold{
		interval: protocol.RenewInterval, renew: func(ctx context.Context) error { return handler.attend(ctx, found) },
	})

	defer stop()

	if found, err = handler.measure(ctx, found); err != nil {
		return err
	}

	if condition := value(params.IfRange); condition != "" && condition != found.tag() {
		params.Range = nil
	}

	asked, err := found.interpret(value(params.Range))

	if err != nil {
		w.Header().Set("Content-Range", "bytes */"+strconv.FormatInt(value(found.Size), 10))

		return err
	}

	delivery := &delivery{
		handler: handler, w: w, control: control, transfer: found, span: asked, position: asked.start, noted: asked.start,
		watch: time.Now(),
	}

	defer delivery.leave(ctx)

	err = delivery.run(ctx)

	// The status is sent, so cutting the connection is the only way to show that content is missing.
	if err != nil && delivery.begun {
		delivery.leave(ctx)

		panic(http.ErrAbortHandler)
	}

	return err
}

// tag identifies the content, which stays the same for as long as the transfer exists.
func (transfer *Transfer) tag() string {
	return `"` + transfer.ID.String() + `"`
}

// measure waits until the source has described the content.
func (handler *Handler) measure(ctx context.Context, found *Transfer) (*Transfer, error) {
	signal, leave := handler.signals.join(found.ID)

	defer leave()

	deadline := time.Now().Add(holdLimit)

	for {
		current, err := find(ctx, handler.pool, found.Workspace, found.ID, false)

		if err == nil {
			err = ended(current)
		}

		if err != nil || current.PartSize != nil {
			return current, err
		}

		again, err := handler.wait(ctx, signal, deadline)

		if err != nil {
			return nil, err
		}

		if !again {
			return nil, unready()
		}
	}
}

func unready() error {
	refused := fault.Unavailable("transfer_waiting", "The instance has not sent this content yet. Try again.", nil)
	refused.Wait = time.Second

	return refused
}

// interpret reads a Range header. As the protocol demands, one that it cannot read counts as absent.
func (transfer *Transfer) interpret(header string) (span, error) {
	whole := span{end: -1}

	if transfer.Size != nil {
		whole.end = *transfer.Size
	}

	unit, set, _ := strings.Cut(header, "=")
	first, last, found := strings.Cut(strings.TrimSpace(set), "-")
	start, startError := strconv.ParseInt(first, 10, 64)
	end, endError := strconv.ParseInt(last, 10, 64)

	asked := span{start: start, end: min(end, math.MaxInt64-1) + 1, partial: true}

	switch {
	case unit != "bytes" || !found || strings.Contains(set, ","):
		asked = whole
	case first == "" && endError == nil && transfer.Size != nil:
		asked = span{start: max(*transfer.Size-end, 0), end: *transfer.Size, partial: true}

		if end == 0 {
			return span{}, unsatisfiable()
		}
	case startError != nil || start < 0 || (last != "" && (endError != nil || end < start)):
		asked = whole
	case last == "":
		asked.end = whole.end
	}

	if transfer.Size != nil {
		asked.end = min(asked.end, *transfer.Size)
	}

	if asked.partial && transfer.Size != nil && asked.start >= *transfer.Size {
		return span{}, unsatisfiable()
	}

	if asked.partial && asked.end < 0 {
		// Nobody can name the last byte of such an answer, and a browser would take a shorter one for all of it.
		return span{}, fault.New(
			http.StatusRequestedRangeNotSatisfiable, "transfer_growing",
			"The size of this archive is not known yet, so a range must name its end.",
		)
	}

	if asked.start < transfer.passed() {
		return span{}, fault.Conflict(
			"transfer_passed", "The instance no longer keeps this part of the archive. Start a new download.",
		).Detailed(map[string]any{"passed": transfer.passed()})
	}

	return asked, nil
}

func unsatisfiable() error {
	return fault.New(
		http.StatusRequestedRangeNotSatisfiable, "range_invalid", "The content ends before the requested range.",
	)
}

// delivery answers one request for content with the parts that the source sends.
type delivery struct {
	handler *Handler

	w http.ResponseWriter

	control *http.ResponseController

	transfer *Transfer

	span span

	// position is the offset of the next byte for the client.
	position int64

	// noted is the position that the record knows of, and watch is when it did.
	noted int64

	watch time.Time

	// begun means that the status has been sent, and single that it promised exactly one part.
	begun bool

	single bool

	// next waits for the part after the present one.
	next *desk
}

func (delivery *delivery) leave(ctx context.Context) {
	if delivery.next != nil {
		delivery.handler.dismiss(ctx, delivery.next)

		delivery.next = nil
	}
}

func (delivery *delivery) run(ctx context.Context) error {
	for delivery.position != delivery.span.end {
		done, err := delivery.advance(ctx)

		if err != nil {
			// What the client has received counts, whatever became of the rest.
			if refused := delivery.note(ctx); refused != nil && !delivery.begun {
				return refused
			}

			return err
		}

		if done {
			break
		}
	}

	if !delivery.begun {
		if err := delivery.begin(ctx, nil); err != nil {
			return err
		}
	}

	if err := delivery.control.Flush(); err != nil {
		return err
	}

	return delivery.note(ctx)
}

// advance sends what the client needs of one part. It returns true when the content has turned out to end before it.
func (delivery *delivery) advance(ctx context.Context) (bool, error) {
	size := *delivery.transfer.PartSize
	offset := delivery.position / size * size

	if delivery.next != nil && delivery.next.offset != offset {
		delivery.leave(ctx)
	}

	if delivery.next == nil {
		if err := delivery.ask(ctx, offset); err != nil {
			return false, err
		}
	}

	parcel, err := delivery.await(ctx, delivery.next)

	if err != nil || parcel == nil {
		return parcel == nil, err
	}

	// The sender's request ends with the desk, so the desk stays until all of the part has been read.
	present := delivery.next
	delivery.next = nil

	defer delivery.handler.dismiss(ctx, present)

	err = delivery.pass(ctx, parcel, offset)

	if errors.Is(err, errClientLeft) {
		parcel.result <- unwanted()

		return false, err
	}

	parcel.result <- err

	// A connection to the sender that breaks is no reason to break the one to the client.
	if err != nil && delivery.repairable(ctx, err) {
		return false, nil
	}

	return false, err
}

// ask confirms that the client may still have the content, and asks the source for a part.
func (delivery *delivery) ask(ctx context.Context, offset int64) error {
	if err := delivery.handler.confirm(ctx, delivery.transfer); err != nil {
		return err
	}

	next, err := delivery.handler.summon(ctx, delivery.transfer, offset)

	delivery.next = next

	return err
}

// await returns the part that a desk waits for, or nil when the content ends before it.
func (delivery *delivery) await(ctx context.Context, waiting *desk) (*parcel, error) {
	handler := delivery.handler
	signal, leave := handler.signals.join(waiting.transfer)

	defer leave()

	patience := holdLimit

	if delivery.begun {
		patience = absence
	}

	limit := time.NewTimer(patience)

	defer limit.Stop()

	ticker := time.NewTicker(renewInterval)

	defer ticker.Stop()

	for {
		current, err := find(ctx, handler.pool, delivery.transfer.Workspace, waiting.transfer, false)

		if err == nil {
			err = ended(current)
		}

		if err != nil {
			return nil, err
		}

		delivery.transfer = current

		if size := delivery.transfer.Size; size != nil && waiting.offset >= *size {
			if !delivery.begun && delivery.span.partial {
				return nil, unsatisfiable()
			}

			return nil, nil
		}

		select {
		case <-ctx.Done():
			return nil, context.Cause(ctx)
		case <-handler.closing:
			return nil, unready()
		case <-limit.C:
			return nil, unready()
		case <-signal:
		case <-ticker.C:
			if err := handler.request(ctx, waiting, false); err != nil {
				return nil, err
			}
		case parcel := <-waiting.arrival:
			return parcel, nil
		}
	}
}

// pass copies what the client needs of a part. The intake hands out the last bytes only after it has verified all.
func (delivery *delivery) pass(ctx context.Context, parcel *parcel, offset int64) error {
	size := parcel.body.size
	buffer := make([]byte, bufferSize)
	began := time.Now()

	for read := int64(0); ; {
		count, err := parcel.body.Read(buffer)

		if errors.Is(err, io.EOF) {
			return nil
		}

		if err != nil {
			return err
		}

		if !delivery.begun {
			if err := delivery.begin(ctx, parcel); err != nil {
				return err
			}
		}

		content := buffer[:count]
		content = content[min(max(delivery.position-offset-read, 0), int64(count)):]
		read += int64(count)

		if excess := offset + read - delivery.span.end; delivery.span.end >= 0 && excess > 0 {
			content = content[:max(int64(len(content))-excess, 0)]
		}

		if len(content) > 0 {
			_ = delivery.control.SetWriteDeadline(time.Now().Add(stallLimit))

			if _, err := delivery.w.Write(content); err != nil {
				return errClientLeft
			}

			delivery.position += int64(len(content))
		}

		if time.Since(delivery.watch) > noteInterval {
			if err := delivery.note(ctx); err != nil {
				return err
			}
		}

		if err := delivery.prepare(ctx, offset+size, size-read, float64(read)/time.Since(began).Seconds()); err != nil {
			return err
		}
	}
}

// prepare asks for the next part shortly before it is needed. A slow client would otherwise keep a part waiting for so
// long that its sender gives up.
func (delivery *delivery) prepare(ctx context.Context, offset int64, remaining int64, speed float64) error {
	end := delivery.span.end

	if end < 0 && delivery.transfer.Size != nil {
		end = *delivery.transfer.Size
	}

	if delivery.next != nil || (end >= 0 && offset >= end) || float64(remaining) > speed*lead.Seconds() {
		return nil
	}

	return delivery.ask(ctx, offset)
}

var errClientLeft = errors.New("the client no longer reads the content")

// repairable reports whether the rest of a part can be sent again within the same answer.
func (delivery *delivery) repairable(ctx context.Context, cause error) bool {
	var failure *fault.Error

	if ctx.Err() != nil {
		return false
	}

	if errors.Is(cause, errClosed) {
		return true
	}

	if !errors.As(cause, &failure) {
		return false
	}

	if failure.Code == "part_mismatch" {
		delivery.condemn(ctx)

		return false
	}

	// The body of the sender's request ended early.
	return failure.Code == "part_size" || failure.Code == "invalid_request"
}

// condemn ends a download whose client has been sent damaged bytes that it cannot find. A client that asked for exactly
// one part has its digest, and asks again.
func (delivery *delivery) condemn(ctx context.Context) {
	if !delivery.begun || delivery.single {
		return
	}

	handler := delivery.handler
	ctx = context.WithoutCancel(ctx)

	err := handler.alter(ctx, delivery.transfer.Workspace, delivery.transfer.ID, func(tx pgx.Tx, transfer *Transfer) error {
		if transfer.Ended() {
			return nil
		}

		return fail(ctx, tx, transfer, "part_mismatch")
	})

	if err != nil {
		handler.logger.ErrorContext(ctx, "A damaged download could not be ended.", "transfer", delivery.transfer.ID, "error", err)
	}
}

// begin records the disclosure and sends the status. Without a parcel, the content is empty.
func (delivery *delivery) begin(ctx context.Context, parcel *parcel) error {
	if err := delivery.handler.disclose(ctx, delivery.transfer); err != nil {
		return err
	}

	transfer := delivery.transfer
	header := delivery.w.Header()
	start, status := delivery.span.start, http.StatusOK

	if parcel != nil {
		offset := start / *transfer.PartSize * *transfer.PartSize

		// The size of an archive becomes known with its last part, which can end before the range does.
		if transfer.Size == nil && delivery.span.partial {
			delivery.span.end = min(delivery.span.end, offset+parcel.body.size)
		}

		if delivery.span.partial && delivery.span.end <= start {
			return unsatisfiable()
		}

		delivery.single = delivery.span.partial && start == offset && delivery.span.end == offset+parcel.body.size
	}

	if delivery.span.end < 0 && transfer.Size != nil {
		delivery.span.end = *transfer.Size
	}

	if delivery.single {
		header.Set(protocol.HeaderDigest, protocol.FormatDigest(parcel.body.expected))
	}

	if delivery.span.end >= 0 {
		header.Set("Content-Length", strconv.FormatInt(delivery.span.end-start, 10))
	}

	if delivery.span.partial {
		size := "*"

		if transfer.Size != nil {
			size = strconv.FormatInt(*transfer.Size, 10)
		}

		header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%s", start, delivery.span.end-1, size))

		status = http.StatusPartialContent
	}

	name, kind := transfer.filename()

	header.Set("Content-Type", kind)
	header.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	header.Set("Accept-Ranges", "bytes")
	header.Set("Cache-Control", "no-store")
	header.Set("ETag", transfer.tag())

	// A proxy that stores the content first would hide how much the client has.
	header.Set("X-Accel-Buffering", "no")

	delivery.w.WriteHeader(status)

	delivery.begun = true

	return nil
}

// filename suggests a name for what the client saves, and says what it is.
func (transfer *Transfer) filename() (string, string) {
	details := transfer.Source.Details
	name := path.Base(details.Path)

	if !details.Archive {
		return name, "application/octet-stream"
	}

	if name == "." || name == "/" {
		name = "files"

		if details.Volume != "" {
			name = details.Volume
		}
	}

	return name + ".tar.gz", "application/gzip"
}

// note records what the client has been sent.
func (delivery *delivery) note(ctx context.Context) error {
	sent := protocol.TransferSpan{Offset: delivery.noted, Size: delivery.position - delivery.noted}
	elapsed := time.Since(delivery.watch)
	handler := delivery.handler

	// The client may have left with what it has.
	limited, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)

	defer cancel()

	var refused error

	err := handler.alter(limited, delivery.transfer.Workspace, delivery.transfer.ID, func(tx pgx.Tx, transfer *Transfer) error {
		if refused = ended(transfer); refused != nil {
			// The client may have approved the content already.
			if transfer.Succeeded() {
				refused = nil
			}

			return nil
		}

		if sent.Size > 0 {
			if err := handler.credit(limited, tx, transfer, sent, elapsed); err != nil {
				return err
			}
		}

		refused = ended(transfer)

		return nil
	})

	if err == nil {
		delivery.noted, delivery.watch = delivery.position, time.Now()
	}

	return errors.Join(err, refused)
}

// credit adds a run of bytes to what the client of a transfer has.
func (handler *Handler) credit(
	ctx context.Context,
	tx pgx.Tx,
	transfer *Transfer,
	sent protocol.TransferSpan,
	elapsed time.Duration,
) error {
	const statement = `
		UPDATE transfers SET received = $2, spans = $3, rate = $4, progressed_at = now(),
			expires_at = greatest(expires_at, now() + $5::interval)
		WHERE id = $1`

	spans := merge(transfer.spans, sent)

	// A client that asks for scattered bytes gets them, but they do not count.
	if len(spans) > spanLimit {
		return nil
	}

	received := int64(0)

	for _, run := range spans {
		received += run.Size
	}

	speed := smooth(transfer.rate, sent.Size, elapsed)

	if _, err := tx.Exec(ctx, statement, transfer.ID, received, spans, speed, handler.limits.Expiry); err != nil {
		return fmt.Errorf("record progress: %w", err)
	}

	transfer.Received, transfer.spans = received, spans

	if handler.exceeds(received) {
		return fail(ctx, tx, transfer, "transfer_too_large")
	}

	if transfer.State == stateRunning && transfer.delivered() {
		return move(ctx, tx, transfer, stateVerifying, "")
	}

	return notify(ctx, tx, transfer.ID)
}

// merge adds a run to others, which are in order and do not touch.
func merge(runs []protocol.TransferSpan, added protocol.TransferSpan) []protocol.TransferSpan {
	merged := make([]protocol.TransferSpan, 0, len(runs)+1)
	placed := false

	for _, run := range runs {
		switch {
		case run.Offset+run.Size < added.Offset:
			merged = append(merged, run)
		case added.Offset+added.Size < run.Offset:
			if !placed {
				merged = append(merged, added)
				placed = true
			}

			merged = append(merged, run)
		default:
			end := max(run.Offset+run.Size, added.Offset+added.Size)
			added.Offset = min(run.Offset, added.Offset)
			added.Size = end - added.Offset
		}
	}

	if !placed {
		merged = append(merged, added)
	}

	return merged
}

// approve ends a download whose client has verified the content, or fails it when the client has something else.
func (handler *Handler) approve(ctx context.Context, found *Transfer, digest string) (*Transfer, error) {
	if digest == "" {
		return nil, fault.Invalid("The digest of what you received is required.").Detailed(map[string]any{"field": "digest"})
	}

	signal, leave := handler.signals.join(found.ID)

	defer leave()

	began := time.Now()

	for {
		current, err := find(ctx, handler.pool, found.Workspace, found.ID, false)

		if err == nil && !current.Succeeded() {
			err = ended(current)
		}

		if err != nil || current.Succeeded() {
			return current, err
		}

		if current.complete() && current.Digest != nil {
			break
		}

		// The client can be quicker than the record of what it was sent. The source calculates its digest beside the
		// parts, and may still be reading the last ones.
		patience := holdLimit

		if !current.complete() {
			patience = noteInterval
		}

		again, err := handler.wait(ctx, signal, began.Add(patience))

		if err != nil {
			return nil, err
		}

		if !again && !current.complete() {
			return nil, incomplete(current.Received)
		}

		if !again {
			return nil, unready()
		}
	}

	matched := false

	err := handler.alter(ctx, found.Workspace, found.ID, func(tx pgx.Tx, transfer *Transfer) error {
		if transfer.Succeeded() {
			matched = true

			return nil
		}

		if err := ended(transfer); err != nil {
			return err
		}

		if matched = *transfer.Digest == digest; !matched {
			return mismatch(ctx, tx, transfer, digest)
		}

		return finish(ctx, tx, transfer, stateSucceeded, "")
	})

	if err != nil {
		return nil, err
	}

	if !matched {
		return nil, fault.Unprocessable(
			"digest_mismatch", "What you received does not have the digest that the source calculated. Start again.",
		)
	}

	return find(ctx, handler.pool, found.Workspace, found.ID, false)
}
