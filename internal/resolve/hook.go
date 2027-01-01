package resolve

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

const (
	// maxHookSeconds bounds how long one hook, or the wait after it, can hold an instance.
	maxHookSeconds = 3_600

	maxRetries = 10

	maxThreshold = 10_000

	maxArguments = 64

	maxHookText = 16_384

	maxInput = 1_000

	maxRules = 50

	maxPatterns = 50

	maxGlob = 512

	maxOrder = 1_000_000
)

var (
	// commandPattern matches the names an agent can allow. A path is never one, so a release cannot choose a program.
	commandPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)

	rulePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)

	headerPattern = regexp.MustCompile("^[A-Za-z0-9!#$%&'*+.^_`|~-]{1,128}$")
)

// collectHookReferences adds the variables that hooks name. Their paths begin with workload:hooks.
func collectHookReferences(places map[string][]string, hooks release.Hooks) {
	// The callback never fails.
	_, _ = hooks.ExpandText(func(place string, text string) (string, error) {
		for _, reference := range Scan([]byte(text)) {
			places[reference.Name] = append(places[reference.Name], "workload:"+place)
		}

		return text, nil
	})
}

func checkHookRules(hooks release.Hooks) []string {
	var problems []string

	for _, phase := range release.ListPhases() {
		hook := hooks.SelectPhase(phase)

		if hook == nil {
			continue
		}

		report := func(reason string) {
			problems = append(problems, "hooks."+phase+"."+reason)
		}

		checkHookFields(*hook, report)
		checkHookLimits(*hook, report)

		if hook.OnFailure != "" && (phase != release.PhaseDrain || hook.OnFailure != release.FailureContinue) {
			report("onFailure can only be continue, and only on the drain hook")
		}
	}

	if hooks.Drain != nil && hooks.Restore == nil {
		problems = append(problems, "hooks.drain needs hooks.restore, or a cancelled operation could not return traffic")
	}

	return append(problems, checkChangeRules(hooks.Changes)...)
}

func checkChangeRules(changes *release.ChangeHooks) []string {
	if changes == nil {
		return nil
	}

	var problems []string

	if !validMode(changes.Mode) {
		problems = append(problems, "hooks.changes.mode must be skip, automatic, or deferred")
	}

	if len(changes.Rules) > maxRules {
		problems = append(problems, fmt.Sprintf("hooks.changes.rules can have at most %d entries", maxRules))
	}

	for _, name := range slices.Sorted(maps.Keys(changes.Rules)) {
		rule := changes.Rules[name]
		report := func(reason string) {
			problems = append(problems, "hooks.changes.rules."+name+"."+reason)
		}

		if !rulePattern.MatchString(name) {
			problems = append(problems, fmt.Sprintf(
				"hooks.changes.rules has an invalid name %q. Use lowercase letters, digits, hyphens, and underscores", name,
			))
		}

		checkHookFields(rule.Hook, report)
		checkHookLimits(rule.Hook, report)
		checkRuleFields(rule, report)
	}

	return problems
}

func checkRuleFields(rule release.ChangeHook, report func(reason string)) {
	if !validMode(rule.Mode) {
		report("mode must be skip, automatic, or deferred")
	}

	if rule.OnFailure != "" && rule.OnFailure != release.FailureRollback {
		report("onFailure can only be rollback")
	}

	if rule.Order < -maxOrder || rule.Order > maxOrder {
		report(fmt.Sprintf("order must be between -%d and %d", maxOrder, maxOrder))
	}

	if len(rule.Paths) == 0 {
		report("paths needs at least one pattern")
	}

	for _, list := range []struct {
		name string

		patterns []string
	}{{"paths", rule.Paths}, {"exclude", rule.Exclude}} {
		if len(list.patterns) > maxPatterns {
			report(fmt.Sprintf("%s can have at most %d patterns", list.name, maxPatterns))
		}

		for _, pattern := range list.patterns {
			if len(pattern) > maxGlob || !protocol.ValidPattern(pattern) {
				report(list.name + " has a pattern that is not a relative path")

				break
			}
		}
	}
}

func validMode(mode string) bool {
	return mode == "" || mode == release.ModeSkip || mode == release.ModeAutomatic || mode == release.ModeDeferred
}

func checkHookLimits(hook release.Hook, report func(reason string)) {
	if hook.TimeoutSeconds < 0 || hook.TimeoutSeconds > maxHookSeconds {
		report(fmt.Sprintf("timeoutSeconds must be between 0 and %d", maxHookSeconds))
	}

	if hook.WaitSeconds < 0 || hook.WaitSeconds > maxHookSeconds {
		report(fmt.Sprintf("waitSeconds must be between 0 and %d", maxHookSeconds))
	}

	if hook.Retries < 0 || hook.Retries > maxRetries {
		report(fmt.Sprintf("retries must be between 0 and %d", maxRetries))
	}

	if hook.Retries > 0 && !hook.Repeatable {
		report("retries needs repeatable, which says that running the hook again does no harm")
	}
}

// checkHookFields also refuses fields of another kind, which would otherwise be ignored without a word.
func checkHookFields(hook release.Hook, report func(reason string)) {
	request := hook.URL != "" || hook.Method != "" || len(hook.Headers) > 0 || hook.Body != ""

	switch hook.Kind {
	case release.HookCommand:
		checkCommandFields(hook, report)

		if request || hook.Input != "" {
			report("kind command takes only command")
		}
	case release.HookHTTP:
		checkRequestFields(hook, report)

		if len(hook.Command) > 0 || hook.Input != "" {
			report("kind http takes only url, method, headers, and body")
		}
	case release.HookConsole:
		if hook.Input == "" || len(hook.Input) > maxInput || hasControlCharacter(hook.Input) {
			report(fmt.Sprintf("input must be one line of at most %d characters", maxInput))
		}

		if request || len(hook.Command) > 0 {
			report("kind console takes only input")
		}
	default:
		report("kind must be command, http, or console")
	}
}

func checkCommandFields(hook release.Hook, report func(reason string)) {
	if len(hook.Command) == 0 || !commandPattern.MatchString(hook.Command[0]) {
		report("command must begin with a name that the agent's own configuration allows, not a path")
	}

	if len(hook.Command) > maxArguments {
		report(fmt.Sprintf("command can have at most %d items", maxArguments))
	}

	if text := strings.Join(hook.Command, ""); len(text) > maxHookText || strings.ContainsRune(text, 0) {
		report(fmt.Sprintf("command must not contain a null character or more than %d characters", maxHookText))
	}
}

func checkRequestFields(hook release.Hook, report func(reason string)) {
	// A variable may supply the rest, so only the agent can check the whole address.
	if !strings.HasPrefix(hook.URL, "http://") && !strings.HasPrefix(hook.URL, "https://") {
		report("url must begin with http:// or https://")
	} else if len(hook.URL) > maxHookText || hasControlCharacter(hook.URL) {
		report("url is too long or contains control characters")
	}

	if !slices.Contains([]string{"", "GET", "POST", "PUT", "PATCH", "DELETE"}, hook.Method) {
		report("method must be GET, POST, PUT, PATCH, or DELETE")
	}

	if len(hook.Body) > maxHookText {
		report(fmt.Sprintf("body can have at most %d characters", maxHookText))
	}

	for _, name := range slices.Sorted(maps.Keys(hook.Headers)) {
		if !headerPattern.MatchString(name) || hasControlCharacter(hook.Headers[name]) {
			report(fmt.Sprintf("headers has an invalid entry %q", name))
		}
	}
}
