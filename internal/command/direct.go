package command

import (
	"context"
	"crypto/md5"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/client"
)

const (
	// directSenders is how many parts travel to storage at once, and how many addresses are requested together.
	directSenders = 4

	// directFailures is how many parts in a row may fail before the rest goes through the server.
	directFailures = 8

	// directStall ends a request that has stopped moving.
	directStall = 2 * time.Minute
)

// errIndirect means that storage cannot be used from here, although the upload itself is sound.
var errIndirect = errors.New("storage could not be used directly")

// delivery sends the parts of one upload straight to storage.
type delivery struct {
	cli *console

	source io.ReaderAt

	upload client.Upload

	sender *http.Client

	mutex sync.Mutex

	// waiting has the offsets that storage lacks, in order.
	waiting []int64

	// sent counts bytes, and streak the failures since the last part that arrived.
	sent int64

	streak int

	reported time.Time
}

// sendContent prefers storage and falls back to the server. A file of one part takes the way through the server, which
// then needs no second reading to verify it.
func (cli *console) sendContent(ctx context.Context, space uuid.UUID, upload client.Upload, source io.ReaderAt) error {
	if upload.Direct && upload.Size > upload.PartSize {
		err := cli.sendDirect(ctx, space, upload, source)

		if !errors.Is(err, errIndirect) {
			return err
		}

		cli.note("Storage cannot be reached from here, so the rest goes through the server.")

		current, err := fetch[client.Upload](cli.api.GetUpload(ctx, space, upload.ID))

		if err != nil {
			return err
		}

		upload = current.value
	}

	return cli.sendParts(ctx, space, upload, source)
}

func (cli *console) sendDirect(ctx context.Context, space uuid.UUID, upload client.Upload, source io.ReaderAt) error {
	held, err := fetch[client.TransferParts](cli.api.ListTransferParts(ctx, space, upload.ID))

	if err != nil {
		return avoidable(ctx, err)
	}

	// The addresses must not travel to another host, and storage must never see the credential of the CLI.
	refuse := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	wire := http.DefaultTransport.(*http.Transport).Clone()

	defer wire.CloseIdleConnections()

	task := &delivery{
		cli:      cli,
		source:   source,
		upload:   upload,
		sender:   &http.Client{Transport: wire, CheckRedirect: refuse},
		reported: time.Now(),
	}

	for offset := int64(0); offset < upload.Size; offset += upload.PartSize {
		if covered(held.value.Received, offset) {
			task.sent += task.measure(offset)
		} else {
			task.waiting = append(task.waiting, offset)
		}
	}

	return task.run(ctx, space)
}

// avoidable turns whatever the way through the server may avoid into errIndirect.
func avoidable(ctx context.Context, err error) error {
	var fault *failure

	if ctx.Err() != nil {
		return ctx.Err()
	}

	if errors.As(err, &fault) && (fault.Code == "transfer_unsupported" || isRepairable(err)) {
		return errIndirect
	}

	return err
}

func covered(spans []client.TransferSpan, offset int64) bool {
	for _, span := range spans {
		if offset >= span.Offset && offset < span.Offset+span.Size {
			return true
		}
	}

	return false
}

func (task *delivery) measure(offset int64) int64 {
	return min(task.upload.PartSize, task.upload.Size-offset)
}

// run requests addresses just ahead of the senders, so that none waits long enough to expire.
func (task *delivery) run(ctx context.Context, space uuid.UUID) error {
	jobs := make(chan client.TransferAddress)

	var senders sync.WaitGroup

	for range directSenders {
		senders.Go(func() {
			for address := range jobs {
				task.settle(ctx, address, task.send(ctx, address))
			}
		})
	}

	err := task.feed(ctx, space, jobs)

	close(jobs)
	senders.Wait()

	// Parts that failed last have come back. A few failures say nothing about the store.
	for err == nil && task.remaining() {
		if err = pause(ctx, task.cli.streams.Interval); err == nil {
			err = task.repeat(ctx, space)
		}
	}

	return err
}

func (task *delivery) repeat(ctx context.Context, space uuid.UUID) error {
	addresses, err := task.invite(ctx, space, task.take())

	for _, address := range addresses {
		if err == nil {
			task.settle(ctx, address, task.send(ctx, address))
		}
	}

	if err == nil {
		err = task.halted(ctx)
	}

	return err
}

