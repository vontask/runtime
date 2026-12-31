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
	"github.com/vontask/runtime/internal/release"
)

// Contribution is one file that another part of the control plane puts into a draft on behalf of the caller.
type Contribution struct {
	Scope uuid.UUID

	// Environment is nil for a file that applies to every environment.
	Environment *uuid.UUID

	Path string

	Content string

	Template bool

	// Asset replaces the content when it is set.
	Asset *AssetPin
}

// AssetPin is one version of an asset.
type AssetPin struct {
	ID uuid.UUID

	Version int
}

// Destination is one application in one environment.
type Destination struct {
	Application uuid.UUID

	Environment uuid.UUID
}

type trustKey struct{}

// Entrust lets the server change drafts of its own because a policy asks for it, without anybody's permissions. It also
// makes the server the author, so no person's request can be widened by it. Mandatory entries stay protected.
func Entrust(ctx context.Context) context.Context {
	return context.WithValue(access.Attach(ctx, access.System), trustKey{}, true)
}

// Entrusted reports whether the server acts for a policy.
func Entrusted(ctx context.Context) bool {
	return ctx.Value(trustKey{}) != nil && access.Current(ctx).Kind == access.KindSystem
}

// OpenDraft locks a draft that the caller may edit, or starts one with the title when there is no ID.
func OpenDraft(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	id *uuid.UUID,
	title string,
) (uuid.UUID, error) {
	if id == nil {
		if err := checkText("title", title); err != nil {
			return uuid.Nil, err
		}

		draft, err := startDraft(ctx, tx, workspace, title)

		return draft.ID, err
	}

	draft, err := lockDraft(ctx, tx, workspace, *id)

	if err != nil {
		return uuid.Nil, err
	}

	if !ownsDraft(ctx, draft) {
		return uuid.Nil, fault.Forbidden("Only the draft's author can edit it.")
	}

	if draft.State != generated.Open {
		return uuid.Nil, closedDraft()
	}

	return draft.ID, nil
}

// Contribute adds a file to a draft with every check that applies to a change made by hand. It never replaces another
// change of the draft, or an entry that is already published in the same place. A transaction
// that contributes several files must do so in the order of their digests.
func Contribute(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	draft uuid.UUID,
	contribution Contribution,
) error {
	const published = `
		SELECT EXISTS (
			SELECT 1 FROM entries e JOIN entry_versions x ON x.entry_id = e.id AND x.revision = e.revision
			WHERE e.scope_id = $1 AND e.environment_id IS NOT DISTINCT FROM $2 AND e.family = 'content' AND e.path = $3
				AND NOT x.deleted
		)`

	const existing = `
		SELECT NOT deleted AND CASE kind
			WHEN 'file' THEN $7::uuid IS NULL AND digest = $5 AND template = $6
			WHEN 'asset' THEN asset_id = $7 AND asset_version = $8
			ELSE false
		END FROM draft_changes
		WHERE draft_id = $1 AND scope_id = $2 AND environment_id IS NOT DISTINCT FROM $3 AND family = 'content'
			AND path = $4`

	var taken, same bool

	err := tx.QueryRow(ctx, published, contribution.Scope, contribution.Environment, contribution.Path).Scan(&taken)

	if err != nil {
		return fmt.Errorf("read published entry: %w", err)
	}

	if taken {
		return fault.Conflict("path_managed", "The published configuration already has this path.")
	}

	body := generated.ChangePut{
		ScopeID:       contribution.Scope,
		EnvironmentID: contribution.Environment,
		Kind:          generated.EntryKindFile,
		Path:          contribution.Path,
	}

	var asset *uuid.UUID
	var version *int

	digest := release.HashContent([]byte(contribution.Content))

	if contribution.Asset != nil {
		asset = &contribution.Asset.ID
		version = &contribution.Asset.Version
		body.Kind = generated.EntryKindAsset
		body.Asset = &generated.AssetReference{ID: *asset, Version: version}
	} else {
		body.File = &generated.FileInput{Text: &contribution.Content, Template: &contribution.Template}
	}

	err = tx.QueryRow(
		ctx, existing, draft, contribution.Scope, contribution.Environment, contribution.Path, digest,
		contribution.Template, asset, version,
	).Scan(&same)

	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("read existing change: %w", err)
	}

	if err == nil && !same {
		return fault.Conflict("draft_conflict", "The draft already changes this path in another way.")
	}

	_, err = putChange(ctx, tx, workspace, draft, body)

	return err
}

