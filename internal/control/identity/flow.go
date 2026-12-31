package identity

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/credential"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

const (
	flowCookie = "runtime_sign_in"

	flowLifetime = 10 * time.Minute

	flowLimit = 60

	signInPath = "/sign-in"

	// A workspace address cannot start with a hyphen, so this page never hides one.
	accountPath = "/-/account"
)

// proof holds what ties a provider's answer to the browser that asked. All but the state derive from its cookie, so the
// database never holds anything that could finish somebody's sign-in.
type proof struct {
	state string

	verifier string

	nonce string
}

func prepareProof(cookie string, state string) proof {
	encoding := base64.RawURLEncoding

	return proof{
		state:    state,
		verifier: encoding.EncodeToString(credential.Digest("verifier\n" + cookie)),
		nonce:    encoding.EncodeToString(credential.Digest("nonce\n" + cookie)),
	}
}

func (handler *Handler) StartProviderSignIn(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	var body generated.ProviderSignIn

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	budget := Budget{Key: "flow\n" + origin(r), Uses: flowLimit, Span: attemptWindow}

	if err := Spend(ctx, handler.pool, budget); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	handler.depart(w, r, body.ProviderID, nil)
}

func (handler *Handler) LinkIdentity(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	var body generated.ProviderSignIn

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	principal, err := recent(ctx, handler.pool)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	handler.depart(w, r, body.ProviderID, &principal.Session)
}

// depart stores the flow and returns the provider's address. Session is set when somebody links an identity.
func (handler *Handler) depart(w http.ResponseWriter, r *http.Request, id uuid.UUID, session *uuid.UUID) {
	const statement = `
		INSERT INTO sign_in_flows (state, browser, provider_id, session_id, expires_at) VALUES ($1, $2, $3, $4, $5)`

	ctx := r.Context()
	stored, err := lookup(ctx, handler.pool, id, "")

	if err == nil && !stored.Enabled {
		err = fault.Missing("identity provider")
	}

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	party, err := handler.parties.discover(ctx, stored)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	config, err := handler.configure(ctx, stored, party)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	cookie, browser := credential.Generate("")
	state, digest := credential.Generate("")
	expires := time.Now().UTC().Add(flowLifetime)
	address := prepareProof(cookie, state).request(config)

	if _, err := handler.pool.Exec(ctx, statement, digest, browser, id, session, expires); err != nil {
		httpapi.Fail(w, r, fmt.Errorf("store sign-in: %w", err))

		return
	}

	handler.remember(w, flowCookie, cookie, expires)
	httpapi.Respond(w, r, http.StatusCreated, generated.ProviderRedirect{URL: address})
}

// FinishProviderSignIn always redirects, because a person is looking at this address in their browser.
func (handler *Handler) FinishProviderSignIn(
	w http.ResponseWriter,
	r *http.Request,
	params generated.FinishProviderSignInParams,
) {
	outcome, err := handler.arrive(r, params)

	handler.forget(w, flowCookie)

	w.Header().Set("Cache-Control", "no-store")

	target := signInPath

	if outcome.linking {
		target = accountPath
	}

	if err != nil {
		failure := httpapi.Report(r, err)
		query := url.Values{"error": {failure.Code}}

		http.Redirect(w, r, handler.locate(target+"?"+query.Encode()), http.StatusSeeOther)

		return
	}

	if outcome.owed != nil {
		handler.remember(w, challengeCookie, outcome.owed.value, outcome.owed.expires)
	}

	if outcome.opened.value != "" {
		handler.settle(w, outcome.opened)
	}

	http.Redirect(w, r, handler.locate(target), http.StatusSeeOther)
}

// arrival is the result of a finished flow: a session, a challenge, or a linked identity.
type arrival struct {
	linking bool

	opened session

	owed *challenge
}

