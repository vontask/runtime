package agent

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/vontask/runtime/internal/deploy"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

// backlog is what an instance remembers about change hooks between operations.
type backlog struct {
	// Process is the process that the pending hooks wait for. One that started since has read its files anyway.
	Process string `json:"process,omitempty"`

	Pending []protocol.PendingHook `json:"pending,omitempty"`

	// Matched names the rules that matched the most recent application of files.
	Matched []string `json:"matched,omitempty"`
}

// current returns the hooks that wait for this process.
func (waiting backlog) current(process string) []protocol.PendingHook {
	if process == "" || process != waiting.Process {
		return nil
	}

	return waiting.Pending
}

// applied is what one operation means for change hooks. It is on disk before a hook runs.
type applied struct {
	// Process is the process that the hooks are meant for.
	Process string `json:"process"`

	// Matches holds the rules that the files or the command chose, and what became of them.
	Matches []protocol.HookOutcome `json:"matches,omitempty"`

	// Before lists the hooks that waited when the operation began, which the return of the previous files restores.
	Before []protocol.PendingHook `json:"before,omitempty"`

	// Begun names the hooks that have started, which run again when the previous files return.
	Begun []string `json:"begun,omitempty"`
}

// outcomes returns what the result reports.
func (change *applied) outcomes() []protocol.HookOutcome {
	if change == nil {
		return nil
	}

	var decided []protocol.HookOutcome

	for _, match := range change.Matches {
		if match.State != "" {
			decided = append(decided, match)
		}
	}

	return decided
}

// matchRules returns the rules that cover any of the paths, in the order their hooks run.
func matchRules(changes *release.ChangeHooks, paths []string) []protocol.HookOutcome {
	var matches []protocol.HookOutcome

	for _, name := range changes.Names() {
		rule := changes.Rules[name]
		covers := func(target string) bool {
			within := func(pattern string) bool { return protocol.MatchPath(pattern, target) }

			return slices.ContainsFunc(rule.Paths, within) && !slices.ContainsFunc(rule.Exclude, within)
		}

		count := 0

		for _, target := range paths {
			if covers(target) {
				count++
			}
		}

		if count > 0 {
			matches = append(matches, protocol.HookOutcome{Name: name, Files: count})
		}
	}

	return matches
}

// revise changes what the instance remembers about change hooks. The caller must hold busy.
func (item *instance) revise(change func(waiting *backlog)) error {
	settled := item.settlement()
	settled.Backlog.Pending = slices.Clone(settled.Backlog.Pending)

	change(&settled.Backlog)

	return item.persist(settled)
}

// pend keeps one entry for each rule, and drops those that waited for an earlier process.
func (item *instance) pend(process, name string, reason protocol.PendingReason) error {
	return item.revise(func(waiting *backlog) {
		waiting.Pending = slices.Clone(waiting.current(process))
		waiting.Process = process

		entry := protocol.PendingHook{Name: name, Reason: reason}
		index, found := slices.BinarySearchFunc(waiting.Pending, name, func(earlier protocol.PendingHook, name string) int {
			return cmp.Compare(earlier.Name, name)
		})

		if found {
			waiting.Pending[index] = entry
		} else {
			waiting.Pending = slices.Insert(waiting.Pending, index, entry)
		}
	})
}

// dismiss removes the entries of the rules that keep rejects.
func (item *instance) dismiss(keep func(name string) bool) error {
	return item.revise(func(waiting *backlog) {
		waiting.Pending = slices.DeleteFunc(waiting.Pending, func(entry protocol.PendingHook) bool {
			return !keep(entry.Name)
		})
	})
}

func (item *instance) engage(name string) {
	item.update(func() { item.hooking = name })
}

// permit refuses hooks that could never run here, before anything has changed.
func (task *errand) permit(plan script) error {
	changes := plan.hooks.Changes

	for _, name := range changes.Names() {
		if changes.SelectMode(name, task.operation.ChangeHooks) != release.ModeAutomatic {
			continue
		}

		if err := task.authorise(plan, name); err != nil {
			return err
		}
	}

	return nil
}

func (task *errand) authorise(plan script, name string) error {
	err := task.agent.permit(task.provider, plan.hooks.Changes.Rules[name].Hook)

	if err != nil {
		return fail(codeRefused, fmt.Errorf("the change hook %s cannot run: %w", name, plan.censor(err)))
	}

	return nil
}

// note stores what the operation means for change hooks.
func (task *errand) note() error {
	if err := task.agent.ledger.amend(task.item.id, task.deed); err != nil {
		return fail(codeInternal, err)
	}

	return nil
}

