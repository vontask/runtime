package loop

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/assets"
	"github.com/vontask/runtime/internal/control/configuration"
	"github.com/vontask/runtime/internal/control/database"
	inventories "github.com/vontask/runtime/internal/control/discovery"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/releases"
	"github.com/vontask/runtime/internal/patch"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/resolve"
)

// item is one change of configuration that some live changes of a path lead to, or some new files.
type item struct {
	changes []change

	// offers are discovered files that the item adopts, in place of changes.
	offers []offer

	path string

	// entries has more than one only if the environment decides some of the changed keys and the application the others.
	entries []generated.ChangePut

	// contested names the keys that are left out, because the source changed them as well. They stay undecided.
	contested []string

	// protected names the keys whose new value is a credential that stayed on the machine.
	protected []string

	// adoptions are the credentials that become versions of secrets with the item.
	adoptions []adoption

	// successor is the file of another name that takes the place of the path, and must exist afterwards.
	successor *protocol.Successor

	// expected is the source that the path must have afterwards, or nil if it must have none.
	expected *text

	mode generated.LoopMode

	result string

	// owners are the revisions of the application's own entries.
	owners []int64
}

// waiting is what the changes say while a draft holds the item.
func (item item) waiting() verdict {
	if len(item.contested) > 0 {
		return verdict{
			state: generated.LoopPending, reason: "partly_contested", conflicts: item.contested,
			message: "The source changed some of these keys since the release. The other keys are used without them.",
		}
	}

	if len(item.protected) > 0 {
		return verdict{
			state: generated.LoopPending, reason: partlyWithheld, conflicts: item.protected,
			message: "Some of these keys hold credentials. The other keys are used without them.",
		}
	}

	return verdict{state: generated.LoopPending}
}

func (item item) everywhere() bool {
	return slices.ContainsFunc(item.entries, func(entry generated.ChangePut) bool { return entry.EnvironmentID == nil })
}

// route says where a change goes and in which form.
type route struct {
	destination generated.LoopDestination

	// whole replaces files even in formats with semantic patches.
	whole bool
}

func (rule rule) route() route {
	return route{
		destination: rule.destination, whole: rule.representation == generated.RepresentationFile,
	}
}

// inspection is what comparing a change with current configuration showed.
type inspection struct {
	released *text

	// base is what the live content and the source were last known to share, which is later than the release if Loop
	// published an earlier edit of the same file.
	base *text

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

	vault Vault

	// stages holds the requests for credentials by change and reference.
	stages map[uuid.UUID]map[string]stage

	// known holds the credentials that agents delivered, by path.
	known map[string][]credential

	// refusals says by path why a credential was not adopted.
	refusals map[string]verdict

	// taken holds the names that other files of the same reconciliation use.
	taken map[string]bool

	// mapped holds the secrets that variables of the same decision refer to, by their names.
	mapped map[string]uuid.UUID

	// personal is true when a person decides about credentials, and not about conflicts.
	personal bool

	// uploads is nil when nothing can bring files into asset storage.
	uploads Uploads

	// receipts holds the newest request for each change that needs an upload.
	receipts map[uuid.UUID]assets.Receipt

	// wishes are the uploads that have to be requested, and awaited all changes that wait for one.
	wishes []assets.Wish

	awaited []uuid.UUID
}

