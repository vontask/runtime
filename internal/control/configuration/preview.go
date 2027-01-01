package configuration

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/resolve"
)

// impact is everything a draft would do if it were published on the snapshot's revision.
type impact struct {
	snapshot *snapshot

	environments []uuid.UUID

	items []generated.PreviewItem

	violations []generated.Violation

	outcomes []Outcome

	// uses lists where each conversion has effect, by the ID of the change.
	uses map[uuid.UUID][]generated.ConversionApplication
}

// PreviewPosition is where a page of a preview ends.
type PreviewPosition struct {
	Path string `json:"p"`

	Application uuid.UUID `json:"a"`

	Environment uuid.UUID `json:"e"`
}

func (handler *Handler) PreviewDraft(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	draft generated.DraftPath,
	params generated.PreviewDraftParams,
) {
	ctx := r.Context()
	position, err := httpapi.Position[PreviewPosition](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var preview generated.Preview

	err = ReadSnapshot(ctx, handler.pool, func(tx pgx.Tx) error {
		changes, err := openChanges(ctx, tx, workspace, draft)

		if err != nil {
			return err
		}

		preview.Conflicts, err = findConflicts(ctx, tx, workspace, draft)

		if err != nil {
			return err
		}

		measured, err := measureImpact(ctx, tx, workspace, changes)

		if err != nil {
			return err
		}

		pending, failed := describeAssets(changes)

		preview.Items = measured.items
		preview.PendingAssets = &pending
		preview.Violations = append(failed, measured.violations...)

		obstacles, err := traceConversions(ctx, tx, measured.snapshot, changes)

		if err != nil {
			return err
		}

		undecided, err := handler.traceCredentials(ctx, tx, workspace, changes)

		if err != nil {
			return err
		}

		preview.Violations = slices.Concat(preview.Violations, obstacles, undecided)

		moved, err := traceMoves(ctx, tx, workspace, draft, changes, measured)

		preview.Conflicts = append(preview.Conflicts, moved...)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	RespondPreview(w, r, preview, position, httpapi.Limit(params.Limit))
}

// RespondPreview sends one page of a complete preview.
func RespondPreview(
	w http.ResponseWriter,
	r *http.Request,
	preview generated.Preview,
	position *PreviewPosition,
	limit int,
) {
	if position != nil {
		preview.Items = slices.DeleteFunc(preview.Items, func(item generated.PreviewItem) bool {
			return comparePositions(positionItem(item), *position) <= 0
		})
	}

	var err error

	preview.Items, preview.NextCursor, err = httpapi.Paginate(preview.Items, limit, positionItem)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, preview)
}

func positionItem(item generated.PreviewItem) PreviewPosition {
	return PreviewPosition{
		Path:        item.ApplicationPath,
		Application: item.ApplicationID,
		Environment: item.EnvironmentID,
	}
}

func comparePositions(left PreviewPosition, right PreviewPosition) int {
	return cmp.Or(
		strings.Compare(left.Path, right.Path),
		slices.Compare(left.Application[:], right.Application[:]),
		slices.Compare(left.Environment[:], right.Environment[:]),
	)
}

// openChanges returns the changes of an unpublished draft that the caller may read. A submitted one is still compared
// and previewed, because that is what its reviewers judge.
func openChanges(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	id uuid.UUID,
) ([]record, error) {
	draft, err := findDraft(ctx, source, workspace, id)

	if err != nil {
		return nil, err
	}

	if draft.State != generated.Open && draft.State != generated.Submitted {
		return nil, closedDraft()
	}

	return loadChanges(ctx, source, workspace, id)
}

func loadChanges(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	draft uuid.UUID,
) ([]record, error) {
	const statement = `
		SELECT ` + changeColumns + ` FROM` + changeSources + `
		WHERE x.workspace_id = $1 AND x.draft_id = $2 ORDER BY x.id`

	const staged = "SELECT secret_id, id FROM secret_stages WHERE workspace_id = $1 AND draft_id = $2"

	changes, err := queryRecords(ctx, source, statement, workspace, draft)

	if err != nil {
		return nil, err
	}

	rows, err := source.Query(ctx, staged, workspace, draft)

	if err != nil {
		return nil, fmt.Errorf("read staged secrets: %w", err)
	}

	stages := map[uuid.UUID]uuid.UUID{}

	var secret, stage uuid.UUID

	_, err = pgx.ForEachRow(rows, []any{&secret, &stage}, func() error {
		stages[secret] = stage

		return nil
	})

	if err != nil {
		return nil, fmt.Errorf("read staged secrets: %w", err)
	}

	for index := range changes {
		change := &changes[index]

		change.draft = draft

		if change.secret == nil {
			continue
		}

		if stage, found := stages[*change.secret]; found {
			change.stage = &stage
		}
	}

	return changes, nil
}

// findConflicts lists entries that were published after the draft's base revision under a key the draft changes.
func findConflicts(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	draft uuid.UUID,
) ([]generated.Conflict, error) {
	const statement = `
		SELECT c.id, e.id, e.path, e.revision
		FROM drafts d
		JOIN draft_changes c ON c.draft_id = d.id
		JOIN entries e ON e.scope_id = c.scope_id AND e.environment_id IS NOT DISTINCT FROM c.environment_id
			AND e.family = c.family AND e.path = c.path
		WHERE d.workspace_id = $1 AND d.id = $2 AND e.revision > d.base_revision
		ORDER BY c.id`

	rows, err := source.Query(ctx, statement, workspace, draft)

	if err != nil {
		return nil, fmt.Errorf("read conflicts: %w", err)
	}

	conflicts, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (found generated.Conflict, err error) {
		err = row.Scan(&found.ChangeID, &found.EntryID, &found.Path, &found.Revision)

		return found, err
	})

	if err != nil {
		return nil, fmt.Errorf("read conflicts: %w", err)
	}

	return conflicts, nil
}

// measureImpact resolves every application and environment that a change can reach, on the latest revision.
func measureImpact(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	changes []record,
) (impact, error) {
	var measured impact

	revision, err := chooseRevision(ctx, source, workspace, nil)

	if err != nil {
		return impact{}, err
	}

	measured.environments, err = listEnvironments(ctx, source, workspace)

	if err != nil {
		return impact{}, err
	}

	tree, err := loadTree(ctx, source, workspace, revision, region{subtrees: changedScopes(changes)})

	if err != nil {
		return impact{}, err
	}

	measured.snapshot, err = loadSnapshot(ctx, source, workspace, revision, tree, measured.environments)

	if err != nil {
		return impact{}, err
	}

	measured.snapshot.applyDraft(changes)

	targets := measured.snapshot.affectedTargets(changes, measured.environments)
	compared := make([][]Outcome, len(targets))
	traced := make([][]usage, len(targets))

	items, violations, err := measured.snapshot.measureTargets(
		ctx, source, targets, func(index int, before resolution, after resolution) {
			compared[index] = measured.snapshot.compareOutcomes(targets[index], before.result, after.result)
			traced[index] = measured.snapshot.traceUses(targets[index], after.result)
		},
	)

	if err != nil {
		return impact{}, err
	}

	measured.items = items
	measured.violations = violations
	measured.outcomes = slices.Concat(compared...)
	measured.uses = map[uuid.UUID][]generated.ConversionApplication{}

	for _, found := range slices.Concat(traced...) {
		measured.uses[found.change] = append(measured.uses[found.change], found.application)
	}

	return measured, nil
}

// measureTargets summarises every target that changes and describes every violation. Inspect runs concurrently and must
// not keep a resolution.
func (snapshot *snapshot) measureTargets(
	ctx context.Context,
	source database.Source,
	targets []target,
	inspect func(index int, before resolution, after resolution),
) ([]generated.PreviewItem, []generated.Violation, error) {
	summaries := make([]generated.PreviewItem, len(targets))
	problems := make([][]generated.Violation, len(targets))
	providers, err := loadProviders(ctx, source, snapshot.workspace, targets)

	if err != nil {
		return nil, nil, err
	}

	visit := func(index int, before resolution, after resolution) {
		summaries[index] = snapshot.summariseTarget(targets[index], before, after)
		problems[index] = slices.Concat(
			snapshot.describeViolations(targets[index], after.violations, before.violations),
			snapshot.describeIncomplete(targets[index], providers[targets[index]], before, after),
		)

		inspect(index, before, after)
	}

	if err := snapshot.resolveTargets(ctx, source, targets, visit); err != nil {
		return nil, nil, err
	}

	items, violations := []generated.PreviewItem{}, []generated.Violation{}

	for index, summary := range summaries {
		violations = append(violations, problems[index]...)

		introduced := slices.ContainsFunc(problems[index], func(violation generated.Violation) bool {
			return violation.Introduced
		})

		if !targets[index].partial && (introduced || changesItem(summary)) {
			items = append(items, summary)
		}
	}

	slices.SortFunc(items, func(left generated.PreviewItem, right generated.PreviewItem) int {
		return comparePositions(positionItem(left), positionItem(right))
	})

	return items, violations, nil
}

// listEnvironments leaves out archived environments, which receive no releases.
func listEnvironments(ctx context.Context, source database.Source, workspace uuid.UUID) ([]uuid.UUID, error) {
	const statement = "SELECT id FROM environments WHERE workspace_id = $1 AND archived_at IS NULL ORDER BY id"

	rows, err := source.Query(ctx, statement, workspace)

	if err != nil {
		return nil, fmt.Errorf("read environments: %w", err)
	}

	environments, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])

	if err != nil {
		return nil, fmt.Errorf("read environments: %w", err)
	}

	return environments, nil
}

