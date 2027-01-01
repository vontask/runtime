// Package identity proves who is calling. It owns users, passwords, second factors, identity providers,
// browser sessions, and token authentication.
package identity

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/api"
	"github.com/vontask/runtime/internal/build"
	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/credential"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/secrets"
)

// ReasonAddress is recorded when a token was used from outside its networks.
const ReasonAddress = "address_refused"

// contractTag changes with the served document.
var contractTag = sync.OnceValue(func() string {
	return fmt.Sprintf(`"%x"`, sha256.Sum256(api.Document))
})

// Synchronise makes somebody's access match the groups that a provider reported.
type Synchronise func(
	ctx context.Context, tx pgx.Tx, user generated.User, provider uuid.UUID, groups []string,
) error

// Options configures how people sign in.
type Options struct {
	// Origin is the server's public URL.
	Origin *url.URL

	// Setup is the token that creates the first administrator. An empty one disables setup.
	Setup string

	Vault *secrets.Vault

	// Roots verifies identity providers instead of the system's certificates when it is set.
	Roots *x509.CertPool

	Synchronise Synchronise

	// ApplicationName returns the configured application name, or an empty string for the default. It names the
	// issuer of new authenticator enrolments.
	ApplicationName func(context.Context, database.Source) (string, error)

	// DisplayName names this installation in browser passkey prompts. An empty value uses the product name.
	DisplayName string
}

// Handler serves setup, sign-in, identity providers, and the caller's own account.
type Handler struct {
	pool *pgxpool.Pool

	origin *url.URL

	setup string

	vault *secrets.Vault

	synchronise Synchronise

	applicationName func(context.Context, database.Source) (string, error)

	parties *parties

	// passkeys is nil when browsers would not allow them at this address.
	passkeys *webauthn.WebAuthn
}

func NewHandler(pool *pgxpool.Pool, options Options) (*Handler, error) {
	handler := &Handler{
		pool:            pool,
		origin:          options.Origin,
		setup:           options.Setup,
		vault:           options.Vault,
		synchronise:     options.Synchronise,
		applicationName: options.ApplicationName,
		parties:         newParties(options.Roots),
	}

	host := options.Origin.Hostname()
	_, literal := netip.ParseAddr(host)

	if literal == nil || (options.Origin.Scheme != "https" && host != "localhost") {
		return handler, nil
	}

	displayName := options.DisplayName

	if displayName == "" {
		displayName = "Runtime"
	}

	passkeys, err := webauthn.New(&webauthn.Config{
		RPID:          host,
		RPDisplayName: displayName,
		RPOrigins:     []string{options.Origin.Scheme + "://" + options.Origin.Host},
	})

	if err != nil {
		return nil, fmt.Errorf("prepare passkeys: %w", err)
	}

	handler.passkeys = passkeys

	return handler, nil
}

// Email returns the form in which addresses are stored and compared.
func Email(address string) (string, error) {
	email := strings.ToLower(strings.TrimSpace(address))
	local, domain, found := strings.Cut(email, "@")

	malformed := strings.ContainsAny(email, " \t\r\n<>") || strings.Contains(domain, "@")

	if !found || local == "" || domain == "" || malformed {
		return "", fault.Invalid("Enter a valid email address.")
	}

	return email, nil
}

// Authenticate identifies the caller from a bearer token or session cookie. A bearer token takes precedence. An error
// may come with the principal of a revoked or expired token, which serves only to attribute the refusal.
func (handler *Handler) Authenticate(r *http.Request) (access.Principal, error) {
	const session = `
		SELECT u.id, u.name, u.administrator, s.id
		FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.digest = $1 AND s.expires_at > now()`

	unauthenticated := fault.New(http.StatusUnauthorized, "unauthenticated", "Sign in or send a valid API token.")

	if authorization := r.Header.Get("Authorization"); authorization != "" {
		scheme, value, _ := strings.Cut(authorization, " ")

		if !strings.EqualFold(scheme, "Bearer") || !strings.HasPrefix(value, credential.PrefixToken) {
			return access.Principal{}, unauthenticated
		}

		return handler.token(r, value, unauthenticated)
	}

	cookie, err := r.Cookie(sessionCookie)

	if err != nil {
		return access.Principal{}, unauthenticated
	}

	principal := access.Principal{Kind: access.KindUser}

	row := handler.pool.QueryRow(r.Context(), session, credential.Digest(cookie.Value))

	err = row.Scan(&principal.ID, &principal.Name, &principal.Administrator, &principal.Session)

	if errors.Is(err, pgx.ErrNoRows) {
		return access.Principal{}, unauthenticated
	}

	if err != nil {
		return access.Principal{}, fmt.Errorf("read session: %w", err)
	}

	return principal, nil
}

