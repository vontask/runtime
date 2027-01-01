package identity

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/credential"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/secrets"
)

const (
	factorLimit = 10

	recoveryCount = 10

	recoveryLength = 10

	recoveryGroup = 4
)

// AuthenticatorKeys is the shelf of the keys that authenticator apps share with Runtime.
var AuthenticatorKeys = secrets.Shelf{
	Name:     "authenticatorKeys",
	Table:    "second_factors",
	Kind:     "authenticator:",
	Identity: "'00000000-0000-0000-0000-000000000000'::uuid, id, 1",
	Present:  "kind = 'totp'",
}

// holder presents an account to the WebAuthn library.
type holder struct {
	user generated.User

	passkeys []webauthn.Credential
}

func (holder holder) WebAuthnID() []byte {
	return holder.user.ID[:]
}

func (holder holder) WebAuthnName() string {
	return holder.user.Email
}

func (holder holder) WebAuthnDisplayName() string {
	return holder.user.Name
}

func (holder holder) WebAuthnCredentials() []webauthn.Credential {
	return holder.passkeys
}

type authenticator struct {
	id uuid.UUID

	sealed secrets.Envelope
}

type factors struct {
	authenticators []authenticator

	passkeys []webauthn.Credential
}

// confirmed returns the factors that protect the account.
func confirmed(ctx context.Context, source database.Source, user uuid.UUID) (factors, error) {
	const statement = `
		SELECT id, kind, ciphertext, nonce, wrapped_key, key_nonce, coalesce(key_id, ''), credential
		FROM second_factors WHERE user_id = $1 AND confirmed_at IS NOT NULL ORDER BY id`

	var found factors

	rows, err := source.Query(ctx, statement, user)

	if err != nil {
		return found, fmt.Errorf("read second factors: %w", err)
	}

	var kind generated.SecondFactorKind
	var app authenticator
	var passkey *webauthn.Credential

	columns := []any{
		&app.id, &kind, &app.sealed.Ciphertext, &app.sealed.Nonce, &app.sealed.Wrapped, &app.sealed.Binding,
		&app.sealed.KeyID, &passkey,
	}

	_, err = pgx.ForEachRow(rows, columns, func() error {
		if kind == generated.FactorTOTP {
			found.authenticators = append(found.authenticators, app)
		}

		if passkey != nil {
			found.passkeys = append(found.passkeys, *passkey)
		}

		passkey = nil

		return nil
	})

	if err != nil {
		return found, fmt.Errorf("read second factors: %w", err)
	}

	return found, nil
}

// redeem accepts a code of any of the apps, once. The step only ever rises, so two requests cannot use one code.
func (handler *Handler) redeem(ctx context.Context, tx pgx.Tx, apps []authenticator, code string) (bool, error) {
	const statement = "UPDATE second_factors SET step = $2, last_used_at = now() WHERE id = $1 AND step < $2"

	for _, app := range apps {
		secret, err := handler.vault.Unseal(ctx, AuthenticatorKeys, uuid.Nil, app.id, 1, app.sealed)

		if err != nil {
			return false, fmt.Errorf("open authenticator key: %w", err)
		}

		step, err := match(secret, code, time.Now())

		if err != nil {
			return false, err
		}

		if step == 0 {
			continue
		}

		tag, err := tx.Exec(ctx, statement, app.id, step)

		if err != nil {
			return false, fmt.Errorf("use authenticator code: %w", err)
		}

		if tag.RowsAffected() == 1 {
			return true, nil
		}
	}

	return false, nil
}

// spend uses up a recovery code.
func spend(ctx context.Context, tx pgx.Tx, user uuid.UUID, code string) (bool, error) {
	const statement = `
		UPDATE recovery_codes SET used_at = now() WHERE user_id = $1 AND digest = $2 AND used_at IS NULL`

	tag, err := tx.Exec(ctx, statement, user, credential.Digest(canonical(code)))

	if err != nil {
		return false, fmt.Errorf("use recovery code: %w", err)
	}

	return tag.RowsAffected() == 1, nil
}

// canonical undoes how people type and separate a recovery code.
func canonical(code string) string {
	return strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(code))
}