func changedScopes(changes []record) []uuid.UUID {
	scopes := []uuid.UUID{}

	for _, change := range changes {
		if !slices.Contains(scopes, change.scope) {
			scopes = append(scopes, change.scope)
		}
	}

	return scopes
}

// affectedTargets lists the applications beneath each change, in the environments the change covers. A scope without
// applications becomes a partial target, so an override of a mandatory entry is rejected before one exists there. An
// archived scope is left out, because restoring it resolves it again.
func (snapshot *snapshot) affectedTargets(changes []record, environments []uuid.UUID) []target {
	occupied := snapshot.tree.listOccupied()
	selected := map[target]bool{}

	for _, change := range changes {
		replaced, exists := snapshot.findPublished(change)

		covered := environments

		if change.environment != nil {
			covered = []uuid.UUID{}

			if slices.Contains(environments, *change.environment) {
				covered = []uuid.UUID{*change.environment}
			}
		} else if len(environments) == 0 {
			covered = []uuid.UUID{uuid.Nil}
		}

		for id, item := range snapshot.tree {
			application := item.kind == generated.ScopeKindApplication

			if item.archive != uuid.Nil || !slices.Contains(item.lineage, change.scope) || !application && occupied[id] {
				continue
			}

			if !change.selectsLineage(item.lineage) && (!exists || !replaced.selectsLineage(item.lineage)) {
				continue
			}

			for _, environment := range covered {
				partial := !application || environment == uuid.Nil
				selected[target{scope: id, environment: environment, partial: partial}] = true
			}
		}
	}

	return snapshot.tree.orderTargets(selected)
}

