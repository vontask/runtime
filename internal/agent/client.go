package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/vontask/runtime/internal/protocol"
)

const (
	// patience bounds a request beyond any time the server was asked to wait.
	patience = 15 * time.Second

	// urgent bounds a renewal, so that one lost request leaves time for others before the lease expires.
	urgent = 7 * time.Second

	// retrieval bounds one object download.
	retrieval = 30 * time.Minute

	// ceiling bounds a decoded response.
	ceiling = 64 << 20
)

const (
	codeLost = "lease_lost"

	codeProtocol = "protocol_unsupported"
)

// Failure is an error response from the control plane.
type Failure struct {
	Status int

	Code string

	Message string
}

func (failure *Failure) Error() string {
	return fmt.Sprintf("Runtime server returned %d %s: %s", failure.Status, failure.Code, failure.Message)
}

// Client makes the agent's outbound requests.
type Client struct {
	address    string
	credential string
	http       *http.Client

	// bulk carries parts of large files, whose waiting requests must not hold up any others.
	bulk *http.Client

	// heard is told whether each finished request reached the control plane.
	heard func(reached bool)
}

// NewClient validates the control plane address. The credential may be empty until enrolment.
func NewClient(address, credential string, transport http.RoundTripper) (*Client, error) {
	parsed, err := url.Parse(address)

	if err != nil || parsed.Host == "" || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return nil, fmt.Errorf("invalid Runtime server address %q", address)
	}

	// A redirect could send the credential or a report somewhere the operator did not configure.
	refuse := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	return &Client{
		address:    strings.TrimRight(address, "/"),
		credential: credential,
		http:       &http.Client{Transport: transport, CheckRedirect: refuse},
		bulk:       &http.Client{Transport: bulkTransport(transport), CheckRedirect: refuse},
	}, nil
}

// Enrol spends a single-use token on this agent's own credential. Repeating the same request is safe.
func (client *Client) Enrol(ctx context.Context, enrolment protocol.Enrolment) (protocol.Identity, error) {
	var identity protocol.Identity

	_, err := client.exchange(ctx, patience, protocol.PathEnrol, enrolment, &identity)

	if err != nil {
		return protocol.Identity{}, err
	}

	if identity.AgentID == "" {
		return protocol.Identity{}, errors.New("the Runtime server returned an incomplete identity")
	}

	return identity, nil
}

// Report replaces the agent's observed state and returns what the agent no longer holds.
func (client *Client) Report(ctx context.Context, report protocol.Report) (protocol.Verdict, error) {
	var verdict protocol.Verdict

	_, err := client.exchange(ctx, patience, protocol.PathReports, report, &verdict)

	return verdict, err
}

// Claim waits for one operation and returns nil when the wait ends without work.
func (client *Client) Claim(ctx context.Context, wait time.Duration) (*protocol.Operation, error) {
	var operation protocol.Operation

	claim := protocol.Claim{WaitSeconds: int(wait / time.Second)}
	status, err := client.exchange(ctx, wait+patience, protocol.PathClaims, claim, &operation)

	if err != nil || status == http.StatusNoContent {
		return nil, err
	}

	return &operation, nil
}

// Renew extends a lease and delivers progress.
func (client *Client) Renew(ctx context.Context, id string, renewal protocol.Renewal) (protocol.Directive, error) {
	var directive protocol.Directive

	_, err := client.exchange(ctx, urgent, operationPath(id, "renewals"), renewal, &directive)

	return directive, err
}

// Finish records the final result of an attempt.
func (client *Client) Finish(ctx context.Context, id string, result protocol.Result) error {
	_, err := client.exchange(ctx, patience, operationPath(id, "results"), result, nil)

	return err
}

// Testify delivers journalled evidence and returns what the control plane has committed.
func (client *Client) Testify(ctx context.Context, batch protocol.Batch) (protocol.Receipt, error) {
	var receipt protocol.Receipt

	_, err := client.exchange(ctx, patience, protocol.PathEvidence, batch, &receipt)

	return receipt, err
}

// Present delivers the result of a search for unmanaged files.
func (client *Client) Present(ctx context.Context, inventory protocol.Inventory) error {
	_, err := client.exchange(ctx, abidance, protocol.PathInventories, inventory, nil)

	return err
}

