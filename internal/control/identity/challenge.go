package identity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/credential"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

const (
	challengeCookie = "runtime_challenge"

	challengeLifetime = 5 * time.Minute

	challengeLimit = 5
)

// challenge is a sign-in that still owes its second factor.
type challenge struct {
	value string

	digest []byte

	user generated.User

	provider *uuid.UUID

	expires time.Time

	ceremony *webauthn.SessionData
}

func lapsed() *fault.Error {
	return fault.Conflict("challenge_expired", "This sign-in has expired. Start again.")
}

// oblige stores a new challenge.
func (handler *Handler) oblige(ctx context.Context, tx pgx.Tx, entry entry) (*challenge, error) {
	const statement = `
		INSERT INTO sign_in_challenges (digest, user_id, provider_id, expires_at) VALUES ($1, $2, $3, $4)`

	value, digest := credential.Generate("")

	owed := &challenge{
		value: value, digest: digest, user: entry.user, provider: entry.provider,
		expires: time.Now().UTC().Add(challengeLifetime),
	}

	if _, err := tx.Exec(ctx, statement, digest, owed.user.ID, owed.provider, owed.expires); err != nil {
		return nil, fmt.Errorf("create challenge: %w", err)
	}

	return owed, nil
}

// demand answers a correct password with the second factor that is still owed.
func (handler *Handler) demand(w http.ResponseWriter, r *http.Request, owed challenge) {
	response, err := handler.present(r.Context(), owed)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	handler.remember(w, challengeCookie, owed.value, owed.expires)

	httpapi.Respond(w, r, http.StatusAccepted, response)
}

// present describes the challenge and starts a passkey ceremony when the account has a passkey.
func (handler *Handler) present(ctx context.Context, owed challenge) (generated.SignInChallenge, error) {
	const codes = "SELECT EXISTS (SELECT 1 FROM recovery_codes WHERE user_id = $1 AND used_at IS NULL)"

	response := generated.SignInChallenge{ExpiresAt: owed.expires, Methods: []generated.SecondFactorKind{}}
	factors, err := confirmed(ctx, handler.pool, owed.user.ID)

	if err != nil {
		return response, err
	}

	if len(factors.authenticators) > 0 {
		response.Methods = append(response.Methods, generated.FactorTOTP)
	}

	if len(factors.passkeys) > 0 && handler.passkeys != nil {
		options, ceremony, err := handler.passkeys.BeginLogin(holder{owed.user, factors.passkeys})

		if err != nil {
			return response, fmt.Errorf("begin passkey sign-in: %w", err)
		}

		if err := handler.expect(ctx, owed.digest, ceremony); err != nil {
			return response, err
		}

		passkey, err := encode(options.Response)

		if err != nil {
			return response, err
		}

		response.Methods = append(response.Methods, generated.FactorPasskey)
		response.Passkey = &passkey
	}

	if err := handler.pool.QueryRow(ctx, codes, owed.user.ID).Scan(&response.RecoveryCodes); err != nil {
		return response, fmt.Errorf("read recovery codes: %w", err)
	}

	return response, nil
}

func (handler *Handler) expect(ctx context.Context, digest []byte, ceremony *webauthn.SessionData) error {
	const statement = "UPDATE sign_in_challenges SET ceremony = $2 WHERE digest = $1"

	if _, err := handler.pool.Exec(ctx, statement, digest, ceremony); err != nil {
		return fmt.Errorf("store passkey ceremony: %w", err)
	}

	return nil
}

// encode returns the options in the form that browsers parse.
func encode(options any) (map[string]any, error) {
	content, err := json.Marshal(options)

	if err != nil {
		return nil, fmt.Errorf("encode passkey options: %w", err)
	}

	var encoded map[string]any

	if err := json.Unmarshal(content, &encoded); err != nil {
		return nil, fmt.Errorf("encode passkey options: %w", err)
	}

	return encoded, nil
}

func (handler *Handler) GetSignInChallenge(w http.ResponseWriter, r *http.Request) {
	const statement = `
		SELECT c.expires_at, u.id, u.email, u.name FROM sign_in_challenges c JOIN users u ON u.id = c.user_id
		WHERE c.digest = $1 AND c.expires_at > now() AND c.failures < $2`

	ctx := r.Context()
	cookie, err := r.Cookie(challengeCookie)

	if err != nil {
		httpapi.Fail(w, r, lapsed())

		return
	}

	owed := challenge{digest: credential.Digest(cookie.Value)}

	err = handler.pool.QueryRow(ctx, statement, owed.digest, challengeLimit).Scan(
		&owed.expires, &owed.user.ID, &owed.user.Email, &owed.user.Name,
	)

	if errors.Is(err, pgx.ErrNoRows) {
		httpapi.Fail(w, r, lapsed())

		return
	}

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("read challenge: %w", err))

		return
	}

	response, err := handler.present(ctx, owed)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, response)
}

