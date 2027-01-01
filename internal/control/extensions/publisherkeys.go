package extensions

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/extension"
)

var publisherPattern = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

type keyPosition struct {
	CreatedAt time.Time `json:"at"`
	ID        uuid.UUID `json:"id"`
}

func loadKey(ctx context.Context, source database.Source, keyID uuid.UUID) (generated.ExtensionPublisherKey, error) {
	const query = `SELECT id, publisher, public_key, fingerprint, label, created_at, author_kind, author_id,
		author_name, revoked_at FROM extension_publisher_keys WHERE id = $1`

	var key generated.ExtensionPublisherKey
	var authorKind string
	var authorID *uuid.UUID
	var authorName string
	var revokedAt *time.Time

	err := source.QueryRow(ctx, query, keyID).Scan(
		&key.ID, &key.Publisher, &key.PublicKey, &key.Fingerprint, &key.Label, &key.CreatedAt, &authorKind,
		&authorID, &authorName, &revokedAt,
	)

	if errors.Is(err, pgx.ErrNoRows) {
		return generated.ExtensionPublisherKey{}, fault.Missing("publisher key")
	}

	if err != nil {
		return generated.ExtensionPublisherKey{}, fmt.Errorf("read publisher key: %w", err)
	}

	key.Author = generated.Actor{Kind: generated.ActorKind(authorKind), ID: authorID, Name: authorName}
	key.Revoked = revokedAt != nil
	key.RevokedAt = revokedAt

	return key, nil
}