func (handler *Handler) arrive(r *http.Request, params generated.FinishProviderSignInParams) (arrival, error) {
	const statement = `
		DELETE FROM sign_in_flows WHERE state = $1 AND browser = $2 AND expires_at > now()
		RETURNING provider_id, session_id`

	ctx := r.Context()
	expired := fault.New(http.StatusUnauthorized, "sign_in_expired", "This sign-in has expired. Start again.")
	cookie, err := r.Cookie(flowCookie)

	if err != nil || params.State == nil {
		return arrival{}, expired
	}

	var provider uuid.UUID
	var linker *uuid.UUID

	row := handler.pool.QueryRow(
		ctx, statement, credential.Digest(*params.State), credential.Digest(cookie.Value),
	)

	err = row.Scan(&provider, &linker)

	if errors.Is(err, pgx.ErrNoRows) {
		return arrival{}, expired
	}

	if err != nil {
		return arrival{}, fmt.Errorf("read sign-in: %w", err)
	}

	outcome := arrival{linking: linker != nil}
	stored, err := lookup(ctx, handler.pool, provider, "")

	if err != nil {
		return outcome, err
	}

	party, err := handler.parties.discover(ctx, stored)

	if err != nil {
		return outcome, err
	}

	mismatched := params.Iss != nil && *params.Iss != stored.Issuer

	if mismatched || (params.Iss == nil && party.metadata.NamesIssuer) {
		return outcome, fault.New(
			http.StatusUnauthorized, "provider_rejected", "The answer came from another identity provider.",
		)
	}

	if params.Error != nil || params.Code == nil {
		return outcome, fault.New(
			http.StatusUnauthorized, "provider_refused", "The identity provider did not complete the sign-in.",
		)
	}

	person, err := handler.exchange(ctx, stored, party, *params.Code, prepareProof(cookie.Value, *params.State))

	if err != nil {
		return outcome, err
	}

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if linker != nil {
			return handler.link(ctx, tx, stored, person, *linker)
		}

		user, err := handler.acquaint(ctx, tx, stored, person)

		if err != nil {
			return err
		}

		outcome.opened, outcome.owed, err = handler.admit(
			ctx, tx, r, entry{user: user, provider: &stored.ID, method: "provider"},
		)

		return err
	})

	return outcome, err
}

// link gives a signed-in account the provider's identity. This is the only way an existing account gains one: a matching
// email address proves nothing, because a provider can state any address.
func (handler *Handler) link(ctx context.Context, tx pgx.Tx, stored provider, person claims, session uuid.UUID) error {
	const read = "SELECT u.id, u.name FROM sessions s JOIN users u ON u.id = s.user_id WHERE s.id = $1 AND s.expires_at > now()"

	const statement = `
		INSERT INTO identities (id, user_id, provider_id, subject, email, last_used_at)
		VALUES ($1, $2, $3, $4, nullif($5, ''), now())`

	principal := access.Principal{Kind: access.KindUser, Session: session}

	err := tx.QueryRow(ctx, read, session).Scan(&principal.ID, &principal.Name)

	if errors.Is(err, pgx.ErrNoRows) {
		return fault.New(http.StatusUnauthorized, "sign_in_expired", "Your session has ended. Sign in and try again.")
	}

	if err != nil {
		return fmt.Errorf("read session: %w", err)
	}

	user, err := secure(ctx, tx, principal.ID)

	if err != nil {
		return err
	}

	id, err := uuid.NewV7()

	if err != nil {
		return fmt.Errorf("create identity ID: %w", err)
	}

	_, err = tx.Exec(ctx, statement, id, user.ID, stored.ID, person.subject, person.address)

	switch database.Constraint(err) {
	case "identities_subject":
		return fault.Conflict("identity_linked", "This identity already belongs to an account.")
	case "identities_user":
		return fault.Conflict("provider_linked", "Your account already has an identity from this provider.")
	}

	if err != nil {
		return fmt.Errorf("link identity: %w", err)
	}

	err = audit.Write(access.Attach(ctx, principal), tx, audit.Record{
		Action:   "identity.linked",
		Kind:     "identity",
		Resource: id,
		Details:  map[string]any{"providerId": stored.ID, "provider": stored.Name},
	})

	if err != nil {
		return err
	}

	return handler.synchronise(ctx, tx, user, stored.ID, person.groups)
}

// acquaint returns the account of the provider's identity and brings its access up to date. It creates an account only
// when the provider may do that.
func (handler *Handler) acquaint(
	ctx context.Context,
	tx pgx.Tx,
	stored provider,
	person claims,
) (generated.User, error) {
	const read = `
		UPDATE identities SET last_used_at = now(), email = nullif($3, '')
		WHERE provider_id = $1 AND subject = $2 RETURNING user_id`

	var id uuid.UUID
	var user generated.User

	err := tx.QueryRow(ctx, read, stored.ID, person.subject, person.address).Scan(&id)

	switch {
	case errors.Is(err, pgx.ErrNoRows):
		user, err = handler.provision(ctx, tx, stored, person)
	case err == nil:
		user, err = secure(ctx, tx, id)
	default:
		err = fmt.Errorf("read identity: %w", err)
	}

	if err != nil {
		return user, err
	}

	return user, handler.synchronise(ctx, tx, user, stored.ID, person.groups)
}