// Download opens the content with the given digest. The caller verifies and closes it.
func (client *Client) Download(ctx context.Context, digest string) (io.ReadCloser, error) {
	scope, cancel := context.WithTimeout(ctx, retrieval)

	//nolint:bodyclose // The caller closes it through download.
	response, err := client.send(scope, http.MethodGet, protocol.PathBlobs+"/"+url.PathEscape(digest), nil)

	if err != nil {
		cancel()

		return nil, err
	}

	return &download{ReadCloser: response.Body, cancel: cancel}, nil
}

type download struct {
	io.ReadCloser

	cancel context.CancelFunc
}

func (body *download) Close() error {
	defer body.cancel()

	return body.ReadCloser.Close()
}

func (client *Client) exchange(
	ctx context.Context,
	limit time.Duration,
	path string,
	request any,
	target any,
) (int, error) {
	scope, cancel := context.WithTimeout(ctx, limit)

	defer cancel()

	content, err := json.Marshal(request)

	if err != nil {
		return 0, fmt.Errorf("encode request: %w", err)
	}

	response, err := client.send(scope, http.MethodPost, path, bytes.NewReader(content))

	if err != nil {
		return 0, err
	}

	defer response.Body.Close()

	if target == nil || response.StatusCode == http.StatusNoContent {
		// Reading to the end lets the connection be reused.
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 1<<16))

		return response.StatusCode, nil
	}

	if err := json.NewDecoder(io.LimitReader(response.Body, ceiling)).Decode(target); err != nil {
		return 0, fmt.Errorf("decode response from %s: %w", path, err)
	}

	return response.StatusCode, nil
}

func (client *Client) send(ctx context.Context, method, path string, body io.Reader) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, method, client.address+path, body)

	if err != nil {
		return nil, err
	}

	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}

	return client.perform(ctx, request)
}

// perform sends a request to the control plane with the agent's credential.
func (client *Client) perform(ctx context.Context, request *http.Request) (*http.Response, error) {
	request.Header.Set(protocol.HeaderVersion, strconv.Itoa(protocol.Version))

	if client.credential != "" {
		request.Header.Set("Authorization", "Bearer "+client.credential)
	}

	carrier := client.http
	large := strings.HasPrefix(request.URL.Path, protocol.PathTransfers+"/") && request.Method != http.MethodPost

	if large {
		carrier = client.bulk
	}

	response, err := carrier.Do(request)
	reached := err == nil && response.StatusCode < http.StatusInternalServerError

	// A request this agent gave up on says nothing about the control plane, and neither does a part that got stuck.
	if client.heard != nil && !errors.Is(ctx.Err(), context.Canceled) && (reached || !large) {
		client.heard(reached)
	}

	if err != nil {
		return nil, err
	}

	if response.StatusCode >= 200 && response.StatusCode < 300 {
		return response, nil
	}

	defer response.Body.Close()

	var envelope struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}

	// A proxy may answer with something other than the structured body. The status still decides what happens.
	_ = json.NewDecoder(io.LimitReader(response.Body, 1<<16)).Decode(&envelope)

	return nil, &Failure{Status: response.StatusCode, Code: envelope.Error.Code, Message: envelope.Error.Message}
}

// bulkTransport returns connections that each carry one part at a time. Parts that share a connection would share its
// flow control as well, and lose the advantage of being sent side by side.
func bulkTransport(custom http.RoundTripper) http.RoundTripper {
	if custom != nil {
		return custom
	}

	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Protocols = new(http.Protocols)
	transport.MaxIdleConnsPerHost = 32

	transport.Protocols.SetHTTP1(true)

	return transport
}

func operationPath(id, action string) string {
	return protocol.PathOperations + "/" + url.PathEscape(id) + "/" + action
}

func hasCode(err error, code string) bool {
	var failure *Failure

	return errors.As(err, &failure) && failure.Code == code
}

// isTransient reports whether the same request could succeed later. A revoked credential or refused protocol version
// is transient because an operator can correct either without touching this machine's work.
func isTransient(err error) bool {
	var failure *Failure

	if !errors.As(err, &failure) || failure.Code == codeProtocol {
		return true
	}

	switch failure.Status {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusRequestTimeout, http.StatusTooManyRequests:
		return true
	default:
		return failure.Status < 400 || failure.Status >= 500
	}
}