func (handler *Handler) AnswerSignInChallenge(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	var body generated.SignInAnswer

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	owed, err := handler.attempt(ctx, r)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	entrant := entry{user: owed.user, provider: owed.provider}

	if body.Code != nil {
		if entrant.refund, err = handler.ration(r, owed.user.ID); err != nil {
			httpapi.Fail(w, r, err)

			return
		}
	}

	var opened session

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		// The row lock orders this after any change to the account's factors.
		if _, err := tx.Exec(ctx, "SELECT 1 FROM users WHERE id = $1 FOR SHARE", owed.user.ID); err != nil {
			return fmt.Errorf("lock user: %w", err)
		}

		tag, err := tx.Exec(ctx, "DELETE FROM sign_in_challenges WHERE digest = $1", owed.digest)

		if err != nil {
			return fmt.Errorf("end challenge: %w", err)
		}

		if tag.RowsAffected() == 0 {
			return lapsed()
		}

		if entrant.method, err = handler.prove(ctx, tx, owed, body); err != nil {
			return err
		}

		opened, err = enter(ctx, tx, r, entrant)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	handler.forget(w, challengeCookie)
	handler.welcome(w, r, opened)
}

// attempt counts an answer before it is checked, so parallel answers cannot exceed the limit. It also ends the passkey
// ceremony, which makes its answer usable once.
func (handler *Handler) attempt(ctx context.Context, r *http.Request) (challenge, error) {
	const statement = `
		UPDATE sign_in_challenges c SET failures = failures + 1, ceremony = NULL FROM users u
		WHERE u.id = c.user_id AND c.digest = $1 AND c.expires_at > now() AND c.failures < $2
		RETURNING u.id, u.email, u.name, u.administrator, c.provider_id, old.ceremony`

	cookie, err := r.Cookie(challengeCookie)

	if err != nil {
		return challenge{}, lapsed()
	}

	owed := challenge{digest: credential.Digest(cookie.Value)}

	err = handler.pool.QueryRow(ctx, statement, owed.digest, challengeLimit).Scan(
		&owed.user.ID, &owed.user.Email, &owed.user.Name, &owed.user.Administrator, &owed.provider, &owed.ceremony,
	)

	if errors.Is(err, pgx.ErrNoRows) {
		return challenge{}, lapsed()
	}

	if err != nil {
		return challenge{}, fmt.Errorf("count answer: %w", err)
	}

	return owed, nil
}

// ration limits guesses at six digits across challenges. Passkeys and recovery codes cannot be guessed, so they stay
// available when somebody has used up the guesses.
func (handler *Handler) ration(r *http.Request, user uuid.UUID) (string, error) {
	key, budgets, err := handler.meter(r, "code\n"+user.String(), user)

	if err != nil {
		return "", err
	}

	if len(budgets) > 1 {
		budgets = append(budgets, Budget{Key: "code\n" + user.String(), Uses: codeLimit, Span: codeWindow})
	}

	return key, handler.charge(r.Context(), budgets...)
}

// prove checks the answer and uses it up. It returns the name of the method for the audit log.
func (handler *Handler) prove(
	ctx context.Context,
	tx pgx.Tx,
	owed challenge,
	body generated.SignInAnswer,
) (string, error) {
	rejected := fault.New(http.StatusUnauthorized, "code_rejected", "This code or passkey was not accepted.")
	rejected.Subject = owed.user.ID

	factors, err := confirmed(ctx, tx, owed.user.ID)

	if err != nil {
		return "", err
	}

	var accepted bool
	var method string

	switch {
	case body.Code != nil:
		method = "totp"
		accepted, err = handler.redeem(ctx, tx, factors.authenticators, *body.Code)
	case body.RecoveryCode != nil:
		method = "recovery_code"
		accepted, err = spend(ctx, tx, owed.user.ID, *body.RecoveryCode)
	case body.Passkey != nil:
		method = "passkey"
		accepted, err = handler.assert(ctx, tx, owed, factors.passkeys, *body.Passkey)
	}

	if err != nil {
		return "", err
	}

	if !accepted {
		return "", rejected
	}

	return method, nil
}
