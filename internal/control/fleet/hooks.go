package fleet

import (
	"regexp"
	"slices"

	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
)

// matchedLimit bounds how many files one reported outcome may claim.
const matchedLimit = 1_000_000

var ruleName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)

// CheckSelection returns the selection that a command carries, which only run-hooks may and must have.
func CheckSelection(
	action generated.InstanceCommandAction,
	chosen *generated.HookSelection,
) (*protocol.HookSelection, error) {
	if action != generated.InstanceCommandActionRunHooks {
		if chosen != nil {
			return nil, fault.Invalid("Only run-hooks takes a selection of hooks.")
		}

		return nil, nil
	}

	if chosen == nil || !chosen.Select.Valid() {
		return nil, fault.Invalid("run-hooks needs hooks.select, which is pending, matched, or named.")
	}

	selection := &protocol.HookSelection{Select: protocol.SelectionKind(chosen.Select)}

	var names []string

	if chosen.Names != nil {
		names = *chosen.Names
	}

	if (selection.Select == protocol.SelectNamed) != (len(names) > 0) {
		return nil, fault.Invalid("Give hooks.names when hooks.select is named, and only then.")
	}

	if len(names) > protocol.HookLimit || slices.ContainsFunc(names, func(name string) bool {
		return !ruleName.MatchString(name)
	}) {
		return nil, fault.Invalid("hooks.names holds at most 50 names of change hooks.")
	}

	selection.Names = names

	return selection, nil
}

// describeOutcomes keeps what an agent may say about change hooks and drops the rest.
func describeOutcomes(reported []protocol.HookOutcome) []generated.ChangeHookOutcome {
	described := []generated.ChangeHookOutcome{}
	seen := map[string]bool{}

	for _, outcome := range reported[:min(len(reported), protocol.HookLimit)] {
		item := generated.ChangeHookOutcome{
			Name:  outcome.Name,
			State: generated.ChangeHookOutcomeState(outcome.State),
			Files: min(max(outcome.Files, 0), matchedLimit),
		}

		if ruleName.MatchString(item.Name) && item.State.Valid() && !seen[item.Name] {
			seen[item.Name] = true
			described = append(described, item)
		}
	}

	return described
}

// describePending does the same for the hooks that wait on an instance.
func describePending(reported []protocol.PendingHook) []protocol.PendingHook {
	described := []protocol.PendingHook{}
	seen := map[string]bool{}

	for _, entry := range reported[:min(len(reported), protocol.HookLimit)] {
		known := generated.PendingHookReason(entry.Reason).Valid()

		if ruleName.MatchString(entry.Name) && known && !seen[entry.Name] {
			seen[entry.Name] = true
			described = append(described, entry)
		}
	}

	return described
}
