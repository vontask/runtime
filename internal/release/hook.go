package release

import (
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

// Hooks run around an application's stop and start. A nil hook does nothing.
type Hooks struct {
	Drain *Hook `json:"drain,omitempty"`

	Validate *Hook `json:"validate,omitempty"`

	Restore *Hook `json:"restore,omitempty"`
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