// assert checks a passkey's answer to the ceremony of this challenge.
func (handler *Handler) assert(
	ctx context.Context,
	tx pgx.Tx,
	owed challenge,
	passkeys []webauthn.Credential,
	answer map[string]any,
) (bool, error) {
	const statement = "UPDATE second_factors SET credential = $2, last_used_at = now() WHERE credential_id = $1"

	if handler.passkeys == nil || owed.ceremony == nil {
		return false, nil
	}

	content, err := json.Marshal(answer)

	if err != nil {
		return false, nil //nolint:nilerr // A passkey that does not verify is a wrong answer.
	}

	parsed, err := protocol.ParseCredentialRequestResponseBytes(content)

	if err != nil {
		return false, nil //nolint:nilerr // A passkey that does not verify is a wrong answer.
	}

	passkey, err := handler.passkeys.ValidateLogin(holder{owed.user, passkeys}, *owed.ceremony, parsed)

	// A counter that went backwards means that somebody has copied the key.
	if err != nil || passkey.Authenticator.CloneWarning {
		return false, nil //nolint:nilerr // A passkey that does not verify is a wrong answer.
	}

	if _, err := tx.Exec(ctx, statement, passkey.ID, passkey); err != nil {
		return false, fmt.Errorf("record passkey use: %w", err)
	}

	return true, nil
}

func (handler *Handler) GetAccountSecurity(w http.ResponseWriter, r *http.Request) {
	const account = `
		SELECT password_hash IS NOT NULL,
			(SELECT count(*) FROM recovery_codes WHERE user_id = $1 AND used_at IS NULL)
		FROM users WHERE id = $1`

	const listed = `
		SELECT id, kind, name, created_at, last_used_at FROM second_factors
		WHERE user_id = $1 AND confirmed_at IS NOT NULL ORDER BY id`

	const linked = `
		SELECT i.id, i.provider_id, p.name, i.email, i.created_at, i.last_used_at
		FROM identities i JOIN identity_providers p ON p.id = i.provider_id WHERE i.user_id = $1 ORDER BY p.name`

	ctx := r.Context()
	principal, err := personal(ctx)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	response := generated.AccountSecurity{PasskeysAvailable: handler.passkeys != nil}

	err = handler.pool.QueryRow(ctx, account, principal.ID).Scan(&response.Password, &response.RecoveryCodes)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("read account: %w", err))

		return
	}

	if response.Fresh, err = fresh(ctx, handler.pool, principal.Session); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	rows, err := handler.pool.Query(ctx, listed, principal.ID)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list second factors: %w", err))

		return
	}

	response.SecondFactors, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (generated.SecondFactor, error) {
		var factor generated.SecondFactor

		err := row.Scan(&factor.ID, &factor.Kind, &factor.Name, &factor.CreatedAt, &factor.LastUsedAt)

		return factor, err
	})

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list second factors: %w", err))

		return
	}

	if rows, err = handler.pool.Query(ctx, linked, principal.ID); err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list identities: %w", err))

		return
	}

	response.Identities, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (generated.LinkedIdentity, error) {
		var identity generated.LinkedIdentity

		err := row.Scan(
			&identity.ID, &identity.ProviderID, &identity.ProviderName, &identity.Email, &identity.CreatedAt,
			&identity.LastUsedAt,
		)

		return identity, err
	})

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list identities: %w", err))

		return
	}

	httpapi.Respond(w, r, http.StatusOK, response)
}

func (handler *Handler) CreateSecondFactor(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	var body generated.SecondFactorCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var setup generated.SecondFactorSetup

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		setup, err = handler.prepare(ctx, tx, body)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	w.Header().Set("Cache-Control", "no-store")
	httpapi.Respond(w, r, http.StatusCreated, setup)
}

