// Package configuration owns drafts, publication, revisions, and effective configuration.
//
// The releases domain resolves a revision through ResolveRevision and stores content through StoreBlob. Every revision
// is created by Handler.Publish, whatever its origin, or by Movement.Publish when a scope moves.
package configuration

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/intake"
	"github.com/vontask/runtime/internal/control/secrets"
)

// Handler serves entries, drafts, revisions, and effective configuration.
type Handler struct {
	pool *pgxpool.Pool

	gate Gate

	vault *secrets.Vault

	policies intake.Policies
}

// NewHandler publishes directly when the gate is nil. The vault holds what conversions and extractions protect. Without
// policies, built-in detection examines what people enter.
func NewHandler(pool *pgxpool.Pool, gate Gate, vault *secrets.Vault, policies intake.Policies) *Handler {
	return &Handler{pool: pool, gate: gate, vault: vault, policies: policies}
}

// ReadSnapshot runs work against one consistent view of the database, so that several queries agree.
func ReadSnapshot(ctx context.Context, pool *pgxpool.Pool, work func(pgx.Tx) error) error {
	options := pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}

	return pgx.BeginTxFunc(ctx, pool, options, work)
}

// chooseRevision returns the requested revision, or the latest one when none was requested.
func chooseRevision(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	requested *int64,
) (int64, error) {
	var latest int64

	err := source.QueryRow(ctx, "SELECT revision FROM workspaces WHERE id = $1", workspace).Scan(&latest)

	if errors.Is(err, pgx.ErrNoRows) {
		return 0, fault.Missing("workspace")
	}

	if err != nil {
		return 0, fmt.Errorf("read latest revision: %w", err)
	}

	if requested == nil {
		return latest, nil
	}

	if *requested > latest || *requested < 0 {
		return 0, fault.Missing("revision")
	}

	return *requested, nil
}

// hideMissing names the resource the caller asked about instead of the scope that made it invisible.
func hideMissing(err error, resource string) error {
	var refused *fault.Error

	if errors.As(err, &refused) && refused.Status == http.StatusNotFound {
		return fault.Missing(resource)
	}

	return err
}

// checkText rejects characters that PostgreSQL cannot store or that would corrupt a log or terminal.
func checkText(name string, text string) error {
	if strings.ContainsFunc(text, func(letter rune) bool {
		return unicode.IsControl(letter) && letter != '\n' && letter != '\t' && letter != '\r'
	}) {
		return fault.Invalid("The " + name + " cannot contain control characters.")
	}

	return nil
}

// RequireApplication authorises an action on one application in one environment.
func RequireApplication(
	ctx context.Context,
	source database.Source,
	request access.Request,
) error {
	const statement = "SELECT kind = 'application' FROM scopes WHERE workspace_id = $1 AND id = $2"

	if request.Scope == uuid.Nil {
		return fault.Missing("application")
	}

	if err := access.Require(ctx, source, request); err != nil {
		return hideMissing(err, "application or environment")
	}

	var application bool

	if err := source.QueryRow(ctx, statement, request.Workspace, request.Scope).Scan(&application); err != nil {
		return fmt.Errorf("read application: %w", err)
	}

	if !application {
		return fault.Unprocessable("not_an_application", "This scope is not an application.")
	}

	return nil
}