// listOccupied returns the scopes that are or contain an application in use.
func (tree hierarchy) listOccupied() map[uuid.UUID]bool {
	occupied := map[uuid.UUID]bool{}

	for _, item := range tree {
		if item.kind == generated.ScopeKindApplication && item.archive == uuid.Nil {
			for _, ancestor := range item.lineage {
				occupied[ancestor] = true
			}
		}
	}

	return occupied
}

// orderTargets places neighbours together. They share ancestors, so a batch reuses more content and pages stay stable.
func (tree hierarchy) orderTargets(selected map[target]bool) []target {
	targets := slices.Collect(maps.Keys(selected))

	slices.SortFunc(targets, func(left target, right target) int {
		return cmp.Or(
			strings.Compare(tree.scopePath(left.scope), tree.scopePath(right.scope)),
			slices.Compare(left.environment[:], right.environment[:]),
		)
	})

	return targets
}

func (record record) selectsLineage(lineage []uuid.UUID) bool {
	covers := func(id uuid.UUID) bool {
		return slices.Contains(lineage, id)
	}

	if record.deleted {
		return false
	}

	if len(record.include) > 0 {
		return slices.ContainsFunc(record.include, covers)
	}

	return !slices.ContainsFunc(record.exclude, covers)
}

func (snapshot *snapshot) summariseTarget(target target, before resolution, after resolution) generated.PreviewItem {
	item := generated.PreviewItem{
		ApplicationID:    target.scope,
		ApplicationPath:  snapshot.tree.scopePath(target.scope),
		EnvironmentID:    target.environment,
		ChangedVariables: len(changedVariables(before.result.Variables, after.result.Variables)),
		WorkloadChanged:  !reflect.DeepEqual(before.result.Manifest.Workload, after.result.Manifest.Workload),
	}

	for _, pair := range compareFiles(before.result.Manifest.Files, after.result.Manifest.Files) {
		switch {
		case pair.before == nil:
			item.AddedFiles++
		case pair.after == nil:
			item.RemovedFiles++
		default:
			item.ChangedFiles++
		}
	}

	return item
}

