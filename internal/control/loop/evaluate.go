package loop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/configuration"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/releases"
	"github.com/vontask/runtime/internal/patch"
	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/resolve"
)

// item is one change of configuration that some live changes of a path lead to.
type item struct {
	changes []change

	entry generated.ChangePut

	// expected is the source that the path must have afterwards. It is nil for a removed file.
	expected *text

	mode generated.LoopMode

	result string

	// owner is the revision of the entry that this one replaces, or zero.
	owner int64
}

// inspection is what comparing a change with current configuration showed.
type inspection struct {
	released *text

	merged *text

	place generated.LoopPlace

	item item

	verdict verdict

	// settled is true when the verdict decides and there is nothing to publish.
	settled bool
}

// evaluator compares changes of one target with one snapshot of its configuration.
type evaluator struct {
	source database.Source

	target target

	bench *configuration.Workbench

	files map[uuid.UUID]map[string]release.File

	// forced is true when a person chose the change, which decides everything that is not a rule for people as well.
	forced bool
}

func openEvaluator(ctx context.Context, source database.Source, target target, forced bool) (*evaluator, error) {
	bench, err := configuration.OpenWorkbench(ctx, source, target.workspace, target.application, target.environment)

	if err != nil {
		return nil, err
	}

	return &evaluator{
		source: source, target: target, bench: bench, files: map[uuid.UUID]map[string]release.File{}, forced: forced,
	}, nil
}

// readReleased returns the source that a release was made from.
func (evaluator *evaluator) readReleased(ctx context.Context, id uuid.UUID, path string) (*text, error) {
	files, known := evaluator.files[id]

	if !known {
		stored, err := releases.LoadManifest(ctx, evaluator.source, evaluator.target.workspace, id)

		if err != nil {
			return nil, err
		}

		files = make(map[string]release.File, len(stored.Manifest.Files))

		for _, file := range stored.Manifest.Files {
			files[file.Path] = file
		}

		evaluator.files[id] = files
	}

	file, exists := files[path]

	if !exists {
		return nil, nil
	}

	if file.Asset {
		return &text{asset: true, digest: file.Digest, executable: file.Executable}, nil
	}

	content, err := configuration.ReadBlob(ctx, evaluator.source, evaluator.target.workspace, file.Digest)

	return &text{
		content: content, digest: file.Digest, executable: file.Executable, template: file.Template,
	}, err
}

