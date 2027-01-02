package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/vontask/runtime/internal/protocol"
)

// stalled is how long an asset download may deliver nothing. Its whole duration has no limit, because no single one
// suits every size.
const stalled = time.Minute

var errQuiet = errors.New("the download delivered nothing for too long")

// retrieve opens an asset from an offset. Every attempt asks for a new location, because an address expires.
func (agent *Agent) retrieve(ctx context.Context, digest string, offset int64) (io.ReadCloser, error) {
	delay := newBackoff()

	for attempt := 1; ; attempt++ {
		body, err := agent.client.Retrieve(ctx, digest, offset)

		if err == nil || !isTransient(err) || attempt == downloads {
			return body, err
		}

		if !pause(ctx, agent.clock, delay.next()) {
			return nil, ctx.Err()
		}
	}
}

// Retrieve opens an asset from an offset, directly from storage when the control plane supplies an address. The caller
// verifies and closes it.
func (client *Client) Retrieve(ctx context.Context, digest string, offset int64) (io.ReadCloser, error) {
	location, err := client.locate(ctx, digest)

	if err != nil {
		return nil, err
	}

	scope, cancel := context.WithCancelCause(ctx)
	body := &stream{cancel: cancel, scope: scope, limit: stalled}
	body.timer = time.AfterFunc(body.limit, func() { cancel(errQuiet) })

	//nolint:bodyclose // The caller closes it through the stream.
	response, err := client.open(scope, location, digest, offset)

	if err != nil {
		body.finish()

		return nil, body.explain(err)
	}

	body.source = response.Body

	if offset == 0 || response.StatusCode == http.StatusPartialContent {
		return body, nil
	}

	// The other side ignored the range, so the part that is already here comes first.
	if _, err := io.CopyN(io.Discard, body, offset); err != nil {
		_ = body.Close()

		return nil, fmt.Errorf("skip received content: %w", err)
	}

	return body, nil
}

func (client *Client) locate(ctx context.Context, digest string) (protocol.Location, error) {
	scope, cancel := context.WithTimeout(ctx, patience)

	defer cancel()

	var location protocol.Location

	response, err := client.send(scope, http.MethodGet, protocol.PathAssets+"/"+url.PathEscape(digest), nil)

	if err != nil {
		return location, err
	}

	defer response.Body.Close()

	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<16)).Decode(&location); err != nil {
		return location, fmt.Errorf("decode asset location: %w", err)
	}

	return location, nil
}

func (client *Client) open(
	ctx context.Context,
	location protocol.Location,
	digest string,
	offset int64,
) (*http.Response, error) {
	address := location.Address

	if address == "" {
		address = client.address + protocol.AssetContent(url.PathEscape(digest))
	}

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)

	if err != nil {
		return nil, errors.New("the Runtime server supplied an invalid asset address")
	}

	if offset > 0 {
		request.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	}

	if location.Address == "" {
		return client.perform(ctx, request)
	}

	// The address is the whole credential. The agent's own never goes to storage.
	response, err := client.http.Do(request)

	if err != nil {
		return nil, conceal(err)
	}

	if response.StatusCode != http.StatusOK && response.StatusCode != http.StatusPartialContent {
		_ = response.Body.Close()

		return nil, fmt.Errorf("asset storage returned status %d", response.StatusCode)
	}

	return response, nil
}

// conceal removes the address from an error, because it grants access to the asset.
func conceal(err error) error {
	var failure *url.Error

	if errors.As(err, &failure) {
		err = failure.Err
	}

	return fmt.Errorf("reach asset storage: %w", err)
}

// stream is a response body that ends when nothing arrives for a while.
type stream struct {
	source io.ReadCloser

	scope context.Context

	cancel context.CancelCauseFunc

	timer *time.Timer

	limit time.Duration
}

func (stream *stream) Read(content []byte) (int, error) {
	stream.timer.Reset(stream.limit)

	count, err := stream.source.Read(content)

	// Writing what arrived must not count against the other side.
	stream.timer.Stop()

	return count, stream.explain(err)
}

func (stream *stream) Close() error {
	defer stream.finish()

	return stream.source.Close()
}

func (stream *stream) finish() {
	stream.timer.Stop()
	stream.cancel(context.Canceled)
}

// explain tells a stalled download from one that the caller gave up on.
func (stream *stream) explain(err error) error {
	if err != nil && !errors.Is(err, io.EOF) && errors.Is(context.Cause(stream.scope), errQuiet) {
		return errQuiet
	}

	return err
}