// prepare stores a factor that protects nothing yet. It replaces one that was prepared before and never confirmed.
func (handler *Handler) prepare(
	ctx context.Context,
	tx pgx.Tx,
	body generated.SecondFactorCreate,
) (generated.SecondFactorSetup, error) {
	const clear = "DELETE FROM second_factors WHERE user_id = $1 AND confirmed_at IS NULL"

	const app = `
		INSERT INTO second_factors (id, user_id, kind, name, ciphertext, nonce, wrapped_key, key_nonce, key_id)
		VALUES ($1, $2, 'totp', $3, $4, $5, $6, $7, $8)`

	const passkey = `
		INSERT INTO second_factors (id, user_id, kind, name, ceremony) VALUES ($1, $2, 'passkey', $3, $4)`

	var setup generated.SecondFactorSetup

	principal, err := recent(ctx, tx)

	if err != nil {
		return setup, err
	}

	user, err := secure(ctx, tx, principal.ID)

	if err != nil {
		return setup, err
	}

	if _, err := tx.Exec(ctx, clear, user.ID); err != nil {
		return setup, fmt.Errorf("clear unconfirmed factors: %w", err)
	}

	existing, err := confirmed(ctx, tx, user.ID)

	if err != nil {
		return setup, err
	}

	if len(existing.authenticators)+len(existing.passkeys) >= factorLimit {
		return setup, fault.Conflict(
			"second_factor_limit", fmt.Sprintf("An account can have up to %d second factors.", factorLimit),
		)
	}

	if setup.ID, err = uuid.NewV7(); err != nil {
		return setup, fmt.Errorf("create factor ID: %w", err)
	}

	if body.Kind == generated.FactorTOTP {
		secret := mint()
		issuer := "Runtime " + handler.origin.Host

		if handler.applicationName != nil {
			name, err := handler.applicationName(ctx, tx)

			if err != nil {
				return setup, err
			}

			if name != "" {
				issuer = name + " " + handler.origin.Host
			}
		}

		address := describe(issuer, user.Email, secret)

		setup.Secret = &secret
		setup.URI = &address

		sealed, err := handler.vault.Seal(ctx, tx, AuthenticatorKeys, uuid.Nil, setup.ID, 1, secret)

		if err != nil {
			return setup, fmt.Errorf("seal authenticator key: %w", err)
		}

		_, err = tx.Exec(
			ctx, app, setup.ID, user.ID, body.Name, sealed.Ciphertext, sealed.Nonce, sealed.Wrapped, sealed.Binding,
			sealed.KeyID,
		)

		if err != nil {
			return setup, fmt.Errorf("store second factor: %w", err)
		}
	} else {
		if handler.passkeys == nil {
			return setup, fault.Conflict(
				"passkeys_unavailable", "Passkeys are available only when Runtime has a host name and uses HTTPS.",
			)
		}

		exclusions := make([]protocol.CredentialDescriptor, len(existing.passkeys))

		for index, known := range existing.passkeys {
			exclusions[index] = known.Descriptor()
		}

		options, ceremony, err := handler.passkeys.BeginRegistration(
			holder{user, existing.passkeys}, webauthn.WithExclusions(exclusions),
		)

		if err != nil {
			return setup, fmt.Errorf("begin passkey registration: %w", err)
		}

		encoded, err := encode(options.Response)

		if err != nil {
			return setup, err
		}

		setup.Passkey = &encoded

		if _, err := tx.Exec(ctx, passkey, setup.ID, user.ID, body.Name, ceremony); err != nil {
			return setup, fmt.Errorf("store second factor: %w", err)
		}
	}

	return setup, audit.Write(ctx, tx, audit.Record{
		Action:   "second_factor.prepared",
		Kind:     "second_factor",
		Resource: setup.ID,
		Details:  map[string]any{"kind": body.Kind, "name": body.Name},
	})
}

// secure locks the account while its protection changes.
func secure(ctx context.Context, tx pgx.Tx, id uuid.UUID) (generated.User, error) {
	user := generated.User{ID: id}

	row := tx.QueryRow(ctx, "SELECT email, name, administrator FROM users WHERE id = $1 FOR UPDATE", id)

	if err := row.Scan(&user.Email, &user.Name, &user.Administrator); err != nil {
		return user, fmt.Errorf("lock user: %w", err)
	}

	return user, nil
}