// Protect rejects a state-changing request that a browser may have sent for another site. Required is true when the
// request authenticates with a cookie. Otherwise a missing Origin is accepted, but a foreign one never is.
func (handler *Handler) Protect(r *http.Request, required bool) error {
	if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
		return nil
	}

	origin := r.Header.Get("Origin")

	if origin == "" && !required {
		return nil
	}

	if origin != handler.origin.Scheme+"://"+handler.origin.Host {
		return fault.New(http.StatusForbidden, "origin_rejected", "The request came from another address.")
	}

	return nil
}

func (handler *Handler) token(r *http.Request, value string, rejected *fault.Error) (access.Principal, error) {
	const touch = "UPDATE tokens SET last_used_at = now() WHERE id = $1"

	const read = `
		SELECT t.id, t.name, t.workspace_id, u.id, u.name,
			t.last_used_at IS NULL OR t.last_used_at < now() - interval '5 minutes',
			t.revoked_at IS NOT NULL, coalesce(t.expires_at <= now(), false), t.networks
		FROM tokens t JOIN users u ON u.id = t.owner_id
		WHERE t.digest = $1`

	principal := access.Principal{Kind: access.KindToken}

	var outdated, revoked, expired bool
	var networks []netip.Prefix

	ctx := r.Context()

	err := handler.pool.QueryRow(ctx, read, credential.Digest(value)).Scan(
		&principal.ID,
		&principal.Name,
		&principal.Workspace,
		&principal.Owner,
		&principal.OwnerName,
		&outdated,
		&revoked,
		&expired,
		&networks,
	)

	if errors.Is(err, pgx.ErrNoRows) {
		return access.Principal{}, rejected
	}

	if err != nil {
		return access.Principal{}, fmt.Errorf("read token: %w", err)
	}

	caller := address(r)

	elsewhere := len(networks) > 0 && !slices.ContainsFunc(networks, func(network netip.Prefix) bool {
		return network.Contains(caller)
	})

	if revoked || expired || elsewhere {
		refused := *rejected

		switch {
		case revoked:
			refused.Reason = "credential_revoked"
		case expired:
			refused.Reason = "credential_expired"
		default:
			// The caller gets the same answer as for an unknown token, so a stolen one does not reveal its limits.
			refused.Reason = ReasonAddress
		}

		return principal, &refused
	}

	if outdated {
		if _, err := handler.pool.Exec(ctx, touch, principal.ID); err != nil {
			return access.Principal{}, fmt.Errorf("record token use: %w", err)
		}
	}

	return principal, nil
}

func (handler *Handler) GetBuild(w http.ResponseWriter, r *http.Request) {
	response := generated.Build{Version: build.Version()}

	if commit := build.Commit(); commit != "" {
		response.Commit = &commit
	}

	httpapi.Respond(w, r, http.StatusOK, response)
}

// GetContract serves the document that this server validates requests against.
func (handler *Handler) GetContract(w http.ResponseWriter, r *http.Request) {
	header := w.Header()

	header.Set("Content-Type", "application/yaml")
	header.Set("Cache-Control", "no-cache")
	header.Set("ETag", contractTag())

	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(api.Document))
}

func (handler *Handler) GetSetup(w http.ResponseWriter, r *http.Request) {
	required, err := Vacant(r.Context(), handler.pool)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.Setup{Required: required})
}

