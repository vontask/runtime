package server_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/settings"
)

const (
	clientID = "runtime-tests"

	clientSecret = "client-secret-of-the-tests/+ &="
)

// issuer is a small OpenID Connect provider over HTTPS. It checks everything the protocol lets a provider check, and
// signs in whoever its person field describes.
type issuer struct {
	*httptest.Server

	mutex sync.Mutex

	key *ecdsa.PrivateKey

	keyID string

	// impostor signs in place of the published key when it is set.
	impostor *ecdsa.PrivateKey

	codes map[string]authorisation

	tokens map[string]object

	// person holds the claims of whoever signs in.
	person object

	// alter changes the ID token's claims, to imitate a broken or hostile provider.
	alter func(claims object)

	// aside holds the names of claims that only the user information endpoint returns.
	aside []string

	down bool

	exchanges int
}

type authorisation struct {
	query url.Values

	person object
}

func provide(t *testing.T) *issuer {
	t.Helper()

	provider := &issuer{codes: map[string]authorisation{}, tokens: map[string]object{}, person: object{
		"sub": "subject-1", "email": "ada@example.com", "email_verified": true, "name": "Ada", "groups": []string{},
	}}
	provider.rotate(t)

	router := http.NewServeMux()
	router.HandleFunc("GET /.well-known/openid-configuration", provider.discovery)
	router.HandleFunc("GET /authorize", provider.authorize)
	router.HandleFunc("POST /token", provider.token)
	router.HandleFunc("GET /userinfo", provider.information)
	router.HandleFunc("GET /keys", provider.keys)

	provider.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		provider.mutex.Lock()

		defer provider.mutex.Unlock()

		if provider.down {
			w.WriteHeader(http.StatusBadGateway)

			return
		}

		router.ServeHTTP(w, r)
	}))

	t.Cleanup(provider.Close)

	return provider
}

func (provider *issuer) set(change func()) {
	provider.mutex.Lock()

	defer provider.mutex.Unlock()

	change()
}

// rotate replaces the signing key, and the published set then holds only the new one.
func (provider *issuer) rotate(t *testing.T) {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)

	if err != nil {
		t.Fatal(err)
	}

	provider.set(func() {
		provider.key = key
		provider.keyID = uuid.NewString()
	})
}

func answer(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)

	_ = json.NewEncoder(w).Encode(body)
}

func (provider *issuer) discovery(w http.ResponseWriter, _ *http.Request) {
	answer(w, 200, object{
		"issuer":                                         provider.URL,
		"authorization_endpoint":                         provider.URL + "/authorize",
		"token_endpoint":                                 provider.URL + "/token",
		"userinfo_endpoint":                              provider.URL + "/userinfo",
		"jwks_uri":                                       provider.URL + "/keys",
		"end_session_endpoint":                           provider.URL + "/logout",
		"id_token_signing_alg_values_supported":          []string{"ES256"},
		"token_endpoint_auth_methods_supported":          []string{"client_secret_basic"},
		"authorization_response_iss_parameter_supported": true,
	})
}

func (provider *issuer) authorize(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	target, err := url.Parse(query.Get("redirect_uri"))

	missing := query.Get("state") == "" || query.Get("nonce") == "" || query.Get("code_challenge") == ""

	if err != nil || missing || query.Get("client_id") != clientID || query.Get("response_type") != "code" ||
		query.Get("code_challenge_method") != "S256" || !strings.Contains(query.Get("scope"), "openid") {
		http.Error(w, "bad request", http.StatusBadRequest)

		return
	}

	code := rand.Text()

	provider.codes[code] = authorisation{query: query, person: maps.Clone(provider.person)}

	returned := url.Values{"code": {code}, "state": {query.Get("state")}, "iss": {provider.URL}}
	target.RawQuery = returned.Encode()

	http.Redirect(w, r, target.String(), http.StatusFound)
}