func (handler *Handler) ConfirmSecondFactor(w http.ResponseWriter, r *http.Request, id uuid.UUID) {
	ctx := r.Context()

	var body generated.SecondFactorConfirm

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	codes := []string{}

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		principal, err := recent(ctx, tx)

		if err != nil {
			return err
		}

		user, err := secure(ctx, tx, principal.ID)

		if err != nil {
			return err
		}

		existing, err := confirmed(ctx, tx, user.ID)

		if err != nil {
			return err
		}

		if err := handler.confirm(ctx, tx, user, id, body); err != nil {
			return err
		}

		if len(existing.authenticators)+len(existing.passkeys) == 0 {
			if codes, err = replenish(ctx, tx, user.ID); err != nil {
				return err
			}
		}

		// Sessions and sign-ins from before the change never proved this factor.
		return revoke(ctx, tx, user.ID, principal.Session)
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	w.Header().Set("Cache-Control", "no-store")
	httpapi.Respond(w, r, http.StatusOK, generated.RecoveryCodes{Codes: codes})
}

// confirm activates a prepared factor after the app or passkey has shown that it works.
func (handler *Handler) confirm(
	ctx context.Context,
	tx pgx.Tx,
	user generated.User,
	id uuid.UUID,
	body generated.SecondFactorConfirm,
) error {
	const read = `
		SELECT kind, name, ciphertext, nonce, wrapped_key, key_nonce, coalesce(key_id, ''), ceremony
		FROM second_factors
		WHERE id = $1 AND user_id = $2 AND confirmed_at IS NULL AND created_at > now() - interval '15 minutes'`

	const update = `
		UPDATE second_factors SET confirmed_at = now(), ceremony = NULL, step = $2, credential_id = $3, credential = $4
		WHERE id = $1`

	var kind generated.SecondFactorKind
	var name string
	var sealed secrets.Envelope
	var ceremony *webauthn.SessionData

	err := tx.QueryRow(ctx, read, id, user.ID).Scan(
		&kind, &name, &sealed.Ciphertext, &sealed.Nonce, &sealed.Wrapped, &sealed.Binding, &sealed.KeyID, &ceremony,
	)

	if errors.Is(err, pgx.ErrNoRows) {
		return fault.Missing("second factor")
	}

	if err != nil {
		return fmt.Errorf("read second factor: %w", err)
	}

	var step int64
	var key []byte
	var passkey *webauthn.Credential

	if kind == generated.FactorTOTP {
		if body.Code == nil {
			return fault.Invalid("Send the code that the authenticator app shows.")
		}

		secret, err := handler.vault.Unseal(ctx, AuthenticatorKeys, uuid.Nil, id, 1, sealed)

		if err != nil {
			return fmt.Errorf("open authenticator key: %w", err)
		}

		if step, err = match(secret, *body.Code, time.Now()); err != nil {
			return err
		}

		if step == 0 {
			return fault.Unprocessable("code_rejected", "The code is not correct. Check the clock of your device.")
		}
	} else {
		if passkey = handler.register(user, ceremony, body.Passkey); passkey == nil {
			return fault.Unprocessable("code_rejected", "The passkey could not be verified. Try again.")
		}

		key = passkey.ID
	}

	_, err = tx.Exec(ctx, update, id, step, key, passkey)

	if database.Constraint(err) == "second_factors_credential_id_key" {
		return fault.Conflict("passkey_exists", "This passkey already belongs to an account.")
	}

	if err != nil {
		return fmt.Errorf("confirm second factor: %w", err)
	}

	return audit.Write(ctx, tx, audit.Record{
		Action:   "second_factor.created",
		Kind:     "second_factor",
		Resource: id,
		Details:  map[string]any{"kind": kind, "name": name},
	})
}

// register returns the new passkey, or nil when the browser's answer does not fit the ceremony.
func (handler *Handler) register(
	user generated.User,
	ceremony *webauthn.SessionData,
	answer *map[string]any,
) *webauthn.Credential {
	if handler.passkeys == nil || ceremony == nil || answer == nil {
		return nil
	}

	content, err := json.Marshal(*answer)

	if err != nil {
		return nil
	}

	parsed, err := protocol.ParseCredentialCreationResponseBytes(content)

	if err != nil {
		return nil
	}

	passkey, err := handler.passkeys.CreateCredential(holder{user: user}, *ceremony, parsed)

	if err != nil {
		return nil
	}

	return passkey
}