// Vacant reports whether the installation has no users.
func Vacant(ctx context.Context, source database.Source) (bool, error) {
	var vacant bool

	if err := source.QueryRow(ctx, "SELECT NOT EXISTS (SELECT 1 FROM users)").Scan(&vacant); err != nil {
		return false, fmt.Errorf("read setup state: %w", err)
	}

	return vacant, nil
}

func (handler *Handler) CompleteSetup(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	var body generated.SetupComplete

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if handler.setup == "" || subtle.ConstantTimeCompare([]byte(body.Token), []byte(handler.setup)) != 1 {
		httpapi.Fail(w, r, fault.Forbidden("The setup token is not valid."))

		return
	}

	email, err := Email(body.Email)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	hash, err := Hash(ctx, body.Password)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var opened session

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		// The lock lets only one of several concurrent setups find the table empty.
		if _, err := tx.Exec(ctx, "LOCK TABLE users IN SHARE ROW EXCLUSIVE MODE"); err != nil {
			return fmt.Errorf("lock users: %w", err)
		}

		vacant, err := Vacant(ctx, tx)

		if err != nil {
			return err
		}

		if !vacant {
			return fault.Conflict("setup_complete", "This installation already has an administrator.")
		}

		user, err := Create(ctx, tx, generated.User{Email: email, Name: body.Name, Administrator: true}, hash)

		if err != nil {
			return err
		}

		creator := access.Attach(ctx, access.Principal{Kind: access.KindUser, ID: user.ID, Name: user.Name})

		err = audit.Write(creator, tx, audit.Record{Action: "user.created", Kind: "user", Resource: user.ID})

		if err != nil {
			return err
		}

		opened, err = open(ctx, tx, user, nil)

		if err != nil {
			return err
		}

		opened.browser, err = recognise(ctx, tx, r, user.ID)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	handler.welcome(w, r, opened)
}

// Create inserts a user with a new ID. Hash is the result of Hash, or empty for somebody without a password.
func Create(ctx context.Context, tx pgx.Tx, user generated.User, hash string) (generated.User, error) {
	const statement = "INSERT INTO users (id, email, name, administrator, password_hash) VALUES ($1, $2, $3, $4, nullif($5, ''))"

	id, err := uuid.NewV7()

	if err != nil {
		return generated.User{}, fmt.Errorf("create user ID: %w", err)
	}

	user.ID = id

	_, err = tx.Exec(ctx, statement, id, user.Email, user.Name, user.Administrator, hash)

	if database.Constraint(err) == "users_email_key" {
		return generated.User{}, fault.Conflict("user_exists", "An account with this email address already exists.")
	}

	if err != nil {
		return generated.User{}, fmt.Errorf("create user: %w", err)
	}

	return user, nil
}

func (handler *Handler) GetPrincipal(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	principal := access.Current(ctx)

	if principal.Kind == access.KindPlugin {
		httpapi.Fail(w, r, fault.Forbidden("Only a person or token can read an account."))

		return
	}

	workspaces, err := handler.workspaces(ctx, principal.ID)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	response := generated.Principal{
		Kind:       generated.SubjectKind(principal.Kind),
		ID:         principal.ID,
		Name:       principal.Name,
		Workspaces: workspaces,
	}

	if principal.Kind == access.KindToken {
		response.OwnerID = &principal.Owner
	}

	if principal.Kind == access.KindUser {
		user := generated.User{ID: principal.ID, Name: principal.Name, Administrator: principal.Administrator}

		row := handler.pool.QueryRow(ctx, "SELECT email FROM users WHERE id = $1", user.ID)

		if err := row.Scan(&user.Email); err != nil {
			httpapi.Fail(w, r, fmt.Errorf("read user: %w", err))

			return
		}

		response.User = &user
	}

	httpapi.Respond(w, r, http.StatusOK, response)
}

