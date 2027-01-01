package assets

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/quotas"
	"github.com/vontask/runtime/internal/control/storage"
	"github.com/vontask/runtime/internal/control/transfers"
)

// Arrival is a file that the server itself reads from elsewhere and publishes as an asset for the current principal.
type Arrival struct {
	Workspace uuid.UUID

	Scope uuid.UUID

	Name string

	Label *string

	Size int64

	// Path says where the file comes from, for people.
	Path string

	// Instance is set when the file belongs to an instance.
	Instance uuid.UUID

	// Source identifies the content where it comes from. Its SHA-256 digest is not known yet.
	Source string
}

// Published names the version that holds the content of an arrival.
type Published struct {
	Asset uuid.UUID

	Version int
}

// PlaceArrival returns the storage that new assets go to. Call it before the transaction that begins the arrival.
func (handler *Handler) PlaceArrival(ctx context.Context) (storage.Place, error) {
	return handler.shelf.Assign(ctx)
}

// FitsArrival reports whether the installation allows an asset of this size.
func (handler *Handler) FitsArrival(size int64) bool {
	return size <= handler.limit
}

// BeginArrival records the transfer of an arrival. AcceptArrival must follow before the content is published.
func (handler *Handler) BeginArrival(
	ctx context.Context,
	tx pgx.Tx,
	place storage.Place,
	arrival Arrival,
) (uuid.UUID, error) {
	if err := quotas.Check(ctx, tx, quotas.Request{
		Workspace: arrival.Workspace, Resource: quotas.ResourceAssetBytes, Scope: arrival.Scope, Amount: arrival.Size,
	}); err != nil {
		return uuid.Nil, err
	}

	// Keys have the shape of a digest there, which the cleanup of forgotten uploads relies on.
	sum := sha256.Sum256([]byte(arrival.Source))
	stand := hex.EncodeToString(sum[:])

	begun, err := handler.core.Begin(ctx, tx, transfers.Draft{
		Workspace: arrival.Workspace, Purpose: purpose, Class: 3, Size: &arrival.Size,
		Source: transfers.End{Kind: transfers.KindObject, Details: transfers.Details{Path: arrival.Path}},
		Target: transfers.End{
			Kind: transfers.KindObject, Scope: arrival.Scope, Permission: access.ConfigWrite,
			Details: transfers.Details{Path: arrival.Name},
		},
		Profile: place.Profile,
		Key: func(id uuid.UUID) string {
			return place.Key(arrival.Workspace, stand[:2], stand, id.String())
		},
	})

	if err != nil {
		return uuid.Nil, err
	}

	return begun.ID, nil
}

// AcceptArrival makes a transfer whose content was verified an upload that can be published.
func (handler *Handler) AcceptArrival(ctx context.Context, tx pgx.Tx, id uuid.UUID, arrival Arrival) error {
	const insert = "INSERT INTO asset_uploads (id, workspace_id, scope_id, name, label) VALUES ($1, $2, $3, $4, $5)"

	if err := checkAssetName(ctx, tx, arrival.Workspace, arrival.Scope, arrival.Name, id); err != nil {
		return err
	}

	if _, err := tx.Exec(ctx, insert, id, arrival.Workspace, arrival.Scope, arrival.Name, arrival.Label); err != nil {
		return fmt.Errorf("accept arrival: %w", err)
	}

	return nil
}

// SettleArrival returns the version that a successful transfer has published.
func (handler *Handler) SettleArrival(
	ctx context.Context,
	tx pgx.Tx,
	transfer *transfers.Transfer,
) (Published, error) {
	found, err := findUpload(ctx, tx, transfer)

	if err != nil {
		return Published{}, err
	}

	if found.asset == nil || found.version == nil {
		return Published{}, fmt.Errorf("transfer %s has published no asset", transfer.ID)
	}

	return Published{Asset: *found.asset, Version: *found.version}, nil
}

// ReuseArrival publishes content that the workspace already holds, and reports false when it does not. A version of the
// same asset with this content is returned as it is, even if newer ones exist.
func (handler *Handler) ReuseArrival(
	ctx context.Context,
	tx pgx.Tx,
	arrival Arrival,
	digest string,
) (Published, bool, error) {
	// The lock keeps collection away from content that only this transaction is about to reference. Only an object
	// that a confirmed version references can be shared: a declared upload is never reused, even when its digest matches.
	const choose = `
		SELECT o.id FROM asset_objects o
		WHERE o.workspace_id = $1 AND o.digest = $2 AND o.discarded_at IS NULL
			AND EXISTS (SELECT 1 FROM asset_versions v WHERE v.object_id = o.id AND v.verification = 'confirmed')
		FOR SHARE OF o`

	const repeat = `
		SELECT v.asset_id, v.version FROM assets a JOIN asset_versions v ON v.asset_id = a.id
		WHERE a.scope_id = $1 AND a.name = $2 AND a.archived_at IS NULL AND v.object_id = $3
		ORDER BY v.version DESC LIMIT 1`

	var content uuid.UUID

	err := tx.QueryRow(ctx, choose, arrival.Workspace, digest).Scan(&content)

	if errors.Is(err, pgx.ErrNoRows) {
		return Published{}, false, nil
	}

	if err != nil {
		return Published{}, false, fmt.Errorf("read asset object: %w", err)
	}

	var known Published

	err = tx.QueryRow(ctx, repeat, arrival.Scope, arrival.Name, content).Scan(&known.Asset, &known.Version)

	if err == nil {
		return known, true, nil
	}

	if !errors.Is(err, pgx.ErrNoRows) {
		return Published{}, false, fmt.Errorf("read asset version: %w", err)
	}

	if err := checkAssetReservations(
		ctx, tx, arrival.Workspace, arrival.Scope, arrival.Name, arrival.Size, uuid.Nil,
	); err != nil {
		return Published{}, false, err
	}

	found := upload{
		workspace: arrival.Workspace, scope: arrival.Scope, name: arrival.Name, label: arrival.Label, digest: digest,
		size: arrival.Size,
	}

	if arrival.Instance != uuid.Nil {
		found.instance = &arrival.Instance
	}

	id, version, created, err := appendVersion(ctx, tx, found, &content)

	if err != nil {
		return Published{}, false, err
	}

	found.asset, found.version = &id, &version

	record := found.describe("asset.published")
	record.Details["created"] = created

	return Published{Asset: id, Version: version}, true, audit.Write(ctx, tx, record)
}
