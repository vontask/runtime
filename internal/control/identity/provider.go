package identity

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/secrets"
)

const (
	providerLimit = 20

	callbackPath = "/api/v1/sign-ins/callback"

	groupsClaim = "groups"

	readProvider = `
		SELECT id, name, issuer, client_id, scopes, groups_claim, provision, enabled, version, created_at,
			ciphertext, nonce, wrapped_key, key_nonce, coalesce(key_id, ''), secret_version
		FROM identity_providers`
)

// ClientSecrets is the shelf of the secrets with which Runtime proves itself to identity providers.
var ClientSecrets = secrets.Shelf{
	Name:     "clientSecrets",
	Table:    "identity_providers",
	Kind:     "identity-provider:",
	Identity: "'00000000-0000-0000-0000-000000000000'::uuid, id, secret_version",
	Present:  "ciphertext IS NOT NULL",
}

// provider is a stored identity provider.
type provider struct {
	generated.IdentityProvider

	version int

	sealed secrets.Envelope

	revision int
}

func scan(row pgx.CollectableRow) (provider, error) {
	var found provider

	err := row.Scan(
		&found.ID, &found.Name, &found.Issuer, &found.ClientID, &found.Scopes, &found.GroupsClaim, &found.Provision,
		&found.Enabled, &found.version, &found.CreatedAt, &found.sealed.Ciphertext, &found.sealed.Nonce,
		&found.sealed.Wrapped, &found.sealed.Binding, &found.sealed.KeyID, &found.revision,
	)

	found.ClientSecretSet = found.sealed.Ciphertext != nil

	return found, err
}

// lookup reads one provider. Suffix locks it, or is empty.
func lookup(ctx context.Context, source database.Source, id uuid.UUID, suffix string) (provider, error) {
	rows, err := source.Query(ctx, readProvider+" WHERE id = $1"+suffix, id)

	if err != nil {
		return provider{}, fmt.Errorf("read identity provider: %w", err)
	}

	found, err := pgx.CollectExactlyOneRow(rows, scan)

	if errors.Is(err, pgx.ErrNoRows) {
		return provider{}, fault.Missing("identity provider")
	}

	if err != nil {
		return provider{}, fmt.Errorf("read identity provider: %w", err)
	}

	return found, nil
}

func (handler *Handler) expose(stored provider) generated.IdentityProvider {
	exposed := stored.IdentityProvider

	exposed.CallbackURL = handler.locate(callbackPath)

	if exposed.Scopes == nil {
		exposed.Scopes = []string{}
	}

	return exposed
}

func (handler *Handler) locate(path string) string {
	return handler.origin.Scheme + "://" + handler.origin.Host + path
}

func (handler *Handler) GetSignInMethods(w http.ResponseWriter, r *http.Request) {
	const statement = "SELECT id, name FROM identity_providers WHERE enabled ORDER BY lower(name)"

	ctx := r.Context()
	rows, err := handler.pool.Query(ctx, statement)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list sign-in methods: %w", err))

		return
	}

	options, err := pgx.CollectRows(rows, pgx.RowToStructByPos[generated.ProviderOption])

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list sign-in methods: %w", err))

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.SignInMethods{Password: true, Providers: options})
}

func (handler *Handler) ListIdentityProviders(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	if _, err := supervise(ctx); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	rows, err := handler.pool.Query(ctx, readProvider+" ORDER BY lower(name)")

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list identity providers: %w", err))

		return
	}

	stored, err := pgx.CollectRows(rows, scan)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list identity providers: %w", err))

		return
	}

	list := generated.IdentityProviderList{Items: make([]generated.IdentityProvider, len(stored))}

	for index, provider := range stored {
		list.Items[index] = handler.expose(provider)
	}

	httpapi.Respond(w, r, http.StatusOK, list)
}

