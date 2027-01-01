// Package outbound fetches public HTTP resources. It validates every address after name resolution and dials the
// validated address itself, so a name that changes its answer cannot reach an internal service.
package outbound

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	// MaxURL bounds the address that one request may name.
	MaxURL = 4096

	// MaxRedirects bounds how many times a fetch follows a redirect.
	MaxRedirects = 5
)

// Codes identify refusals that a caller can show to a person.
const (
	CodeInvalid     = "url_invalid"
	CodeScheme      = "url_scheme"
	CodeCredentials = "url_credentials"
	CodeForbidden   = "address_forbidden"
	CodeRedirect    = "redirect_limit"
	CodeTimeout     = "fetch_timeout"
	CodeFailed      = "fetch_failed"
)

const (
	userAgent = "vontask-runtime"

	// A redirect to another scheme would otherwise carry the request to a protocol that is not fetched.
	allowedHTTP = "http"
	allowedTLS  = "https"
)

// Error is a refusal that a person may read. Its message never repeats the address.
type Error struct {
	Code string

	Message string
}

func (failure *Error) Error() string {
	return failure.Message
}

func refusal(code string, message string) *Error {
	return &Error{Code: code, Message: message}
}

// reserved lists the networks that never belong to an endpoint on the internet. It includes every IPv6 form that
// carries an IPv4 address, so an encoded private address cannot pass the check.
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

// Permit reports whether an address is a public unicast address. IPv4-mapped IPv6 addresses and zoned addresses are
// refused whatever they map to.
func Permit(address netip.Addr) bool {
	if !address.IsValid() || address.Zone() != "" || address.Is4In6() {
		return false
	}

	address = address.Unmap()

	if !address.IsGlobalUnicast() {
		return false
	}

	for _, network := range reserved {
		if network.Contains(address) {
			return false
		}
	}

	return true
}

// Describe returns the scheme and host of an address for an audit record, without its path, query, or user.
func Describe(address *url.URL) string {
	if address == nil || address.Scheme == "" || address.Host == "" {
		return ""
	}

	return strings.ToLower(address.Scheme) + "://" + address.Host
}

// CheckURL validates an address for a fetch. Literal internal addresses are refused here; host names are checked when
// the client resolves them for each connection.
func CheckURL(source string) (*url.URL, error) {
	return checkURL(source, Permit)
}

func checkURL(source string, permit func(netip.Addr) bool) (*url.URL, error) {
	if source == "" || len(source) > MaxURL {
		return nil, refusal(CodeInvalid, "The address must be an HTTP or HTTPS URL of at most 4096 bytes.")
	}

	address, err := url.Parse(source)

	if err != nil {
		return nil, refusal(CodeInvalid, "The address is not a valid URL.")
	}

	scheme := strings.ToLower(address.Scheme)

	if scheme == "" {
		return nil, refusal(CodeInvalid, "The address is not a valid URL.")
	}

	if scheme != allowedHTTP && scheme != allowedTLS {
		return nil, refusal(CodeScheme, "Only HTTP and HTTPS addresses can be fetched.")
	}

	if address.Opaque != "" || address.Host == "" || address.Hostname() == "" {
		return nil, refusal(CodeInvalid, "The address is not a valid URL.")
	}

	if address.User != nil {
		return nil, refusal(CodeCredentials, "The address must not contain a user or password.")
	}

	if strings.Contains(address.Host, "%") {
		return nil, refusal(CodeInvalid, "The address is not a valid URL.")
	}

	if port := address.Port(); port != "" {
		number, err := strconv.Atoi(port)

		if err != nil || number < 1 || number > 65535 {
			return nil, refusal(CodeInvalid, "The address has an invalid port.")
		}
	}

	if literal, err := netip.ParseAddr(address.Hostname()); err == nil && !permit(literal) {
		return nil, refusal(CodeForbidden, "The address is a private, local, or reserved network address.")
	}

	address.Scheme = scheme

	return address, nil
}

// Resolver resolves a host name for the guarded client.
type Resolver interface {
	LookupNetIP(ctx context.Context, network string, host string) ([]netip.Addr, error)
}

type limits struct {
	dial   time.Duration
	header time.Duration
	stall  time.Duration
}

var defaults = limits{dial: 10 * time.Second, header: 30 * time.Second, stall: 60 * time.Second}

// Client fetches over HTTP or HTTPS without a proxy, following only permitted addresses.
type Client struct {
	http *http.Client

	permit func(netip.Addr) bool
}

// NewClient returns a guarded client. A nil permit applies the public-address policy; a non-nil permit replaces it and
// is intended for tests and embedding with an explicit egress policy.
func NewClient(permit func(netip.Addr) bool) *Client {
	if permit == nil {
		permit = Permit
	}

	return newClient(permit, net.DefaultResolver, defaults)
}