// inspectChange decides what changes with the same content on several instances mean for current configuration.
func (evaluator *evaluator) inspectChange(
	ctx context.Context,
	changes []change,
	destination generated.LoopDestination,
) (inspection, error) {
	// The latest report was compared with the release that is most likely still active.
	latest := slices.MaxFunc(changes, func(left change, right change) int { return left.Received.Compare(right.Received) })
	target := evaluator.target
	place := generated.ChangePut{ScopeID: target.application, Path: latest.Path}
	found := inspection{place: generated.LoopPlace{ScopeID: target.application}}

	if destination == generated.LoopDestinationEnvironment {
		place.EnvironmentID = &target.environment
		found.place.EnvironmentID = &target.environment
	}

	released, err := evaluator.readReleased(ctx, latest.Release, latest.Path)

	if err != nil {
		return found, err
	}

	found.released = released

	own, err := evaluator.bench.ReadEntry(ctx, evaluator.source, place.EnvironmentID, latest.Path)

	if err != nil {
		return found, err
	}

	file, exists := evaluator.bench.ReadFile(latest.Path)
	found.item = item{changes: changes}

	if own != nil {
		found.item.owner = own.Revision
	}

	if latest.Form == generated.LoopFormMissing {
		return evaluator.inspectAbsence(ctx, found, place, own, file, exists)
	}

	if latest.Form == generated.LoopFormAsset {
		return found.inspectAsset(latest, file, exists), nil
	}

	if !exists || file.Asset || released == nil || released.asset {
		return found.conflict(nil, "The source no longer holds a file that this change could apply to."), nil
	}

	present := text{content: file.Content, executable: file.Executable, template: file.Template}
	wanted, err := applyChange(latest, *released)

	var failure *patch.Error

	if errors.As(err, &failure) {
		return found.hold("invalid_change", "The change cannot be applied to the source of its release."), nil
	}

	if err != nil {
		return found, err
	}

	if destroys(latest.Path, released.content, wanted.content) && !evaluator.forced {
		found.merged = &wanted

		return found.hold("destructive", "More than half of the file would be removed. A person has to decide."), nil
	}

	merged, conflicts, err := evaluator.combine(latest, *released, present, wanted)

	if errors.Is(err, errDiverged) {
		return found.conflict(conflicts, "The source changed in the same place since the release."), nil
	}

	if errors.As(err, &failure) {
		return found.hold("invalid_change", "The change cannot be combined with the current source."), nil
	}

	if err != nil {
		return found, err
	}

	found.merged = &merged
	found.item.result = digestText(merged)
	found.item.expected = &merged

	if merged.executable == present.executable && sameContent(latest.Path, present.content, merged.content) {
		return found.converge(file.Revision), nil
	}

	if own != nil && own.Mandatory && !evaluator.forced {
		return found.hold(
			"mandatory_configuration", "The destination is mandatory, so only a person can change it.",
		), nil
	}

	beneath, err := evaluator.readBeneath(ctx, place, own)

	if err != nil {
		return found, err
	}

	return evaluator.chooseEntry(ctx, found, draftEntries(place, own, present, beneath, merged))
}

// uploadPending is the reason of a binary whose bytes are not in asset storage yet.
const uploadPending = "upload_pending"

// inspectAsset compares a binary by its digest alone, because two versions cannot be merged. Its bytes must be in asset
// storage before anything may refer to them.
func (found inspection) inspectAsset(change change, file configuration.SourceFile, exists bool) inspection {
	found.item.result = change.Digest

	switch {
	case exists && file.Digest == change.Digest:
		return found.converge(file.Revision)
	case !exists || !file.Asset || found.released == nil || file.Digest != found.released.digest:
		return found.conflict([]string{""}, "The source has another version of this file since the release.")
	}

	return found.hold(uploadPending, "The file has not been uploaded to asset storage yet.")
}

// combine merges the change with what was published since its release. A person who chose a change in a conflict chose
// its side.
func (evaluator *evaluator) combine(
	change change,
	released text,
	present text,
	wanted text,
) (text, []string, error) {
	merged := text{executable: present.executable, template: present.template || wanted.template}

	if wanted.executable != released.executable {
		merged.executable = wanted.executable
	}

	if released.template != present.template && !evaluator.forced {
		return merged, []string{""}, errDiverged
	}

	content, conflicts, err := mergeContent(change.Path, released.content, present.content, wanted.content)

	if errors.Is(err, errDiverged) && evaluator.forced {
		if change.Form == generated.LoopFormContent {
			return wanted, nil, nil
		}

		content, err = applyPatch(change.Path, present.content, change.Patch)
	}

	merged.content = content

	return merged, conflicts, err
}

// readBeneath returns the file as it would be without the destination's own patch.
func (evaluator *evaluator) readBeneath(
	ctx context.Context,
	place generated.ChangePut,
	own *configuration.OwnedEntry,
) (*text, error) {
	if own == nil || own.Kind != generated.EntryKindPatch {
		return nil, nil
	}

	place.Kind = own.Kind
	place.Delete = new(true)

	trial, err := evaluator.bench.TryChanges(ctx, evaluator.source, []generated.ChangePut{place})

	if err != nil {
		return nil, err
	}

	file, exists := trial.ReadFile(place.Path)

	if !exists || file.Asset {
		return nil, nil
	}

	return &text{content: file.Content, executable: file.Executable, template: file.Template}, nil
}

