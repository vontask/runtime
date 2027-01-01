package delivery

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"math"
	"math/rand/v2"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"syscall"
	"time"

	"github.com/vontask/runtime/internal/control/fault"
)

const (
	dialTimeout = 10 * time.Second

	sendTimeout = 30 * time.Second

	// answerLimit is how much of a response is read so that its connection can be used again.
	answerLimit = 64 << 10
)

// CodeAddress means that the operator does not allow connections to an address.
const CodeAddress = "address_forbidden"

// CodeCredential means that a stored credential or signing secret could not be decrypted.
const CodeCredential = "credential_unreadable"

const (
	codeRedirected  = "redirected"
	codeRejected    = "rejected"
	codeTimeout     = "timed_out"
	codeTLS         = "tls_failed"
	codeUnreachable = "unreachable"
	codeWrite       = "write_failed"

	// codeUnacknowledged means that a collector answered without saying that it took the events.
	codeUnacknowledged = "unacknowledged"

	// codeConflict means that the bucket holds other content under the name of a batch.
	codeConflict = "object_conflict"

	// codeUnverified means that an object did not read back as it was written.
	codeUnverified = "verify_failed"
)

// ErrAddress reports a connection to an address that the operator does not allow.
var ErrAddress = errors.New("the address is not allowed")

// reserved lists the networks that never belong to an endpoint on the internet. An operator can allow parts of them.
// The IPv6 entries include every form that carries an IPv4 address.
var reserved = parseNetworks(
	"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12", "192.0.0.0/24",
	"192.0.2.0/24", "192.88.99.0/24", "192.168.0.0/16", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24",
	"224.0.0.0/4", "240.0.0.0/4",
	"::/96", "64:ff9b::/96", "64:ff9b:1::/48", "100::/64", "2001::/23", "2001:db8::/32", "2002::/16", "3fff::/20",
	"5f00::/16", "fc00::/7", "fe80::/10", "fec0::/10", "ff00::/8",
)

func parseNetworks(texts ...string) []netip.Prefix {
	networks := make([]netip.Prefix, 0, len(texts))

	for _, text := range texts {
		networks = append(networks, netip.MustParsePrefix(text))
	}

	return networks
}

// permit reports whether a connection to the address is allowed.
func permit(address netip.Addr, allowed []netip.Prefix) bool {
	address = address.Unmap().WithZone("")

	for _, network := range allowed {
		if network.Contains(address) {
			return true
		}
	}

	for _, network := range reserved {
		if network.Contains(address) {
			return false
		}
	}

	return address.IsValid()
}

// NewDialer connects only to permitted addresses. The check runs on the address that is dialled, after the name was
// resolved, so a name that changes its answer cannot pass it.
func NewDialer(allowed []netip.Prefix) *net.Dialer {
	return &net.Dialer{
		Timeout: dialTimeout,
		Control: func(_ string, address string, _ syscall.RawConn) error {
			target, err := netip.ParseAddrPort(address)

			if err != nil || !permit(target.Addr(), allowed) {
				return ErrAddress
			}

			return nil
		},
	}
}

// NewClient sends requests over connections of NewDialer. It follows no redirect.
func NewClient(allowed []netip.Prefix, roots *x509.CertPool) *http.Client {
	dialer := NewDialer(allowed)

	return &http.Client{
		Timeout: sendTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
		// No proxy is configured, because one would connect on Runtime's behalf without this check.
		Transport: &http.Transport{
			DialContext:         dialer.DialContext,
			TLSClientConfig:     &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12},
			TLSHandshakeTimeout: dialTimeout,
			IdleConnTimeout:     time.Minute,
			MaxIdleConns:        32,
			ForceAttemptHTTP2:   true,
			DisableCompression:  true,
		},
	}
}

// Permits reports whether a client of NewClient may connect to the host. Only an address can be judged here, so every
// name passes and is checked when the client connects.
func Permits(host string, allowed []netip.Prefix) bool {
	literal, err := netip.ParseAddr(host)

	return err != nil || permit(literal, allowed)
}

// CheckAddress refuses what could never be delivered to. The connection itself is checked again each time.
func CheckAddress(address string, allowed []netip.Prefix) error {
	target, err := url.Parse(address)

	valid := err == nil && target.Scheme == "https" && target.Hostname() != "" && target.User == nil &&
		target.RawQuery == "" && !target.ForceQuery && target.Fragment == "" && target.Opaque == ""

	if valid && target.Port() != "" {
		port, err := strconv.Atoi(target.Port())

		valid = err == nil && port > 0 && port < 1<<16
	}

	if !valid {
		return fault.Invalid("The address must be an https URL without a user, query, or fragment.")
	}

	if !Permits(target.Hostname(), allowed) {
		return fault.Unprocessable(CodeAddress, "Runtime does not deliver to private or reserved addresses.")
	}

	return nil
}

// Failure is why a delivery did not succeed. It never holds text from the endpoint, which could repeat a record or the
// credential.
type Failure struct {
	Code string

	Status int
}

// Post sends the content with the headers and returns nil only when the endpoint accepted it. Nothing the endpoint
// answers is read beyond its status.
func Post(ctx context.Context, client *http.Client, address string, header http.Header, content []byte) *Failure {
	return post(ctx, client, address, header, content, nil)
}

// post is Post, except that a check can require more of an accepting answer than its status. The check sees at most
// answerLimit bytes, which are neither stored nor logged.
func post(
	ctx context.Context,
	client *http.Client,
	address string,
	header http.Header,
	content []byte,
	acknowledged func(answer []byte) bool,
) *Failure {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, address, bytes.NewReader(content))

	if err != nil {
		return &Failure{Code: codeUnreachable}
	}

	request.Header = header.Clone()
	request.Header.Set("User-Agent", "vontask-runtime")

	response, err := client.Do(request)

	if err != nil {
		return &Failure{Code: Classify(err)}
	}

	answer, _ := io.ReadAll(io.LimitReader(response.Body, answerLimit))
	_ = response.Body.Close()

	switch status := response.StatusCode; {
	case status >= 200 && status < 300 && (acknowledged == nil || acknowledged(answer)):
		return nil
	case status >= 200 && status < 300:
		return &Failure{Code: codeUnacknowledged, Status: status}
	case status >= 300 && status < 400:
		return &Failure{Code: codeRedirected, Status: status}
	default:
		return &Failure{Code: codeRejected, Status: status}
	}
}

// Classify reduces a failed connection to a code, because the text of an error can repeat an address.
func Classify(err error) string {
	var network net.Error
	var verification *tls.CertificateVerificationError
	var alert tls.AlertError
	var header tls.RecordHeaderError

	switch {
	case errors.Is(err, ErrAddress):
		return CodeAddress
	case errors.Is(err, http.ErrSchemeMismatch) || errors.As(err, &verification) || errors.As(err, &alert) ||
		errors.As(err, &header):
		return codeTLS
	case errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &network) && network.Timeout()):
		return codeTimeout
	default:
		return codeUnreachable
	}
}

// Backoff doubles from one second up to the ceiling and spreads retries over the second half of each step.
func Backoff(attempts int, ceiling time.Duration) time.Duration {
	step := min(time.Duration(math.Exp2(float64(min(attempts-1, 16))))*time.Second, ceiling)

	return step/2 + rand.N(step/2)
}
