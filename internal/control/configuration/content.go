package configuration

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/release"
)

// ReadBlob returns stored content by digest, or not_found. The caller decides who may read it.
func ReadBlob(ctx context.Context, source database.Source, workspace uuid.UUID, digest string) ([]byte, error) {
	const statement = "SELECT content FROM blobs WHERE workspace_id = $1 AND digest = $2"

	var content []byte

	err := source.QueryRow(ctx, statement, workspace, digest).Scan(&content)

	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fault.Missing("content")
	}

	if err != nil {
		return nil, fmt.Errorf("read content: %w", err)
	}

	return content, nil
}

// StoreBlob saves content once for each workspace and returns its digest. A transaction that stores several blobs must
// do so in digest order, because two transactions storing the same ones in different orders could deadlock.
func StoreBlob(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, content []byte) (string, error) {
	const statement = `
		INSERT INTO blobs (workspace_id, digest, content) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`

	digest := release.HashContent(content)

	if content == nil {
		content = []byte{}
	}

	if _, err := tx.Exec(ctx, statement, workspace, digest, content); err != nil {
		return "", fmt.Errorf("store content: %w", err)
	}

	return digest, nil
}

// StoredElsewhere refuses to serve an asset as ordinary content, whose limits do not suit it.
func StoredElsewhere() error {
	return fault.Conflict("content_is_asset", "This path is an asset. Download the asset version instead.")
}

// WriteContent responds with raw bytes. The content type and disposition stop a browser from rendering them.
func WriteContent(w http.ResponseWriter, digest string, content []byte) {
	header := w.Header()

	header.Set("Content-Type", "application/octet-stream")
	header.Set("Content-Disposition", "attachment")
	header.Set("Cache-Control", "private, no-cache")
	header.Set("ETag", `"`+digest+`"`)

	// The client has gone if this fails, and the status is already sent.
	_, _ = w.Write(content)
}