// inspectAbsence handles a file that is gone. The destination's own entry is removed, or an inherited file is hidden.
func (evaluator *evaluator) inspectAbsence(
	ctx context.Context,
	found inspection,
	place generated.ChangePut,
	own *configuration.OwnedEntry,
	file configuration.SourceFile,
	exists bool,
) (inspection, error) {
	if !exists {
		return found.converge(evaluator.bench.Revision()), nil
	}

	released := found.released
	unchanged := released != nil && released.asset == file.Asset &&
		(released.digest == file.Digest || (!file.Asset && sameContent(place.Path, file.Content, released.content)))

	if !unchanged && !evaluator.forced {
		return found.conflict([]string{""}, "The source changed since the release, and the live file is gone."), nil
	}

	if own != nil && own.Mandatory && !evaluator.forced {
		return found.hold(
			"mandatory_configuration", "The destination is mandatory, so only a person can change it.",
		), nil
	}

	entries := []generated.ChangePut{}

	if own != nil {
		removal := place

		removal.Kind = own.Kind
		removal.Delete = new(true)

		entries = append(entries, removal)
	}

	exclusion := place

	exclusion.Kind = generated.EntryKindExclusion

	return evaluator.chooseEntry(ctx, found, append(entries, exclusion))
}

// chooseEntry takes the first entry that leads to exactly the expected file and breaks nothing.
func (evaluator *evaluator) chooseEntry(
	ctx context.Context,
	found inspection,
	entries []generated.ChangePut,
) (inspection, error) {
	refused := found.hold("overridden", "Another layer decides what this file holds, so the change has no effect here.")

	for _, entry := range entries {
		found.item.entry = entry

		trial, err := evaluator.bench.TryChanges(ctx, evaluator.source, []generated.ChangePut{entry})

		var failure *fault.Error

		if errors.As(err, &failure) && failure.Status < http.StatusInternalServerError {
			refused = found.hold(failure.Code, failure.Message)

			continue
		}

		if err != nil {
			return found, err
		}

		if len(trial.Violations) > 0 {
			refused = found.violate(trial.Violations)

			continue
		}

		if reaches(trial, found.item) {
			return found, nil
		}
	}

	return refused, nil
}

// reaches reports whether a trial leads to the file that an item expects.
func reaches(trial configuration.Trial, item item) bool {
	path := item.entry.Path
	file, exists := trial.ReadFile(path)

	if item.expected == nil {
		return !exists
	}

	return exists && file.Executable == item.expected.executable && file.Template == item.expected.template &&
		sameContent(path, file.Content, item.expected.content)
}

func (found inspection) settle(outcome verdict) inspection {
	found.verdict = outcome
	found.settled = true

	return found
}

func (found inspection) hold(reason string, message string) inspection {
	return found.settle(verdict{state: generated.LoopHeld, reason: reason, message: message})
}

func (found inspection) conflict(places []string, message string) inspection {
	return found.settle(verdict{
		state: generated.LoopConflict, reason: "source_changed", message: message, conflicts: places,
	})
}

func (found inspection) converge(revision int64) inspection {
	return found.settle(verdict{
		state: generated.LoopPublished, message: "Published configuration already holds this change.",
		revision: &revision, ruling: tolerate, result: optional(found.item.result),
	})
}

func (found inspection) violate(violations []generated.Violation) inspection {
	mandatory := slices.ContainsFunc(violations, func(violation generated.Violation) bool {
		return violation.Code == resolve.CodeMandatory
	})

	if mandatory {
		found = found.hold("mandatory_configuration", "Mandatory configuration of a parent decides this file.")
	} else {
		found = found.hold("validation_failed", "The configuration would not be valid with this change.")
	}

	found.verdict.violations = violations

	return found
}

// plan says what to do with every open change of a target.
type plan struct {
	moves []move

	direct []item

	proposed []item

	// next is when a waiting change can be looked at again. It is zero when none waits for a time.
	next time.Time

	// settling is true while newer content of a path waits, which may replace what a proposal holds.
	settling bool
}

