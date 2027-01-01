// Package discovery keeps what agents found beside the files of a release, and imports it into drafts. Nothing here
// changes configuration by itself.
package discovery

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/assets"
	"github.com/vontask/runtime/internal/control/bundles"
	"github.com/vontask/runtime/internal/control/configuration"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/secrets"
)

const (
	cleanInterval = 10 * time.Minute

	// cleanBatch bounds how many rows one statement of the cleaning touches.
	cleanBatch = 5000
)

// Contents is the shelf of the collected text.
var Contents = secrets.Shelf{
	Name:     "discoveredContent",
	Table:    "discovery_files",
	Kind:     "discovery:",
	Identity: "workspace_id, id, version",
	Present:  "ciphertext IS NOT NULL",
}

// Refresher gives agents a new policy bundle once the transaction commits.
type Refresher interface {
	Refresh(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, agents []uuid.UUID) error
}

// Uploads brings files from machines into asset storage.
type Uploads interface {
	RequestContent(ctx context.Context, tx pgx.Tx, wish assets.Wish) (assets.Errand, error)

	WithdrawContent(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, holder string, reference uuid.UUID) error
}

// Options holds what discovery borrows from the rest of the control plane.
type Options struct {
	Vault *secrets.Vault

	// Refresher tells agents about a requested search. Without one, they learn of it with their next bundle.
	Refresher Refresher

	// Uploads receives the binaries that somebody imports. Without it, their content has to be uploaded by hand.
	Uploads Uploads

	// Drafts receives what somebody imports.
	Drafts *configuration.Handler

	Logger *slog.Logger
}

// Handler serves the discovery endpoints, and stores what agents send.
type Handler struct {
	pool *pgxpool.Pool

	vault *secrets.Vault

	refresher Refresher

	uploads Uploads

	drafts *configuration.Handler

	// adopter is nil when nothing adopts files without a person.
	adopter Adopter

	logger *slog.Logger
}

func NewHandler(pool *pgxpool.Pool, options Options) *Handler {
	return &Handler{
		pool: pool, vault: options.Vault, refresher: options.Refresher, uploads: options.Uploads, drafts: options.Drafts,
		logger: options.Logger,
	}
}

// ListDecisions returns the number of the latest requested search for each of the agent's instances.
func (handler *Handler) ListDecisions(
	ctx context.Context,
	source database.Source,
	agent uuid.UUID,
) (map[uuid.UUID]bundles.Decision, error) {
	const statement = `
		SELECT v.instance_id, v.request FROM discovery_inventories v JOIN instances i ON i.id = v.instance_id
		WHERE i.agent_id = $1 AND i.removed_at IS NULL AND v.request > 0`

	rows, err := source.Query(ctx, statement, agent)

	if err != nil {
		return nil, fmt.Errorf("read requested searches: %w", err)
	}

	var instance uuid.UUID
	var request int64

	decisions := map[uuid.UUID]bundles.Decision{}

	_, err = pgx.ForEachRow(rows, []any{&instance, &request}, func() error {
		decisions[instance] = bundles.Decision{Request: request}

		return nil
	})

	if err != nil {
		return nil, fmt.Errorf("read requested searches: %w", err)
	}

	return decisions, nil
}

// Run deletes what is no longer needed until the context ends. Several servers may run it at once.
func (handler *Handler) Run(ctx context.Context) {
	ticker := time.NewTicker(cleanInterval)

	defer ticker.Stop()

	for {
		if err := handler.Clean(ctx); err != nil && ctx.Err() == nil {
			handler.logger.WarnContext(ctx, "Old discovered files could not be deleted.", "error", err)
		}

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Clean deletes expired content, files that were gone or managed for a month, and everything about removed instances.
// A dismissed file stays, because the dismissal also applies to instances that the target gets later.
func (handler *Handler) Clean(ctx context.Context) error {
	const expire = `
		UPDATE discovery_files SET ciphertext = NULL, nonce = NULL, wrapped_key = NULL, key_nonce = NULL, key_id = NULL,
			expires_at = NULL
		WHERE id IN (
			SELECT id FROM discovery_files WHERE expires_at <= now() ORDER BY id LIMIT $1 FOR UPDATE SKIP LOCKED
		)`

	const forget = `
		DELETE FROM discovery_files WHERE id IN (
			SELECT id FROM discovery_files
			WHERE (managed OR gone) AND NOT dismissed AND latest_at < now() - interval '30 days'
			ORDER BY id LIMIT $1 FOR UPDATE SKIP LOCKED
		)`

	const remove = `
		DELETE FROM discovery_files WHERE id IN (
			SELECT f.id FROM discovery_files f JOIN instances i ON i.id = f.instance_id
			WHERE i.removed_at IS NOT NULL AND NOT f.dismissed
			ORDER BY f.id LIMIT $1 FOR UPDATE OF f SKIP LOCKED
		)`

	const conclude = `
		DELETE FROM discovery_inventories v USING instances i WHERE i.id = v.instance_id AND i.removed_at IS NOT NULL`

	for _, statement := range []string{expire, forget, remove} {
		for {
			tag, err := handler.pool.Exec(ctx, statement, cleanBatch)

			if err != nil {
				return fmt.Errorf("clean discovered files: %w", err)
			}

			if tag.RowsAffected() < cleanBatch {
				break
			}
		}
	}

	if _, err := handler.pool.Exec(ctx, conclude); err != nil {
		return fmt.Errorf("clean searches: %w", err)
	}

	return nil
}
