package configuration

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// ReadableAsset returns a condition that keeps an asset version, v of asset a, when the caller may read the asset's
// scope or a scope whose entry, unfinished draft, or release references that version. Parameters are the caller's ID
// and their roles, starting at first.
func ReadableAsset(first int) string {
	return `(` + access.Clause("a.scope_id", "NULL::uuid", first) + ` OR EXISTS (
			SELECT 1 FROM entry_versions x JOIN entries e ON e.id = x.entry_id
			WHERE x.asset_id = v.asset_id AND x.asset_version = v.version AND ` + readableEntry(first) + `
		) OR EXISTS (
			SELECT 1 FROM draft_changes used JOIN drafts d ON d.id = used.draft_id
			WHERE used.asset_id = v.asset_id AND used.asset_version = v.version AND d.state IN ('open', 'submitted')
				AND ` + ReadableDraft(first) + `
		) OR EXISTS (
			SELECT 1 FROM release_assets used JOIN releases r ON r.id = used.release_id
			WHERE used.asset_id = v.asset_id AND used.version = v.version
				AND ` + access.Clause("r.application_id", "r.environment_id", first) + `
		))`
}

func refuseAsset() error {
	return fault.Unprocessable(
		"asset_unavailable", "A referenced asset or version does not exist, was deleted, or is not available to you.",
	)
}

// pinAsset turns a reference without a version into one to the newest, and keeps collection away from it.
func pinAsset(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, change record) (record, error) {
	const newest = "SELECT latest_version FROM assets WHERE workspace_id = $1 AND id = $2"

	if change.asset.id == nil {
		return change, nil
	}

	if change.asset.version == nil {
		var version int

		err := tx.QueryRow(ctx, newest, workspace, *change.asset.id).Scan(&version)

		if errors.Is(err, pgx.ErrNoRows) {
			return record{}, refuseAsset()
		}

		if err != nil {
			return record{}, fmt.Errorf("read asset: %w", err)
		}

		change.asset.version = &version
	}

	if err := checkAssets(ctx, tx, workspace, []record{change}); err != nil {
		return record{}, err
	}

	if err := HoldAssets(ctx, tx, []uuid.UUID{*change.asset.id}, []int{*change.asset.version}); err != nil {
		return record{}, err
	}

	return change, nil
}

// checkAssets confirms that every referenced version still has content and that the caller may read it. Referring to an
// asset delivers it to an application, so an ID learned elsewhere must not be enough.
func checkAssets(ctx context.Context, source database.Source, workspace uuid.UUID, changes []record) error {
	statement := `
		SELECT count(*) FROM unnest($2::uuid[], $3::int[]) AS wanted (asset, version)
		JOIN assets a ON a.workspace_id = $1 AND a.id = wanted.asset
		JOIN asset_versions v ON v.asset_id = a.id AND v.version = wanted.version AND v.object_id IS NOT NULL
		WHERE ` + ReadableAsset(4)

	var assets []uuid.UUID
	var versions []int

	for _, change := range changes {
		if change.kind == generated.EntryKindAsset && !change.deleted {
			assets = append(assets, *change.asset.id)
			versions = append(versions, *change.asset.version)
		}
	}

	if len(assets) == 0 {
		return nil
	}

	var usable int

	subject, roles := access.Current(ctx).ID, access.Roles(access.ConfigRead)

	if err := source.QueryRow(ctx, statement, workspace, assets, versions, subject, roles).Scan(&usable); err != nil {
		return fmt.Errorf("read referenced assets: %w", err)
	}

	if usable != len(assets) {
		return refuseAsset()
	}

	return nil
}

// HoldAssets locks asset versions until the transaction ends, so that collection sees the reference the transaction is
// about to commit. It fails with asset_collected when the content of one is already gone.
func HoldAssets(ctx context.Context, tx pgx.Tx, assets []uuid.UUID, versions []int) error {
	// The order prevents deadlocks between transactions that hold several of the same versions.
	const hold = `
		SELECT v.object_id IS NOT NULL FROM asset_versions v
		WHERE (v.asset_id, v.version) IN (SELECT * FROM unnest($1::uuid[], $2::int[]))
		ORDER BY v.asset_id, v.version FOR UPDATE OF v`

	const renew = `
		UPDATE asset_versions v SET unreferenced_at = NULL
		WHERE (v.asset_id, v.version) IN (SELECT * FROM unnest($1::uuid[], $2::int[]))
			AND v.unreferenced_at IS NOT NULL`

	if len(assets) == 0 {
		return nil
	}

	rows, err := tx.Query(ctx, hold, assets, versions)

	if err != nil {
		return fmt.Errorf("hold assets: %w", err)
	}

	present, err := pgx.CollectRows(rows, pgx.RowTo[bool])

	if err != nil {
		return fmt.Errorf("hold assets: %w", err)
	}

	for _, stored := range present {
		if !stored {
			return fault.Conflict(
				"asset_collected", "An asset version this needs was deleted because nothing had used it.",
			)
		}
	}

	if _, err := tx.Exec(ctx, renew, assets, versions); err != nil {
		return fmt.Errorf("hold assets: %w", err)
	}

	return nil
}
