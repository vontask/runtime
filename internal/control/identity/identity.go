// Package identity proves who is calling. It owns users, passwords, browser sessions, and token authentication.
package identity

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/build"
	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/credential"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

const (
	cookieName = "runtime_session"

	sessionLifetime = 7 * 24 * time.Hour

	failureLimit = 10
)

// Handler serves setup, sessions, and the caller's own account.
type Handler struct {
	pool *pgxpool.Pool

	origin *url.URL

	setup string
}

// NewHandler takes the server's public URL and the setup token. An empty setup token disables setup.
func NewHandler(pool *pgxpool.Pool, origin *url.URL, setup string) *Handler {
	return &Handler{pool: pool, origin: origin, setup: setup}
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

		return handler.token(r.Context(), value, unauthenticated)
	}

	cookie, err := r.Cookie(cookieName)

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

func (handler *Handler) token(ctx context.Context, value string, rejected *fault.Error) (access.Principal, error) {
	const touch = "UPDATE tokens SET last_used_at = now() WHERE id = $1"

	const read = `
		SELECT t.id, t.name, t.workspace_id, u.id, u.name,
			t.last_used_at IS NULL OR t.last_used_at < now() - interval '5 minutes',
			t.revoked_at IS NOT NULL, coalesce(t.expires_at <= now(), false)
		FROM tokens t JOIN users u ON u.id = t.owner_id
		WHERE t.digest = $1`

	principal := access.Principal{Kind: access.KindToken}

	var outdated, revoked, expired bool

	err := handler.pool.QueryRow(ctx, read, credential.Digest(value)).Scan(
		&principal.ID,
		&principal.Name,
		&principal.Workspace,
		&principal.Owner,
		&principal.OwnerName,
		&outdated,
		&revoked,
		&expired,
	)

	if errors.Is(err, pgx.ErrNoRows) {
		return access.Principal{}, rejected
	}

	if err != nil {
		return access.Principal{}, fmt.Errorf("read token: %w", err)
	}

	if revoked || expired {
		refused := *rejected
		refused.Reason = "credential_expired"

		if revoked {
			refused.Reason = "credential_revoked"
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

		opened, err = open(ctx, tx, user)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	handler.welcome(w, r, opened)
}

// Create inserts a user with a new ID. Hash is the result of Hash.
func Create(ctx context.Context, tx pgx.Tx, user generated.User, hash string) (generated.User, error) {
	const statement = "INSERT INTO users (id, email, name, administrator, password_hash) VALUES ($1, $2, $3, $4, $5)"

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

func (handler *Handler) CreateSession(w http.ResponseWriter, r *http.Request) {
	const read = "SELECT id, name, administrator, password_hash FROM users WHERE email = $1"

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

	address, _, err := net.SplitHostPort(r.RemoteAddr)

	if err != nil {
		address = r.RemoteAddr
	}

	key := credential.Digest(email + "\n" + address)

	// Counting before the check stops parallel guesses from exceeding the limit.
	if err := handler.count(ctx, key); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	user := generated.User{Email: email}
	hash := decoy

	err = handler.pool.QueryRow(ctx, read, email).Scan(&user.ID, &user.Name, &user.Administrator, &hash)

	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		httpapi.Fail(w, r, fmt.Errorf("read user: %w", err))

		return
	}

	matches, err := verify(ctx, body.Password, hash)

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

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "DELETE FROM sign_in_failures WHERE key = $1", key); err != nil {
			return fmt.Errorf("clear sign-in failures: %w", err)
		}

		opened, err = open(ctx, tx, user)

		if err != nil {
			return err
		}

		entrant := access.Attach(ctx, access.Principal{Kind: access.KindUser, ID: user.ID, Name: user.Name})

		return audit.Write(entrant, tx, audit.Record{Action: "session.created", Kind: "session", Resource: user.ID})
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	handler.welcome(w, r, opened)
}

func (handler *Handler) count(ctx context.Context, key []byte) error {
	const statement = `
		INSERT INTO sign_in_failures (key, failures, window_start) VALUES ($1, 1, now())
		ON CONFLICT (key) DO UPDATE SET
			failures = CASE WHEN sign_in_failures.window_start < now() - interval '15 minutes'
				THEN 1 ELSE sign_in_failures.failures + 1 END,
			window_start = CASE WHEN sign_in_failures.window_start < now() - interval '15 minutes'
				THEN now() ELSE sign_in_failures.window_start END
		RETURNING failures`

	var failures int

	if err := handler.pool.QueryRow(ctx, statement, key).Scan(&failures); err != nil {
		return fmt.Errorf("count sign-in attempts: %w", err)
	}

	if failures > failureLimit {
		return fault.New(http.StatusTooManyRequests, "rate_limited", "Too many attempts. Try again in 15 minutes.")
	}

	return nil
}

type session struct {
	user generated.User

	value string

	expires time.Time
}

func open(ctx context.Context, tx pgx.Tx, user generated.User) (session, error) {
	const statement = "INSERT INTO sessions (id, user_id, digest, expires_at) VALUES ($1, $2, $3, $4)"

	id, err := uuid.NewV7()

	if err != nil {
		return session{}, fmt.Errorf("create session ID: %w", err)
	}

	value, digest := credential.Generate("")

	expires := time.Now().UTC().Add(sessionLifetime)

	if _, err := tx.Exec(ctx, statement, id, user.ID, digest, expires); err != nil {
		return session{}, fmt.Errorf("create session: %w", err)
	}

	return session{user: user, value: value, expires: expires}, nil
}

func (handler *Handler) welcome(w http.ResponseWriter, r *http.Request, opened session) {
	handler.remember(w, opened.value, opened.expires)

	httpapi.Respond(w, r, http.StatusCreated, generated.Session{User: opened.user, ExpiresAt: opened.expires})
}

func (handler *Handler) remember(w http.ResponseWriter, value string, expires time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    value,
		Path:     "/api/",
		Expires:  expires,
		HttpOnly: true,
		Secure:   handler.origin.Scheme == "https",
		SameSite: http.SameSiteStrictMode,
	})
}

