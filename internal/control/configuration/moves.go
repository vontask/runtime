package configuration

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// Relocation gives a scope, and everything beneath it, another home. The caller has authorised it and has checked that
// the parent can hold the scope.
type Relocation struct {
	Workspace uuid.UUID

	Scope uuid.UUID

	Parent uuid.UUID
}

// Movement is what a relocation would do on the latest revision. It keeps no content, however many applications move.
type Movement struct {
	Relocation

	Items []generated.PreviewItem

	Violations []generated.Violation

	// Impact changes whenever the outcome of the move does, in any application and environment.
	Impact string

	snapshot *snapshot

	environments []uuid.UUID
}

// relocated is a move that was published after a draft was started.
type relocated struct {
	revision int64

	scope uuid.UUID

	// visible reports whether the caller may learn which scope moved.
	visible bool
}

// verdict is the digest of everything a move alters in one application and environment.
type verdict struct {
	Application uuid.UUID `json:"application"`

	Environment uuid.UUID `json:"environment"`

	Digest string `json:"digest"`
}

// MeasureMove resolves every application beneath the scope in its present and in its new home. The source must be one
// consistent view of the database.
func MeasureMove(ctx context.Context, source database.Source, relocation Relocation) (Movement, error) {
	movement := Movement{Relocation: relocation}
	environments, err := listEnvironments(ctx, source, relocation.Workspace)

	if err != nil {
		return Movement{}, err
	}

	loaded, err := loadMove(ctx, source, relocation, relocation.coveredRegion(), environments)

	if err != nil {
		return Movement{}, err
	}

	targets := loaded.tree.movedTargets(relocation.Scope, environments)
	digests := make([]string, len(targets))
	failures := make([]error, len(targets))

	movement.Items, movement.Violations, err = loaded.measureTargets(
		ctx, source, targets, func(index int, before resolution, after resolution) {
			outcomes := loaded.compareOutcomes(targets[index], before.result, after.result)

			if len(outcomes) > 0 {
				digests[index], failures[index] = digestImpact(outcomes)
			}
		},
	)

	if err := errors.Join(err, errors.Join(failures...)); err != nil {
		return Movement{}, err
	}

	movement.Impact, err = digestVerdicts(targets, digests)

	if err != nil {
		return Movement{}, err
	}

	stranded, err := loaded.findStranded(ctx, source, relocation)

	if err != nil {
		return Movement{}, err
	}

	movement.Violations = append(movement.Violations, stranded...)
	movement.environments = environments

	movement.snapshot = &snapshot{
		workspace: relocation.Workspace, revision: loaded.revision, tree: loaded.tree, former: loaded.former,
	}

	return movement, nil
}

// CompareMove resolves one application beneath the scope in both homes. The caller has authorised reading it.
func CompareMove(
	ctx context.Context,
	source database.Source,
	relocation Relocation,
	application uuid.UUID,
	environment uuid.UUID,
) (generated.Diff, error) {
	covered := region{places: []uuid.UUID{application, relocation.Scope, relocation.Parent}}
	loaded, err := loadMove(ctx, source, relocation, covered, []uuid.UUID{environment})

	if err != nil {
		return generated.Diff{}, err
	}

	if !slices.Contains(loaded.former[application].lineage, relocation.Scope) {
		return generated.Diff{}, fault.Missing("application beneath this application or group")
	}

	chosen := target{scope: application, environment: environment}
	focused := focus{snapshot: loaded, target: chosen}

	err = loaded.resolveTargets(ctx, source, []target{chosen}, func(_ int, before resolution, after resolution) {
		focused.before = before
		focused.after = after
	})

	if err != nil {
		return generated.Diff{}, err
	}

	return focused.publicDiff()
}

// RefuseIntroduced returns an error that lists the violations the move would introduce, if there are any.
func (movement Movement) RefuseIntroduced() error {
	return refuseViolations(slices.DeleteFunc(slices.Clone(movement.Violations), func(violation generated.Violation) bool {
		return !violation.Introduced
	}))
}