func (handler *Handler) provision(
	ctx context.Context,
	tx pgx.Tx,
	stored provider,
	person claims,
) (generated.User, error) {
	const taken = "SELECT EXISTS (SELECT 1 FROM users WHERE email = $1)"

	const statement = `
		INSERT INTO identities (id, user_id, provider_id, subject, email, last_used_at) VALUES ($1, $2, $3, $4, $5, now())`

	user := generated.User{Email: person.email, Name: person.name}
	unlinked := fault.Forbidden("No account is linked to this identity.")

	unlinked.Code = "account_not_linked"

	if !stored.Provision {
		return user, unlinked
	}

	if user.Email == "" {
		return user, fault.New(
			http.StatusForbidden, "email_unverified", "The identity provider has not verified your email address.",
		)
	}

	var exists bool

	if err := tx.QueryRow(ctx, taken, user.Email).Scan(&exists); err != nil {
		return user, fmt.Errorf("read user: %w", err)
	}

	if exists {
		return user, fault.Conflict(
			"account_link_required", "An account with this address exists. Sign in to it and link this provider there.",
		)
	}

	if user.Name == "" {
		local, _, _ := strings.Cut(user.Email, "@")
		user.Name = shorten(local)
	}

	user, err := Create(ctx, tx, user, "")

	if err != nil {
		return user, err
	}

	id, err := uuid.NewV7()

	if err != nil {
		return user, fmt.Errorf("create identity ID: %w", err)
	}

	if _, err := tx.Exec(ctx, statement, id, user.ID, stored.ID, person.subject, user.Email); err != nil {
		return user, fmt.Errorf("create identity: %w", err)
	}

	creator := access.Attach(ctx, access.Principal{Kind: access.KindUser, ID: user.ID, Name: user.Name})

	return user, audit.Write(creator, tx, audit.Record{
		Action:   "user.created",
		Kind:     "user",
		Resource: user.ID,
		Details:  map[string]any{"providerId": stored.ID, "provider": stored.Name},
	})
}

func (handler *Handler) UnlinkIdentity(w http.ResponseWriter, r *http.Request, id uuid.UUID) {
	const read = `
		SELECT i.provider_id, u.password_hash IS NOT NULL,
			(SELECT count(*) FROM identities other WHERE other.user_id = u.id)
		FROM identities i JOIN users u ON u.id = i.user_id WHERE i.id = $1 AND i.user_id = $2`

	ctx := r.Context()

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		principal, err := recent(ctx, tx)

		if err != nil {
			return err
		}

		user, err := secure(ctx, tx, principal.ID)

		if err != nil {
			return err
		}

		var provider uuid.UUID
		var password bool
		var count int

		err = tx.QueryRow(ctx, read, id, principal.ID).Scan(&provider, &password, &count)

		if errors.Is(err, pgx.ErrNoRows) {
			return fault.Missing("identity")
		}

		if err != nil {
			return fmt.Errorf("read identity: %w", err)
		}

		if !password && count == 1 {
			return fault.Conflict("last_sign_in_method", "This is the only way to sign in to your account.")
		}

		if _, err := tx.Exec(ctx, "DELETE FROM identities WHERE id = $1", id); err != nil {
			return fmt.Errorf("unlink identity: %w", err)
		}

		const end = "DELETE FROM sessions WHERE user_id = $1 AND provider_id = $2 AND id <> $3"

		if _, err := tx.Exec(ctx, end, user.ID, provider, principal.Session); err != nil {
			return fmt.Errorf("end sessions: %w", err)
		}

		err = audit.Write(ctx, tx, audit.Record{
			Action:   "identity.unlinked",
			Kind:     "identity",
			Resource: id,
			Details:  map[string]any{"providerId": provider},
		})

		if err != nil {
			return err
		}

		// Nobody reports this person's groups any more, so access that rests on them ends.
		return handler.synchronise(ctx, tx, user, provider, nil)
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusNoContent, nil)
}