func (handler *Handler) DeleteSession(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	principal := access.Current(ctx)

	if principal.Session == uuid.Nil {
		httpapi.Fail(w, r, fault.Conflict("no_session", "An API token has no session. Revoke the token instead."))

		return
	}

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "DELETE FROM sessions WHERE id = $1", principal.Session); err != nil {
			return fmt.Errorf("end session: %w", err)
		}

		return audit.Write(ctx, tx, audit.Record{Action: "session.deleted", Kind: "session", Resource: principal.ID})
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	handler.remember(w, "", time.Unix(1, 0))

	httpapi.Respond(w, r, http.StatusNoContent, nil)
}

func (handler *Handler) ChangePassword(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	principal := access.Current(ctx)

	if principal.Kind != access.KindUser {
		httpapi.Fail(w, r, fault.Forbidden("Only a signed-in user can change a password."))

		return
	}

	var body generated.PasswordChange

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	err := handler.replace(ctx, principal, body)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusNoContent, nil)
}

func (handler *Handler) replace(ctx context.Context, principal access.Principal, body generated.PasswordChange) error {
	// A stolen session must not allow unlimited guesses at the current password.
	key := credential.Digest("password\n" + principal.ID.String())

	if err := handler.count(ctx, key); err != nil {
		return err
	}

	var current string

	row := handler.pool.QueryRow(ctx, "SELECT password_hash FROM users WHERE id = $1", principal.ID)

	if err := row.Scan(&current); err != nil {
		return fmt.Errorf("read password: %w", err)
	}

	matches, err := verify(ctx, body.CurrentPassword, current)

	if err != nil {
		return err
	}

	if !matches {
		return fault.New(http.StatusForbidden, "credentials_rejected", "The current password is incorrect.")
	}

	replacement, err := Hash(ctx, body.NewPassword)

	if err != nil {
		return err
	}

	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		const update = "UPDATE users SET password_hash = $2 WHERE id = $1 AND password_hash = $3"

		tag, err := tx.Exec(ctx, update, principal.ID, replacement, current)

		if err != nil {
			return fmt.Errorf("change password: %w", err)
		}

		if tag.RowsAffected() == 0 {
			return fault.Conflict("conflict", "The password was changed by another request.")
		}

		const end = "DELETE FROM sessions WHERE user_id = $1 AND id <> $2"

		if _, err := tx.Exec(ctx, end, principal.ID, principal.Session); err != nil {
			return fmt.Errorf("end other sessions: %w", err)
		}

		if _, err := tx.Exec(ctx, "DELETE FROM sign_in_failures WHERE key = $1", key); err != nil {
			return fmt.Errorf("clear sign-in failures: %w", err)
		}

		return audit.Write(ctx, tx, audit.Record{Action: "password.changed", Kind: "user", Resource: principal.ID})
	})
}

func (handler *Handler) GetPrincipal(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	principal := access.Current(ctx)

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
		SELECT w.id, w.slug, w.name, g.scope_id, g.environment_id, g.role
		FROM grants g JOIN workspaces w ON w.id = g.workspace_id
		WHERE g.subject_id = $1 ORDER BY w.slug, g.id`

	rows, err := handler.pool.Query(ctx, statement, subject)

	if err != nil {
		return nil, fmt.Errorf("read grants: %w", err)
	}

	defer rows.Close()

	workspaces := []generated.PrincipalAccess{}

	for rows.Next() {
		var workspace generated.PrincipalAccess
		var grant generated.PrincipalGrant

		err := rows.Scan(
			&workspace.WorkspaceID,
			&workspace.Slug,
			&workspace.Name,
			&grant.ScopeID,
			&grant.EnvironmentID,
			&grant.Role,
		)

		if err != nil {
			return nil, fmt.Errorf("read grants: %w", err)
		}

		grant.Permissions = access.Permissions(string(grant.Role))

		if count := len(workspaces); count == 0 || workspaces[count-1].WorkspaceID != workspace.WorkspaceID {
			workspaces = append(workspaces, workspace)
		}

		last := &workspaces[len(workspaces)-1]
		last.Grants = append(last.Grants, grant)
	}

	return workspaces, rows.Err()
}

// Prune removes expired sessions and old sign-in counters.
func Prune(ctx context.Context, source database.Source) error {
	if _, err := source.Exec(ctx, "DELETE FROM sessions WHERE expires_at < now()"); err != nil {
		return fmt.Errorf("prune sessions: %w", err)
	}

	const statement = "DELETE FROM sign_in_failures WHERE window_start < now() - interval '1 day'"

	if _, err := source.Exec(ctx, statement); err != nil {
		return fmt.Errorf("prune sign-in failures: %w", err)
	}

	return nil
}
