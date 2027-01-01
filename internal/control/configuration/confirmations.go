package configuration

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// confirmationLifetime is how long a person may take to confirm what a preview showed.
const confirmationLifetime = 10 * time.Minute

// coverage is everything that a confirmation holds for.
type coverage struct {
	Draft *uuid.UUID `json:"draft"`

	Revision int64 `json:"revision"`

	Variables []disclosure `json:"variables"`
}

// disclosure is one exact secret version that a confirmation covers.
type disclosure struct {
	Entry uuid.UUID `json:"entry"`

	Secret *uuid.UUID `json:"secret"`

	Version *int `json:"version"`
}

// digestCoverage identifies the state that the conversion was measured on.
func (conversion conversion) digestCoverage() (string, error) {
	covered := coverage{Draft: conversion.draft, Revision: conversion.revision}

	for _, change := range conversion.changes {
		covered.Variables = append(covered.Variables, disclosure{*change.entry, change.secret, change.version})
	}

	slices.SortFunc(covered.Variables, func(left disclosure, right disclosure) int {
		return slices.Compare(left.Entry[:], right.Entry[:])
	})

	return hashDocument(covered)
}

// issueConfirmation returns a token that lets the current principal expose exactly this conversion once. Only its hash
// is stored.
func (handler *Handler) issueConfirmation(ctx context.Context, planned conversion) (string, time.Time, error) {
	const purge = "DELETE FROM conversion_confirmations WHERE workspace_id = $1 AND expires_at <= now()"

	const issue = `
		INSERT INTO conversion_confirmations (token, workspace_id, principal_id, coverage, expires_at)
		VALUES ($1, $2, $3, $4, $5)`

	covered, err := planned.digestCoverage()

	if err != nil {
		return "", time.Time{}, err
	}

	token := rand.Text()
	hash := sha256.Sum256([]byte(token))
	expiry := time.Now().Add(confirmationLifetime)

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, purge, planned.workspace); err != nil {
			return fmt.Errorf("remove expired confirmations: %w", err)
		}

		_, err := tx.Exec(ctx, issue, hash[:], planned.workspace, access.Current(ctx).ID, covered, expiry)

		if err != nil {
			return fmt.Errorf("store confirmation: %w", err)
		}

		return nil
	})

	return token, expiry, err
}

// checkConfirmation refuses to expose anything that the caller has not confirmed. It says nothing about a token that
// belongs to somebody else.
func (conversion conversion) checkConfirmation(ctx context.Context, source database.Source, token *string) error {
	const statement = `
		SELECT coverage FROM conversion_confirmations
		WHERE token = $1 AND workspace_id = $2 AND principal_id = $3 AND expires_at > now()`

	if conversion.target != generated.ConversionPlaintext {
		return nil
	}

	required := fault.Conflict(
		"confirmation_required",
		"Turning secrets into plaintext needs the confirmation of a preview that you requested in the last ten minutes.",
	)

	if token == nil {
		return required
	}

	var known string

	hash := sha256.Sum256([]byte(*token))
	row := source.QueryRow(ctx, statement, hash[:], conversion.workspace, access.Current(ctx).ID)
	err := row.Scan(&known)

	if errors.Is(err, pgx.ErrNoRows) {
		return required
	}

	if err != nil {
		return fmt.Errorf("read confirmation: %w", err)
	}

	covered, err := conversion.digestCoverage()

	if err != nil {
		return err
	}

	if known != covered {
		return fault.Conflict(
			"confirmation_stale",
			"The selection, a secret, the draft, or the configuration is no longer the one that was confirmed. "+
				"Request another preview.",
		)
	}

	return nil
}

// useConfirmation removes a checked confirmation. It returns ErrMoved when it was used or has expired since.
func (conversion conversion) useConfirmation(ctx context.Context, tx pgx.Tx, token string) error {
	const statement = "DELETE FROM conversion_confirmations WHERE token = $1 AND expires_at > now()"

	hash := sha256.Sum256([]byte(token))
	used, err := tx.Exec(ctx, statement, hash[:])

	if err != nil {
		return fmt.Errorf("use confirmation: %w", err)
	}

	if used.RowsAffected() == 0 {
		return ErrMoved
	}

	return nil
}