func (plan *plan) wait(until time.Time) {
	if plan.next.IsZero() || until.Before(plan.next) {
		plan.next = until
	}
}

// planTarget evaluates changes against one snapshot. Changes that a person's own proposal holds are left to it.
func (handler *Handler) planTarget(
	ctx context.Context,
	source database.Source,
	target target,
	changes []change,
	now time.Time,
) (plan, error) {
	planned := plan{}
	rules, err := handler.readRules(ctx, source, target, changes)

	if err != nil {
		return planned, err
	}

	groups := map[string][]change{}

	for _, change := range changes {
		if change.Form == generated.LoopFormWithheld {
			continue
		}

		rule := rules[change.ID]

		if !rule.eligible() {
			planned.moves = append(planned.moves, move{change: change, verdict: verdict{state: generated.LoopObserved}})

			continue
		}

		groups[change.Path] = append(groups[change.Path], change)
	}

	if len(groups) == 0 {
		return planned, nil
	}

	evaluator, err := openEvaluator(ctx, source, target, false)

	if err != nil {
		return planned, err
	}

	items := []item{}

	for _, path := range sortedKeys(groups) {
		found, err := handler.planPath(ctx, evaluator, &planned, groups[path], rules, now)

		if err != nil {
			return planned, err
		}

		if found != nil {
			items = append(items, *found)
		}
	}

	items, err = evaluator.assessTogether(ctx, &planned, items)

	if err != nil {
		return planned, err
	}

	for _, item := range items {
		if item.mode == generated.LoopModeDirect {
			planned.direct = append(planned.direct, item)
		} else {
			planned.proposed = append(planned.proposed, item)
		}
	}

	return planned, nil
}

// planPath returns the item that the changes of one path lead to, or nil when they lead to a verdict or must wait.
func (handler *Handler) planPath(
	ctx context.Context,
	evaluator *evaluator,
	planned *plan,
	changes []change,
	rules map[uuid.UUID]rule,
	now time.Time,
) (*item, error) {
	ids := make([]uuid.UUID, len(changes))
	instances := make([]uuid.UUID, len(changes))

	var ready time.Time

	for index, change := range changes {
		ids[index] = change.ID
		instances[index] = change.Instance

		if settled := change.Received.Add(time.Duration(rules[change.ID].settle) * time.Second); settled.After(ready) {
			ready = settled
		}
	}

	decide := func(outcome verdict) {
		for _, change := range changes {
			planned.moves = append(planned.moves, move{change: change, verdict: outcome})
		}
	}

	if now.Before(ready) {
		planned.wait(ready)

		planned.settling = true

		// A new change waits visibly. One that was proposed or refused keeps saying so until then.
		for _, change := range changes {
			if change.State == generated.LoopObserved {
				planned.moves = append(planned.moves, move{change: change, verdict: verdict{state: generated.LoopPending}})
			}
		}

		return nil, nil
	}

	for _, change := range changes[1:] {
		if change.Payload != changes[0].Payload {
			decide(verdict{
				state: generated.LoopConflict, reason: "instances_diverge",
				message: "Instances hold different content. Choose one of them or restore them all.",
			})

			return nil, nil
		}
	}

	rule := rules[changes[0].ID]
	destination := rule.destination

	for _, change := range changes {
		if rules[change.ID].destination != destination {
			destination = generated.LoopDestinationEnvironment
		}
	}

	found, err := evaluator.inspectChange(ctx, changes, destination)

	if err != nil {
		return nil, err
	}

	if found.settled {
		decide(found.verdict)

		return nil, nil
	}

	modes, err := handler.weighModes(ctx, evaluator.source, evaluator.target, []reach{{
		path: changes[0].Path, instances: instances, everywhere: destination == generated.LoopDestinationApplication,
	}})

	if err != nil {
		return nil, err
	}

	found.item.mode = generated.LoopModeProposal

	// A missing file never leads to more than a proposal.
	if modes[0] == generated.LoopModeDirect && found.item.expected != nil {
		found.item.mode = generated.LoopModeDirect
	}

	// What is already under review was judged when it was proposed.
	reviewed := !slices.ContainsFunc(changes, func(change change) bool {
		return change.State != generated.LoopProposed
	})

	if reviewed {
		return &found.item, nil
	}

	// Frequent editing by a person is normal work.
	if slices.ContainsFunc(changes, func(change change) bool { return change.Session != nil }) {
		return &found.item, nil
	}

	past, err := readHistory(ctx, evaluator.source, evaluator.target, changes[0].Path, rule.churn, ids)

	if err != nil {
		return nil, err
	}

	if outcome, until, restrained := restrainPath(past, rule.churn, found.item.result, now); restrained {
		planned.wait(until)
		decide(outcome)

		return nil, nil
	}

	return &found.item, nil
}

