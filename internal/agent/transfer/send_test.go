package transfer

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/protocol"
)

// reader is a control plane whose receiver asks for one part after the other.
type reader struct {
	mutex    sync.Mutex
	attempt  int64
	offered  bool
	ended    bool
	size     *int64
	digest   string
	bound    int64
	rendered bool
	content  []byte
	results  []protocol.TransferResult

	// limit stops the receiver after that many bytes, while it is above zero.
	limit int
}

func (reader *reader) Claim(ctx context.Context, query protocol.TransferQuery) (protocol.TransferOffer, error) {
	reader.mutex.Lock()
	defer reader.mutex.Unlock()
	if reader.ended {
		return protocol.TransferOffer{Ended: query.Held}, ctx.Err()
	}
	if reader.offered {
		return protocol.TransferOffer{}, errors.New("nothing to do")
	}
	reader.offered = true
	reader.attempt++
	transfer := protocol.Transfer{
		ID: "one", Attempt: reader.attempt, Side: protocol.TransferSource, Purpose: "test", Route: "relay", Parts: 2,
		Size: reader.size,
	}
	if reader.bound > 0 || reader.size != nil {
		transfer.PartSize = partLength
	}
	return protocol.TransferOffer{Transfer: &transfer}, nil
}

func (reader *reader) Renew(
	_ context.Context, _ string, renewal protocol.TransferRenewal,
) (protocol.TransferDirective, error) {
	reader.mutex.Lock()
	defer reader.mutex.Unlock()
	if reader.ended {
		return protocol.TransferDirective{}, &Refusal{Code: codeEnded, Cause: errors.New("ended")}
	}
	if renewal.Size != nil {
		reader.size = renewal.Size
	}
	if renewal.Digest != "" {
		reader.digest = renewal.Digest
	}
	reader.bound = max(reader.bound, renewal.Bound)
	reader.rendered = reader.rendered || renewal.Rendered
	directive := protocol.TransferDirective{
		Size: reader.size, Digest: reader.digest, Received: int64(len(reader.content)),
		Passed: max(int64(len(reader.content))-2*partLength, 0),
	}
	if reader.size != nil || reader.bound > 0 {
		directive.PartSize = partLength
	}
	return directive, nil
}

func (reader *reader) Finish(_ context.Context, _ string, result protocol.TransferResult) error {
	reader.mutex.Lock()
	defer reader.mutex.Unlock()
	reader.results = append(reader.results, result)
	reader.ended = true
	return nil
}

func (reader *reader) Wanted(ctx context.Context, _ string, wanted protocol.TransferWanted) ([]int64, error) {
	for ctx.Err() == nil {
		reader.mutex.Lock()
		next := int64(len(reader.content))
		open := (reader.limit == 0 || len(reader.content) < reader.limit) && !slices.Contains(wanted.Sending, next) &&
			(reader.size == nil || next < *reader.size)
		reader.mutex.Unlock()
		if open {
			return []int64{next}, nil
		}
		time.Sleep(time.Millisecond)
	}
	return nil, ctx.Err()
}

func (reader *reader) Send(_ context.Context, _ string, _ int64, part Part, content io.Reader) error {
	body, err := io.ReadAll(content)
	if err != nil {
		return err
	}
	reader.mutex.Lock()
	defer reader.mutex.Unlock()
	if part.Digest != sum(body) || int64(len(body)) != part.Size {
		return errors.New("damaged")
	}
	if part.Size < partLength && reader.size == nil {
		return errors.New("the last part came before the size")
	}
	reader.content = append(reader.content, body...)
	return nil
}

func (reader *reader) Fetch(context.Context, string, int64, int64) (*Arrival, error) {
	return nil, errors.New("unexpected")
}

// origin is a source in memory, which may grow while it is sent.
type origin struct {
	content []byte
	grows   bool
	changed bool

	mutex     sync.Mutex
	written   int64
	complete  bool
	released  int64
	discarded bool
	news      chan struct{}
}

func (origin *origin) Source(context.Context, protocol.Transfer) (Source, error) {
	if origin.grows {
		return &growth{origin}, nil
	}
	return origin, nil
}

func (origin *origin) Target(context.Context, protocol.Transfer) (Target, error) {
	return nil, ErrAbsent
}

func (origin *origin) Begin(context.Context, protocol.Transfer, int64) (Target, error) {
	return nil, errors.New("unexpected")
}

func (origin *origin) Placed(context.Context, protocol.Transfer, string) (bool, error) {
	return false, nil
}

func (origin *origin) Discard(protocol.Transfer) error {
	origin.mutex.Lock()
	defer origin.mutex.Unlock()
	origin.discarded = true
	return nil
}

func (origin *origin) ReadAt(target []byte, offset int64) (int, error) {
	return bytes.NewReader(origin.content).ReadAt(target, offset)
}

func (origin *origin) Close() error { return nil }

func (origin *origin) Size() int64 { return int64(len(origin.content)) }

func (origin *origin) Stamp() string { return "" }

func (origin *origin) Rendered() bool { return true }

func (origin *origin) Check() error {
	origin.mutex.Lock()
	defer origin.mutex.Unlock()
	if origin.changed {
		return &Fault{Code: CodeChanged, Cause: errors.New("changed")}
	}
	return nil
}

// growth creates the content of an origin in steps that match no part.
type growth struct{ *origin }

func (growth *growth) Bound() int64 { return 1 << 20 }

