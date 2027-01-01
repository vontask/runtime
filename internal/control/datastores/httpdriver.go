package datastores

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
)

const (
	driverResponseLimit = 1 << 20

	driverDialTimeout = 10 * time.Second

	driverRetryBase = 50 * time.Millisecond

	driverRetryCeiling = time.Second
)

var driverErrorCodePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,63}$`)

var errDriverAddress = errors.New("the address is not allowed")

// driverReserved lists the networks that never belong to a public driver service. An operator can allow parts of them
// explicitly for an internal deployment.
var driverReserved = parseDriverNetworks(
	"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12", "192.0.0.0/24",
	"192.0.2.0/24", "192.88.99.0/24", "192.168.0.0/16", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24",
	"224.0.0.0/4", "240.0.0.0/4",
	"::/96", "64:ff9b::/96", "64:ff9b:1::/48", "100::/64", "2001::/23", "2001:db8::/32", "2002::/16", "3fff::/20",
	"5f00::/16", "fc00::/7", "fe80::/10", "fec0::/10", "ff00::/8",
)

func parseDriverNetworks(texts ...string) []netip.Prefix {
	networks := make([]netip.Prefix, 0, len(texts))

	for _, text := range texts {
		networks = append(networks, netip.MustParsePrefix(text))
	}

	return networks
}

func permitDriverAddress(address netip.Addr, allowed []netip.Prefix) bool {
	address = address.Unmap().WithZone("")

	for _, network := range allowed {
		if network.Contains(address) {
			return true
		}
	}

	for _, network := range driverReserved {
		if network.Contains(address) {
			return false
		}
	}

	return address.IsValid()
}

// HTTPOptions configures one external HTTP driver service.
type HTTPOptions struct {
	Name string

	Endpoint string

	// Secret signs every request with HMAC-SHA256 and is never sent directly.
	Secret []byte

	Timeout time.Duration

	Attempts int

	AllowHTTP bool

	Networks []netip.Prefix

	Roots *x509.CertPool
}

// HTTPDriver dispatches the six driver operations to an external HTTP service. It signs each request, refuses
// redirects and addresses that are not explicitly allowed, retries transient failures with the same request ID, and
// rejects malformed or secret-bearing responses.
type HTTPDriver struct {
	name string

	endpoint string

	secret []byte

	timeout time.Duration

	attempts int

	client *http.Client
}

func NewHTTPDriver(options HTTPOptions) (*HTTPDriver, error) {
	name := strings.TrimSpace(strings.ToLower(options.Name))

	if name == "" || name == "external" || name == "fake" || strings.ContainsAny(name, " \t/") {
		return nil, errors.New("an external driver needs a distinct name without spaces or slashes")
	}

	endpoint, err := cleanDriverEndpoint(options.Endpoint, options.AllowHTTP)
	if err != nil {
		return nil, err
	}

	if len(options.Secret) < 16 {
		return nil, errors.New("an external driver signing secret must contain at least 16 bytes")
	}

	timeout := options.Timeout

	if timeout == 0 {
		timeout = 15 * time.Second
	}

	if timeout < 100*time.Millisecond || timeout > 2*time.Minute {
		return nil, errors.New("an external driver timeout must be from 100ms to 2m")
	}

	attempts := options.Attempts

	if attempts == 0 {
		attempts = 3
	}

	if attempts < 1 || attempts > 5 {
		return nil, errors.New("an external driver must attempt between 1 and 5 times")
	}

	parsed, _ := url.Parse(endpoint)

	if literal, err := netip.ParseAddr(parsed.Hostname()); err == nil && !permitDriverAddress(literal, options.Networks) {
		return nil, errors.New("the driver endpoint is a private or reserved address that is not allowed")
	}

	dialer := &net.Dialer{
		Timeout: driverDialTimeout,
		Control: func(_ string, address string, _ syscall.RawConn) error {
			target, err := netip.ParseAddrPort(address)

			if err != nil || !permitDriverAddress(target.Addr(), options.Networks) {
				return errDriverAddress
			}

			return nil
		},
	}

	client := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
		Transport: &http.Transport{
			// No proxy is configured, because one would connect on Runtime's behalf without the address check.
			Proxy:               nil,
			DialContext:         dialer.DialContext,
			TLSClientConfig:     &tls.Config{RootCAs: options.Roots, MinVersion: tls.VersionTLS12},
			TLSHandshakeTimeout: driverDialTimeout,
			IdleConnTimeout:     time.Minute,
			MaxIdleConns:        32,
			ForceAttemptHTTP2:   true,
			DisableCompression:  true,
		},
	}

	return &HTTPDriver{
		name: name, endpoint: endpoint, secret: bytes.Clone(options.Secret), timeout: timeout, attempts: attempts,
		client: client,
	}, nil
}

func cleanDriverEndpoint(endpoint string, allowHTTP bool) (string, error) {
	cleaned := strings.TrimRight(endpoint, "/")
	parsed, err := url.Parse(cleaned)

	valid := err == nil && parsed.Host != "" && parsed.User == nil && parsed.RawQuery == "" && !parsed.ForceQuery &&
		parsed.Fragment == "" && parsed.Opaque == "" && (parsed.Path == "" || parsed.Path == "/") &&
		(parsed.Scheme == "https" || (allowHTTP && parsed.Scheme == "http"))

	if !valid {
		return "", errors.New("an external driver endpoint must be an https address without a user, path, query, or fragment")
	}

	return cleaned, nil
}

func (driver *HTTPDriver) Name() string {
	return driver.name
}

func (driver *HTTPDriver) Create(ctx context.Context, spec Spec) (Outcome, error) {
	return driver.perform(ctx, "create", spec)
}

func (driver *HTTPDriver) Adopt(ctx context.Context, spec Spec) (Outcome, error) {
	return driver.perform(ctx, "adopt", spec)
}

func (driver *HTTPDriver) Archive(ctx context.Context, spec Spec) (Outcome, error) {
	return driver.perform(ctx, "archive", spec)
}

func (driver *HTTPDriver) Remove(ctx context.Context, spec Spec) (Outcome, error) {
	return driver.perform(ctx, "remove", spec)
}

func (driver *HTTPDriver) RotateCredential(ctx context.Context, spec Spec) (Outcome, error) {
	return driver.perform(ctx, "rotate_credential", spec)
}

func (driver *HTTPDriver) RetireCredential(ctx context.Context, spec Spec) (Outcome, error) {
	return driver.perform(ctx, "retire_credential", spec)
}

type driverRequest struct {
	RequestID string `json:"requestId"`

	Operation string `json:"operation"`

	WorkspaceID string `json:"workspaceId"`

	DatastoreID string `json:"datastoreId"`

	Engine string `json:"engine"`

	Endpoint driverEndpoint `json:"endpoint"`

	Database string `json:"database"`

	Account string `json:"account"`

	Password string `json:"password,omitempty"`
}

type driverEndpoint struct {
	Host string `json:"host"`

	Port *int `json:"port,omitempty"`

	Database string `json:"database"`

	Options map[string]string `json:"options"`
}

type driverAnswer struct {
	Database string         `json:"database"`
	Account  string         `json:"account"`
	State    string         `json:"state"`
	Details  map[string]any `json:"details"`
}

type driverAnswerBody struct {
	Error driverAnswerError `json:"error"`
}

type driverAnswerError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (driver *HTTPDriver) perform(ctx context.Context, operation string, spec Spec) (Outcome, error) {
	requestID := spec.RequestID

	if requestID == uuid.Nil {
		var err error

		requestID, err = uuid.NewV7()

		if err != nil {
			return Outcome{}, &DriverError{Code: "driver_failed", Message: "The driver request ID could not be created."}
		}
	}

	options := spec.Options

	if options == nil {
		options = map[string]string{}
	}

	body, err := json.Marshal(driverRequest{
		RequestID: requestID.String(), Operation: operation, WorkspaceID: spec.Workspace.String(),
		DatastoreID: spec.Datastore.String(), Engine: spec.Engine,
		Endpoint: driverEndpoint{
			Host: spec.Host, Port: spec.Port, Database: spec.EndpointDatabase, Options: options,
		},
		Database: spec.Database, Account: spec.Account, Password: rotationPassword(operation, spec),
	})

	if err != nil {
		return Outcome{}, &DriverError{Code: "driver_failed", Message: "The driver request could not be encoded."}
	}

	var failure *DriverError

	for attempt := 1; attempt <= driver.attempts; attempt++ {
		outcome, current, retryable := driver.attempt(ctx, operation, requestID, body, spec)

		if current == nil {
			return outcome, nil
		}

		failure = current

		if !retryable || attempt == driver.attempts {
			break
		}

		delay := min(driverRetryBase*time.Duration(1<<(attempt-1)), driverRetryCeiling)

		select {
		case <-ctx.Done():
			return Outcome{}, failure
		case <-time.After(delay):
		}
	}

	return Outcome{}, failure
}

func rotationPassword(operation string, spec Spec) string {
	if operation == "rotate_credential" {
		return spec.Password
	}

	return ""
}

func (driver *HTTPDriver) attempt(
	ctx context.Context,
	operation string,
	requestID uuid.UUID,
	body []byte,
	spec Spec,
) (Outcome, *DriverError, bool) {
	attemptCtx, cancel := context.WithTimeout(ctx, driver.timeout)

	defer cancel()

	request, err := http.NewRequestWithContext(
		attemptCtx, http.MethodPost, driver.endpoint+"/v1/operations", bytes.NewReader(body),
	)

	if err != nil {
		return Outcome{}, &DriverError{Code: "driver_failed", Message: "The driver request could not be created."}, false
	}

	timestamp := strconv.FormatInt(time.Now().Unix(), 10)

	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("User-Agent", "vontask-runtime")
	request.Header.Set("X-Vontask-Request-Id", requestID.String())
	request.Header.Set("X-Vontask-Timestamp", timestamp)
	request.Header.Set("X-Vontask-Signature", "v1="+driver.sign(timestamp, requestID.String(), body))

	response, err := driver.client.Do(request)

	if err != nil {
		return Outcome{}, driver.transportFailure(err, attemptCtx), driver.retryableTransport(err)
	}

	defer response.Body.Close()

	answer, readErr := io.ReadAll(io.LimitReader(response.Body, driverResponseLimit+1))

	if readErr != nil {
		failure := &DriverError{Code: "driver_unreachable", Message: "The driver response could not be read in full."}

		return Outcome{}, failure, true
	}

	if len(answer) > driverResponseLimit {
		return Outcome{}, invalidDriverResponse(), false
	}

	switch {
	case response.StatusCode >= 300 && response.StatusCode < 400:
		return Outcome{}, &DriverError{Code: "driver_redirected", Message: "The driver redirected, which is not allowed."}, false
	case response.StatusCode == http.StatusOK:
		outcome, failure := validateDriverAnswer(answer, operation, spec)

		return outcome, failure, false
	default:
		retryable := response.StatusCode >= 500 || response.StatusCode == http.StatusTooManyRequests ||
			response.StatusCode == http.StatusRequestTimeout
		failure := validateDriverError(answer, spec.Password)

		return Outcome{}, failure, retryable
	}
}

func (driver *HTTPDriver) sign(timestamp string, requestID string, body []byte) string {
	mac := hmac.New(sha256.New, driver.secret)
	mac.Write([]byte(timestamp + "\n" + requestID + "\n"))
	mac.Write(body)

	return hex.EncodeToString(mac.Sum(nil))
}

func (driver *HTTPDriver) transportFailure(err error, attemptCtx context.Context) *DriverError {
	var network net.Error
	var verification *tls.CertificateVerificationError
	var alert tls.AlertError
	var header tls.RecordHeaderError

	switch {
	case errors.Is(err, errDriverAddress):
		return &DriverError{
			Code: "driver_address_forbidden", Message: "The driver endpoint resolved to a private or reserved address.",
		}
	case errors.Is(err, http.ErrSchemeMismatch) || errors.As(err, &verification) || errors.As(err, &alert) ||
		errors.As(err, &header):
		return &DriverError{Code: "driver_tls_failed", Message: "The driver endpoint's TLS certificate was not accepted."}
	case errors.Is(err, context.DeadlineExceeded) || errors.Is(attemptCtx.Err(), context.DeadlineExceeded) ||
		(errors.As(err, &network) && network.Timeout()):
		return &DriverError{Code: "driver_timeout", Message: "The driver did not answer in time."}
	default:
		return &DriverError{Code: "driver_unreachable", Message: "The driver service could not be reached."}
	}
}

func (driver *HTTPDriver) retryableTransport(err error) bool {
	if errors.Is(err, errDriverAddress) || errors.Is(err, http.ErrSchemeMismatch) {
		return false
	}

	var verification *tls.CertificateVerificationError
	var alert tls.AlertError
	var header tls.RecordHeaderError

	if errors.As(err, &verification) || errors.As(err, &alert) || errors.As(err, &header) {
		return false
	}

	return true
}

func validateDriverAnswer(body []byte, operation string, spec Spec) (Outcome, *DriverError) {
	if secretBearing(body, spec.Password) {
		return Outcome{}, invalidDriverResponse()
	}

	var answer driverAnswer

	if err := decodeDriverJSON(body, &answer); err != nil {
		return Outcome{}, invalidDriverResponse()
	}

	expected := map[string]string{
		"create": "created", "adopt": "adopted", "archive": "archived", "remove": "removed",
		"rotate_credential": "rotated", "retire_credential": "retired",
	}

	if answer.State != expected[operation] || answer.Database == "" || answer.Database != spec.Database ||
		answer.Account != spec.Account || secretBearingValue(answer.Details, spec.Password) {
		return Outcome{}, invalidDriverResponse()
	}

	if answer.Details == nil {
		answer.Details = map[string]any{}
	}

	return Outcome(answer), nil
}

func validateDriverError(body []byte, password string) *DriverError {
	if secretBearing(body, password) {
		return invalidDriverResponse()
	}

	var answer driverAnswerBody

	if err := decodeDriverJSON(body, &answer); err != nil || !driverErrorCodePattern.MatchString(answer.Error.Code) ||
		answer.Error.Message == "" || len(answer.Error.Message) > 1000 {
		return invalidDriverResponse()
	}

	return &DriverError{
		Code: "driver_failed", Message: "The driver refused the operation with code " + answer.Error.Code + ".",
	}
}

func decodeDriverJSON(body []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()

	if err := decoder.Decode(target); err != nil {
		return err
	}

	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return errors.New("trailing content")
	}

	return nil
}

func invalidDriverResponse() *DriverError {
	return &DriverError{
		Code: "driver_invalid_response", Message: "The driver response was not valid for the operation or contained a secret.",
	}
}

// secretBearing refuses a response that repeats the supplied password or names a sensitive field.
func secretBearing(body []byte, password string) bool {
	if password != "" {
		if bytes.Contains(body, []byte(password)) {
			return true
		}

		quoted, _ := json.Marshal(password)

		if bytes.Contains(body, quoted[1:len(quoted)-1]) {
			return true
		}
	}

	var decoded any

	if json.Unmarshal(body, &decoded) != nil {
		return false
	}

	return secretBearingValue(decoded, password)
}

func secretBearingValue(value any, password string) bool {
	switch typed := value.(type) {
	case map[string]any:
		for key, nested := range typed {
			if sensitiveKey(key) || secretBearingValue(nested, password) {
				return true
			}
		}
	case []any:
		for _, nested := range typed {
			if secretBearingValue(nested, password) {
				return true
			}
		}
	case string:
		if password != "" && strings.Contains(typed, password) {
			return true
		}
	}

	return false
}

func sensitiveKey(key string) bool {
	normalised := strings.ToLower(key)

	for _, marker := range []string{"password", "passwd", "secret", "token", "credential", "apikey", "privatekey",
		"authorization"} {
		if strings.Contains(normalised, marker) {
			return true
		}
	}

	return false
}