func (handler *Handler) CreateIdentityProvider(w http.ResponseWriter, r *http.Request) {
	const count = "SELECT count(*) FROM identity_providers"

	const statement = `
		INSERT INTO identity_providers (id, name, issuer, client_id, scopes, groups_claim, provision)
		VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING created_at`

	ctx := r.Context()

	if err := handler.authorise(ctx); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var body generated.IdentityProviderCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	id, err := uuid.NewV7()

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	created := provider{version: 1}

	created.ID = id
	created.Name = body.Name
	created.Issuer = body.Issuer
	created.ClientID = body.ClientID
	created.GroupsClaim = groupsClaim
	created.Enabled = true
	created.Scopes = []string{}

	if body.GroupsClaim != nil {
		created.GroupsClaim = *body.GroupsClaim
	}

	if body.Provision != nil {
		created.Provision = *body.Provision
	}

	if body.Scopes != nil {
		created.Scopes = *body.Scopes
	}

	if !trusted(created.Issuer) {
		httpapi.Fail(w, r, fault.Invalid("The issuer must be an HTTPS address without a query or fragment."))

		return
	}

	if _, err := handler.parties.discover(ctx, created); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		var existing int

		if _, err := tx.Exec(ctx, "LOCK TABLE identity_providers IN SHARE ROW EXCLUSIVE MODE"); err != nil {
			return fmt.Errorf("lock identity providers: %w", err)
		}

		if err := tx.QueryRow(ctx, count).Scan(&existing); err != nil {
			return fmt.Errorf("count identity providers: %w", err)
		}

		if existing >= providerLimit {
			return fault.Conflict(
				"identity_provider_limit", fmt.Sprintf("An installation can have up to %d identity providers.", providerLimit),
			)
		}

		row := tx.QueryRow(
			ctx, statement, id, created.Name, created.Issuer, created.ClientID, created.Scopes, created.GroupsClaim,
			created.Provision,
		)

		if err := unique(row.Scan(&created.CreatedAt)); err != nil {
			return err
		}

		if body.ClientSecret != nil {
			if err := handler.conceal(ctx, tx, &created, *body.ClientSecret); err != nil {
				return err
			}
		}

		return audit.Write(ctx, tx, audit.Record{
			Action: "identity_provider.created", Kind: "identity_provider", Resource: id, Details: created.summarise(),
		})
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusCreated, handler.expose(created))
}

// authorise allows only an installation administrator who signed in recently. Whoever controls a provider decides who
// everybody is.
func (handler *Handler) authorise(ctx context.Context) error {
	if _, err := supervise(ctx); err != nil {
		return err
	}

	_, err := recent(ctx, handler.pool)

	return err
}

func unique(err error) error {
	if database.Constraint(err) == "identity_providers_name_key" {
		return fault.Conflict("identity_provider_exists", "Another identity provider already has this name.")
	}

	if err != nil {
		return fmt.Errorf("store identity provider: %w", err)
	}

	return nil
}

// conceal stores a new client secret.
func (handler *Handler) conceal(ctx context.Context, tx pgx.Tx, stored *provider, secret string) error {
	const statement = `
		UPDATE identity_providers SET ciphertext = $2, nonce = $3, wrapped_key = $4, key_nonce = $5, key_id = $6,
			secret_version = $7
		WHERE id = $1`

	revision := stored.revision + 1
	sealed, err := handler.vault.Seal(ctx, tx, ClientSecrets, uuid.Nil, stored.ID, revision, secret)

	if err != nil {
		return fmt.Errorf("seal client secret: %w", err)
	}

	_, err = tx.Exec(
		ctx, statement, stored.ID, sealed.Ciphertext, sealed.Nonce, sealed.Wrapped, sealed.Binding, sealed.KeyID,
		revision,
	)

	if err != nil {
		return fmt.Errorf("store client secret: %w", err)
	}

	stored.sealed = sealed
	stored.revision = revision
	stored.ClientSecretSet = true

	return nil
}

// summarise returns what the audit log keeps. The client secret is never part of it.
func (provider provider) summarise() map[string]any {
	return map[string]any{
		"name":        provider.Name,
		"issuer":      provider.Issuer,
		"clientId":    provider.ClientID,
		"scopes":      provider.Scopes,
		"groupsClaim": provider.GroupsClaim,
		"provision":   provider.Provision,
		"enabled":     provider.Enabled,
	}
}