// foresee records which rules the files are going to match, so that an attempt that follows an interrupted promotion,
// which has nothing left to write, still knows them.
func (task *errand) foresee(engine *deploy.Engine, plan script, incoming deploy.Pointer, process string) error {
	if task.deed.Applied != nil {
		return nil
	}

	paths, err := engine.Foresee(incoming)

	if err != nil {
		return task.interpret(codePromote, err)
	}

	task.deed.Applied = &applied{
		Process: process,
		Matches: matchRules(plan.hooks.Changes, paths),
		Before:  task.item.settlement().Backlog.current(process),
	}

	task.foreseen = true

	return task.note()
}

// match records the rules that the files really written and removed have matched.
func (task *errand) match(plan script, changed []string, continues bool) error {
	matches := matchRules(plan.hooks.Changes, changed)

	// An attempt that repeats a promotion writes nothing, which says nothing about what was applied.
	if len(changed) > 0 || task.operation.Attempt <= 1 {
		var names []string

		for _, match := range matches {
			names = append(names, match.Name)
		}

		err := task.item.revise(func(waiting *backlog) { waiting.Matched = names })

		if err != nil {
			return fail(codeInternal, err)
		}
	}

	change := task.deed.Applied

	if !continues || change == nil {
		return nil
	}

	if task.foreseen {
		change.Matches = matches

		return task.note()
	}

	for _, match := range matches {
		known := func(earlier protocol.HookOutcome) bool { return earlier.Name == match.Name }

		if !slices.ContainsFunc(change.Matches, known) {
			change.Matches = append(change.Matches, match)
		}
	}

	return task.note()
}

// react tells an application that kept running about its new files. After a return of the previous files it repeats the
// hooks that had begun.
func (task *errand) react(spec Spec, plan script) error {
	change := task.deed.Applied

	if change == nil {
		return nil
	}

	observation, err := task.provider.Observe(task.hard, task.item.id)

	if err != nil {
		return task.interpret(codeProvider, err)
	}

	// A process that started since has read its files anyway.
	if observation.Process != change.Process {
		return nil
	}

	var ran bool

	if task.deed.Failure != nil {
		ran, err = task.repeat(plan)
	} else {
		ran, err = task.announce(plan)
	}

	if err != nil || !ran {
		return err
	}

	if err := task.await(spec); err != nil {
		return fail(codeStart, err)
	}

	return nil
}

// announce treats each matching rule as its mode says. It reports whether any hook ran.
func (task *errand) announce(plan script) (bool, error) {
	var ran bool

	change := task.deed.Applied
	changes := plan.hooks.Changes

	for index := range change.Matches {
		match := &change.Matches[index]

		if changes == nil || changes.Rules[match.Name].Paths == nil {
			continue
		}

		switch changes.SelectMode(match.Name, task.operation.ChangeHooks) {
		case release.ModeSkip:
			match.State = protocol.OutcomeSkipped
		case release.ModeDeferred:
			if err := task.item.pend(change.Process, match.Name, protocol.PendingDeferred); err != nil {
				return ran, fail(codeInternal, err)
			}

			match.State = protocol.OutcomeDeferred
		default:
			state, failure := task.trigger(plan, match.Name, false)

			if task.hard.Err() != nil {
				return ran, task.hard.Err()
			}

			match.State = state
			ran = true

			if failure != nil && changes.Rules[match.Name].OnFailure == release.FailureRollback {
				for later := index + 1; later < len(change.Matches); later++ {
					change.Matches[later].State = protocol.OutcomeSkipped
				}

				if err := task.note(); err != nil {
					return ran, err
				}

				return ran, fail(codeChange, fmt.Errorf("the change hook %s failed: %w", match.Name, failure))
			}
		}
	}

	return ran, task.note()
}

// repeat runs the hooks that had begun once more, as the release that returned defines them. A failure does not stop
// the return.
func (task *errand) repeat(plan script) (bool, error) {
	var ran bool

	change := task.deed.Applied
	changes := plan.hooks.Changes
	defined := func(name string) bool { return changes != nil && changes.Rules[name].Paths != nil }

	err := task.item.revise(func(waiting *backlog) {
		waiting.Process = change.Process
		waiting.Pending = slices.Clone(change.Before)
	})

	if err == nil {
		err = task.item.dismiss(defined)
	}

	if err != nil {
		return false, fail(codeInternal, err)
	}

	for _, name := range change.Begun {
		if !defined(name) {
			continue
		}

		// The outcome stays that of the run under the release that failed.
		_, _ = task.trigger(plan, name, true)

		if task.hard.Err() != nil {
			return ran, task.hard.Err()
		}

		ran = true
	}

	return ran, nil
}

