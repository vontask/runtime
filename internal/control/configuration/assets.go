package configuration

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/intake"
)

// ReadableAsset returns a condition that keeps an asset version, v of asset a, when the caller may read the asset's
// scope or a scope whose entry, unfinished draft, or release references that version. Parameters are the caller's ID
// and their roles, starting at first.
func ReadableAsset(ctx context.Context, first int) string {
	return `(` + access.ScopedClause(ctx, "a.scope_id", "NULL::uuid", first) + ` OR EXISTS (
			SELECT 1 FROM entry_versions x JOIN entries e ON e.id = x.entry_id
			WHERE x.asset_id = v.asset_id AND x.asset_version = v.version AND ` + readableEntry(ctx, first) + `
		) OR EXISTS (
			SELECT 1 FROM draft_changes used JOIN drafts d ON d.id = used.draft_id
			WHERE used.asset_id = v.asset_id AND used.asset_version = v.version AND d.state IN ('open', 'submitted')
				AND ` + ReadableDraft(ctx, first) + `
		) OR EXISTS (
			SELECT 1 FROM release_assets used JOIN releases r ON r.id = used.release_id
			WHERE used.asset_id = v.asset_id AND used.version = v.version
				AND ` + access.ScopedClause(ctx, "r.application_id", "r.environment_id", first) + `
		))`
}

func refuseAsset() error {
	return fault.Unprocessable(
		"asset_unavailable", "A referenced asset or version does not exist, was deleted, or is not available to you.",
	)
}

// unverified names a version whose digest the server has not calculated yet.
type unverified struct {
	ID uuid.UUID `json:"id"`

	Name string `json:"name"`

	Version int `json:"version"`
}

func refuseUnverified(waiting []unverified) error {
	names := make([]string, len(waiting))

	for index, item := range waiting {
		names[index] = fmt.Sprintf("%s v%d", item.Name, item.Version)
	}

	return fault.Conflict(
		"asset_unverified", "These uploads are still being checked: "+strings.Join(names, ", ")+". Try again shortly.",
	).Detailed(map[string]any{"assets": waiting})
}

// pinAsset turns a reference without a version into one to the newest, and keeps collection away from it.
func pinAsset(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, change record) (record, error) {
	const newest = `
		SELECT version FROM asset_versions WHERE workspace_id = $1 AND asset_id = $2 AND verification <> 'failed'
		ORDER BY version DESC LIMIT 1`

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

	if err := holdAssets(ctx, tx, []uuid.UUID{*change.asset.id}, []int{*change.asset.version}, true); err != nil {
		return record{}, err
	}

	return change, nil
}

// describe completes a reference to an exact version with what is known about its content.
func (asset *assetRecord) describe(ctx context.Context, source database.Source, workspace uuid.UUID) error {
	const statement = `
		SELECT a.name, v.digest, v.size, v.verification, v.examination
		FROM asset_versions v JOIN assets a ON a.id = v.asset_id
		WHERE v.workspace_id = $1 AND v.asset_id = $2 AND v.version = $3`

	row := source.QueryRow(ctx, statement, workspace, asset.id, asset.version)
	err := row.Scan(&asset.name, &asset.digest, &asset.size, &asset.verification, &asset.examination)

	if errors.Is(err, pgx.ErrNoRows) {
		return refuseAsset()
	}

	if err != nil {
		return fmt.Errorf("read referenced asset: %w", err)
	}

	return nil
}

// checkAssets confirms that every referenced version still has content, or is being verified, and that the caller may
// read it. Referring to an asset delivers it to an application, so an ID learned elsewhere must not be enough.
func checkAssets(ctx context.Context, source database.Source, workspace uuid.UUID, changes []record) error {
	usable, err := usableAssets(ctx, source, workspace, changes)

	if err != nil {
		return err
	}

	if slices.Contains(usable, false) {
		return refuseAsset()
	}

	return nil
}

// usableAssets tells for each change whether it may keep its reference. One without a reference always may. Loop, which
// holds no grant, may refer to what its target inherits.
func usableAssets(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	changes []record,
) ([]bool, error) {
	statement := `
		SELECT wanted.position FROM unnest($2::uuid[], $3::int[], $6::int[]) AS wanted (asset, version, position)
		JOIN assets a ON a.workspace_id = $1 AND a.id = wanted.asset
		JOIN asset_versions v ON v.asset_id = a.id AND v.version = wanted.version
			AND (v.object_id IS NOT NULL OR v.verification = 'declared')
		WHERE a.scope_id = ANY ((SELECT s.lineage FROM scopes s WHERE s.id = $7)::uuid[]) OR ` + ReadableAsset(ctx, 4)

	var positions []int

	usable := make([]bool, len(changes))

	for index, change := range changes {
		usable[index] = change.kind != generated.EntryKindAsset || change.deleted

		if !usable[index] {
			positions = append(positions, index)
		}
	}

	if len(positions) == 0 {
		return usable, nil
	}

	assets, versions := listAssets(changes)
	subject, roles := access.Author(ctx).ID, access.Allowed(ctx, access.ConfigRead)

	rows, err := source.Query(
		ctx, statement, workspace, assets, versions, subject, roles, positions, entrustedTarget(ctx),
	)

	if err != nil {
		return nil, fmt.Errorf("read referenced assets: %w", err)
	}

	if err := markUsable(rows, usable); err != nil {
		return nil, fmt.Errorf("read referenced assets: %w", err)
	}

	return usable, nil
}

