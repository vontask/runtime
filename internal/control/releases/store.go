// Package releases creates and serves immutable releases.
//
// The fleet reads releases through three functions, each of which accepts a pool or a transaction and authorises
// nothing:
//
//	LoadManifest(ctx, source, workspace, id) (Stored, error)
//	OwnsBlob(ctx, source, workspace, id, digest) (bool, error)
//	configuration.ReadBlob(ctx, source, workspace, digest) ([]byte, error)
//
// An agent may read a blob only when OwnsBlob reports true for a release assigned to it. Secret values for a leased
// operation come from secrets.Vault.Open(ctx, source, workspace, stored.References()).
package releases

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/release"
)

// Stored is a release's manifest with the digest of its canonical encoding.
type Stored struct {
	ID uuid.UUID

	Application uuid.UUID

	Environment uuid.UUID

	Digest string

	Manifest release.Manifest
}

// References lists the secret versions the release needs. A version used by several variables appears once for each.
func (stored Stored) References() []release.Secret {
	references := []release.Secret{}

	for _, variable := range stored.Manifest.Variables {
		if variable.Secret != nil {
			references = append(references, *variable.Secret)
		}
	}

	return references
}

// LoadManifest reads a release, or returns not_found when the workspace has none with that ID.
func LoadManifest(ctx context.Context, source database.Source, workspace uuid.UUID, id uuid.UUID) (Stored, error) {
	const statement = `
		SELECT application_id, environment_id, digest, manifest FROM releases WHERE workspace_id = $1 AND id = $2`

	var content []byte

	stored := Stored{ID: id}
	row := source.QueryRow(ctx, statement, workspace, id)
	err := row.Scan(&stored.Application, &stored.Environment, &stored.Digest, &content)

	if errors.Is(err, pgx.ErrNoRows) {
		return Stored{}, fault.Missing("release")
	}

	if err != nil {
		return Stored{}, fmt.Errorf("read release manifest: %w", err)
	}

	if release.HashContent(content) != stored.Digest {
		return Stored{}, fmt.Errorf("release %s does not match its digest", id)
	}

	if err := json.Unmarshal(content, &stored.Manifest); err != nil {
		return Stored{}, fmt.Errorf("decode release manifest: %w", err)
	}

	return stored, nil
}

// OwnsBlob reports whether a file of the release has the digest.
func OwnsBlob(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	id uuid.UUID,
	digest string,
) (bool, error) {
	const statement = `
		SELECT EXISTS (SELECT 1 FROM release_files WHERE workspace_id = $1 AND release_id = $2 AND digest = $3)`

	var owned bool

	if err := source.QueryRow(ctx, statement, workspace, id, digest).Scan(&owned); err != nil {
		return false, fmt.Errorf("read release files: %w", err)
	}

	return owned, nil
}
