package identity

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/google/uuid"
	"golang.org/x/oauth2"

	"github.com/vontask/runtime/internal/control/fault"
)

const (
	discoveryLifetime = time.Hour

	providerTimeout = 10 * time.Second

	answerLimit = 1 << 20
)

// parties holds what each provider published about itself. Signing keys rotate without it: the library fetches the key
// set again when a token names a key it does not have.
type parties struct {
	client *http.Client

	mutex sync.Mutex

	known map[uuid.UUID]*party
}

// party is one provider's discovery document.
type party struct {
	issuer string

	expires time.Time

	provider *oidc.Provider

	metadata metadata
}

type metadata struct {
	Authorization string `json:"authorization_endpoint"`

	Token string `json:"token_endpoint"`

	Keys string `json:"jwks_uri"`

	UserInfo string `json:"userinfo_endpoint"`

	EndSession string `json:"end_session_endpoint"`

	Algorithms []string `json:"id_token_signing_alg_values_supported"`

	Methods []string `json:"token_endpoint_auth_methods_supported"`

	NamesIssuer bool `json:"authorization_response_iss_parameter_supported"`
}

// bounded limits how much of a provider's answer is read.
type bounded struct {
	http.RoundTripper
}

type limitedBody struct {
	io.Reader

	io.Closer
}

func (bounded bounded) RoundTrip(request *http.Request) (*http.Response, error) {
	response, err := bounded.RoundTripper.RoundTrip(request)

	if err == nil {
		response.Body = limitedBody{io.LimitReader(response.Body, answerLimit), response.Body}
	}

	return response, err
}