func changesItem(item generated.PreviewItem) bool {
	return item.AddedFiles+item.ChangedFiles+item.RemovedFiles+item.ChangedVariables > 0 || item.WorkloadChanged
}

// describeViolations marks a violation as introduced unless the published configuration already has the same one.
func (snapshot *snapshot) describeViolations(
	target target,
	current []resolve.Violation,
	previous []resolve.Violation,
) []generated.Violation {
	known := map[string]bool{}

	for _, violation := range previous {
		for _, key := range snapshot.violationKeys(violation) {
			known[key] = true
		}
	}

	described := make([]generated.Violation, 0, len(current))

	for _, violation := range current {
		item := generated.Violation{Code: violation.Code, Message: describeProblem(violation)}

		if violation.Path != "" {
			item.Path = &violation.Path
		}

		if !target.partial {
			item.ApplicationID = &target.scope
		}

		if target.environment != uuid.Nil {
			item.EnvironmentID = &target.environment
		}

		if violation.Origin != nil {
			item.ChangeID = snapshot.origins[violation.Origin.EntryID].change
		}

		item.Introduced = slices.ContainsFunc(snapshot.violationKeys(violation), func(key string) bool {
			return !known[key]
		})

		described = append(described, item)
	}

	return described
}

// violationKeys identifies a violation by its cause. A new file that uses an already undefined variable is a new
// cause, while a patch that fails at a different line is the same one. Every invalid workload field shares one path,
// so only its message separates them.
func (snapshot *snapshot) violationKeys(violation resolve.Violation) []string {
	key := violation.Code + "\n" + violation.Path

	if violation.Origin != nil {
		source := snapshot.origins[violation.Origin.EntryID]

		key += "\n" + source.scope.String()

		if source.environment != nil {
			key += "\n" + source.environment.String()
		}
	}

	if violation.Code == resolve.CodeWorkload || violation.Code == resolve.CodeIncomplete {
		key += "\n" + violation.Message
	}

	if len(violation.Paths) == 0 {
		return []string{key}
	}

	keys := make([]string, len(violation.Paths))

	for index, path := range violation.Paths {
		keys[index] = key + "\n" + path
	}

	return keys
}

// describeProblem lists every affected path, which the public violation has no property for.
func describeProblem(violation resolve.Violation) string {
	if len(violation.Paths) == 0 {
		return violation.Message
	}

	return violation.Message + " Affected: " + strings.Join(violation.Paths, ", ") + "."
}

// refuseViolations returns nil when there are none. A single cause keeps its own code.
func refuseViolations(violations []generated.Violation) error {
	if len(violations) == 0 {
		return nil
	}

	code := violations[0].Code

	for _, violation := range violations {
		if violation.Code != code {
			code = "configuration_invalid"

			break
		}
	}

	refused := fault.Unprocessable(code, "The configuration cannot be resolved. The details list every violation.")

	return refused.Detailed(map[string]any{"violations": violations})
}
