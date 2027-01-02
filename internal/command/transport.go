package command

import (
	"context"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/vontask/runtime/internal/build"
	"github.com/vontask/runtime/internal/explorer"
)

const (
	cookieName = "runtime_session"

	attemptLimit  = 4
	headerTimeout = 30 * time.Second
	delayCeiling  = 10 * time.Second
)

// transport attaches the credential, refuses unsafe destinations, and retries requests that can be repeated.
type transport struct {
	client *http.Client

	// patient serves requests that answer only when long work has finished, such as a file change by an agent.
	patient *http.Client

	credential credential

	// origin is that of the public URL, if the requests go to another address of the server.
	origin string

	insecure bool
	interval time.Duration
	trace    io.Writer
}

func newTransport(secret credential, insecure bool, interval time.Duration) *transport {
	base := http.DefaultTransport.(*http.Transport).Clone()
	slow := base.Clone()

	base.ResponseHeaderTimeout = headerTimeout

	// A redirect could carry the credential to another host or down to plain HTTP.
	stay := func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}

	return &transport{
		client:     &http.Client{Transport: base, CheckRedirect: stay},
		patient:    &http.Client{Transport: slow, CheckRedirect: stay},
		credential: secret,
		insecure:   insecure,
		interval:   interval,
	}
}

// Do implements the generated client's request doer.
func (wire *transport) Do(request *http.Request) (*http.Response, error) {
	wire.authorise(request)

	sending := request.Header.Get("Authorization") != "" || request.Header.Get("Cookie") != "" || request.Body != nil

	if sending && !wire.insecure && request.URL.Scheme != "https" && !loopback(request.URL) {
		return nil, usage("Refusing to send credentials over plain HTTP. Use an https URL or --allow-insecure-http.")
	}

	ctx := request.Context()

	repeatable := retryable(request) && !explorer.Single(ctx)
	sender := wire.client

	if takesLong(request) {
		sender = wire.patient
	}

	for attempt := 1; ; attempt++ {
		response, err := sender.Do(request)

		wire.record(request, response)

		final := attempt == attemptLimit || !repeatable || ctx.Err() != nil

		if final || (err == nil && !transient(response.StatusCode)) {
			return response, err
		}

		delay := wire.interval << (attempt - 1) / 4

		delay += rand.N(delay/2 + 1)

		if err == nil {
			if seconds, fault := strconv.Atoi(response.Header.Get("Retry-After")); fault == nil && seconds > 0 {
				delay = time.Duration(seconds) * time.Second
			}

			_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 1<<16))
			_ = response.Body.Close()
		}

		if err := pause(ctx, min(delay, delayCeiling)); err != nil {
			return nil, err
		}

		request = request.Clone(ctx)

		if request.GetBody != nil {
			body, err := request.GetBody()

			if err != nil {
				return nil, fmt.Errorf("replay request: %w", err)
			}

			request.Body = body
		}
	}
}

func (wire *transport) authorise(request *http.Request) {
	request.Header.Set("User-Agent", "runtime-cli/"+build.Version())

	if public(request) {
		return
	}

	switch wire.credential.Kind {
	case kindToken:
		request.Header.Set("Authorization", "Bearer "+wire.credential.Value)
	case kindSession:
		request.AddCookie(&http.Cookie{Name: cookieName, Value: wire.credential.Value})

		// The server requires the origin of its public URL on cookie requests that change state.
		request.Header.Set("Origin", first(wire.origin, request.URL.Scheme+"://"+request.URL.Host))
	}
}

func (wire *transport) record(request *http.Request, response *http.Response) {
	if wire.trace == nil {
		return
	}

	status := "no response"

	if response != nil {
		status = strconv.Itoa(response.StatusCode)
	}

	fmt.Fprintf(wire.trace, "%s %s: %s\n", request.Method, printable(request.URL.RequestURI()), status)
}

// public reports the operations that take no credential, so that a stale one cannot make them fail.
func public(request *http.Request) bool {
	path := request.URL.Path

	switch {
	case strings.HasSuffix(path, "/api/v1/version"), strings.HasSuffix(path, "/api/v1/openapi.yaml"),
		strings.HasSuffix(path, "/api/v1/setup"),
		strings.HasSuffix(path, "/api/v1/sign-in-methods"), strings.HasSuffix(path, "/api/v1/sessions/challenge"),
		strings.HasSuffix(path, "/api/v1/account-resets/complete"):
		return true
	default:
		return request.Method == http.MethodPost && strings.HasSuffix(path, "/api/v1/sessions")
	}
}

// retryable excludes DELETE, whose repeat reports not_found after a lost success, and the password change,
// whose repeat fails because the first attempt already replaced the current password. A repeated file change could
// undo what somebody else did in between, and an upload's source has already been read.
func retryable(request *http.Request) bool {
	switch request.Method {
	case http.MethodGet, http.MethodHead:
		return true
	case http.MethodPut:
		return !strings.HasSuffix(request.URL.Path, "/me/password") && !changesFiles(request)
	default:
		return request.Header.Get("Idempotency-Key") != ""
	}
}

func changesFiles(request *http.Request) bool {
	path := request.URL.Path

	return request.Method != http.MethodGet && strings.Contains(path, "/instances/") && strings.Contains(path, "/files/")
}

func takesLong(request *http.Request) bool {
	path := request.URL.Path

	return changesFiles(request) || strings.Contains(path, "/api/v1/storage/") || strings.Contains(path, "/transfers/")
}

func transient(status int) bool {
	switch status {
	case http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout,
		// A proxy such as Cloudflare answers these when it loses or gives up on the server.
		520, 521, 522, 523, 524:
		return true
	default:
		return false
	}
}

func loopback(address *url.URL) bool {
	host := address.Hostname()

	if strings.EqualFold(host, "localhost") {
		return true
	}

	parsed := net.ParseIP(host)

	return parsed != nil && parsed.IsLoopback()
}

func pause(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)

	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