func newClient(permit func(netip.Addr) bool, resolver Resolver, timeouts limits) *Client {
	dialer := &net.Dialer{Timeout: timeouts.dial}
	transport := &http.Transport{
		Proxy:       nil,
		DialContext: guardedDialer(permit, resolver, dialer, timeouts.stall),
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
		},
		TLSHandshakeTimeout:   timeouts.dial,
		ResponseHeaderTimeout: timeouts.header,
		IdleConnTimeout:       30 * time.Second,
		MaxIdleConns:          4,
		ForceAttemptHTTP2:     true,
		// The stored content must be the exact bytes the source sent, so automatic decoding is disabled.
		DisableCompression: true,
	}

	client := &Client{permit: permit}
	client.http = &http.Client{
		Transport: transport,
		CheckRedirect: func(request *http.Request, via []*http.Request) error {
			if len(via) > MaxRedirects {
				return refusal(CodeRedirect, "The source redirected more than 5 times.")
			}

			next, err := checkURL(request.URL.String(), permit)

			if err != nil {
				return err
			}

			request.URL = next
			request.Host = ""
			request.Header = make(http.Header)
			request.Header.Set("User-Agent", userAgent)
			request.Header.Set("Accept", "*/*")

			return nil
		},
	}

	return client
}

// Check validates an address with this client's address policy.
func (client *Client) Check(source string) (*url.URL, error) {
	return checkURL(source, client.permit)
}

// Get fetches a public address. The caller closes the response body. Non-success statuses are returned to the caller.
func (client *Client) Get(ctx context.Context, source string) (*http.Response, *url.URL, error) {
	address, err := client.Check(source)

	if err != nil {
		return nil, nil, err
	}

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address.String(), nil)

	if err != nil {
		return nil, nil, refusal(CodeInvalid, "The address is not a valid URL.")
	}

	request.Header.Set("User-Agent", userAgent)
	request.Header.Set("Accept", "*/*")

	response, err := client.http.Do(request)

	if err != nil {
		var failure *Error

		if errors.As(err, &failure) {
			return nil, nil, failure
		}

		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}

		return nil, nil, classify(err)
	}

	return response, address, nil
}

func classify(err error) error {
	var network net.Error

	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded) ||
		(errors.As(err, &network) && network.Timeout()) {
		return refusal(CodeTimeout, "The source did not answer within its time limit.")
	}

	return refusal(CodeFailed, "The source could not be reached.")
}

func guardedDialer(
	permit func(netip.Addr) bool,
	resolver Resolver,
	dialer *net.Dialer,
	stall time.Duration,
) func(ctx context.Context, network string, address string) (net.Conn, error) {
	return func(ctx context.Context, network string, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)

		if err != nil {
			return nil, err
		}

		addresses, err := resolve(ctx, resolver, host)

		if err != nil {
			return nil, err
		}

		for _, found := range addresses {
			if !permit(found) {
				return nil, refusal(CodeForbidden, "The address is a private, local, or reserved network address.")
			}
		}

		var failures []error

		for _, found := range addresses {
			conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(found.String(), port))

			if err == nil {
				return &deadlineConn{Conn: conn, stall: stall}, nil
			}

			if ctx.Err() != nil {
				return nil, ctx.Err()
			}

			failures = append(failures, err)
		}

		return nil, errors.Join(failures...)
	}
}

func resolve(ctx context.Context, resolver Resolver, host string) ([]netip.Addr, error) {
	if literal, err := netip.ParseAddr(host); err == nil {
		return []netip.Addr{literal}, nil
	}

	found, err := resolver.LookupNetIP(ctx, "ip", host)

	if err != nil {
		return nil, err
	}

	if len(found) == 0 {
		return nil, errors.New("the name did not resolve to an address")
	}

	unique := make([]netip.Addr, 0, len(found))
	seen := make(map[netip.Addr]bool, len(found))

	for _, address := range found {
		if !address.IsValid() || seen[address] {
			continue
		}

		seen[address] = true
		unique = append(unique, address)
	}

	if len(unique) == 0 {
		return nil, errors.New("the name did not resolve to an address")
	}

	return unique, nil
}

// deadlineConn bounds each read and write, so a server that stops sending cannot hold a fetch open forever.
type deadlineConn struct {
	net.Conn

	stall time.Duration
}

func (conn *deadlineConn) Read(target []byte) (int, error) {
	if conn.stall > 0 {
		_ = conn.SetReadDeadline(time.Now().Add(conn.stall))
	}

	return conn.Conn.Read(target)
}

func (conn *deadlineConn) Write(source []byte) (int, error) {
	if conn.stall > 0 {
		_ = conn.SetWriteDeadline(time.Now().Add(conn.stall))
	}

	return conn.Conn.Write(source)
}
