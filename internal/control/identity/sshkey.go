package identity

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rsa"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/ssh"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

const (
	// sshKeyLimit bounds the keys one account can hold.
	sshKeyLimit = 20

	sshKeyNameLimit = 100

	sshKeyLimitBytes = 8 << 10

	sshKeyMinRSA = 2048

	// keyUseInterval keeps SFTP key authentication from writing to the database on every request.
	keyUseInterval = 5 * time.Minute
)

// parsedSshKey is a validated OpenSSH public key in the form that is stored.
type parsedSshKey struct {
	algorithm   string
	fingerprint string
	publicKey   string
	comment     string
}

// parseSshPublicKey accepts one OpenSSH public key and refuses weak, certificate, and option-bearing lines.
func parseSshPublicKey(input string) (parsedSshKey, error) {
	var parsed parsedSshKey

	if len(input) == 0 || len(input) > sshKeyLimitBytes {
		return parsed, fault.Unprocessable("ssh_key_invalid", "Provide one OpenSSH public key of at most 8 KiB.")
	}

	public, comment, options, rest, err := ssh.ParseAuthorizedKey([]byte(strings.TrimSpace(input)))

	if err != nil || len(bytes.TrimSpace(rest)) > 0 || len(options) > 0 {
		return parsed, fault.Unprocessable("ssh_key_invalid", "Provide one OpenSSH public key line without options.")
	}

	if _, certificate := public.(*ssh.Certificate); certificate {
		return parsed, fault.Unprocessable("ssh_key_invalid", "Certificates are not accepted. Add the public key itself.")
	}

	cryptoKey, ok := public.(ssh.CryptoPublicKey)

	if !ok {
		return parsed, fault.Unprocessable("ssh_key_invalid", "The public key uses an unsupported algorithm.")
	}

	switch key := cryptoKey.CryptoPublicKey().(type) {
	case ed25519.PublicKey:
	case *rsa.PublicKey:
		if key.N.BitLen() < sshKeyMinRSA {
			return parsed, fault.Unprocessable("ssh_key_invalid", "RSA keys must have at least 2048 bits.")
		}
	case *ecdsa.PublicKey:
		if key.Curve.Params().BitSize < 256 {
			return parsed, fault.Unprocessable("ssh_key_invalid", "ECDSA keys must use P-256 or a stronger curve.")
		}
	default:
		return parsed, fault.Unprocessable("ssh_key_invalid", "The public key uses an unsupported algorithm.")
	}

	switch public.Type() {
	case ssh.KeyAlgoED25519, ssh.KeyAlgoRSA, ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521:
	default:
		return parsed, fault.Unprocessable("ssh_key_invalid", "The public key uses an unsupported algorithm.")
	}

	comment = strings.ToValidUTF8(comment, "")
	comment = strings.Map(func(character rune) rune {
		if character < 0x20 || character == 0x7f {
			return -1
		}

		return character
	}, comment)
	comment = strings.TrimSpace(comment)

	if utf8.RuneCountInString(comment) > sshKeyNameLimit {
		comment = string([]rune(comment)[:sshKeyNameLimit])
	}

	return parsedSshKey{
		algorithm:   public.Type(),
		fingerprint: ssh.FingerprintSHA256(public),
		publicKey:   strings.TrimSpace(string(ssh.MarshalAuthorizedKey(public))),
		comment:     comment,
	}, nil
}

func (handler *Handler) ListSSHKeys(w http.ResponseWriter, r *http.Request) {
	const statement = `
		SELECT id, name, algorithm, fingerprint, public_key, comment, created_at, expires_at, last_used_at
		FROM ssh_keys WHERE user_id = $1 ORDER BY created_at, id`

	ctx := r.Context()
	principal, err := personal(ctx)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	rows, err := handler.pool.Query(ctx, statement, principal.ID)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list SSH keys: %w", err))

		return
	}

	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (generated.SSHKey, error) {
		var key generated.SSHKey

		err := row.Scan(
			&key.ID, &key.Name, &key.Algorithm, &key.Fingerprint, &key.PublicKey, &key.Comment,
			&key.CreatedAt, &key.ExpiresAt, &key.LastUsedAt,
		)

		return key, err
	})

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list SSH keys: %w", err))

		return
	}

	if items == nil {
		items = []generated.SSHKey{}
	}

	httpapi.Respond(w, r, http.StatusOK, generated.SSHKeyList{Items: items})
}