func (growth *growth) Result() (int64, string, bool) {
	growth.mutex.Lock()
	defer growth.mutex.Unlock()
	return growth.written, sum(growth.content), growth.complete
}

func (growth *growth) Fill(ctx context.Context, _ int64) error {
	for ctx.Err() == nil {
		growth.mutex.Lock()
		growth.written = min(growth.written+700, int64(len(growth.content)))
		growth.complete = growth.written == int64(len(growth.content))
		close(growth.news)
		growth.news = make(chan struct{})
		complete := growth.complete
		growth.mutex.Unlock()
		if complete {
			return nil
		}
		time.Sleep(time.Millisecond)
	}
	return ctx.Err()
}

func (growth *growth) Await(ctx context.Context, offset, size int64) (int64, error) {
	for {
		growth.mutex.Lock()
		written, complete, news := growth.written, growth.complete, growth.news
		growth.mutex.Unlock()
		if complete || written >= offset+size {
			return min(max(written-offset, 0), size), nil
		}
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-news:
		}
	}
}

func (growth *growth) Release(position int64) error {
	growth.mutex.Lock()
	defer growth.mutex.Unlock()
	growth.released = position
	return nil
}

func deliver(t *testing.T, plane *reader, origin *origin, records string, done func() bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	runner := New(Settings{Directory: records, Store: store(), Plane: plane, Active: 1, Logger: slog.New(slog.DiscardHandler)})
	runner.Register("test", origin)
	var working sync.WaitGroup
	working.Go(func() { runner.Run(ctx) })
	for ctx.Err() == nil {
		plane.mutex.Lock()
		finished := done()
		plane.mutex.Unlock()
		if finished {
			cancel()
			working.Wait()
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	working.Wait()
	t.Fatalf("the sender did not get there in time: %+v", plane.results)
}

func TestContentIsSentWhileItGrows(t *testing.T) {
	// A length that is a multiple of the part size ends without a shorter part.
	for name, length := range map[string]int{"short end": 7*partLength + 3, "even end": 7 * partLength} {
		t.Run(name, func(t *testing.T) {
			plane := &reader{}
			source := &origin{content: bytes.Repeat([]byte{1, 2, 3}, length/3+1)[:length], grows: true, news: make(chan struct{})}
			records := t.TempDir()

			deliver(t, plane, source, records, func() bool { return len(plane.content) == length && plane.digest != "" })

			if !bytes.Equal(plane.content, source.content) || plane.digest != sum(source.content) || !plane.rendered {
				t.Fatalf("size = %v, rendered = %v", plane.size, plane.rendered)
			}

			// The transfer ends while the agent is away, which then deletes what it kept.
			plane.ended = true

			deliver(t, plane, source, records, func() bool {
				source.mutex.Lock()
				defer source.mutex.Unlock()
				_, err := os.Stat(filepath.Join(records, "one-source.json"))
				return source.discarded && os.IsNotExist(err)
			})
		})
	}
}

func TestSenderContinuesAfterARestart(t *testing.T) {
	plane := &reader{limit: 3 * partLength}
	source := &origin{content: bytes.Repeat([]byte{5, 6, 7, 8}, 2000)}
	records := t.TempDir()

	deliver(t, plane, source, records, func() bool { return len(plane.content) == plane.limit })

	plane.limit, plane.offered = 0, false

	deliver(t, plane, source, records, func() bool { return len(plane.content) == len(source.content) && plane.digest != "" })

	if !bytes.Equal(plane.content, source.content) || plane.digest != sum(source.content) || plane.attempt != 2 {
		t.Fatalf("attempt = %d", plane.attempt)
	}
}

func TestChangedSourceEndsTheTransfer(t *testing.T) {
	plane := &reader{limit: 2 * partLength}
	source := &origin{content: bytes.Repeat([]byte{5, 6, 7, 8}, 2000)}
	records := t.TempDir()

	deliver(t, plane, source, records, func() bool { return len(plane.content) == plane.limit })

	source.changed, plane.limit, plane.offered, plane.digest = true, 0, false, ""

	deliver(t, plane, source, records, func() bool { return plane.ended })

	if len(plane.results) != 1 || plane.results[0].Code != CodeChanged {
		t.Fatalf("results = %+v", plane.results)
	}
}

// rewritten is a file that somebody truncates and fills again while it is read.
type rewritten struct {
	reads int
}

func (file *rewritten) Read(buffer []byte) (int, error) {
	file.reads++

	if file.reads == 2 {
		return 0, io.EOF
	}

	return min(len(buffer), 4), nil
}

func TestSenderFailsWhenAPartEndsEarly(t *testing.T) {
	watched := watch(t.Context())

	defer watched.stop()

	content := &paced{watched: watched, runner: &Runner{}, content: &rewritten{}, remaining: 8}
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
	}))

	defer server.Close()

	limited, cancel := context.WithTimeout(t.Context(), 10*time.Second)

	defer cancel()

	request, err := http.NewRequestWithContext(limited, http.MethodPut, server.URL, content)

	if err != nil {
		t.Fatal(err)
	}

	request.ContentLength = 8
	response, err := server.Client().Do(request)

	if err == nil {
		_ = response.Body.Close()
	}

	var fault *Fault

	if !errors.As(err, &fault) || fault.Code != CodeChanged {
		t.Fatalf("the request ended with %v", err)
	}
}
