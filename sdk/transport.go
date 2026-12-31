package sdk

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	firstDelay = 250 * time.Millisecond

	longestDelay = 30 * time.Second

	keyHeader = "Idempotency-Key"

	retryHeader = "Retry-After"
)

// transport authenticates each request, repeats it when that is safe, and turns every failure into an error.
type transport struct {
	client *http.Client

	source func(ctx context.Context) (string, error)

	agent string

	attempts int
}

func connect(options Options) *transport {
	var client http.Client

	if options.Client != nil {
		client = *options.Client
	}

	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	source := options.Source

	if source == nil {
		source = func(context.Context) (string, error) { return options.Token, nil }
	}

	return &transport{
		client:   &client,
		source:   source,
		agent:    cmp.Or(options.Agent, defaultAgent),
		attempts: cmp.Or(options.Attempts, defaultAttempts),
	}
}

// Do sends a request of the generated client.
func (transport *transport) Do(request *http.Request) (*http.Response, error) {
	ctx := request.Context()

	request.Header.Set("User-Agent", transport.agent)

	for attempt := 1; ; attempt++ {
		token, err := transport.source(ctx)

		if err != nil {
			return nil, fmt.Errorf("get the token: %w", err)
		}

		if token != "" {
			request.Header.Set("Authorization", "Bearer "+token)
		}

		response, err := transport.client.Do(request)

		if err == nil {
			err = inspect(response)
		}

		if err == nil {
			return response, nil
		}

		if attempt >= transport.attempts || !repeatable(request) || !transient(err) || ctx.Err() != nil {
			return nil, err
		}

		if pause(ctx, delay(attempt, err)) != nil {
			return nil, err
		}

		request = request.Clone(ctx)

		if request.GetBody == nil {
			continue
		}

		request.Body, err = request.GetBody()

		if err != nil {
			return nil, fmt.Errorf("repeat the request: %w", err)
		}
	}
}

// inspect returns an error for a failure, and for an answer that did not come from Runtime, such as the page of a
// proxy. It closes the body in both cases.
func inspect(response *http.Response) error {
	status := response.StatusCode

	switch {
	case status >= http.StatusBadRequest:
	case status == http.StatusMovedPermanently, status == http.StatusFound, status == http.StatusPermanentRedirect:
	case strings.HasPrefix(response.Header.Get("Content-Type"), "text/html"):
	default:
		return nil
	}

	defer response.Body.Close()

	content, err := io.ReadAll(io.LimitReader(response.Body, errorLimit))

	if err != nil {
		content = nil
	}

	return refuse(response, content)
}

// repeatable reports whether sending the request twice does the same as sending it once. A PUT is left out, because
// it could undo what somebody else changed in the meantime.
func repeatable(request *http.Request) bool {
	if request.Body != nil && request.Body != http.NoBody && request.GetBody == nil {
		return false
	}

	switch request.Method {
	case http.MethodGet, http.MethodHead:
		return true
	}

	return request.Header.Get(keyHeader) != ""
}

// delay follows the server's answer when it names a time. Otherwise it doubles, with a random part that keeps many
// clients from returning at the same moment.
func delay(attempt int, err error) time.Duration {
	if failure, found := asFailure(err); found && failure.RetryAfter > 0 {
		return min(failure.RetryAfter, longestDelay)
	}

	base := min(firstDelay<<min(attempt-1, 10), longestDelay)

	return base/2 + rand.N(base/2+1)
}

func pause(ctx context.Context, duration time.Duration) error {
	timer := time.NewTimer(duration)

	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// wait reads the seconds that the server asks to wait. It never sends a date.
func wait(response *http.Response) time.Duration {
	seconds, err := strconv.Atoi(response.Header.Get(retryHeader))

	if err != nil || seconds < 0 || seconds > int(24*time.Hour/time.Second) {
		return 0
	}

	return time.Duration(seconds) * time.Second
}
