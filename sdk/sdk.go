// Package sdk calls the public API of a Vontask Runtime server.
//
// New returns a client with one method for each operation of the contract, which package api holds together with every
// type. Prefer the methods that end in WithResponse. They decode the answer, and they return an *Error for every
// failure that the server reports:
//
//	client, err := sdk.New("https://runtime.example.com", sdk.Options{Token: token})
//	found, err := client.GetPrincipalWithResponse(ctx)
//	fmt.Println(found.JSON200.Name)
//
// Runtime is pre-release software, and a new version may change the contract. +docs/api-compatibility.md in the
// repository defines which changes a client has to expect.
package sdk

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/google/uuid"

	"github.com/vontask/runtime/sdk/api"
)

const (
	basePath = "/api/v1"

	defaultAgent = "vontask-runtime-sdk"

	defaultAttempts = 4
)

// Options configures a client. Only a credential is normally needed.
type Options struct {
	// Token is a workspace token. Without one, only the public operations succeed.
	Token string

	// Source returns the token for each request and replaces Token, for a credential that changes while the client is
	// in use. It must be safe for concurrent use.
	Source func(ctx context.Context) (string, error)

	// Client sends the requests. The client never follows redirects, whatever this one would do, because a redirect
	// could carry the token to another host.
	Client *http.Client

	// Agent is sent as the User-Agent, so that an operator can recognise the caller.
	Agent string

	// Attempts is how often a request that can be repeated is sent in total. The default is 4.
	Attempts int

	// Insecure allows sending the token over plain HTTP to a host other than this one.
	Insecure bool
}

// Client calls one server. It is safe for concurrent use.
type Client struct {
	*api.ClientWithResponses
}

// New returns a client for the server's public address, such as https://runtime.example.com. It sends nothing yet.
func New(address string, options Options) (*Client, error) {
	target, err := url.Parse(address)

	if err != nil {
		// The parser repeats the address, which may contain a password.
		return nil, errors.New("the server address is not a valid URL")
	}

	switch {
	case target.Scheme != "https" && target.Scheme != "http", target.Host == "":
		return nil, errors.New("the server address must be an http or https URL")
	case target.User != nil, target.RawQuery != "", target.Fragment != "":
		return nil, errors.New("the server address must not contain credentials, a query, or a fragment")
	case target.Scheme == "http" && !options.Insecure && !loopback(target.Hostname()):
		return nil, errors.New("the server address uses plain HTTP, which would expose the token")
	}

	if options.Attempts < 0 {
		return nil, errors.New("the number of attempts must not be negative")
	}

	base := strings.TrimSuffix(target.String(), "/") + basePath
	inner, err := api.NewClientWithResponses(base, api.WithHTTPClient(connect(options)))

	if err != nil {
		return nil, fmt.Errorf("create the client: %w", err)
	}

	return &Client{ClientWithResponses: inner}, nil
}

// Key returns a new idempotency key. An operation that accepts one has the same effect once, however often the request
// is sent with the same key, and the client repeats such a request after a transient failure. Keep the key to repeat
// the request yourself, for example after a restart.
func Key() *api.IdempotencyKey {
	key := uuid.NewString()

	return &key
}

func loopback(host string) bool {
	address := net.ParseIP(host)

	return strings.EqualFold(host, "localhost") || address != nil && address.IsLoopback()
}