func (handler *Handler) workspaces(ctx context.Context, subject uuid.UUID) ([]generated.PrincipalAccess, error) {
	const statement = `
		SELECT w.id, w.slug, w.name, g.scope_id, g.environment_id, g.role, g.role_id, c.name, g.authority
		FROM grants g JOIN workspaces w ON w.id = g.workspace_id LEFT JOIN roles c ON c.id = g.role_id
		WHERE g.subject_id = $1 ORDER BY w.slug, g.id`

	rows, err := handler.pool.Query(ctx, statement, subject)

	if err != nil {
		return nil, fmt.Errorf("read grants: %w", err)
	}

	defer rows.Close()

	workspaces := []generated.PrincipalAccess{}

	for rows.Next() {
		workspace := generated.PrincipalAccess{InstanceGrants: []generated.PrincipalInstanceGrant{}}

		var grant generated.PrincipalGrant
		var authority []string

		err := rows.Scan(
			&workspace.WorkspaceID,
			&workspace.Slug,
			&workspace.Name,
			&grant.ScopeID,
			&grant.EnvironmentID,
			&grant.Role,
			&grant.RoleID,
			&grant.RoleName,
			&authority,
		)

		if err != nil {
			return nil, fmt.Errorf("read grants: %w", err)
		}

		grant.Permissions = access.Expand(authority)

		if count := len(workspaces); count == 0 || workspaces[count-1].WorkspaceID != workspace.WorkspaceID {
			workspaces = append(workspaces, workspace)
		}

		last := &workspaces[len(workspaces)-1]
		last.Grants = append(last.Grants, grant)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read grants: %w", err)
	}

	return handler.addInstances(ctx, subject, workspaces)
}

// addInstances adds what the subject may do on single instances, and the workspaces where they have nothing else.
func (handler *Handler) addInstances(
	ctx context.Context,
	subject uuid.UUID,
	workspaces []generated.PrincipalAccess,
) ([]generated.PrincipalAccess, error) {
	const statement = `
		SELECT w.id, w.slug, w.name, g.instance_id, g.authority
		FROM instance_grants g JOIN workspaces w ON w.id = g.workspace_id
		WHERE g.subject_id = $1 ORDER BY w.slug, g.id`

	rows, err := handler.pool.Query(ctx, statement, subject)

	if err != nil {
		return nil, fmt.Errorf("read grants on instances: %w", err)
	}

	defer rows.Close()

	for rows.Next() {
		var authority []string
		var grant generated.PrincipalInstanceGrant

		workspace := generated.PrincipalAccess{
			Grants: []generated.PrincipalGrant{}, InstanceGrants: []generated.PrincipalInstanceGrant{},
		}

		err := rows.Scan(&workspace.WorkspaceID, &workspace.Slug, &workspace.Name, &grant.InstanceID, &authority)

		if err != nil {
			return nil, fmt.Errorf("read grants on instances: %w", err)
		}

		grant.Permissions = access.Shareable(authority)

		index := slices.IndexFunc(workspaces, func(known generated.PrincipalAccess) bool {
			return known.WorkspaceID == workspace.WorkspaceID
		})

		if index < 0 {
			index = len(workspaces)
			workspaces = append(workspaces, workspace)
		}

		workspaces[index].InstanceGrants = append(workspaces[index].InstanceGrants, grant)
	}

	return workspaces, rows.Err()
}

// Prune removes expired sessions, sign-ins, reset codes, counters, and browsers that nobody uses any more.
func Prune(ctx context.Context, source database.Source) error {
	conditions := map[string]string{
		"sessions":           "expires_at < now()",
		"sign_in_flows":      "expires_at < now()",
		"sign_in_challenges": "expires_at < now()",
		"account_resets":     "expires_at < now()",
		"usage_windows":      "ends_at < now()",
		"second_factors":     "confirmed_at IS NULL AND created_at < now() - interval '1 day'",
		"known_browsers":     "seen_at < now() - interval '180 days'",
	}

	for table, condition := range conditions {
		if _, err := source.Exec(ctx, "DELETE FROM "+table+" WHERE "+condition); err != nil {
			return fmt.Errorf("prune %s: %w", table, err)
		}
	}

	return nil
}
