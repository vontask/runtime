package identity

import (
	"context"
	"errors"
	"fmt"
	"net/http"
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
	sessionCookie = "runtime_session"

	browserCookie = "runtime_browser"

	sessionLifetime = 7 * 24 * time.Hour

	// providerLifetime is shorter because a provider reports a change in somebody's groups only when they sign in.
	providerLifetime = 12 * time.Hour

	browserLifetime = 180 * 24 * time.Hour

	// freshLifetime is how long after signing in somebody may change how accounts are protected.
	freshLifetime = 15 * time.Minute
)

type session struct {
	user generated.User

	value string

	expires time.Time

	// browser is a new cookie value, or empty when the browser is known already.
	browser string
}

// entry is a caller who has proved every factor that their account needs.
type entry struct {
	user generated.User

	provider *uuid.UUID

	// refund is the budget key to clear, or empty.
	refund string

	method string
}

func (handler *Handler) CreateSession(w http.ResponseWriter, r *http.Request) {
	const read = "SELECT id, name, administrator, coalesce(password_hash, $2) FROM users WHERE email = $1"

	ctx := r.Context()

	var body generated.SessionCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	email, err := Email(body.Email)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	user := generated.User{Email: email}
	hash := decoy

	err = handler.pool.QueryRow(ctx, read, email, decoy).Scan(&user.ID, &user.Name, &user.Administrator, &hash)

	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		httpapi.Fail(w, r, fmt.Errorf("read user: %w", err))

		return
	}

	key, budgets, err := handler.meter(r, email, user.ID)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if len(budgets) > 1 {
		budgets = append(budgets, Budget{Key: "account\n" + email, Uses: crowdLimit, Span: attemptWindow})
	}

	if err := handler.charge(ctx, budgets...); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	matches, hash, err := handler.check(ctx, user.ID, user.Name, body.Password, hash)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if !matches || user.ID == uuid.Nil {
		rejected := fault.New(
			http.StatusUnauthorized, "credentials_rejected", "The email address or password is incorrect.",
		)

		rejected.Subject = user.ID

		httpapi.Fail(w, r, rejected)

		return
	}

	var opened session
	var owed *challenge

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		unchanged, err := steady(ctx, tx, user.ID, hash)

		if err != nil {
			return err
		}

		if !unchanged {
			return fault.Conflict("conflict", "The password was changed by another request.")
		}

		opened, owed, err = handler.admit(ctx, tx, r, entry{user: user, refund: key, method: "password"})

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if owed != nil {
		handler.demand(w, r, *owed)

		return
	}

	handler.welcome(w, r, opened)
}

// steady holds the account until the transaction ends, so that a second factor cannot be added between the check and
// the new session. It reports whether the password is still the one that was checked.
func steady(ctx context.Context, tx pgx.Tx, user uuid.UUID, hash string) (bool, error) {
	const statement = "SELECT password_hash IS NOT DISTINCT FROM $2 FROM users WHERE id = $1 FOR SHARE"

	var same bool

	err := tx.QueryRow(ctx, statement, user, hash).Scan(&same)

	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}

	if err != nil {
		return false, fmt.Errorf("lock user: %w", err)
	}

	return same, nil
}

// admit opens a session, or a challenge when the account has a second factor. The caller holds the user's row.
func (handler *Handler) admit(
	ctx context.Context,
	tx pgx.Tx,
	r *http.Request,
	entry entry,
) (session, *challenge, error) {
	const statement = "SELECT EXISTS (SELECT 1 FROM second_factors WHERE user_id = $1 AND confirmed_at IS NOT NULL)"

	var protected bool

	if err := tx.QueryRow(ctx, statement, entry.user.ID).Scan(&protected); err != nil {
		return session{}, nil, fmt.Errorf("read second factors: %w", err)
	}

	if protected {
		if entry.refund != "" {
			if err := refund(ctx, tx, entry.refund); err != nil {
				return session{}, nil, err
			}
		}

		owed, err := handler.oblige(ctx, tx, entry)

		return session{}, owed, err
	}

	opened, err := enter(ctx, tx, r, entry)

	return opened, nil, err
}

// enter opens the session, remembers the browser, and records the sign-in.
func enter(ctx context.Context, tx pgx.Tx, r *http.Request, entry entry) (session, error) {
	if entry.refund != "" {
		if err := refund(ctx, tx, entry.refund); err != nil {
			return session{}, err
		}
	}

	opened, err := open(ctx, tx, entry.user, entry.provider)

	if err != nil {
		return session{}, err
	}

	if opened.browser, err = recognise(ctx, tx, r, entry.user.ID); err != nil {
		return session{}, err
	}

	principal := access.Principal{Kind: access.KindUser, ID: entry.user.ID, Name: entry.user.Name}
	details := map[string]any{"method": entry.method}

	if entry.provider != nil {
		details["providerId"] = entry.provider
	}

	return opened, audit.Write(access.Attach(ctx, principal), tx, audit.Record{
		Action: "session.created", Kind: "session", Resource: entry.user.ID, Details: details,
	})
}