func (handler *Handler) CreateSSHKey(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	var body generated.SSHKeyCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	name := strings.TrimSpace(body.Name)

	if name == "" || utf8.RuneCountInString(name) > sshKeyNameLimit {
		httpapi.Fail(w, r, fault.Invalid("Give the key a name of at most 100 characters."))

		return
	}

	if body.ExpiresAt != nil && !body.ExpiresAt.After(time.Now()) {
		httpapi.Fail(w, r, fault.Invalid("The key's expiry must be in the future."))

		return
	}

	parsed, err := parseSshPublicKey(body.PublicKey)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	id, err := uuid.NewV7()

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("create SSH key ID: %w", err))

		return
	}

	key := generated.SSHKey{
		ID: id, Name: name, Algorithm: parsed.algorithm, Fingerprint: parsed.fingerprint,
		PublicKey: parsed.publicKey, Comment: parsed.comment, ExpiresAt: body.ExpiresAt,
	}

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		principal, err := recent(ctx, tx)

		if err != nil {
			return err
		}

		var count int

		if err := tx.QueryRow(ctx, "SELECT count(*) FROM ssh_keys WHERE user_id = $1", principal.ID).Scan(&count); err != nil {
			return fmt.Errorf("count SSH keys: %w", err)
		}

		if count >= sshKeyLimit {
			return fault.Unprocessable(
				"ssh_key_limit", fmt.Sprintf("An account can have up to %d SSH keys. Remove one first.", sshKeyLimit),
			)
		}

		const insert = `
			INSERT INTO ssh_keys (id, user_id, name, algorithm, fingerprint, public_key, comment, expires_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING created_at`

		if err := tx.QueryRow(
			ctx, insert, id, principal.ID, name, parsed.algorithm, parsed.fingerprint, parsed.publicKey,
			parsed.comment, body.ExpiresAt,
		).Scan(&key.CreatedAt); err != nil {
			if database.Constraint(err) == "ssh_keys_user_id_fingerprint_key" {
				return fault.Conflict("ssh_key_exists", "That SSH key is already on your account.")
			}

			return fmt.Errorf("create SSH key: %w", err)
		}

		return audit.Write(ctx, tx, audit.Record{
			Action: "ssh_key.created", Kind: "ssh_key", Resource: id,
			Details: map[string]any{
				"name": name, "algorithm": parsed.algorithm, "fingerprint": parsed.fingerprint,
				"expiresAt": body.ExpiresAt,
			},
		})
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	w.Header().Set("Cache-Control", "no-store")
	httpapi.Respond(w, r, http.StatusCreated, key)
}

func (handler *Handler) DeleteSSHKey(w http.ResponseWriter, r *http.Request, sshKeyID uuid.UUID) {
	const remove = "DELETE FROM ssh_keys WHERE id = $1 AND user_id = $2 RETURNING name, algorithm, fingerprint"

	ctx := r.Context()

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		principal, err := recent(ctx, tx)

		if err != nil {
			return err
		}

		var name, algorithm, fingerprint string

		err = tx.QueryRow(ctx, remove, sshKeyID, principal.ID).Scan(&name, &algorithm, &fingerprint)

		if errors.Is(err, pgx.ErrNoRows) {
			return fault.Missing("SSH key")
		}

		if err != nil {
			return fmt.Errorf("delete SSH key: %w", err)
		}

		return audit.Write(ctx, tx, audit.Record{
			Action: "ssh_key.deleted", Kind: "ssh_key", Resource: sshKeyID,
			Details: map[string]any{"name": name, "algorithm": algorithm, "fingerprint": fingerprint},
		})
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusNoContent, nil)
}

// AuthenticateSftpPassword checks an account password for the SFTP gateway, with the same budgets as HTTP sign-in.
// It returns the credential marker that must still match on each later operation. It never opens a browser session.
func (handler *Handler) AuthenticateSftpPassword(
	ctx context.Context,
	remote string,
	email string,
	password string,
) (access.Principal, string, error) {
	normalised, err := Email(email)

	if err != nil {
		return access.Principal{}, "", fault.New(
			http.StatusUnauthorized, "credentials_rejected", "The email address or password is incorrect.",
		)
	}

	request, err := sftpRequest(ctx, remote)

	if err != nil {
		return access.Principal{}, "", err
	}

	const read = "SELECT id, name, administrator, coalesce(password_hash, $2) FROM users WHERE email = $1"

	var user generated.User

	// Stays in place when no account uses the address, which then costs as much as a wrong password.
	hash := decoy

	lookupErr := handler.pool.QueryRow(ctx, read, normalised, decoy).
		Scan(&user.ID, &user.Name, &user.Administrator, &hash)

	if lookupErr != nil && !errors.Is(lookupErr, pgx.ErrNoRows) {
		return access.Principal{}, "", fmt.Errorf("read user: %w", lookupErr)
	}

	key, budgets, err := handler.meter(request, normalised, user.ID)

	if err != nil {
		return access.Principal{}, "", err
	}

	if err := handler.charge(ctx, budgets...); err != nil {
		return access.Principal{}, "", err
	}

	matches, hash, err := handler.check(ctx, user.ID, user.Name, password, hash)

	if err != nil {
		return access.Principal{}, "", err
	}

	if !matches || user.ID == uuid.Nil {
		return access.Principal{}, "", fault.New(
			http.StatusUnauthorized, "credentials_rejected", "The email address or password is incorrect.",
		)
	}

	if err := refund(ctx, handler.pool, key); err != nil {
		return access.Principal{}, "", err
	}

	var protected bool

	if err := handler.pool.QueryRow(
		ctx, "SELECT EXISTS (SELECT 1 FROM second_factors WHERE user_id = $1 AND confirmed_at IS NOT NULL)", user.ID,
	).Scan(&protected); err != nil {
		return access.Principal{}, "", fmt.Errorf("read second factors: %w", err)
	}

	if protected {
		return access.Principal{}, "", fault.New(
			http.StatusForbidden, "second_factor_required",
			"This account has a second factor. Sign in to SFTP with an SSH key instead.",
		)
	}

	return access.Principal{Kind: access.KindUser, ID: user.ID, Name: user.Name, Administrator: user.Administrator}, hash, nil
}