func openEvaluator(ctx context.Context, source database.Source, target target, forced bool) (*evaluator, error) {
	bench, err := configuration.OpenWorkbench(ctx, source, target.workspace, target.application, target.environment)

	if err != nil {
		return nil, err
	}

	return &evaluator{
		source: source, target: target, bench: bench, files: map[uuid.UUID]map[string]release.File{}, forced: forced,
		known: map[string][]credential{}, refusals: map[string]verdict{}, taken: map[string]bool{},
		mapped: map[string]uuid.UUID{},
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

// readBase returns the content of the last edit in a row whose publication was complete, or otherwise the release. Editing
// a file again before a deployment is no conflict with the source that the first edit led to.
func (evaluator *evaluator) readBase(ctx context.Context, change change, released *text) (*text, error) {
	statement := `
		WITH RECURSIVE chain (id, depth) AS (
			SELECT $1::uuid, 1
			UNION ALL
			SELECT c.ancestor_id, depth + 1 FROM chain JOIN loop_changes c USING (id)
			WHERE c.ancestor_id IS NOT NULL AND c.state <> 'published' AND depth < 100
		)` + selectChanges(true) + ` JOIN chain USING (id)
		WHERE c.state = 'published' AND c.conflicts = '{}' AND c.release_id = $2`

	if change.Ancestor == nil || released == nil {
		return released, nil
	}

	found, err := readChanges(ctx, evaluator.source, statement, *change.Ancestor, change.Release)

	if err != nil || len(found) == 0 {
		return released, err
	}

	former := found[0]

	if released.asset {
		if former.Form != generated.LoopFormAsset {
			return released, nil
		}

		return &text{asset: true, digest: former.Digest, executable: former.Executable}, nil
	}

	if !former.usable() || former.Form == generated.LoopFormAsset || former.Form == generated.LoopFormMissing {
		return released, nil
	}

	origin := *released

	if former.Template {
		origin = origin.lift()
	}

	wanted, err := applyChange(former, origin)

	if err == nil {
		wanted, _, err = withholdCredentials(former, origin, wanted)
	}

	if !released.template {
		wanted = wanted.lower()
	}

	var failure *patch.Error

	if errors.As(err, &failure) {
		return released, nil
	}

	return &wanted, err
}

// inspectChange decides what changes with the same content on several instances mean for current configuration.
func (evaluator *evaluator) inspectChange(
	ctx context.Context,
	changes []change,
	route route,
) (inspection, error) {
	// The latest report was compared with the release that is most likely still active.
	latest := slices.MaxFunc(changes, func(left change, right change) int { return left.Received.Compare(right.Received) })
	target := evaluator.target
	place := generated.ChangePut{ScopeID: target.application, Path: latest.Path}
	found := inspection{place: generated.LoopPlace{ScopeID: target.application}}

	if route.destination == generated.DestinationEnvironment {
		place.EnvironmentID = &target.environment
		found.place.EnvironmentID = &target.environment
	}

	released, err := evaluator.readReleased(ctx, latest.Release, latest.Path)

	if err != nil {
		return found, err
	}

	found.released = released
	found.base, err = evaluator.readBase(ctx, latest, released)

	if err != nil {
		return found, err
	}

	own, err := evaluator.bench.ReadEntry(ctx, evaluator.source, place.EnvironmentID, latest.Path)

	if err != nil {
		return found, err
	}

	file, exists := evaluator.bench.ReadFile(latest.Path)
	found.item = item{changes: changes, path: latest.Path}

	if own != nil {
		found.item.owners = append(found.item.owners, own.Revision)
	}

	if latest.Successor != nil {
		return evaluator.inspectSuccession(ctx, found, latest, file, exists)
	}

	if latest.Form == generated.LoopFormMissing {
		return evaluator.inspectAbsence(ctx, found, place, own, file, exists)
	}

	if latest.Form == generated.LoopFormAsset {
		return evaluator.inspectAsset(ctx, found, latest, file, exists)
	}

	if !exists || file.Asset || released == nil || released.asset {
		return found.conflict(nil, "The source no longer holds a file that this change could apply to."), nil
	}

	present := text{content: file.Content, executable: file.Executable, template: file.Template}
	known := evaluator.known[latest.Path]

	if len(known) == 1 && known[0].reference == "" {
		return evaluator.inspectDedicated(ctx, found, place, own, present)
	}

	origin := *released

	// An agent that left out a credential has escaped everything else that looks like a reference.
	if latest.Template {
		origin = origin.lift()
	}

	original, err := applyChange(latest, origin)

	var failure *patch.Error

	if errors.As(err, &failure) {
		return found.refuse(failure), nil
	}

	if err != nil {
		return found, err
	}

	wanted, protected, err := withholdCredentials(latest, origin, original)

	if errors.As(err, &failure) {
		return found.refuse(failure), nil
	}

	if err != nil {
		return found, err
	}

	if len(known) == 0 && !released.template {
		wanted = wanted.lower()
	}

	if destroys(latest.Path, released.content, wanted.content) && !evaluator.forced {
		found.merged = &wanted

		return found.hold("destructive", "More than half of the file would be removed. A person has to decide."), nil
	}

	base, current := *found.base, present
	converted := present.template && (latest.Ancestor != nil || latest.Template)

	// This change, a decision about one of its credentials, or an earlier change makes a template of the file, so its
	// versions are compared as templates.
	if !released.template && (wanted.template || converted) {
		wanted, base, current = wanted.lift(), base.lift(), current.lift()
	}

	merged, conflicts, err := evaluator.combine(latest.Path, base, current, wanted)

	if err == nil && len(known) > 0 {
		versions := comparison{original: original, base: base, present: current, merged: merged}
		merged, protected, err = evaluator.adoptKeys(ctx, &found.item, place, versions, protected)
	}

	if err == nil {
		protected, err = evaluator.dropSettled(ctx, latest, current, protected)
	}

	if errors.As(err, &failure) {
		return found.refuse(failure), nil
	}

	if err != nil {
		return found, err
	}

	// Without a new reference, nothing makes a template of the file.
	if len(known) > 0 && merged.template && !present.template && len(found.item.adoptions) == 0 {
		delete(evaluator.known, latest.Path)

		return evaluator.inspectChange(ctx, changes, route)
	}

	found.merged = &merged
	found.item.result = digestText(merged)
	found.item.expected = &merged

	same := merged.executable == present.executable && sameContent(latest.Path, current.content, merged.content)

	if same && len(found.item.adoptions) == 0 {
		if len(conflicts) > 0 {
			return found.conflict(conflicts, "The source changed in the same place since the release."), nil
		}

		if len(protected) > 0 {
			return evaluator.protect(found, protected), nil
		}

		return found.converge(file.Revision), nil
	}

	found.item.contested = conflicts
	found.item.protected = protected

	if own != nil && own.Mandatory && !evaluator.forced && !evaluator.personal {
		return found.hold(
			"mandatory_configuration", "The destination is mandatory, so only a person can change it.",
		), nil
	}

	entries := []generated.ChangePut{}

	if !same {
		entries, err = evaluator.amendLayers(ctx, &found.item, place, own, present, merged, route.whole)
	}

	if errors.As(err, &failure) {
		return found.refuse(failure), nil
	}

	var refused *fault.Error

	if errors.As(err, &refused) && refused.Status < http.StatusInternalServerError {
		return found.hold(refused.Code, refused.Message), nil
	}

	if err != nil {
		return found, err
	}

	for _, adopted := range found.item.adoptions {
		if adopted.entry.Path != "" {
			entries = append(entries, adopted.entry)
		}
	}

	return evaluator.chooseEntries(ctx, found, [][]generated.ChangePut{entries})
}

// withholdCredentials undoes the keys of an edit that hold a credential, and returns their names. The rest of the edit
// goes on. Credentials that the vault holds return as references to secrets afterwards, through adoptKeys.
func withholdCredentials(change change, released text, wanted text) (text, []string, error) {
	references := []string{}

	for _, finding := range change.Findings {
		if finding.Reference != "" {
			references = append(references, "${"+finding.Reference+"}")
		}
	}

	selected := func(content string) bool {
		return slices.ContainsFunc(references, func(name string) bool { return strings.Contains(content, name) })
	}

	if len(references) == 0 || !selected(string(wanted.content)) {
		return wanted, nil, nil
	}

	// Text without keys cannot be used in part.
	if !hasKeys(change.Path) {
		wanted.content = released.content

		return wanted, []string{""}, nil
	}

	format, err := patch.DetectFormat(change.Path)

	if err != nil {
		return wanted, nil, err
	}

	content, reverted, err := patch.RevertValues(format, released.content, wanted.content, selected)

	wanted.content = content

	return wanted, nameConflicts(reverted), err
}

// amendLayers returns the entries that record a change at its destination. Keys that the environment's own entry of the
// application decides are amended there, because a change beneath it would have no effect.
func (evaluator *evaluator) amendLayers(
	ctx context.Context,
	item *item,
	place generated.ChangePut,
	own *configuration.OwnedEntry,
	present text,
	wanted text,
	whole bool,
) ([]generated.ChangePut, error) {
	entries := []generated.ChangePut{}
	removed := []generated.ChangePut{}
	published := present

	if wanted.template {
		present = present.lift()
	}

	if place.EnvironmentID == nil {
		above, err := evaluator.bench.ReadEntry(ctx, evaluator.source, &evaluator.target.environment, place.Path)

		if err != nil {
			return nil, err
		}

		if above != nil {
			item.owners = append(item.owners, above.Revision)

			if above.Mandatory && !evaluator.forced && !evaluator.personal {
				return nil, fault.Conflict(
					"mandatory_configuration", "The environment's entry is mandatory, so only a person can change it.",
				)
			}

			upper := place
			upper.EnvironmentID = &evaluator.target.environment

			decided := wanted

			if above.Kind == generated.EntryKindPatch {
				decided, err = selectDecided(place.Path, above.Patch, present, wanted)

				if err != nil {
					return nil, err
				}
			}

			removed = append(removed, removal(upper, above))

			if !sameText(place.Path, present, decided) {
				inherited, err := evaluator.readWithout(ctx, place.Path, published, removed)

				if err != nil {
					return nil, err
				}

				entry, err := layer{place: upper, own: above, inherited: inherited}.amend(present, decided, whole)

				if err != nil {
					return nil, err
				}

				if entry != nil {
					entries = append(entries, *entry)
				}

				present = decided
			}

			if sameText(place.Path, present, wanted) {
				return entries, nil
			}
		}
	}

	if own != nil && own.Kind == generated.EntryKindPatch {
		removed = append(removed, removal(place, own))
	}

	inherited, err := evaluator.readWithout(ctx, place.Path, published, removed)

	if err != nil {
		return nil, err
	}

	entry, err := layer{place: place, own: own, inherited: inherited}.amend(present, wanted, whole)

	if err != nil || entry == nil {
		return entries, err
	}

	return append(entries, *entry), nil
}

func removal(place generated.ChangePut, own *configuration.OwnedEntry) generated.ChangePut {
	place.Kind = own.Kind
	place.Delete = new(true)

	return place
}

// sameText compares everything that an entry can change about a file.
func sameText(path string, left text, right text) bool {
	return left.executable == right.executable && left.template == right.template &&
		sameContent(path, left.content, right.content)
}

func selectDecided(path string, encoded []byte, present text, wanted text) (text, error) {
	format, err := patch.DetectFormat(path)

	if err != nil {
		return present, err
	}

	existing, err := patch.ParsePatch(encoded)

	if err != nil {
		return present, err
	}

	decided := present
	decided.content, err = patch.SelectDecided(format, existing, present.content, wanted.content)

	return decided, err
}

// combine merges the change with what was published since its release. A person who chose a change in a conflict chose
// its side.
func (evaluator *evaluator) combine(
	path string,
	released text,
	present text,
	wanted text,
) (text, []string, error) {
	merged := text{executable: present.executable, template: present.template || wanted.template}

	if wanted.executable != released.executable {
		merged.executable = wanted.executable
	}

	if released.template != present.template && !evaluator.forced {
		return present, []string{""}, nil
	}

	winner := patch.SideLeft

	if evaluator.forced {
		winner = patch.SideRight
	}

	content, conflicts, err := mergeContent(path, released.content, present.content, wanted.content, winner)

	merged.content = content

	if evaluator.forced {
		conflicts = nil
	}

	return merged, conflicts, err
}

// readWithout returns the file as it would be without some of the application's own entries.
func (evaluator *evaluator) readWithout(
	ctx context.Context,
	path string,
	present text,
	removals []generated.ChangePut,
) (text, error) {
	if len(removals) == 0 {
		return present, nil
	}

	trial, err := evaluator.bench.TryChanges(ctx, evaluator.source, removals)

	if err != nil {
		return text{}, err
	}

	// Without the application's own file, nothing may be left to inherit.
	file, _ := trial.ReadFile(path)

	return text{content: file.Content, executable: file.Executable, template: file.Template}, nil
}

// inspectAbsence handles a file that is gone. The destination's own entry is removed, which brings an inherited file back.
// Without such an entry, the inherited file is hidden.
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

	base := found.base
	unchanged := base != nil && base.asset == file.Asset &&
		(base.digest == file.Digest || (!file.Asset && sameContent(place.Path, file.Content, base.content)))

	if !unchanged && !evaluator.forced {
		return found.conflict([]string{""}, "The source changed since the release, and the live file is gone."), nil
	}

	if own != nil && own.Mandatory && !evaluator.forced && !evaluator.personal {
		return found.hold(
			"mandatory_configuration", "The destination is mandatory, so only a person can change it.",
		), nil
	}

	entry := place

	entry.Kind = generated.EntryKindExclusion

	if own != nil {
		entry = removal(place, own)

		trial, err := evaluator.bench.TryChanges(ctx, evaluator.source, []generated.ChangePut{entry})

		if err != nil {
			return found, err
		}

		if inherited, remains := trial.ReadFile(place.Path); remains && !inherited.Asset {
			found.item.expected = &text{
				content: inherited.Content, executable: inherited.Executable, template: inherited.Template,
			}
			found.item.result = digestText(*found.item.expected)
		}
	}

	return evaluator.chooseEntries(ctx, found, [][]generated.ChangePut{{entry}})
}

// chooseEntries takes the first alternative that leads to exactly the expected file and breaks nothing.
func (evaluator *evaluator) chooseEntries(
	ctx context.Context,
	found inspection,
	alternatives [][]generated.ChangePut,
) (inspection, error) {
	refused := found.hold("overridden", "Another entry in the configuration decides what this file holds, so the change has no effect here.")

	for _, entries := range alternatives {
		found.item.entries = entries

		trial, err := evaluator.bench.TryChanges(ctx, evaluator.source, entries)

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
	if item.successor != nil {
		latter, exists := trial.ReadFile(item.successor.Path)

		if !exists || latter.Digest != item.successor.Digest {
			return false
		}
	}

	file, exists := trial.ReadFile(item.path)

	if item.expected == nil {
		return !exists
	}

	if item.expected.asset {
		return exists && file.Digest == item.expected.digest && file.Executable == item.expected.executable
	}

	return exists && file.Executable == item.expected.executable && file.Template == item.expected.template &&
		sameContent(item.path, file.Content, item.expected.content)
}

func (found inspection) settle(outcome verdict) inspection {
	found.verdict = outcome
	found.settled = true

	return found
}

func (found inspection) hold(reason string, message string) inspection {
	return found.settle(verdict{state: generated.LoopHeld, reason: reason, message: message})
}

// refuse holds a change that cannot be expressed as operations, and never turns it into a file of its own.
func (found inspection) refuse(failure *patch.Error) inspection {
	message := "The change cannot be recorded"

	if failure.Path != "" {
		message += " at " + failure.Path
	}

	message += ": " + failure.Reason + "."

	switch failure.Code {
	case patch.CodeConflict:
		return found.hold("overridden", message)
	case patch.CodeDocument, patch.CodeValue, patch.CodeSize:
		return found.hold("unsupported_document", message)
	}

	return found.hold("invalid_change", message)
}

func (found inspection) conflict(places []string, message string) inspection {
	return found.settle(verdict{
		state: generated.LoopConflict, reason: "source_changed", message: message, conflicts: places,
	})
}

// partlyWithheld is the reason of a change that goes on without its credentials.
const partlyWithheld = "partly_withheld"

func (found inspection) protect(places []string) inspection {
	message := "The file holds a credential that nobody has decided about."

	if named := slices.DeleteFunc(slices.Clone(places), func(name string) bool { return name == "" }); len(named) > 0 {
		message = "These keys hold credentials that nobody has decided about: " + strings.Join(named, ", ") + "."
	}

	return found.settle(verdict{state: generated.LoopHeld, reason: "credential", message: truncate(message, textLimit)})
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

	requests []request

	direct []item

	proposed []item

	// next is when a waiting change can be looked at again. It is zero when none waits for a time.
	next time.Time

	// settling is true while newer content of a path waits, which may replace what a proposal holds.
	settling bool

	// wishes are the uploads to request, and awaited all changes that wait for one.
	wishes []assets.Wish

	awaited []uuid.UUID

	// rulings say what becomes of discovered files that lead to no item.
	rulings []inventories.Ruling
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
		rule := rules[change.ID]

		if change.Form == generated.LoopFormWithheld && (!rule.adopts() || len(listCredentials(change)) == 0) {
			planned.returnWithheld(change)

			continue
		}

		if !rule.accepts(change) {
			planned.moves = append(planned.moves, move{change: change, verdict: verdict{state: generated.LoopObserved}})

			continue
		}

		groups[change.Path] = append(groups[change.Path], change)
	}

	offers, err := handler.gatherOffers(ctx, source, target, &planned)

	if err != nil || len(groups)+len(offers) == 0 {
		return planned, err
	}

	evaluator, err := openEvaluator(ctx, source, target, false)

	if err != nil {
		return planned, err
	}

	evaluator.vault = handler.vault

	if err := evaluator.readStages(ctx, changes); err != nil {
		return planned, err
	}

	if err := evaluator.readUploads(ctx, handler, changes); err != nil {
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

	files, err := handler.planFiles(ctx, evaluator, &planned, offers, now)

	if err != nil {
		return planned, err
	}

	planned.wishes = evaluator.wishes
	planned.awaited = evaluator.awaited

	items, err = evaluator.assessTogether(ctx, &planned, append(items, files...))

	if err != nil {
		return planned, err
	}

	for _, item := range items {
		if item.mode == generated.LoopDirect {
			planned.direct = append(planned.direct, item)
		} else {
			planned.proposed = append(planned.proposed, item)
		}
	}

	return planned, nil
}

// returnWithheld gives a change without content its first state again, for example when policy stopped adopting.
func (plan *plan) returnWithheld(change change) {
	if change.State == generated.LoopWithheld {
		return
	}

	plan.moves = append(plan.moves, move{change: change, verdict: verdict{
		state: generated.LoopWithheld, reason: change.Withheld[0].Reason,
	}})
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
	ids := listIDs(changes)

	var ready time.Time

	for _, change := range changes {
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

	withheld := changes[0].Form == generated.LoopFormWithheld

	for _, change := range changes[1:] {
		// Machines key the digests of files with credentials, so only the values themselves can be compared.
		hidden := withheld && change.Form == generated.LoopFormWithheld &&
			slices.EqualFunc(listCredentials(change), listCredentials(changes[0]), credential.matches)

		if change.Payload != changes[0].Payload && !hidden {
			decide(verdict{
				state: generated.LoopConflict, reason: "instances_diverge",
				message: "Instances hold different content. Choose one of them or restore them all.",
			})

			return nil, nil
		}
	}

	adopting := !slices.ContainsFunc(changes, func(change change) bool { return !rules[change.ID].adopts() })

	if adopting {
		divergent, complete, err := evaluator.gatherCredentials(ctx, planned, changes, now)

		if err != nil {
			return nil, err
		}

		if !complete {
			planned.settling = true

			decide(verdict{
				state: generated.LoopPending, reason: credentialRequested,
				message: "The agent was asked for the credentials in this file.",
			})

			return nil, nil
		}

		if len(divergent) > 0 {
			decide(verdict{
				state: generated.LoopConflict, reason: "instances_diverge", conflicts: divergent,
				message: "Instances hold different credentials. Choose one of them or restore them all.",
			})

			return nil, nil
		}
	}

	if withheld && len(evaluator.known[changes[0].Path]) == 0 {
		for _, change := range changes {
			planned.returnWithheld(change)
		}

		return nil, nil
	}

	rule := rules[changes[0].ID]
	found, err := evaluator.inspectChange(ctx, changes, combineRoutes(rules, changes))

	if err != nil {
		return nil, err
	}

	if found.settled {
		decide(found.verdict)

		return nil, nil
	}

	modes, err := handler.weighModes(ctx, evaluator.source, evaluator.target, found.item.spread())

	if err != nil {
		return nil, err
	}

	found.item.mode = generated.LoopProposal

	// A missing file never leads to more than a proposal.
	if modes[0] == generated.LoopDirect && changes[0].Form != generated.LoopFormMissing {
		found.item.mode = generated.LoopDirect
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

	past.suppressed = slices.ContainsFunc(changes, func(change change) bool {
		return change.State == generated.LoopSuppressed
	})

	if outcome, until, restrained := restrainPath(past, rule.churn, found.item.result, now); restrained {
		planned.wait(until)
		decide(outcome)

		return nil, nil
	}

	return &found.item, nil
}

// combineRoutes returns where the changes of one path go. Where policies of the instances differ, the one that reaches
// less decides.
func combineRoutes(rules map[uuid.UUID]rule, changes []change) route {
	combined := rules[changes[0].ID].route()

	for _, change := range changes {
		other := rules[change.ID].route()
		combined.whole = combined.whole && other.whole

		if other.destination != combined.destination {
			combined.destination = generated.DestinationEnvironment
		}
	}

	return combined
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

		outcome := inspection{}.violate(violations).verdict

		planned.adopt(candidate.offers, detain(outcome.reason, outcome.message))

		for _, change := range candidate.changes {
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
		rules[change.ID] = weighRule(policies[target.place(change.Instance)], change)
	}

	return rules, nil
}

func listEntries(items []item) []generated.ChangePut {
	entries := []generated.ChangePut{}

	for _, item := range items {
		entries = append(entries, item.entries...)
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
		parts = append(parts, string(encode(item.entries)), fmt.Sprint(item.owners, item.contested, item.protected))

		// A new value for the same secret needs another review.
		for _, adopted := range item.adoptions {
			parts = append(parts, adopted.stage.String())
		}

		for _, change := range item.changes {
			parts = append(parts, change.ID.String())
		}

		for _, offer := range item.offers {
			parts = append(parts, offer.ID.String(), offer.Digest)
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
