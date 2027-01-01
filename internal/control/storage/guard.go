package storage

import (
	"context"
	"crypto/x509"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"os"
	"time"

	"github.com/vontask/runtime/internal/asset"
	"github.com/vontask/runtime/internal/control/delivery"
	"github.com/vontask/runtime/internal/control/fault"
)

const (
	// answerTimeout limits the wait for the start of a response.
	answerTimeout = 30 * time.Second

	// stallLimit is how long a response may take for each stallSize bytes. Other workspaces share the workers that wait.
	stallLimit = time.Minute

	stallSize = 64 << 10

	// answerSize limits listings and errors, which the SDK holds in memory. A listing of 1,000 keys stays well below it.
	answerSize = 8 << 20
)

const addressMessage = "Runtime does not connect to private or reserved addresses. The operator can allow a network."

// newClient connects only to addresses that the operator allows. An object can take any time as long as it arrives.
func newClient(networks []netip.Prefix, roots *x509.CertPool) *http.Client {
	client := delivery.NewClient(networks, roots)

	client.Timeout = 0

	if transport, ok := client.Transport.(*http.Transport); ok {
		transport.ResponseHeaderTimeout = answerTimeout
	}

	client.Transport = patient{next: client.Transport, limit: stallLimit}

	return client
}

// patient ends responses that stall or that are larger than the SDK should hold.
type patient struct {
	next http.RoundTripper

	limit time.Duration
}

func (patient patient) RoundTrip(request *http.Request) (*http.Response, error) {
	ctx, cancel := context.WithCancel(request.Context())
	response, err := patient.next.RoundTrip(request.WithContext(ctx))

	if err != nil {
		cancel()

		return nil, err
	}

	body := io.Reader(response.Body)

	if response.StatusCode >= http.StatusMultipleChoices || request.URL.Query().Has("list-type") {
		body = io.LimitReader(body, answerSize)
	}

	response.Body = &stream{body: body, closer: response.Body, cancel: cancel, limit: patient.limit}

	return response, nil
}

// stream counts only the time that it waits for the store, never that of its reader.
type stream struct {
	body io.Reader

	closer io.Closer

	cancel context.CancelFunc

	limit time.Duration

	waited time.Duration

	received int
}

func (stream *stream) Read(buffer []byte) (int, error) {
	started := time.Now()
	timer := time.AfterFunc(stream.limit-stream.waited, stream.cancel)
	count, err := stream.body.Read(buffer)

	timer.Stop()

	stream.waited += time.Since(started)
	stream.received += count

	if stream.waited >= stream.limit && err != nil && !errors.Is(err, io.EOF) {
		err = os.ErrDeadlineExceeded
	}

	if stream.received >= stallSize {
		stream.waited, stream.received = 0, 0
	}

	return count, err
}

func (stream *stream) Close() error {
	stream.cancel()

	return stream.closer.Close()
}

// guarded is storage whose address and credentials a workspace chose. What it answers may repeat them, so its errors
// carry only a code and a safe message.
type guarded struct {
	*asset.Remote
}

func (guarded guarded) Open(ctx context.Context, key string, offset int64) (io.ReadCloser, error) {
	body, err := guarded.Remote.Open(ctx, key, offset)

	return body, censor(ctx, err)
}

func (guarded guarded) Measure(ctx context.Context, key string) (int64, error) {
	size, err := guarded.Remote.Measure(ctx, key)

	return size, censor(ctx, err)
}

// Locate offers no address, because agents and browsers would follow it without the checks of this package.
func (guarded guarded) Locate(context.Context, string, string) (string, error) {
	return "", nil
}

func (guarded guarded) Sample(ctx context.Context) asset.Report {
	report := guarded.Remote.Sample(ctx)

	for index := range report.Steps {
		step := &report.Steps[index]

		if errors.Is(step.Cause, delivery.ErrAddress) {
			step.Code, step.Message = delivery.CodeAddress, addressMessage
		}

		step.Cause = nil
	}

	return report
}

func censor(ctx context.Context, err error) error {
	switch {
	case err == nil || errors.Is(err, asset.ErrMissing):
		return err
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, delivery.ErrAddress):
		return fault.Unprocessable(delivery.CodeAddress, addressMessage)
	}

	code, message := asset.Explain(err, "s3:GetObject")

	return fault.Unavailable(code, message, nil)
}