// Confirm returns ErrMoved unless the move would still do what was measured. The caller holds the workspace lock.
func (movement Movement) Confirm(ctx context.Context, tx pgx.Tx) error {
	head, err := chooseRevision(ctx, tx, movement.Workspace, nil)

	if err != nil {
		return err
	}

	return confirmSnapshot(ctx, tx, movement.snapshot, movement.environments, movement.coveredRegion(), head)
}

// Publish records a confirmed move as the next revision, in the transaction that has just changed the tree. The name
// is the one the scope has now.
func (movement Movement) Publish(ctx context.Context, tx pgx.Tx, name string) error {
	const record = `
		INSERT INTO scope_moves (workspace_id, revision, scope_id, former_id, parent_id) VALUES ($1, $2, $3, $4, $5)`

	head, err := chooseRevision(ctx, tx, movement.Workspace, nil)

	if err != nil {
		return err
	}

	number := head + 1
	lineage := movement.snapshot.former[movement.Scope].lineage
	former := lineage[len(lineage)-2]

	id, err := insertRevision(ctx, tx, edition{
		workspace: movement.Workspace,
		number:    number,
		message:   "Move " + name,
		origin:    OriginUser,
	})

	if err != nil {
		return err
	}

	_, err = tx.Exec(ctx, record, movement.Workspace, number, movement.Scope, former, movement.Parent)

	if err != nil {
		return fmt.Errorf("record move: %w", err)
	}

	return audit.Write(ctx, tx, audit.Record{
		Workspace: movement.Workspace,
		Action:    "revision.published",
		Policies:  []map[string]any{},
		Kind:      "revision",
		Resource:  id,
		Scope:     movement.Scope,
		Revision:  number,
		Details: map[string]any{
			"number":       number,
			"origin":       OriginUser,
			"changeCount":  0,
			"movedScopeId": movement.Scope,
		},
	})
}

func (relocation Relocation) coveredRegion() region {
	return region{subtrees: []uuid.UUID{relocation.Scope}, places: []uuid.UUID{relocation.Parent}}
}

// loadMove reads the latest revision with the present hierarchy as the former one.
func loadMove(
	ctx context.Context,
	source database.Source,
	relocation Relocation,
	covered region,
	environments []uuid.UUID,
) (*snapshot, error) {
	workspace := relocation.Workspace
	revision, err := chooseRevision(ctx, source, workspace, nil)

	if err != nil {
		return nil, err
	}

	former, err := loadTree(ctx, source, workspace, revision, covered)

	if err != nil {
		return nil, err
	}

	loaded, err := loadSnapshot(ctx, source, workspace, revision, former, environments)

	if err != nil {
		return nil, err
	}

	loaded.tree = former.relocateScope(relocation.Scope, relocation.Parent)

	return loaded, nil
}

func (tree hierarchy) relocateScope(moved uuid.UUID, parent uuid.UUID) hierarchy {
	relocated := maps.Clone(tree)
	depth := len(tree[moved].lineage) - 1

	for id, item := range tree {
		if slices.Contains(item.lineage, moved) {
			item.lineage = slices.Concat(tree[parent].lineage, item.lineage[depth:])
			relocated[id] = item
		}
	}

	return relocated
}

// movedTargets lists what the move or restoration of a scope affects. A scope without applications becomes a partial
// target, as it does for a draft.
func (tree hierarchy) movedTargets(moved uuid.UUID, environments []uuid.UUID) []target {
	occupied := tree.listOccupied()
	selected := map[target]bool{}

	if len(environments) == 0 {
		environments = []uuid.UUID{uuid.Nil}
	}

	for id, item := range tree {
		application := item.kind == generated.ScopeKindApplication

		if item.archive != uuid.Nil || !slices.Contains(item.lineage, moved) || !application && occupied[id] {
			continue
		}

		for _, environment := range environments {
			partial := !application || environment == uuid.Nil
			selected[target{scope: id, environment: environment, partial: partial}] = true
		}
	}

	return tree.orderTargets(selected)
}