// CountReached returns, for each contribution, how many applications beneath its scope would receive it. It leaves out
// the applications listed for the contribution, and those that replace or exclude the path at a more specific scope.
func CountReached(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	contributions []Contribution,
	origins [][]uuid.UUID,
) ([]int, error) {
	// An entry for one environment does not keep a contribution for all of them away from the application.
	const statement = `
		SELECT (
			SELECT count(*) FROM scopes a
			WHERE a.workspace_id = $1 AND a.kind = 'application' AND a.lineage @> ARRAY[n.scope]
				AND NOT EXISTS (
					SELECT 1 FROM unnest($5::integer[], $6::uuid[]) AS origin (position, application)
					WHERE origin.position = n.position AND origin.application = a.id
				)
				AND NOT EXISTS (
					SELECT 1 FROM entries e JOIN entry_versions x ON x.entry_id = e.id AND x.revision = e.revision
					WHERE e.scope_id = ANY (a.lineage) AND e.family = 'content' AND e.path = n.path
						AND (e.environment_id IS NULL OR e.environment_id = n.environment)
						AND array_position(a.lineage, e.scope_id) > array_position(a.lineage, n.scope)
						AND NOT x.deleted AND x.kind <> 'patch'
						AND (cardinality(x.include) = 0 OR x.include && a.lineage) AND NOT x.exclude && a.lineage
				)
		)
		FROM unnest($2::uuid[], $3::uuid[], $4::text[]) WITH ORDINALITY AS n (scope, environment, path, position)
		ORDER BY n.position`

	scopes, environments := make([]uuid.UUID, len(contributions)), make([]*uuid.UUID, len(contributions))
	paths := make([]string, len(contributions))

	var positions []int
	var applications []uuid.UUID

	for index, contribution := range contributions {
		scopes[index] = contribution.Scope
		environments[index] = contribution.Environment
		paths[index] = contribution.Path

		for _, application := range origins[index] {
			positions = append(positions, index+1)
			applications = append(applications, application)
		}
	}

	rows, err := source.Query(ctx, statement, workspace, scopes, environments, paths, positions, applications)

	if err != nil {
		return nil, fmt.Errorf("count applications: %w", err)
	}

	counts, err := pgx.CollectRows(rows, pgx.RowTo[int])

	if err != nil {
		return nil, fmt.Errorf("count applications: %w", err)
	}

	return counts, nil
}

// FindAssets returns the newest confirmed version that the caller can refer to for each digest that has one. The server
// itself finds only assets of the listed scopes.
func FindAssets(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	digests []string,
	scopes []uuid.UUID,
) (map[string]AssetPin, error) {
	statement := `
		SELECT DISTINCT ON (v.digest) v.digest, v.asset_id, v.version
		FROM asset_versions v JOIN assets a ON a.id = v.asset_id
		WHERE v.workspace_id = $1 AND v.digest = ANY ($2) AND v.object_id IS NOT NULL AND v.verification = 'confirmed'
			AND a.archived_at IS NULL AND (` + ReadableAsset(3) + ` OR ($5 AND a.scope_id = ANY ($6)))
		ORDER BY v.digest, v.created_at DESC, v.asset_id, v.version DESC`

	found := map[string]AssetPin{}

	if len(digests) == 0 {
		return found, nil
	}

	rows, err := source.Query(
		ctx, statement, workspace, digests, access.Current(ctx).ID, access.Roles(access.ConfigRead), Entrusted(ctx),
		scopes,
	)

	if err != nil {
		return nil, fmt.Errorf("find assets: %w", err)
	}

	var digest string
	var pin AssetPin

	_, err = pgx.ForEachRow(rows, []any{&digest, &pin.ID, &pin.Version}, func() error {
		found[digest] = pin

		return nil
	})

	if err != nil {
		return nil, fmt.Errorf("find assets: %w", err)
	}

	return found, nil
}

// ListPaths returns the live paths that the latest revision gives to each destination. It authorises nothing.
func ListPaths(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	destinations []Destination,
) (map[Destination]map[string]bool, error) {
	revision, err := chooseRevision(ctx, source, workspace, nil)

	if err != nil {
		return nil, err
	}

	paths := make(map[Destination]map[string]bool, len(destinations))
	targets := make([]target, len(destinations))
	places := make([]uuid.UUID, len(destinations))
	environments := make([]uuid.UUID, len(destinations))

	for index, destination := range destinations {
		targets[index] = target{scope: destination.Application, environment: destination.Environment}
		places[index] = destination.Application
		environments[index] = destination.Environment
	}

	tree, err := loadTree(ctx, source, workspace, revision, region{places: places})

	if err != nil {
		return nil, err
	}

	loaded, err := loadSnapshot(ctx, source, workspace, revision, tree, environments)

	if err != nil {
		return nil, err
	}

	found := make([]map[string]bool, len(destinations))

	err = loaded.resolveTargets(ctx, source, targets, func(index int, published resolution, _ resolution) {
		files := published.result.Manifest.Files
		found[index] = make(map[string]bool, len(files))

		for _, file := range files {
			found[index][file.Path] = true
		}
	})

	for index, destination := range destinations {
		paths[destination] = found[index]
	}

	return paths, err
}