// ListExtensionPublisherKeys lists trusted publisher keys newest first.
func (handler *Handler) ListExtensionPublisherKeys(
	w http.ResponseWriter, r *http.Request, params generated.ListExtensionPublisherKeysParams,
) {
	ctx := r.Context()

	if err := requireAdministrator(ctx); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit(params.Limit)
	after, err := httpapi.Position[keyPosition](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var afterAt *time.Time
	var afterID *uuid.UUID

	if after != nil {
		afterAt = &after.CreatedAt
		afterID = &after.ID
	}

	const query = `
		SELECT id, created_at FROM extension_publisher_keys
		WHERE $1::timestamptz IS NULL OR (created_at, id) < ($1::timestamptz, $2::uuid)
		ORDER BY created_at DESC, id DESC LIMIT $3`

	rows, err := handler.pool.Query(ctx, query, afterAt, afterID, limit+1)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	positions := make([]keyPosition, 0, limit+1)

	for rows.Next() {
		var position keyPosition

		if err := rows.Scan(&position.ID, &position.CreatedAt); err != nil {
			rows.Close()
			httpapi.Fail(w, r, err)

			return
		}

		positions = append(positions, position)
	}

	if err := rows.Err(); err != nil {
		rows.Close()
		httpapi.Fail(w, r, err)

		return
	}

	rows.Close()

	chosen, next, err := httpapi.Paginate(positions, limit, func(item keyPosition) keyPosition {
		return item
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items := make([]generated.ExtensionPublisherKey, 0, len(chosen))

	for _, position := range chosen {
		key, err := loadKey(ctx, handler.pool, position.ID)

		if err != nil {
			httpapi.Fail(w, r, err)

			return
		}

		items = append(items, key)
	}

	httpapi.Respond(w, r, http.StatusOK, generated.ExtensionPublisherKeyPage{Items: items, NextCursor: next})
}

func parsePublicKey(text string) (ed25519.PublicKey, []byte, error) {
	public, err := extension.ParsePublicKey([]byte(text))

	if err != nil {
		return nil, nil, fault.Invalid("The public key is not a base64 Ed25519 public key or PKIX PEM public key.")
	}

	encoded, err := extension.EncodePublicKey(public)

	if err != nil {
		return nil, nil, err
	}

	return public, encoded, nil
}

// AddExtensionPublisherKey trusts an Ed25519 key for one publisher.
func (handler *Handler) AddExtensionPublisherKey(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	if err := requireAdministrator(ctx); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var body generated.ExtensionPublisherKeyCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if len(body.Publisher) > 64 || !publisherPattern.MatchString(body.Publisher) {
		httpapi.Fail(w, r, fault.Invalid("The publisher must be lowercase ASCII letters, digits, and single hyphens."))

		return
	}

	public, encoded, err := parsePublicKey(body.PublicKey)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	fingerprint := extension.KeyID(public)

	var added generated.ExtensionPublisherKey

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if err := lockPackageGraph(ctx, tx); err != nil {
			return err
		}

		const existingQuery = `SELECT id, revoked_at FROM extension_publisher_keys
			WHERE publisher = $1 AND fingerprint = $2 FOR UPDATE`

		var existingID uuid.UUID
		var revokedAt *time.Time

		err := tx.QueryRow(ctx, existingQuery, body.Publisher, fingerprint).Scan(&existingID, &revokedAt)

		author := access.Current(ctx)
		label := ""

		if body.Label != nil {
			label = *body.Label
		}

		switch {
		case err == nil && revokedAt == nil:
			return fault.Conflict(
				"publisher_key_exists", "This publisher key is already trusted for that publisher.",
			)
		case err == nil:
			const restore = `UPDATE extension_publisher_keys SET revoked_at = NULL, label = $2,
				created_at = now(), author_kind = $3, author_id = $4, author_name = $5 WHERE id = $1`

			if _, err := tx.Exec(
				ctx, restore, existingID, label, author.Kind, author.Identifier(), author.Name,
			); err != nil {
				return fmt.Errorf("restore publisher key: %w", err)
			}

			added, err = loadKey(ctx, tx, existingID)

			if err != nil {
				return err
			}
		case errors.Is(err, pgx.ErrNoRows):
			keyID, err := uuid.NewV7()

			if err != nil {
				return fmt.Errorf("create publisher key ID: %w", err)
			}

			const insert = `INSERT INTO extension_publisher_keys (id, publisher, public_key, fingerprint, label,
				author_kind, author_id, author_name) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`

			if _, err := tx.Exec(
				ctx, insert, keyID, body.Publisher, string(encoded), fingerprint, label,
				author.Kind, author.Identifier(), author.Name,
			); err != nil {
				return fmt.Errorf("store publisher key: %w", err)
			}

			added, err = loadKey(ctx, tx, keyID)

			if err != nil {
				return err
			}
		default:
			return fmt.Errorf("read publisher key: %w", err)
		}

		details := map[string]any{
			"publisher": body.Publisher, "fingerprint": fingerprint, "label": added.Label,
			"publisherKeyId": added.ID,
		}

		return writeAudit(ctx, tx, "extension.publisher_key.added", "extension", added.ID, details)
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusCreated, added)
}

// RemoveExtensionPublisherKey revokes a trusted publisher key.
func (handler *Handler) RemoveExtensionPublisherKey(
	w http.ResponseWriter, r *http.Request, keyID uuid.UUID,
) {
	ctx := r.Context()

	if err := requireAdministrator(ctx); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if err := lockPackageGraph(ctx, tx); err != nil {
			return err
		}

		const revoke = `UPDATE extension_publisher_keys SET revoked_at = now()
			WHERE id = $1 AND revoked_at IS NULL RETURNING publisher, fingerprint`

		var publisher string
		var fingerprint string

		err := tx.QueryRow(ctx, revoke, keyID).Scan(&publisher, &fingerprint)

		if errors.Is(err, pgx.ErrNoRows) {
			return fault.Missing("publisher key")
		}

		if err != nil {
			return fmt.Errorf("revoke publisher key: %w", err)
		}

		details := map[string]any{
			"publisher": publisher, "fingerprint": fingerprint, "publisherKeyId": keyID,
		}

		return writeAudit(ctx, tx, "extension.publisher_key.removed", "extension", keyID, details)
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	w.WriteHeader(http.StatusNoContent)
}
