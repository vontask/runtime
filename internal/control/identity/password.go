package identity

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/argon2"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

const (
	saltLength = 16

	keyLength = 32

	memoryKiB = 46 * 1024

	hashPasses = 1

	hashThreads = 1
)

// hashing bounds the memory and processor time that concurrent sign-ins can use.
var hashing = make(chan struct{}, 4)

// decoy gives an unknown email address the same cost as a wrong password.
const decoy = "$argon2id$v=19$m=47104,t=1,p=1$AAAAAAAAAAAAAAAAAAAAAA$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

// Hash returns an encoded argon2id hash.
func Hash(ctx context.Context, password string) (string, error) {
	salt := make([]byte, saltLength)

	_, _ = rand.Read(salt)

	key, err := derive(ctx, password, salt)

	if err != nil {
		return "", err
	}

	encoding := base64.RawStdEncoding

	return fmt.Sprintf(
		"$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, memoryKiB, hashPasses, hashThreads,
		encoding.EncodeToString(salt), encoding.EncodeToString(key),
	), nil
}

func verify(ctx context.Context, password string, encoded string) (bool, error) {
	prefix := fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$", argon2.Version, memoryKiB, hashPasses, hashThreads)

	// Changing the cost needs a migration path for hashes stored with the earlier parameters.
	remainder, known := strings.CutPrefix(encoded, prefix)

	if !known {
		return false, errors.New("unsupported password hash parameters")
	}

	first, second, _ := strings.Cut(remainder, "$")
	salt, invalid := base64.RawStdEncoding.DecodeString(first)
	expected, malformed := base64.RawStdEncoding.DecodeString(second)

	if invalid != nil || malformed != nil || len(expected) != keyLength {
		return false, errors.New("malformed password hash")
	}

	actual, err := derive(ctx, password, salt)

	if err != nil {
		return false, err
	}

	return subtle.ConstantTimeCompare(actual, expected) == 1, nil
}

func derive(ctx context.Context, password string, salt []byte) ([]byte, error) {
	release, err := reserve(ctx)

	if err != nil {
		return nil, err
	}

	defer release()

	return argon2.IDKey([]byte(password), salt, hashPasses, memoryKiB, hashThreads, keyLength), nil
}

// reserve waits for one of the places that bound concurrent hashing. The caller must call the returned function.
func reserve(ctx context.Context) (func(), error) {
	select {
	case hashing <- struct{}{}:
		return func() { <-hashing }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (handler *Handler) ChangePassword(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	principal, err := personal(ctx)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var body generated.PasswordChange

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if err := handler.replace(ctx, principal, body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusNoContent, nil)
}

func (handler *Handler) replace(ctx context.Context, principal access.Principal, body generated.PasswordChange) error {
	// A stolen session must not allow unlimited guesses at the current password.
	key := "password\n" + principal.ID.String()

	if err := Spend(ctx, handler.pool, Budget{Key: key, Uses: guessLimit, Span: attemptWindow}); err != nil {
		return err
	}

	var current *string

	row := handler.pool.QueryRow(ctx, "SELECT password_hash FROM users WHERE id = $1", principal.ID)

	if err := row.Scan(&current); err != nil {
		return fmt.Errorf("read password: %w", err)
	}

	if current == nil {
		return fault.Conflict("no_password", "This account has no password. An administrator can issue a reset code.")
	}

	matches, hash, err := handler.check(ctx, principal.ID, principal.Name, body.CurrentPassword, *current)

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

		tag, err := tx.Exec(ctx, update, principal.ID, replacement, hash)

		if err != nil {
			return fmt.Errorf("change password: %w", err)
		}

		if tag.RowsAffected() == 0 {
			return fault.Conflict("conflict", "The password was changed by another request.")
		}

		if err := revoke(ctx, tx, principal.ID, principal.Session); err != nil {
			return err
		}

		if err := refund(ctx, tx, key); err != nil {
			return err
		}

		return audit.Write(ctx, tx, audit.Record{Action: "password.changed", Kind: "user", Resource: principal.ID})
	})
}