func (provider *issuer) token(w http.ResponseWriter, r *http.Request) {
	provider.exchanges++

	user, secret, _ := r.BasicAuth()
	secret, _ = url.QueryUnescape(secret)

	if user != clientID || secret != clientSecret {
		answer(w, 401, object{"error": "invalid_client"})

		return
	}

	// A code works once, whatever follows.
	granted, found := provider.codes[r.FormValue("code")]

	delete(provider.codes, r.FormValue("code"))

	sum := sha256.Sum256([]byte(r.FormValue("code_verifier")))

	if !found || r.FormValue("grant_type") != "authorization_code" ||
		r.FormValue("redirect_uri") != granted.query.Get("redirect_uri") ||
		base64.RawURLEncoding.EncodeToString(sum[:]) != granted.query.Get("code_challenge") {
		answer(w, 400, object{"error": "invalid_grant"})

		return
	}

	access := rand.Text()
	hash := sha256.Sum256([]byte(access))
	claims := maps.Clone(granted.person)

	provider.tokens[access] = granted.person

	for _, name := range provider.aside {
		delete(claims, name)
	}

	maps.Copy(claims, object{
		"iss": provider.URL, "aud": clientID, "nonce": granted.query.Get("nonce"),
		"iat": time.Now().Unix(), "exp": time.Now().Add(time.Minute).Unix(),
		"at_hash": base64.RawURLEncoding.EncodeToString(hash[:16]),
	})

	if provider.alter != nil {
		provider.alter(claims)
	}

	answer(w, 200, object{
		"access_token": access, "token_type": "Bearer", "expires_in": 60, "id_token": provider.sign(claims),
	})
}

func (provider *issuer) sign(claims object) string {
	private := provider.key

	if provider.impostor != nil {
		private = provider.impostor
	}

	key := jose.SigningKey{Algorithm: jose.ES256, Key: jose.JSONWebKey{Key: private, KeyID: provider.keyID}}
	signer, _ := jose.NewSigner(key, nil)
	content, _ := json.Marshal(claims)
	signed, _ := signer.Sign(content)
	compact, _ := signed.CompactSerialize()

	return compact
}

func (provider *issuer) information(w http.ResponseWriter, r *http.Request) {
	person, found := provider.tokens[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]

	if !found {
		answer(w, 401, object{"error": "invalid_token"})

		return
	}

	answer(w, 200, person)
}

func (provider *issuer) keys(w http.ResponseWriter, _ *http.Request) {
	answer(w, 200, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{
		{Key: provider.key.Public(), KeyID: provider.keyID, Algorithm: "ES256", Use: "sig"},
	}})
}

// connect starts a control plane that trusts the provider's certificate.
func connect(t *testing.T, provider *issuer, options ...func(*settings.Settings)) *controltest.Control {
	t.Helper()

	return controltest.Start(t, append(options, func(configured *settings.Settings) {
		configured.Roots = x509.NewCertPool()
		configured.Roots.AddCert(provider.Certificate())
	})...)
}

func register(
	t *testing.T,
	root *controltest.Caller,
	provider *issuer,
	provision bool,
) (generated.IdentityProvider, string) {
	t.Helper()

	created := create[generated.IdentityProvider](t, root, "/identity-providers", object{
		"name": "Directory", "issuer": provider.URL, "clientId": clientID, "clientSecret": clientSecret,
		"provision": provision,
	})

	return created, "/identity-providers/" + created.ID.String()
}

// arrive signs in through the provider and returns where the browser ends up in the dashboard.
func (browser *browser) arrive(t *testing.T, id uuid.UUID) string {
	t.Helper()

	return browser.follow(t, "/sign-ins", id)
}

func (browser *browser) follow(t *testing.T, path string, id uuid.UUID) string {
	t.Helper()

	begun := expect[generated.ProviderRedirect](t, browser, 201, post, path, object{"providerId": id})

	return browser.finish(t, begun.URL)
}

// finish opens the provider's page, which returns the browser to the server.
func (browser *browser) finish(t *testing.T, address string) string {
	t.Helper()

	outside := &http.Client{
		Transport: http.DefaultTransport.(*http.Transport).Clone(),
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	outside.Transport.(*http.Transport).TLSClientConfig = insecure()

	response, err := outside.Get(address)

	if err != nil {
		t.Fatal(err)
	}

	defer response.Body.Close()

	callback, err := response.Location()

	if err != nil {
		t.Fatalf("the provider answered %d", response.StatusCode)
	}

	landed := browser.visit(t, callback.String())

	return strings.TrimPrefix(landed.String(), browser.origin)
}

func describe(principal generated.Principal) string {
	return fmt.Sprintf("%s has %d workspaces", principal.Name, len(principal.Workspaces))
}