// listAssets returns the versions that the changes refer to.
func listAssets(changes []record) ([]uuid.UUID, []int) {
	var assets []uuid.UUID
	var versions []int

	for _, change := range changes {
		if change.kind == generated.EntryKindAsset && !change.deleted {
			assets = append(assets, *change.asset.id)
			versions = append(versions, *change.asset.version)
		}
	}

	return assets, versions
}

// checkVerified refuses a draft while a digest is outstanding, by what was read together with its changes.
func checkVerified(changes []record) error {
	pending, violations := describeAssets(changes)

	if len(violations) > 0 {
		return refuseViolations(violations)
	}

	if len(pending) == 0 {
		return nil
	}

	waiting := make([]unverified, len(pending))

	for index, reference := range pending {
		waiting[index] = unverified{ID: reference.ID, Name: *reference.Name, Version: *reference.Version}
	}

	return refuseUnverified(waiting)
}

// describeAssets returns the assets of a draft that are still being verified, and a violation for each that failed.
func describeAssets(changes []record) ([]generated.AssetReference, []generated.Violation) {
	pending := []generated.AssetReference{}
	violations := []generated.Violation{}

	for _, change := range changes {
		if change.asset.verification == nil || change.deleted {
			continue
		}

		examination := generated.AssetExamination("")

		if change.asset.examination != nil {
			examination = generated.AssetExamination(*change.asset.examination)
		}

		verification := generated.AssetVerification(*change.asset.verification)

		switch {
		case verification == generated.AssetVerificationFailed:
			violations = append(violations, generated.Violation{
				Code: "asset_unavailable", Introduced: true, Path: &change.path, ChangeID: change.change,
				EnvironmentID: change.environment, Message: fmt.Sprintf(
					"The content of %s, version %d, failed verification. Choose another version.",
					*change.asset.name, *change.asset.version,
				),
			})
		case verification == generated.AssetVerificationDeclared || examination == generated.AssetExaminationPending:
			pending = append(pending, *change.assetReference())
		case examination == generated.AssetExaminationHeld:
			violations = append(violations, generated.Violation{
				Code: intake.CodeDetected, Introduced: true, Path: &change.path, ChangeID: change.change,
				EnvironmentID: change.environment, Message: fmt.Sprintf(
					"%s, version %d, seems to contain credentials. Decide about them at the asset first.",
					*change.asset.name, *change.asset.version,
				),
			})
		}
	}

	return pending, violations
}

// HoldAssets locks asset versions until the transaction ends, so that collection sees the reference the transaction is
// about to commit. It fails with asset_collected when the content of one is already gone, with asset_unverified while the
// server still has to verify or examine it, and with credentials_detected while credentials in it need a decision.
// Everything that writes a revision or a release must call it.
func HoldAssets(ctx context.Context, tx pgx.Tx, assets []uuid.UUID, versions []int) error {
	return holdAssets(ctx, tx, assets, versions, false)
}

// holdAssets also accepts versions that are being verified if declared is true, which only a draft may refer to.
func holdAssets(ctx context.Context, tx pgx.Tx, assets []uuid.UUID, versions []int, declared bool) error {
	// The order prevents deadlocks between transactions that hold several of the same versions.
	const hold = `
		SELECT v.object_id IS NOT NULL, v.verification = 'declared' OR coalesce(v.examination = 'pending', false),
			coalesce(v.examination = 'held', false), v.asset_id, v.version, a.name
		FROM asset_versions v JOIN assets a ON a.id = v.asset_id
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

	var stored, pending, withheld bool

	var item unverified

	missing := false
	waiting, detected := []unverified{}, []unverified{}
	columns := []any{&stored, &pending, &withheld, &item.ID, &item.Version, &item.Name}

	_, err = pgx.ForEachRow(rows, columns, func() error {
		switch {
		case pending:
			waiting = append(waiting, item)
		case !stored:
			missing = true
		case withheld:
			detected = append(detected, item)
		}

		return nil
	})

	if err != nil {
		return fmt.Errorf("hold assets: %w", err)
	}

	if missing {
		return fault.Conflict("asset_collected", "The content of an asset version this needs has been deleted.")
	}

	if len(waiting) > 0 && !declared {
		return refuseUnverified(waiting)
	}

	if len(detected) > 0 && !declared {
		return fault.Conflict(
			intake.CodeDetected, "Nobody has decided about the credentials that were found in these assets yet.",
		).Detailed(map[string]any{"assets": detected})
	}

	if _, err := tx.Exec(ctx, renew, assets, versions); err != nil {
		return fmt.Errorf("hold assets: %w", err)
	}

	return nil
}
