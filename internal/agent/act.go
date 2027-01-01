package agent

import (
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/vontask/runtime/internal/deploy"
	"github.com/vontask/runtime/internal/protocol"
)

// list returns the paths of all tracks in a stable order.
func (watch *watch) list() []string {
	return slices.Sorted(maps.Keys(watch.tracks))
}

// judgement is what policy asks for at one path now.
type judgement struct {
	action protocol.DriftAction

	// ruled is true when a ruling decided instead of the rule.
	ruled bool

	// remaining is how long a tolerated change may still stay, or zero without a limit.
	remaining time.Duration
}

// weigh applies the mandate to one change.
func (view *view) weigh(track *track, rule *protocol.LoopRule) judgement {
	missing := track.Change.Form == protocol.FormMissing

	for _, ruling := range view.mandate.Rulings {
		exact := ruling.Path == track.Change.Path && ruling.Digest == track.Change.Digest &&
			missing == (ruling.Digest == "")

		if exact && (ruling.Action == protocol.DriftTolerate || ruling.Action == protocol.DriftRestore) {
			return judgement{action: ruling.Action, ruled: true}
		}
	}

	// Restoring the old version would leave both side by side while the replacement is on its way to configuration.
	if track.Change.Successor != nil && (rule.Mode == protocol.LoopDirect || rule.Mode == protocol.LoopProposal) {
		return judgement{action: protocol.DriftTolerate}
	}

	if rule.Mode == protocol.LoopAuthoritative {
		return judgement{action: protocol.DriftRestore}
	}

	if rule.Drift != protocol.DriftTolerate || rule.ToleranceSeconds <= 0 {
		return judgement{action: rule.Drift}
	}

	limit := time.Duration(rule.ToleranceSeconds) * time.Second

	age := view.reading - track.Since

	// The system clock helps when the record of elapsed time was lost. Later changes may count from another time than
	// the first one.
	if track.Restored == 0 && track.Change.Count == 1 {
		age = max(age, view.now.Sub(track.Change.First))
	}

	if age < limit {
		return judgement{action: protocol.DriftTolerate, remaining: limit - age}
	}

	if rule.FollowUp == "" {
		return judgement{action: protocol.DriftEscalate}
	}

	return judgement{action: rule.FollowUp}
}

// group is what one policy asks to restore. It shares one record of evidence.
type group struct {
	policy  string
	version int
	need    urgency
}

// act tolerates, escalates, or restores every captured change.
func (view *view) act(ctx context.Context) error {
	watch := view.watch
	stale := view.mandate.lapsed(view.agent.tenure.state()) > 0
	barred := !view.marked || view.mandate.Suspended || view.depleted() || watch.header.Rebuilding
	batches := make(map[group][]string)

	for _, path := range watch.list() {
		track := watch.tracks[path]
		rule := view.mandate.rule(path)

		if !track.Active || !track.Captured || rule == nil {
			continue
		}

		verdict := view.weigh(track, rule)
		kind := group{policy: rule.PolicyID, version: rule.PolicyVersion, need: ordinary}

		if rule.Mandatory {
			kind.need = essential
		}

		if err := view.note(track, verdict); err != nil {
			return err
		}

		switch verdict.action {
		case protocol.DriftEscalate:
			if err := view.escalate(track, kind); err != nil {
				return err
			}
		case protocol.DriftRestore:
			// Age never makes the agent more permissive, and only what is mandatory outlives a stale mandate.
			if barred || (stale && !rule.Mandatory) || view.reading < track.patience() {
				continue
			}

			batches[kind] = append(batches[kind], path)
		}
	}

	for kind, paths := range batches {
		for chunk := range slices.Chunk(paths, listing) {
			if ctx.Err() != nil {
				return nil
			}

			if err := view.restore(kind, chunk); err != nil {
				return err
			}
		}
	}

	return nil
}

// depleted reports whether so many files are missing that the control plane has to judge the loss first. Files must not be
// written into a volume that is damaged or only partly mounted.
func (view *view) depleted() bool {
	return view.mandate.Loss != nil && view.mandate.Loss.Reached(view.missing, view.managed)
}

// patience returns the reading before which a contested file is left alone.
func (track *track) patience() time.Duration {
	if track.Strikes == 0 {
		return 0
	}

	return track.Restored + min(yielding<<min(track.Strikes-1, 16), surrender)
}

// note stores what a verdict changes about a track besides its action.
func (view *view) note(track *track, verdict judgement) error {
	kept := verdict.ruled && verdict.action == protocol.DriftTolerate
	limited := verdict.remaining > 0

	if track.Kept == kept && limited == (track.Change.Due != nil) {
		return nil
	}

	track.Kept = kept
	track.Change.Due = nil

	if limited {
		due := view.now.Add(verdict.remaining)
		track.Change.Due = &due
	}

	return view.watch.store(track, nil)
}

func (view *view) escalate(track *track, kind group) error {
	if track.Change.Action == protocol.DriftEscalate {
		return nil
	}

	record := protocol.Record{
		Action: protocol.ActionEscalate, Phase: protocol.PhaseObserved, InstanceID: view.item.id,
		ReleaseID: view.watch.header.Release, PolicyID: kind.policy, PolicyVersion: int64(kind.version),
		Paths: []string{track.Change.Path},
	}

	// Without space for evidence the next look tries again.
	if view.agent.journal.Append(record, kind.need) == nil {
		track.Change.Action = protocol.DriftEscalate

		return view.watch.store(track, nil)
	}

	return nil
}