// replenish replaces every recovery code. Only digests are stored, and a fast hash suffices for 80 random bits.
func replenish(ctx context.Context, tx pgx.Tx, user uuid.UUID) ([]string, error) {
	const statement = "INSERT INTO recovery_codes (user_id, digest) SELECT $1, unnest($2::bytea[])"

	codes := make([]string, recoveryCount)
	digests := make([][]byte, recoveryCount)

	for index := range codes {
		random := make([]byte, recoveryLength)

		_, _ = rand.Read(random)

		code := base.EncodeToString(random)
		groups := slices.Collect(slices.Chunk([]byte(code), recoveryGroup))

		codes[index] = string(bytes.Join(groups, []byte("-")))
		digests[index] = credential.Digest(code)
	}

	if _, err := tx.Exec(ctx, "DELETE FROM recovery_codes WHERE user_id = $1", user); err != nil {
		return nil, fmt.Errorf("remove recovery codes: %w", err)
	}

	if _, err := tx.Exec(ctx, statement, user, digests); err != nil {
		return nil, fmt.Errorf("store recovery codes: %w", err)
	}

	return codes, nil
}

// revoke ends the account's sessions except one, and every unfinished sign-in.
func revoke(ctx context.Context, tx pgx.Tx, user uuid.UUID, kept uuid.UUID) error {
	if _, err := tx.Exec(ctx, "DELETE FROM sessions WHERE user_id = $1 AND id <> $2", user, kept); err != nil {
		return fmt.Errorf("end sessions: %w", err)
	}

	if _, err := tx.Exec(ctx, "DELETE FROM sign_in_challenges WHERE user_id = $1", user); err != nil {
		return fmt.Errorf("end challenges: %w", err)
	}

	return nil
}

func (handler *Handler) DeleteSecondFactor(w http.ResponseWriter, r *http.Request, id uuid.UUID) {
	const remove = `
		DELETE FROM second_factors WHERE id = $1 AND user_id = $2 AND confirmed_at IS NOT NULL RETURNING kind, name`

	// Recovery codes answer for a second factor, so they go with the last one.
	const clear = `
		DELETE FROM recovery_codes WHERE user_id = $1
			AND NOT EXISTS (SELECT 1 FROM second_factors WHERE user_id = $1 AND confirmed_at IS NOT NULL)`

	ctx := r.Context()

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		principal, err := recent(ctx, tx)

		if err != nil {
			return err
		}

		if _, err := secure(ctx, tx, principal.ID); err != nil {
			return err
		}

		var kind, name string

		err = tx.QueryRow(ctx, remove, id, principal.ID).Scan(&kind, &name)

		if errors.Is(err, pgx.ErrNoRows) {
			return fault.Missing("second factor")
		}

		if err != nil {
			return fmt.Errorf("remove second factor: %w", err)
		}

		if _, err := tx.Exec(ctx, clear, principal.ID); err != nil {
			return fmt.Errorf("remove recovery codes: %w", err)
		}

		return audit.Write(ctx, tx, audit.Record{
			Action:   "second_factor.deleted",
			Kind:     "second_factor",
			Resource: id,
			Details:  map[string]any{"kind": kind, "name": name},
		})
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusNoContent, nil)
}

func (handler *Handler) ReplaceRecoveryCodes(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	var codes []string

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		principal, err := recent(ctx, tx)

		if err != nil {
			return err
		}

		if _, err := secure(ctx, tx, principal.ID); err != nil {
			return err
		}

		existing, err := confirmed(ctx, tx, principal.ID)

		if err != nil {
			return err
		}

		if len(existing.authenticators)+len(existing.passkeys) == 0 {
			return fault.Conflict("no_second_factor", "Add a second factor first.")
		}

		if codes, err = replenish(ctx, tx, principal.ID); err != nil {
			return err
		}

		return audit.Write(ctx, tx, audit.Record{
			Action: "recovery_codes.replaced", Kind: "user", Resource: principal.ID,
		})
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	w.Header().Set("Cache-Control", "no-store")
	httpapi.Respond(w, r, http.StatusCreated, generated.RecoveryCodes{Codes: codes})
}