func (task *delivery) feed(ctx context.Context, space uuid.UUID, jobs chan<- client.TransferAddress) error {
	for {
		if err := task.halted(ctx); err != nil {
			return err
		}

		wanted := task.take()

		if len(wanted) == 0 {
			return nil
		}

		addresses, err := task.invite(ctx, space, wanted)

		if err != nil {
			return err
		}

		for _, address := range addresses {
			select {
			case jobs <- address:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
}

// halted reports whether continuing is pointless.
func (task *delivery) halted(ctx context.Context) error {
	task.mutex.Lock()

	defer task.mutex.Unlock()

	if ctx.Err() == nil && task.streak >= directFailures {
		return errIndirect
	}

	return ctx.Err()
}

func (task *delivery) take() []int64 {
	task.mutex.Lock()

	defer task.mutex.Unlock()

	count := min(directSenders, len(task.waiting))
	taken := task.waiting[:count]

	task.waiting = task.waiting[count:]

	return taken
}

func (task *delivery) remaining() bool {
	task.mutex.Lock()

	defer task.mutex.Unlock()

	return len(task.waiting) > 0
}

// invite requests an address for each part that storage lacks.
func (task *delivery) invite(ctx context.Context, space uuid.UUID, offsets []int64) ([]client.TransferAddress, error) {
	var body client.TransferAddressRequest

	for _, offset := range offsets {
		hash := md5.New()

		if _, err := io.Copy(hash, io.NewSectionReader(task.source, offset, task.measure(offset))); err != nil {
			return nil, usage("Could not read the input: " + err.Error())
		}

		body.Parts = append(body.Parts, struct {
			Digest string `json:"digest"`
			Offset int64  `json:"offset"`
		}{Digest: base64.StdEncoding.EncodeToString(hash.Sum(nil)), Offset: offset})
	}

	for attempt := 1; ; attempt++ {
		issued, err := fetch[client.TransferAddressList](
			task.cli.api.CreateTransferAddresses(ctx, space, task.upload.ID, body),
		)

		if err == nil {
			for _, offset := range issued.value.Held {
				task.advance(task.measure(offset))
			}

			return issued.value.Items, nil
		}

		if !isRepairable(err) || attempt == uploadFailures {
			return nil, avoidable(ctx, err)
		}

		if err := pause(ctx, task.cli.streams.Interval<<min(attempt-1, 4)); err != nil {
			return nil, err
		}
	}
}

// send uploads one part. Its errors never carry the address, which grants access to storage, or what storage answered.
func (task *delivery) send(ctx context.Context, address client.TransferAddress) error {
	ctx, cancel := context.WithCancel(ctx)

	defer cancel()

	watch := time.AfterFunc(directStall, cancel)

	defer watch.Stop()

	body := func() (io.ReadCloser, error) {
		part := io.NewSectionReader(task.source, address.Offset, address.Size)

		return io.NopCloser(&watched{Reader: part, watch: watch}), nil
	}

	content, _ := body()
	request, err := http.NewRequestWithContext(ctx, http.MethodPut, address.URL, content)

	if err != nil {
		return errors.New("the server supplied an invalid storage address")
	}

	request.ContentLength, request.GetBody = address.Size, body

	for name, value := range address.Headers {
		if !strings.EqualFold(name, "Content-Length") && !strings.EqualFold(name, "Host") {
			request.Header.Set(name, value)
		}
	}

	response, err := task.sender.Do(request)

	if err != nil {
		var fault *url.Error

		if errors.As(err, &fault) {
			err = fault.Err
		}

		return fmt.Errorf("reach storage: %w", err)
	}

	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 1<<16))
	_ = response.Body.Close()

	if response.StatusCode != http.StatusOK {
		return errors.New("storage answered " + response.Status)
	}

	return nil
}

// settle records what became of a part. One that failed gets a new address later, because the old may have expired.
func (task *delivery) settle(ctx context.Context, address client.TransferAddress, err error) {
	if err == nil {
		task.advance(address.Size)

		return
	}

	task.mutex.Lock()

	defer task.mutex.Unlock()

	task.waiting = append(task.waiting, address.Offset)
	task.streak++

	if task.streak == 1 && ctx.Err() == nil {
		task.cli.note("A part is sent again: %v.", err)
	}
}

func (task *delivery) advance(size int64) {
	task.mutex.Lock()

	defer task.mutex.Unlock()

	task.sent += size
	task.streak = 0

	if time.Since(task.reported) >= progressInterval {
		task.reported = time.Now()

		task.cli.note("Uploaded %d of %d MiB.", task.sent>>20, task.upload.Size>>20)
	}
}

// watched postpones the end of a request while its body moves.
type watched struct {
	io.Reader

	watch *time.Timer
}

func (body *watched) Read(buffer []byte) (int, error) {
	body.watch.Reset(directStall)

	return body.Reader.Read(buffer)
}

// awaitVerification follows the server while it reads back what went straight to storage, and returns the outcome.
func (cli *console) awaitVerification(
	ctx context.Context,
	space uuid.UUID,
	upload uuid.UUID,
	declared client.AssetVersion,
) (record[client.AssetVersion], error) {
	reported := time.Now()

	cli.note("The server is verifying version %d.", declared.Version)

	err := cli.poll(ctx, func() error {
		current, err := fetch[client.Transfer](cli.api.GetTransfer(ctx, space, upload))

		if err != nil {
			return err
		}

		if current.value.FinishedAt != nil {
			return nil
		}

		if verified := current.value.Verified; verified != nil && time.Since(reported) >= progressInterval {
			reported = time.Now()

			cli.note("Verified %d of %d MiB.", *verified>>20, declared.Size>>20)
		}

		return errUnfinished
	})

	if err != nil {
		return record[client.AssetVersion]{}, err
	}

	return findVersion(ctx, cli.api, space, declared.AssetID, declared.Version)
}

func unusable(version client.AssetVersion) error {
	message := fmt.Sprintf(
		"Version %d failed verification (%s) and cannot be used. Upload the file again.", version.Version,
		optional(version.Failure),
	)

	return &failure{Code: "verification_failed", Message: message, exit: exitFailed}
}