// restore returns files to the active release. What replaced them is already captured, and the engine backs it up.
func (view *view) restore(kind group, paths []string) error {
	watch := view.watch
	paths, err := view.recheck(paths)

	if err != nil || len(paths) == 0 {
		return err
	}

	record := protocol.Record{
		Action: protocol.ActionRestore, Phase: protocol.PhaseAnnounced, InstanceID: view.item.id,
		ReleaseID: watch.header.Release, PolicyID: kind.policy, PolicyVersion: int64(kind.version), Paths: paths,
	}

	// The announcement comes first, so a restoration that cannot be recorded does not happen.
	if !view.agent.journal.Sound(kind.need) {
		return nil
	}

	for _, path := range paths {
		track := watch.tracks[path]
		track.Attempted = true

		if err := watch.store(track, nil); err != nil {
			return err
		}
	}

	if err := view.agent.journal.Append(record, kind.need); err != nil {
		return view.withdraw(paths)
	}

	restored, err := view.engine.Restore(paths)

	record.Phase = protocol.PhaseEnded
	record.Outcome, record.Code = judge(err, codeRestore)

	view.agent.note(record, essential)
	view.agent.tally.restore(record.Outcome)

	done := make([]string, 0, len(restored))

	for _, restoration := range restored {
		done = append(done, restoration.Path)
	}

	// A file that already matched again needed no restoration, and is no longer different either.
	if err == nil {
		done = paths
	}

	for _, path := range done {
		if failure := view.finish(watch.tracks[path]); failure != nil {
			return errors.Join(err, failure)
		}
	}

	drifted := slices.DeleteFunc(slices.Clone(view.item.drift()), func(path string) bool {
		return slices.Contains(done, path)
	})

	view.item.update(func() { view.item.drifted = drifted })

	notify(view.agent.changed)

	if err == nil {
		return nil
	}

	failed := slices.DeleteFunc(slices.Clone(paths), func(path string) bool { return slices.Contains(done, path) })

	view.agent.logger.Error("Restoring live files failed and will be retried.", "instance", view.item.id, "error", err)

	// A file that cannot be replaced must not fill the journal with attempts.
	for _, path := range failed {
		watch.tracks[path].Restored = view.reading
		watch.tracks[path].Strikes++

		watch.notices[path] = []protocol.Diagnostic{{
			Code: codeRestore, Path: path, PolicyID: kind.policy, Message: "The agent could not restore this file.",
		}}
	}

	return view.withdraw(failed)
}

// recheck leaves out files that changed since they were captured, because no decision was made about their content.
func (view *view) recheck(paths []string) ([]string, error) {
	findings, err := view.engine.Survey(view.watch.known)

	if err != nil {
		return nil, err
	}

	current := make(map[string]deploy.Finding, len(findings))

	for _, found := range findings {
		current[found.Path] = found
	}

	return slices.DeleteFunc(slices.Clone(paths), func(path string) bool {
		found, exists := current[path]
		track := view.watch.tracks[path]
		missing := track.Change.Form == protocol.FormMissing

		return !exists || found.Failure != nil || found.Signature.Digest != track.Digest || found.Missing != missing
	}), nil
}

func (view *view) withdraw(paths []string) error {
	for _, path := range paths {
		track := view.watch.tracks[path]
		track.Attempted = false

		if err := view.watch.store(track, nil); err != nil {
			return err
		}
	}

	return nil
}

// finish records that a path matches the release because the agent restored it.
func (view *view) finish(track *track) error {
	path := track.Change.Path

	delete(view.watch.known, path)
	delete(view.watch.unsteady, path)
	delete(view.watch.notices, path)

	if track.Change.Form == protocol.FormMissing {
		view.missing--
	}

	track.Active = false
	track.Attempted = false
	track.Restored = view.reading
	track.Change.Action = protocol.DriftRestore
	track.Change.Due = nil

	return view.watch.store(track, nil)
}

// attribute returns a function that finds out which files a session's change has altered. It must run right after the
// change, while the caller still holds busy, so that nothing else can have happened in between.
func (agent *Agent) attribute(item *instance, session string, touched []string) func() {
	nothing := func() {}
	held := agent.charter.current()

	if held == nil {
		return nothing
	}

	mandate := held.mandates[item.id]

	if mandate == nil || !mandate.detects || mandate.Placement != item.settlement().Placement {
		return nothing
	}

	engine, err := agent.open(item)

	if err != nil {
		return nothing
	}

	watch, err := agent.state(item)

	var before []deploy.Finding

	if err == nil {
		before, err = engine.Survey(watch.known)
	}

	if err != nil {
		_ = engine.Close()

		return nothing
	}

	return func() {
		defer engine.Close()

		after, err := engine.Survey(watch.known)

		if err == nil {
			err = watch.credit(session, touched, before, after)
		}

		if err != nil {
			agent.logger.Error("Recording who changed a file failed.", "instance", item.id, "error", err)
		}
	}
}

// credit notes the session for every path below the touched ones that differs between the surveys.
func (watch *watch) credit(session string, touched []string, before, after []deploy.Finding) error {
	digests := make(map[string]string, len(before))

	for _, found := range before {
		digests[found.Path] = found.Signature.Digest
	}

	authors := maps.Clone(watch.header.Authors)

	if authors == nil {
		authors = make(map[string]authorship)
	}

	for _, found := range after {
		if found.Signature.Digest == digests[found.Path] || !below(found.Path, touched) {
			continue
		}

		authors[found.Path] = authorship{Session: session, Digest: found.Signature.Digest}
	}

	if maps.Equal(authors, watch.header.Authors) {
		return nil
	}

	watch.header.Authors = authors

	return watch.save()
}

func below(name string, folders []string) bool {
	return slices.ContainsFunc(folders, func(folder string) bool {
		return folder == "" || folder == "." || name == folder ||
			(len(name) > len(folder) && name[:len(folder)] == folder && name[len(folder)] == '/')
	})
}
