package configuration

import (
	"context"
	"errors"
	"maps"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/resolve"
)

// Restoration is what an archived scope, and everything archived with it, would resolve to on the latest revision.
type Restoration struct {
	Workspace uuid.UUID

	Scope uuid.UUID

	Violations []generated.Violation

	// Impact changes whenever what any restored application would receive does.
	Impact string

	snapshot *snapshot

	environments []uuid.UUID
}

// MeasureRestore resolves every application that restoring the scope would bring back. The source must be one
// consistent view of the database.
func MeasureRestore(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	scope uuid.UUID,
) (Restoration, error) {
	restoration := Restoration{Workspace: workspace, Scope: scope, Violations: []generated.Violation{}}
	revision, err := chooseRevision(ctx, source, workspace, nil)

	if err != nil {
		return Restoration{}, err
	}

	restoration.environments, err = listEnvironments(ctx, source, workspace)

	if err != nil {
		return Restoration{}, err
	}

	former, err := loadTree(ctx, source, workspace, revision, region{subtrees: []uuid.UUID{scope}})

	if err != nil {
		return Restoration{}, err
	}

	loaded, err := loadSnapshot(ctx, source, workspace, revision, former, restoration.environments)

	if err != nil {
		return Restoration{}, err
	}

	loaded.tree = former.restoreScope(scope)

	targets := loaded.tree.movedTargets(scope, restoration.environments)
	problems := make([][]generated.Violation, len(targets))
	digests := make([]string, len(targets))
	failures := make([]error, len(targets))

	err = loaded.resolveTargets(ctx, source, targets, func(index int, _ resolution, after resolution) {
		problems[index] = loaded.describeViolations(targets[index], after.violations, nil)

		outcomes := loaded.compareOutcomes(targets[index], resolve.Result{}, after.result)

		digests[index], failures[index] = digestImpact(outcomes)
	})

	if err := errors.Join(err, errors.Join(failures...)); err != nil {
		return Restoration{}, err
	}

	stranded, err := findUnreachable(ctx, source, workspace, loaded.tree, scope)

	if err != nil {
		return Restoration{}, err
	}

	restoration.Violations = append(restoration.Violations, slices.Concat(problems...)...)
	restoration.Violations = append(restoration.Violations, stranded...)
	restoration.Impact, err = digestVerdicts(targets, digests)
	restoration.snapshot = &snapshot{workspace: workspace, revision: revision, tree: loaded.tree, former: former}

	return restoration, err
}

// RefuseViolations returns an error that lists what is wrong with the configuration, if anything is.
func (restoration Restoration) RefuseViolations() error {
	return refuseViolations(restoration.Violations)
}

// Confirm returns ErrMoved unless the restoration would still do what was measured. The caller holds the workspace lock.
func (restoration Restoration) Confirm(ctx context.Context, tx pgx.Tx) error {
	head, err := chooseRevision(ctx, tx, restoration.Workspace, nil)

	if err != nil {
		return err
	}

	covered := region{subtrees: []uuid.UUID{restoration.Scope}}

	return confirmSnapshot(ctx, tx, restoration.snapshot, restoration.environments, covered, head)
}

// restoreScope returns the hierarchy with everything that was archived with the scope in use again.
func (tree hierarchy) restoreScope(restored uuid.UUID) hierarchy {
	changed := maps.Clone(tree)

	for id, item := range tree {
		if item.archive == restored {
			item.archive = uuid.Nil
			changed[id] = item
		}
	}

	return changed
}

// findUnreachable lists entries of the restored scopes that use a secret or template of a scope that no longer contains
// them, because a group above them moved while they were archived.
func findUnreachable(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	tree hierarchy,
	restored uuid.UUID,
) ([]generated.Violation, error) {
	const statement = `
		SELECT e.path, e.environment_id, CASE WHEN s.kind = 'application' THEN s.id END, n.id IS NOT NULL
		FROM entries e
		JOIN scopes s ON s.id = e.scope_id
		JOIN entry_versions x ON x.entry_id = e.id AND x.revision = e.revision
		LEFT JOIN secrets n ON n.workspace_id = $1 AND n.id = x.secret_id AND NOT n.scope_id = ANY (s.lineage)
		LEFT JOIN templates t ON t.workspace_id = $1 AND t.id::text = x.workload->'template'->>'id'
			AND NOT t.scope_id = ANY (s.lineage)
		WHERE e.workspace_id = $1 AND e.scope_id = ANY ($2) AND NOT x.deleted
			AND (n.id IS NOT NULL OR t.id IS NOT NULL)
		ORDER BY e.path, e.id`

	return listStranded(ctx, source, statement, workspace, tree.activeBeneath(restored))
}

// activeBeneath lists the scope and what lives in it, except for what is archived.
func (tree hierarchy) activeBeneath(top uuid.UUID) []uuid.UUID {
	found := []uuid.UUID{}

	for id, item := range tree {
		if item.archive == uuid.Nil && slices.Contains(item.lineage, top) {
			found = append(found, id)
		}
	}

	return found
}