func open(ctx context.Context, tx pgx.Tx, user generated.User, provider *uuid.UUID) (session, error) {
	const statement = `
		INSERT INTO sessions (id, user_id, digest, expires_at, provider_id) VALUES ($1, $2, $3, $4, $5)`

	id, err := uuid.NewV7()

	if err != nil {
		return session{}, fmt.Errorf("create session ID: %w", err)
	}

	lifetime := sessionLifetime

	if provider != nil {
		lifetime = providerLifetime

		var enabled bool

		// The lock makes a request that disables the provider wait, and then end this session too.
		row := tx.QueryRow(ctx, "SELECT enabled FROM identity_providers WHERE id = $1 FOR SHARE", provider)

		if err := row.Scan(&enabled); err != nil {
			return session{}, fmt.Errorf("read identity provider: %w", err)
		}

		if !enabled {
			return session{}, fault.Forbidden("This identity provider is disabled.")
		}
	}

	value, digest := credential.Generate("")

	expires := time.Now().UTC().Add(lifetime)

	if _, err := tx.Exec(ctx, statement, id, user.ID, digest, expires, provider); err != nil {
		return session{}, fmt.Errorf("create session: %w", err)
	}

	return session{user: user, value: value, expires: expires}, nil
}

// recognise remembers the browser for the account. It returns a new cookie value when the browser had none for it.
func recognise(ctx context.Context, tx pgx.Tx, r *http.Request, user uuid.UUID) (string, error) {
	const touch = "UPDATE known_browsers SET seen_at = now() WHERE digest = $1 AND user_id = $2"

	if cookie, err := r.Cookie(browserCookie); err == nil {
		tag, err := tx.Exec(ctx, touch, credential.Digest(cookie.Value), user)

		if err != nil {
			return "", fmt.Errorf("remember browser: %w", err)
		}

		if tag.RowsAffected() == 1 {
			return "", nil
		}
	}

	value, digest := credential.Generate("")

	if _, err := tx.Exec(ctx, "INSERT INTO known_browsers (digest, user_id) VALUES ($1, $2)", digest, user); err != nil {
		return "", fmt.Errorf("remember browser: %w", err)
	}

	return value, nil
}

func (handler *Handler) welcome(w http.ResponseWriter, r *http.Request, opened session) {
	handler.settle(w, opened)

	httpapi.Respond(w, r, http.StatusCreated, generated.Session{User: opened.user, ExpiresAt: opened.expires})
}

// settle sets the cookies of a new session.
func (handler *Handler) settle(w http.ResponseWriter, opened session) {
	handler.remember(w, sessionCookie, opened.value, opened.expires)

	if opened.browser != "" {
		handler.remember(w, browserCookie, opened.browser, time.Now().Add(browserLifetime))
	}
}

func (handler *Handler) remember(w http.ResponseWriter, name string, value string, expires time.Time) {
	mode := http.SameSiteStrictMode

	// A provider returns the person from another site, and a strict cookie would not come along.
	if name == flowCookie {
		mode = http.SameSiteLaxMode
	}

	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     "/api/",
		Expires:  expires,
		HttpOnly: true,
		Secure:   handler.origin.Scheme == "https",
		SameSite: mode,
	})
}

func (handler *Handler) forget(w http.ResponseWriter, name string) {
	handler.remember(w, name, "", time.Unix(1, 0))
}

func (handler *Handler) DeleteSession(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	principal := access.Current(ctx)

	if principal.Session == uuid.Nil {
		httpapi.Fail(w, r, fault.Conflict("no_session", "An API token has no session. Revoke the token instead."))

		return
	}

	var provider *uuid.UUID

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		row := tx.QueryRow(ctx, "DELETE FROM sessions WHERE id = $1 RETURNING provider_id", principal.Session)

		if err := row.Scan(&provider); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("end session: %w", err)
		}

		return audit.Write(ctx, tx, audit.Record{Action: "session.deleted", Kind: "session", Resource: principal.ID})
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	handler.forget(w, sessionCookie)

	if provider != nil {
		if address := handler.farewell(ctx, *provider); address != "" {
			httpapi.Respond(w, r, http.StatusOK, generated.SessionEnded{SignOutURL: address})

			return
		}
	}

	httpapi.Respond(w, r, http.StatusNoContent, nil)
}

// personal returns the signed-in user. An API token never manages how its owner signs in.
func personal(ctx context.Context) (access.Principal, error) {
	principal := access.Current(ctx)

	if principal.Kind != access.KindUser || principal.Session == uuid.Nil {
		return principal, fault.Forbidden("Only a signed-in user can do this.")
	}

	return principal, nil
}

// RequireFresh returns an error unless the caller is a signed-in user who proved who they are recently. Other domains
// use it for actions that need a fresh sign-in, such as revealing or destroying a datastore.
func RequireFresh(ctx context.Context, source database.Source) error {
	_, err := recent(ctx, source)

	return err
}

// recent returns the signed-in user when they proved who they are a short time ago. A session left open or stolen
// later must not change how accounts are protected.
func recent(ctx context.Context, source database.Source) (access.Principal, error) {
	principal, err := personal(ctx)

	if err != nil {
		return principal, err
	}

	fresh, err := fresh(ctx, source, principal.Session)

	if err != nil {
		return principal, err
	}

	if !fresh {
		return principal, fault.New(
			http.StatusForbidden, "fresh_sign_in_required",
			"To protect your account, this action needs a recent sign-in. Sign in again to continue.",
		)
	}

	return principal, nil
}

func fresh(ctx context.Context, source database.Source, session uuid.UUID) (bool, error) {
	const statement = "SELECT created_at > now() - $2 * interval '1 second' FROM sessions WHERE id = $1"

	var fresh bool

	err := source.QueryRow(ctx, statement, session, freshLifetime.Seconds()).Scan(&fresh)

	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}

	if err != nil {
		return false, fmt.Errorf("read session: %w", err)
	}

	return fresh, nil
}

// supervise returns the signed-in installation administrator.
func supervise(ctx context.Context) (access.Principal, error) {
	principal, err := personal(ctx)

	if err != nil {
		return principal, err
	}

	if !principal.Administrator {
		return principal, fault.Forbidden("Only an installation administrator can do this.")
	}

	return principal, nil
}