// digestVerdicts identifies the outcome of a move without its paths, which a rename changes.
func digestVerdicts(targets []target, digests []string) (string, error) {
	verdicts := []verdict{}

	for index, digest := range digests {
		if digest != "" {
			verdicts = append(verdicts, verdict{targets[index].scope, targets[index].environment, digest})
		}
	}

	slices.SortFunc(verdicts, func(left verdict, right verdict) int {
		return strings.Compare(
			left.Application.String()+left.Environment.String(), right.Application.String()+right.Environment.String(),
		)
	})

	return hashDocument(verdicts)
}

// findStranded lists entries that move away from the scope that holds the secret or template they use. A publication
// refuses such an entry, although it would still resolve. Archived environments count, because they can be restored.
// Archived scopes do not, because restoring one checks this again.
func (snapshot *snapshot) findStranded(
	ctx context.Context,
	source database.Source,
	relocation Relocation,
) ([]generated.Violation, error) {
	const statement = `
		SELECT e.path, e.environment_id, CASE WHEN s.kind = 'application' THEN s.id END, n.id IS NOT NULL
		FROM entries e
		JOIN scopes s ON s.id = e.scope_id
		JOIN entry_versions x ON x.entry_id = e.id AND x.revision = e.revision
		LEFT JOIN secrets n ON n.workspace_id = $1 AND n.id = x.secret_id AND n.scope_id = ANY ($3)
		LEFT JOIN templates t ON t.workspace_id = $1 AND t.scope_id = ANY ($3)
			AND t.id::text = x.workload->'template'->>'id'
		WHERE e.workspace_id = $1 AND e.scope_id = ANY ($2) AND NOT x.deleted
			AND (n.id IS NOT NULL OR t.id IS NOT NULL)
		ORDER BY e.path, e.id`

	moved := snapshot.former.activeBeneath(relocation.Scope)
	kept := snapshot.tree[relocation.Scope].lineage

	abandoned := slices.DeleteFunc(
		slices.Clone(snapshot.former[relocation.Scope].lineage),
		func(id uuid.UUID) bool {
			return slices.Contains(kept, id)
		},
	)

	return listStranded(ctx, source, statement, relocation.Workspace, moved, abandoned)
}

// listStranded describes the path, environment, and application of each entry that a statement finds, and whether it
// uses a secret instead of a template.
func listStranded(
	ctx context.Context,
	source database.Source,
	statement string,
	arguments ...any,
) ([]generated.Violation, error) {
	rows, err := source.Query(ctx, statement, arguments...)

	if err != nil {
		return nil, fmt.Errorf("read stranded entries: %w", err)
	}

	stranded, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (generated.Violation, error) {
		var path string
		var sealed bool

		found := generated.Violation{Introduced: true}
		err := row.Scan(&path, &found.EnvironmentID, &found.ApplicationID, &sealed)

		found.Path = &path
		found.Code = "template_unavailable"
		found.Message = "The workload uses a template from an application, group, or workspace that would not contain it."

		if sealed {
			found.Code = "secret_unavailable"
			found.Message = "The variable uses a secret from an application, group, or workspace that would not contain it."
		}

		return found, err
	})

	if err != nil {
		return nil, fmt.Errorf("read stranded entries: %w", err)
	}

	return stranded, nil
}