// newParties verifies providers with the given certificates, or with the system's when there are none.
func newParties(roots *x509.CertPool) *parties {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}

	return &parties{
		known: map[uuid.UUID]*party{},
		client: &http.Client{
			Transport: bounded{transport},
			Timeout:   providerTimeout,
			// A redirect could carry the client secret to an address that nobody configured.
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

func (parties *parties) attach(ctx context.Context) context.Context {
	return oidc.ClientContext(ctx, parties.client)
}

// discover returns the provider's metadata, reading it when the copy is missing or old.
func (parties *parties) discover(ctx context.Context, stored provider) (*party, error) {
	parties.mutex.Lock()

	found := parties.known[stored.ID]

	parties.mutex.Unlock()

	if found != nil && found.issuer == stored.Issuer && time.Now().Before(found.expires) {
		return found, nil
	}

	discovered, err := oidc.NewProvider(parties.attach(ctx), stored.Issuer)

	if err != nil {
		return nil, unreachable(err)
	}

	found = &party{issuer: stored.Issuer, expires: time.Now().Add(discoveryLifetime), provider: discovered}

	if err := discovered.Claims(&found.metadata); err != nil {
		return nil, unreachable(err)
	}

	if err := found.metadata.check(); err != nil {
		return nil, unreachable(err)
	}

	parties.mutex.Lock()

	defer parties.mutex.Unlock()

	parties.known[stored.ID] = found

	return found, nil
}

func unreachable(cause error) *fault.Error {
	return fault.Unavailable(
		"provider_unavailable", "The identity provider did not answer as expected. Sign in another way or try later.",
		cause,
	)
}

// check refuses endpoints that somebody on the network could change or read.
func (metadata metadata) check() error {
	required := []string{metadata.Authorization, metadata.Token, metadata.Keys}

	for _, optional := range []string{metadata.UserInfo, metadata.EndSession} {
		if optional != "" {
			required = append(required, optional)
		}
	}

	for _, endpoint := range required {
		address, _, _ := strings.Cut(endpoint, "?")

		if !trusted(address) {
			return errors.New("the discovery document names an endpoint that does not use HTTPS")
		}
	}

	return nil
}

// configure prepares the client for one provider.
func (handler *Handler) configure(ctx context.Context, stored provider, party *party) (*oauth2.Config, error) {
	config := &oauth2.Config{
		ClientID:    stored.ClientID,
		Endpoint:    party.provider.Endpoint(),
		RedirectURL: handler.locate(callbackPath),
		Scopes:      []string{oidc.ScopeOpenID, "email", "profile"},
	}

	for _, scope := range stored.Scopes {
		if !slices.Contains(config.Scopes, scope) {
			config.Scopes = append(config.Scopes, scope)
		}
	}

	// Naming the method avoids trying both, which would send the single-use code twice.
	config.Endpoint.AuthStyle = oauth2.AuthStyleInHeader

	methods := party.metadata.Methods
	posts := len(methods) > 0 && !slices.Contains(methods, "client_secret_basic")

	if posts || !stored.ClientSecretSet {
		config.Endpoint.AuthStyle = oauth2.AuthStyleInParams
	}

	if !stored.ClientSecretSet {
		return config, nil
	}

	secret, err := handler.vault.Unseal(ctx, ClientSecrets, uuid.Nil, stored.ID, stored.revision, stored.sealed)

	if err != nil {
		return nil, fmt.Errorf("open client secret: %w", err)
	}

	config.ClientSecret = secret

	return config, nil
}

// claims is what a provider says about a person.
type claims struct {
	subject string

	name string

	// email is empty unless the provider states that it has verified the address.
	email string

	// address is the reported address, verified or not. It is only ever displayed.
	address string

	groups []string
}

// exchange trades the code for the person's claims. Every failure is a fault that hides what the provider said.
func (handler *Handler) exchange(
	ctx context.Context,
	stored provider,
	party *party,
	code string,
	proof proof,
) (claims, error) {
	rejected := fault.New(http.StatusUnauthorized, "provider_rejected", "The identity provider's answer is not valid.")
	config, err := handler.configure(ctx, stored, party)

	if err != nil {
		return claims{}, err
	}

	ctx = handler.parties.attach(ctx)

	token, err := config.Exchange(ctx, code, oauth2.VerifierOption(proof.verifier))

	var refusal *oauth2.RetrieveError

	if errors.As(err, &refusal) && refusal.Response.StatusCode < http.StatusInternalServerError {
		// The body may quote the request, so only the code of the error is kept.
		rejected.Cause = fmt.Errorf("token endpoint answered %d %q", refusal.Response.StatusCode, refusal.ErrorCode)

		return claims{}, rejected
	}

	if refusal != nil {
		return claims{}, unreachable(fmt.Errorf("token endpoint answered %d", refusal.Response.StatusCode))
	}

	if err != nil {
		return claims{}, unreachable(err)
	}

	raw, _ := token.Extra("id_token").(string)
	verified, err := party.provider.Verifier(&oidc.Config{ClientID: stored.ClientID}).Verify(ctx, raw)

	if err != nil {
		rejected.Cause = fmt.Errorf("verify ID token: %w", err)

		return claims{}, rejected
	}

	stated := map[string]any{}

	if err := verified.Claims(&stated); err != nil {
		rejected.Cause = fmt.Errorf("read ID token: %w", err)

		return claims{}, rejected
	}

	authorised, named := stated["azp"].(string)

	switch {
	case verified.Nonce != proof.nonce:
		rejected.Cause = errors.New("the nonce of the ID token does not match")
	case verified.Subject == "" || len(verified.Subject) > 255:
		rejected.Cause = errors.New("the ID token names no valid subject")
	case named && authorised != stored.ClientID, !named && len(verified.Audience) > 1:
		rejected.Cause = errors.New("the ID token was issued to another client")
	case verified.AccessTokenHash != "" && verified.VerifyAccessToken(token.AccessToken) != nil:
		rejected.Cause = errors.New("the access token does not belong to the ID token")
	}

	if rejected.Cause != nil {
		return claims{}, rejected
	}

	incomplete := stated["email"] == nil || stated[stored.GroupsClaim] == nil

	if incomplete && party.metadata.UserInfo != "" {
		information, err := party.provider.UserInfo(ctx, oauth2.StaticTokenSource(token))

		if err != nil {
			return claims{}, unreachable(errors.New("the user information endpoint did not answer"))
		}

		if information.Subject != verified.Subject {
			rejected.Cause = errors.New("the user information belongs to somebody else")

			return claims{}, rejected
		}

		additional := map[string]any{}

		if err := information.Claims(&additional); err != nil {
			return claims{}, unreachable(errors.New("the user information is malformed"))
		}

		supplement(stated, additional)
	}

	return interpret(verified.Subject, stated, stored.GroupsClaim), nil
}

// supplement adds missing claims. An address and its verification always come from the same answer.
func supplement(stated map[string]any, additional map[string]any) {
	if stated["email"] == nil {
		stated["email"] = additional["email"]
		stated["email_verified"] = additional["email_verified"]
	}

	for name, value := range additional {
		if name != "email_verified" && stated[name] == nil {
			stated[name] = value
		}
	}
}

func interpret(subject string, stated map[string]any, claim string) claims {
	result := claims{subject: subject}

	for _, name := range []string{"name", "preferred_username"} {
		if text, _ := stated[name].(string); result.name == "" {
			result.name = shorten(strings.TrimSpace(text))
		}
	}

	if address, _ := stated["email"].(string); address != "" {
		// Some providers send the flag as text.
		verified := stated["email_verified"] == true || stated["email_verified"] == "true"
		email, err := Email(address)

		if err == nil && len(email) <= 254 {
			result.address = email

			if verified {
				result.email = email
			}
		}
	}

	switch groups := stated[claim].(type) {
	case string:
		result.groups = []string{groups}
	case []any:
		for _, group := range groups {
			if name, ok := group.(string); ok {
				result.groups = append(result.groups, name)
			}
		}
	}

	return result
}

func shorten(name string) string {
	characters := []rune(name)

	return string(characters[:min(len(characters), 100)])
}

// request returns the address where the person signs in.
func (proof proof) request(config *oauth2.Config) string {
	return config.AuthCodeURL(proof.state, oidc.Nonce(proof.nonce), oauth2.S256ChallengeOption(proof.verifier))
}
