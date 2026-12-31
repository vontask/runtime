package delivery

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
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

const (
	codeAddress     = "address_forbidden"
	codeCredential  = "credential_unreadable"
	codeRedirected  = "redirected"
	codeRejected    = "rejected"
	codeTimeout     = "timed_out"
	codeTLS         = "tls_failed"
	codeUnreachable = "unreachable"
	codeWrite       = "write_failed"
)

var errAddress = errors.New("the address is not allowed")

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

// newClient connects only to permitted addresses. The check runs on the address that is dialled, after the name was
// resolved, so a name that changes its answer cannot pass it.
func newClient(allowed []netip.Prefix, roots *x509.CertPool) *http.Client {
	dialer := &net.Dialer{
		Timeout: dialTimeout,
		Control: func(_ string, address string, _ syscall.RawConn) error {
			target, err := netip.ParseAddrPort(address)

			if err != nil || !permit(target.Addr(), allowed) {
				return errAddress
			}

			return nil
		},
	}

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

// checkAddress refuses what could never be delivered to. The connection itself is checked again each time.
func checkAddress(address string, allowed []netip.Prefix) error {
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

	literal, err := netip.ParseAddr(target.Hostname())

	if err == nil && !permit(literal, allowed) {
		return fault.Unprocessable(codeAddress, "Runtime does not deliver to private or reserved addresses.")
	}

	return nil
}

// failure is why a delivery did not succeed. It never holds text from the endpoint, which could repeat a record or the
// credential.
type failure struct {
	code string

	status int
}

// post sends one batch and returns nil only when the endpoint accepted it.
func post(ctx context.Context, client *http.Client, address string, credential string, content []byte) *failure {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, address, bytes.NewReader(content))

	if err != nil {
		return &failure{code: codeUnreachable}
	}

	request.Header.Set("Content-Type", "application/x-ndjson")
	request.Header.Set("User-Agent", "vontask-runtime")

	if credential != "" {
		request.Header.Set("Authorization", "Bearer "+credential)
	}

	response, err := client.Do(request)

	if err != nil {
		return &failure{code: classify(err)}
	}

	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, answerLimit))
	_ = response.Body.Close()

	switch status := response.StatusCode; {
	case status >= 200 && status < 300:
		return nil
	case status >= 300 && status < 400:
		return &failure{code: codeRedirected, status: status}
	default:
		return &failure{code: codeRejected, status: status}
	}
}

func classify(err error) string {
	var network net.Error
	var verification *tls.CertificateVerificationError
	var alert tls.AlertError
	var header tls.RecordHeaderError

	switch {
	case errors.Is(err, errAddress):
		return codeAddress
	case errors.Is(err, http.ErrSchemeMismatch) || errors.As(err, &verification) || errors.As(err, &alert) ||
		errors.As(err, &header):
		return codeTLS
	case errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &network) && network.Timeout()):
		return codeTimeout
	default:
		return codeUnreachable
	}
}