// trigger runs the hook of one rule. The rule counts as pending until the run has succeeded, so an interruption leaves
// it that way.
func (task *errand) trigger(plan script, name string, back bool) (protocol.OutcomeState, error) {
	change := task.deed.Applied

	if err := task.item.pend(change.Process, name, protocol.PendingInterrupted); err != nil {
		return protocol.OutcomeFailed, fail(codeInternal, err)
	}

	if !back && !slices.Contains(change.Begun, name) {
		change.Begun = append(change.Begun, name)
	}

	if err := task.note(); err != nil {
		return protocol.OutcomeFailed, err
	}

	task.item.engage(name)

	defer task.item.engage("")

	entry := rite{Phase: release.PhaseChange, Rule: name, Back: back}
	failure := task.usher().conduct(task.hard, entry, plan.hooks.Changes.Rules[name].Hook, plan)

	if task.hard.Err() != nil {
		return protocol.OutcomeInterrupted, task.hard.Err()
	}

	if failure == nil {
		if err := task.item.dismiss(func(other string) bool { return other != name }); err != nil {
			return protocol.OutcomeFailed, fail(codeInternal, err)
		}

		return protocol.OutcomeSucceeded, nil
	}

	state, reason := protocol.OutcomeFailed, protocol.PendingFailed

	if _, code := judge(failure, codeHook); code == codeInterrupted {
		state, reason = protocol.OutcomeInterrupted, protocol.PendingInterrupted
	}

	if err := task.item.pend(change.Process, name, reason); err != nil {
		return state, fail(codeInternal, err)
	}

	return state, failure
}

// choose returns the rules that a command selects, in the order their hooks run.
func (task *errand) choose(plan script, process string) []protocol.HookOutcome {
	selection := task.operation.Selection
	waiting := task.item.settlement().Backlog

	var names []string

	switch selection.Select {
	case protocol.SelectPending:
		for _, entry := range waiting.current(process) {
			names = append(names, entry.Name)
		}
	case protocol.SelectMatched:
		names = waiting.Matched
	default:
		names = selection.Names
	}

	var chosen []protocol.HookOutcome

	for _, name := range plan.hooks.Changes.Names() {
		if slices.Contains(names, name) {
			chosen = append(chosen, protocol.HookOutcome{Name: name})
		}
	}

	return chosen
}

// summon runs change hooks because somebody asked for it. It changes no files and restarts nothing.
func (task *errand) summon(engine *deploy.Engine) error {
	if task.operation.Selection == nil {
		return fail(codeInvalid, errors.New("the operation does not say which hooks to run"))
	}

	// A relocation or backup is copying the files, and a hook could change them.
	if task.item.settlement().Held {
		return fail(codeIdle, errors.New("the application is held stopped while its files are copied"))
	}

	if err := task.healthy(); err != nil {
		return err
	}

	tree, err := engine.Active()

	if err != nil {
		return task.interpret(codeInternal, err)
	}

	plan, err := task.agent.read(task.provider, engine, tree)

	if err != nil {
		return task.interpret(codeInternal, err)
	}

	observation, err := task.provider.Observe(task.soft, task.item.id)

	if err != nil {
		return task.interpret(codeProvider, err)
	}

	if !observation.running() {
		return fail(codeIdle, errors.New("the application is not running"))
	}

	// An earlier attempt has chosen already, and some of its hooks no longer wait.
	if task.deed.Applied == nil {
		process := observation.Process
		task.deed.Applied = &applied{Process: process, Matches: task.choose(plan, process)}
	}

	change := task.deed.Applied

	if change.Process != observation.Process {
		change.Matches = nil
		change.Process = observation.Process
	}

	for _, match := range change.Matches {
		if err := task.authorise(plan, match.Name); err != nil {
			return err
		}
	}

	if err := task.begin(); err != nil {
		return err
	}

	defined := plan.hooks.Changes.Names()

	if err := task.item.dismiss(func(name string) bool { return slices.Contains(defined, name) }); err != nil {
		return fail(codeInternal, err)
	}

	if len(change.Matches) == 0 {
		task.journey.record("hooks", "There was no change hook to run.")

		return task.note()
	}

	var failed []string

	for index := range change.Matches {
		match := &change.Matches[index]
		state, failure := task.trigger(plan, match.Name, false)

		if task.hard.Err() != nil {
			return task.hard.Err()
		}

		match.State = state

		if failure != nil {
			failed = append(failed, match.Name)
		}
	}

	if err := task.note(); err != nil {
		return err
	}

	if len(failed) > 0 {
		return fail(codeChange, fmt.Errorf("change hooks failed: %s", strings.Join(failed, ", ")))
	}

	return nil
}
