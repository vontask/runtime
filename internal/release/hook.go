package release

import (
	"cmp"
	"maps"
	"slices"
)

// The phases of a lifecycle hook.
const (
	// PhaseDrain takes traffic away before a running application is stopped.
	PhaseDrain = "drain"

	// PhaseValidate decides whether a started application may receive traffic.
	PhaseValidate = "validate"

	// PhaseRestore returns traffic.
	PhaseRestore = "restore"

	// PhaseChange tells a running application that files were replaced. It belongs to no stop or start.
	PhaseChange = "change"
)

// The adapters that can carry out a hook.
const (
	// HookCommand runs a program that the agent's own configuration allows by name.
	HookCommand = "command"

	HookHTTP = "http"

	// HookConsole sends a line to the application through its provider.
	HookConsole = "console"
)

// FailureContinue lets an operation go on after its drain hook failed.
const FailureContinue = "continue"

// FailureRollback puts the previous files back after a change hook failed.
const FailureRollback = "rollback"

// The modes of change hooks.
const (
	// ModeSkip runs nothing and keeps nothing. It applies where no mode is named.
	ModeSkip = "skip"

	// ModeAutomatic runs the hooks once the files are in place.
	ModeAutomatic = "automatic"

	// ModeDeferred keeps the hooks on the instance until somebody runs them.
	ModeDeferred = "deferred"
)

// Hooks run around an application's stop and start. A nil hook does nothing.
type Hooks struct {
	Drain *Hook `json:"drain,omitempty"`

	Validate *Hook `json:"validate,omitempty"`

	Restore *Hook `json:"restore,omitempty"`

	Changes *ChangeHooks `json:"changes,omitempty"`
}

// ChangeHooks run when the files of a running application change.
type ChangeHooks struct {
	// Mode applies to every rule that names none. Empty means ModeSkip.
	Mode string `json:"mode,omitempty"`

	Rules map[string]ChangeHook `json:"rules,omitempty"`
}

// ChangeHook is a hook that runs when a file that it covers was written or removed.
type ChangeHook struct {
	Hook

	Mode string `json:"mode,omitempty"`

	// Order decides which hook runs first. Hooks of the same order run by name.
	Order int `json:"order,omitempty"`

	// Paths holds patterns like those of Loop policies. Exclude takes matching paths out again.
	Paths []string `json:"paths"`

	Exclude []string `json:"exclude,omitempty"`
}

// Hook is one step outside the application. Its text fields may refer to variables.
type Hook struct {
	Kind string `json:"kind"`

	// Command holds the name the agent allows, followed by arguments. No shell reads it.
	Command []string `json:"command,omitempty"`

	URL string `json:"url,omitempty"`

	// Method is GET when it is empty.
	Method string `json:"method,omitempty"`

	Headers map[string]string `json:"headers,omitempty"`

	Body string `json:"body,omitempty"`

	// Input is one console line.
	Input string `json:"input,omitempty"`

	// TimeoutSeconds limits one run. Zero uses the agent's default.
	TimeoutSeconds int `json:"timeoutSeconds,omitempty"`

	// WaitSeconds is how long to wait after a success, for connections that are still finishing.
	WaitSeconds int `json:"waitSeconds,omitempty"`

	// Repeatable says that running the hook again does no harm. Without it, one operation never runs the hook twice.
	Repeatable bool `json:"repeatable,omitempty"`

	// Retries is how many more runs a failure allows. It needs Repeatable.
	Retries int `json:"retries,omitempty"`

	// OnFailure is empty or FailureContinue.
	OnFailure string `json:"onFailure,omitempty"`
}

// Rollout says how a deployment of the release reacts to failed instances.
type Rollout struct {
	// FailureThreshold is how many failed instances stop the deployment. Zero means one.
	FailureThreshold int `json:"failureThreshold,omitempty"`

	// Rollback returns every instance to the previous active release after the deployment fails.
	Rollback bool `json:"rollback,omitempty"`
}

// ListPhases returns every phase in the order an operation passes them.
func ListPhases() []string {
	return []string{PhaseDrain, PhaseValidate, PhaseRestore}
}

// SelectPhase returns the hook of one phase, or nil.
func (hooks Hooks) SelectPhase(phase string) *Hook {
	switch phase {
	case PhaseDrain:
		return hooks.Drain
	case PhaseValidate:
		return hooks.Validate
	case PhaseRestore:
		return hooks.Restore
	default:
		return nil
	}
}

// Names returns the names of the rules in the order their hooks run.
func (changes *ChangeHooks) Names() []string {
	if changes == nil {
		return nil
	}

	return slices.SortedFunc(maps.Keys(changes.Rules), func(first string, second string) int {
		return cmp.Or(cmp.Compare(changes.Rules[first].Order, changes.Rules[second].Order), cmp.Compare(first, second))
	})
}

// SelectMode returns the mode of one rule. A mode that a deployment chose replaces every configured one.
func (changes *ChangeHooks) SelectMode(name string, chosen string) string {
	if changes == nil {
		return ModeSkip
	}

	return cmp.Or(chosen, changes.Rules[name].Mode, changes.Mode, ModeSkip)
}

// ExpandText returns a copy in which replace has rewritten every text that may refer to a variable. A place names the
// field, as in hooks.drain.url.
func (hooks Hooks) ExpandText(replace func(place string, text string) (string, error)) (Hooks, error) {
	for _, phase := range []struct {
		name string
		hook **Hook
	}{{PhaseDrain, &hooks.Drain}, {PhaseValidate, &hooks.Validate}, {PhaseRestore, &hooks.Restore}} {
		if *phase.hook == nil {
			continue
		}

		expanded, err := (*phase.hook).expandText("hooks."+phase.name+".", replace)

		if err != nil {
			return Hooks{}, err
		}

		*phase.hook = &expanded
	}

	if hooks.Changes == nil {
		return hooks, nil
	}

	changes := *hooks.Changes
	changes.Rules = maps.Clone(changes.Rules)

	for _, name := range slices.Sorted(maps.Keys(changes.Rules)) {
		rule := changes.Rules[name]
		expanded, err := rule.expandText("hooks.changes.rules."+name+".", replace)

		if err != nil {
			return Hooks{}, err
		}

		rule.Hook = expanded
		changes.Rules[name] = rule
	}

	hooks.Changes = &changes

	return hooks, nil
}

func (hook Hook) expandText(prefix string, replace func(place string, text string) (string, error)) (Hook, error) {
	var err error

	hook.Command = slices.Clone(hook.Command)
	hook.Headers = maps.Clone(hook.Headers)

	// The first item names the program, which must stay visible to whoever reviews the release.
	for index := 1; index < len(hook.Command); index++ {
		if hook.Command[index], err = replace(prefix+"command", hook.Command[index]); err != nil {
			return Hook{}, err
		}
	}

	for _, name := range slices.Sorted(maps.Keys(hook.Headers)) {
		if hook.Headers[name], err = replace(prefix+"headers."+name, hook.Headers[name]); err != nil {
			return Hook{}, err
		}
	}

	if hook.URL, err = replace(prefix+"url", hook.URL); err != nil {
		return Hook{}, err
	}

	if hook.Body, err = replace(prefix+"body", hook.Body); err != nil {
		return Hook{}, err
	}

	if hook.Input, err = replace(prefix+"input", hook.Input); err != nil {
		return Hook{}, err
	}

	return hook, nil
}