// sftpRequest stands for an SFTP connection where the budgets of sign-in expect a request.
func sftpRequest(ctx context.Context, remote string) (*http.Request, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "/", nil)

	if err != nil {
		return nil, fmt.Errorf("prepare SFTP sign-in: %w", err)
	}

	request.RemoteAddr = remote

	return request, nil
}

// ChargeSftpFailure counts a refused SFTP sign-in, and fails once its source has used up what is recorded of them.
func (handler *Handler) ChargeSftpFailure(ctx context.Context, remote string) error {
	request, err := sftpRequest(ctx, remote)

	if err != nil {
		return err
	}

	return Spend(ctx, handler.pool, Budget{
		Key: "sftp failure\n" + origin(request), Uses: crowdLimit, Span: attemptWindow,
	})
}

// AuthenticateSftpSshKey finds the personal key that belongs to the named account and is still active.
func (handler *Handler) AuthenticateSftpSshKey(
	ctx context.Context,
	email string,
	fingerprint string,
) (access.Principal, uuid.UUID, error) {
	const find = `
		SELECT u.id, u.name, u.administrator, k.id
		FROM users u JOIN ssh_keys k ON k.user_id = u.id
		WHERE u.email = $1 AND k.fingerprint = $2 AND (k.expires_at IS NULL OR k.expires_at > now())`

	normalised, err := Email(email)

	if err != nil {
		return access.Principal{}, uuid.Nil, fault.New(
			http.StatusUnauthorized, "unauthenticated", "The SSH key is not accepted.",
		)
	}

	var principal access.Principal
	var keyID uuid.UUID

	err = handler.pool.QueryRow(ctx, find, normalised, fingerprint).
		Scan(&principal.ID, &principal.Name, &principal.Administrator, &keyID)

	if errors.Is(err, pgx.ErrNoRows) {
		return access.Principal{}, uuid.Nil, fault.New(
			http.StatusUnauthorized, "unauthenticated", "The SSH key is not accepted.",
		)
	}

	if err != nil {
		return access.Principal{}, uuid.Nil, fmt.Errorf("read SSH key: %w", err)
	}

	principal.Kind = access.KindUser

	if _, err := handler.pool.Exec(ctx, `
		UPDATE ssh_keys SET last_used_at = now()
		WHERE id = $1 AND (last_used_at IS NULL OR last_used_at < now() - $2 * interval '1 second')`,
		keyID, keyUseInterval.Seconds(),
	); err != nil {
		return access.Principal{}, uuid.Nil, fmt.Errorf("record SSH key use: %w", err)
	}

	return principal, keyID, nil
}

// VerifySftpPassword reports whether the password that authenticated a session still signs the account in. A second
// factor confirmed since ends the session, because a password alone would no longer be accepted.
func (handler *Handler) VerifySftpPassword(ctx context.Context, userID uuid.UUID, marker string) error {
	const read = `
		SELECT password_hash FROM users u WHERE id = $1 AND NOT EXISTS (
			SELECT 1 FROM second_factors f WHERE f.user_id = u.id AND f.confirmed_at IS NOT NULL)`

	var current *string

	err := handler.pool.QueryRow(ctx, read, userID).Scan(&current)

	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (current == nil || subtle.ConstantTimeCompare([]byte(*current), []byte(marker)) != 1)) {
		return fault.New(http.StatusUnauthorized, "unauthenticated", "The credential is no longer valid.")
	}

	if err != nil {
		return fmt.Errorf("verify SFTP password: %w", err)
	}

	return nil
}

// VerifySftpSshKey reports whether a personal key is still present, belongs to the user, and has not expired.
func (handler *Handler) VerifySftpSshKey(ctx context.Context, userID uuid.UUID, keyID uuid.UUID) error {
	const statement = `
		SELECT EXISTS (
			SELECT 1 FROM ssh_keys k JOIN users u ON u.id = k.user_id
			WHERE k.id = $1 AND k.user_id = $2 AND (k.expires_at IS NULL OR k.expires_at > now()))`

	var active bool

	if err := handler.pool.QueryRow(ctx, statement, keyID, userID).Scan(&active); err != nil {
		return fmt.Errorf("verify SFTP SSH key: %w", err)
	}

	if !active {
		return fault.New(http.StatusUnauthorized, "unauthenticated", "The credential is no longer valid.")
	}

	return nil
}