// traceMoves lists the changes whose effect differs because a scope moved after the draft was started. Nobody has
// reviewed that effect in the draft, so publishing it needs a new one. A move that alters nothing the draft does is no
// conflict.
func traceMoves(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	draft uuid.UUID,
	changes []record,
	measured impact,
) ([]generated.Conflict, error) {
	base, moves, err := listMoves(ctx, source, workspace, draft)

	if err != nil || len(moves) == 0 || len(changes) == 0 {
		return nil, err
	}

	current := measured.snapshot
	former, err := loadTree(ctx, source, workspace, base, region{subtrees: changedScopes(changes)})

	if err != nil || former.sameLineages(current.tree) {
		return nil, err
	}

	earlier, err := loadSnapshot(ctx, source, workspace, current.revision, former, measured.environments)

	if err != nil {
		return nil, err
	}

	earlier.applyDraft(changes)

	displaced := func(id uuid.UUID) bool {
		return !slices.Equal(former[id].lineage, current.tree[id].lineage)
	}

	targets := slices.DeleteFunc(earlier.affectedTargets(changes, measured.environments), func(target target) bool {
		return target.partial || !displaced(target.scope)
	})

	results := make([][]Outcome, len(targets))

	err = earlier.resolveTargets(ctx, source, targets, func(index int, before resolution, after resolution) {
		results[index] = earlier.compareOutcomes(targets[index], before.result, after.result)
	})

	if err != nil {
		return nil, err
	}

	// An outcome that both sides have is one the author saw. What remains appears on one side only.
	unseen := map[Outcome]bool{}

	for _, outcome := range slices.Concat(results...) {
		unseen[outcome] = true
	}

	for _, outcome := range measured.outcomes {
		if !displaced(outcome.Application) {
			continue
		}

		if unseen[outcome] {
			delete(unseen, outcome)
		} else {
			unseen[outcome] = true
		}
	}

	conflicts := map[uuid.UUID]generated.Conflict{}

	for outcome := range unseen {
		cause := findCause(moves, former[outcome.Application].lineage, current.tree[outcome.Application].lineage)

		for _, change := range selectCausing(changes, outcome, former, current.tree) {
			if known, ok := conflicts[*change.change]; ok && known.Revision >= cause.revision {
				continue
			}

			conflict := generated.Conflict{ChangeID: *change.change, Path: change.path, Revision: cause.revision}

			if cause.visible {
				conflict.MovedScopeID = &cause.scope
			}

			conflicts[*change.change] = conflict
		}
	}

	return slices.SortedFunc(maps.Values(conflicts), func(left generated.Conflict, right generated.Conflict) int {
		return slices.Compare(left.ChangeID[:], right.ChangeID[:])
	}), nil
}

// listMoves returns the draft's base revision and the moves since then, oldest first.
func listMoves(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	draft uuid.UUID,
) (int64, []relocated, error) {
	statement := `
		SELECT d.base_revision, m.revision, m.scope_id, ` + access.ScopedVisible(ctx, "s", 3) + `
		FROM drafts d
		JOIN scope_moves m ON m.workspace_id = d.workspace_id AND m.revision > d.base_revision
		JOIN scopes s ON s.id = m.scope_id
		WHERE d.workspace_id = $1 AND d.id = $2 ORDER BY m.revision`

	rows, err := source.Query(ctx, statement, workspace, draft, access.Subject(ctx))

	if err != nil {
		return 0, nil, fmt.Errorf("read later moves: %w", err)
	}

	var base int64

	moves, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (move relocated, err error) {
		err = row.Scan(&base, &move.revision, &move.scope, &move.visible)

		return move, err
	})

	if err != nil {
		return 0, nil, fmt.Errorf("read later moves: %w", err)
	}

	return base, moves, nil
}

// findCause returns the latest move of a scope that is or was above the application. There is one whenever the two
// lineages differ.
func findCause(moves []relocated, former []uuid.UUID, present []uuid.UUID) relocated {
	for _, move := range slices.Backward(moves) {
		if slices.Contains(former, move.scope) || slices.Contains(present, move.scope) {
			return move
		}
	}

	return relocated{}
}

// selectCausing returns the changes that name the altered path, or every change that reaches the application when none
// does. A variable, for example, alters the templates that use it.
func selectCausing(changes []record, outcome Outcome, trees ...hierarchy) []record {
	reaching := slices.DeleteFunc(slices.Clone(changes), func(change record) bool {
		if change.environment != nil && *change.environment != outcome.Environment {
			return true
		}

		return !slices.ContainsFunc(trees, func(tree hierarchy) bool {
			return slices.Contains(tree[outcome.Application].lineage, change.scope)
		})
	})

	named := slices.DeleteFunc(slices.Clone(reaching), func(change record) bool {
		return change.path != outcome.Path || change.keyFamily() != outcome.Family
	})

	if len(named) > 0 {
		return named
	}

	return reaching
}

func refuseConflicts(conflicts []generated.Conflict) error {
	if len(conflicts) == 0 {
		return nil
	}

	return fault.Conflict(
		"conflict",
		"Something this draft depends on was published after the draft was started. The details list what changed.",
	).Detailed(map[string]any{"conflicts": conflicts})
}