// assessTogether returns the items that are valid in combination, and holds the ones that are not.
func (evaluator *evaluator) assessTogether(ctx context.Context, planned *plan, items []item) ([]item, error) {
	violations, err := evaluator.tryItems(ctx, items)

	if err != nil || len(violations) == 0 {
		return items, err
	}

	accepted := []item{}

	for _, candidate := range items {
		violations, err := evaluator.tryItems(ctx, append(accepted[:len(accepted):len(accepted)], candidate))

		if err != nil {
			return nil, err
		}

		if len(violations) == 0 {
			accepted = append(accepted, candidate)

			continue
		}

		for _, change := range candidate.changes {
			outcome := inspection{}.violate(violations).verdict
			planned.moves = append(planned.moves, move{change: change, verdict: outcome})
		}
	}

	return accepted, nil
}

func (evaluator *evaluator) tryItems(ctx context.Context, items []item) ([]generated.Violation, error) {
	if len(items) < 2 {
		return nil, nil
	}

	trial, err := evaluator.bench.TryChanges(ctx, evaluator.source, listEntries(items))

	return trial.Violations, err
}

func (handler *Handler) readRules(
	ctx context.Context,
	source database.Source,
	target target,
	changes []change,
) (map[uuid.UUID]rule, error) {
	places := listPlaces(target, changes)
	policies, err := handler.resolve(ctx, source, target.workspace, places)

	if err != nil {
		return nil, err
	}

	rules := make(map[uuid.UUID]rule, len(changes))

	for _, change := range changes {
		rules[change.ID] = chooseRule(policies[target.place(change.Instance)], change.Path)
	}

	return rules, nil
}

func listEntries(items []item) []generated.ChangePut {
	entries := make([]generated.ChangePut, len(items))

	for index, item := range items {
		entries[index] = item.entry
	}

	return entries
}

func listChanges(items []item) []change {
	changes := []change{}

	for _, item := range items {
		changes = append(changes, item.changes...)
	}

	return changes
}

// digestItems changes whenever the draft that would be made of the items does.
func digestItems(items []item) string {
	parts := []string{}

	for _, item := range items {
		entry, _ := json.Marshal(item.entry)

		parts = append(parts, string(entry), fmt.Sprint(item.owner))

		for _, change := range item.changes {
			parts = append(parts, change.ID.String())
		}
	}

	return release.HashContent([]byte(strings.Join(parts, "\n")))
}

// readClock returns the database's time, which every server agrees on.
func readClock(ctx context.Context, source database.Source) (time.Time, error) {
	var now time.Time

	if err := source.QueryRow(ctx, "SELECT now()").Scan(&now); err != nil {
		return now, fmt.Errorf("read clock: %w", err)
	}

	return now, nil
}

// readStage runs work on one consistent view of the database.
func (handler *Handler) readStage(ctx context.Context, work func(tx pgx.Tx) error) error {
	return configuration.ReadSnapshot(ctx, handler.pool, work)
}