func (handler *Handler) UpdateIdentityProvider(w http.ResponseWriter, r *http.Request, id uuid.UUID) {
	const statement = `
		UPDATE identity_providers SET name = $2, client_id = $3, scopes = $4, groups_claim = $5, provision = $6,
			enabled = $7, version = version + 1, updated_at = now()
		WHERE id = $1`

	ctx := r.Context()

	if err := handler.authorise(ctx); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var body generated.IdentityProviderUpdate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var updated provider

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		if updated, err = lookup(ctx, tx, id, " FOR UPDATE"); err != nil {
			return err
		}

		updated.apply(body)

		_, err = tx.Exec(
			ctx, statement, id, updated.Name, updated.ClientID, updated.Scopes, updated.GroupsClaim, updated.Provision,
			updated.Enabled,
		)

		if err := unique(err); err != nil {
			return err
		}

		details := updated.summarise()

		if body.ClientSecret != nil {
			if err := handler.conceal(ctx, tx, &updated, *body.ClientSecret); err != nil {
				return err
			}

			details["clientSecretChanged"] = true
		}

		if !updated.Enabled {
			if err := suspend(ctx, tx, id); err != nil {
				return err
			}
		}

		return audit.Write(ctx, tx, audit.Record{
			Action: "identity_provider.updated", Kind: "identity_provider", Resource: id, Details: details,
		})
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, handler.expose(updated))
}

func (provider *provider) apply(body generated.IdentityProviderUpdate) {
	if body.Name != nil {
		provider.Name = *body.Name
	}

	if body.ClientID != nil {
		provider.ClientID = *body.ClientID
	}

	if body.Scopes != nil {
		provider.Scopes = *body.Scopes
	}

	if body.GroupsClaim != nil {
		provider.GroupsClaim = *body.GroupsClaim
	}

	if body.Provision != nil {
		provider.Provision = *body.Provision
	}

	if body.Enabled != nil {
		provider.Enabled = *body.Enabled
	}
}

// suspend ends everything that a provider opened. The caller holds the provider's row, so no new session slips past.
func suspend(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	for _, table := range []string{"sessions", "sign_in_challenges", "sign_in_flows"} {
		if _, err := tx.Exec(ctx, "DELETE FROM "+table+" WHERE provider_id = $1", id); err != nil {
			return fmt.Errorf("end sessions of identity provider: %w", err)
		}
	}

	return nil
}

func (handler *Handler) DeleteIdentityProvider(w http.ResponseWriter, r *http.Request, id uuid.UUID) {
	ctx := r.Context()

	if err := handler.authorise(ctx); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		var name string

		err := tx.QueryRow(ctx, "DELETE FROM identity_providers WHERE id = $1 RETURNING name", id).Scan(&name)

		if errors.Is(err, pgx.ErrNoRows) {
			return fault.Missing("identity provider")
		}

		if database.Constraint(err) == "group_mappings_provider" {
			return fault.Conflict("provider_in_use", "A workspace still maps groups of this provider. Disable it instead.")
		}

		if err != nil {
			return fmt.Errorf("delete identity provider: %w", err)
		}

		return audit.Write(ctx, tx, audit.Record{
			Action:   "identity_provider.deleted",
			Kind:     "identity_provider",
			Resource: id,
			Details:  map[string]any{"name": name},
		})
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusNoContent, nil)
}

// trusted accepts HTTPS addresses, and plain HTTP only on this machine, where nobody can change it on the way.
func trusted(address string) bool {
	parsed, err := url.Parse(address)

	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return false
	}

	if parsed.Scheme == "https" {
		return true
	}

	literal, err := netip.ParseAddr(parsed.Hostname())

	return parsed.Scheme == "http" && (parsed.Hostname() == "localhost" || (err == nil && literal.IsLoopback()))
}

// farewell returns the address that signs the person out at the provider, or nothing when it offers none. A provider
// that is down never keeps anybody from signing out here.
func (handler *Handler) farewell(ctx context.Context, id uuid.UUID) string {
	limited, cancel := context.WithTimeout(ctx, 3*time.Second)

	defer cancel()

	stored, err := lookup(limited, handler.pool, id, "")

	if err != nil {
		return ""
	}

	party, err := handler.parties.discover(limited, stored)

	if err != nil || party.metadata.EndSession == "" {
		return ""
	}

	address, err := url.Parse(party.metadata.EndSession)

	if err != nil {
		return ""
	}

	query := address.Query()
	query.Set("client_id", stored.ClientID)
	query.Set("post_logout_redirect_uri", handler.locate("/sign-in"))

	address.RawQuery = query.Encode()

	return address.String()
}
