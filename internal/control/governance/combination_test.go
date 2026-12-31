package governance

import (
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// chain is a root, a group, and an application, with one instance in one of two environments.
type chain struct {
	root, group, application uuid.UUID

	live, test uuid.UUID

	instance uuid.UUID
}

type option func(*policy)

func mandatory(policy *policy) {
	policy.settings.Mandatory = true
}

func onPath(path string) option {
	return func(policy *policy) {
		policy.path = path
	}
}

func inside(environment uuid.UUID) option {
	return func(policy *policy) {
		policy.environment = &environment
	}
}

func toInstance(environment uuid.UUID, instance uuid.UUID) option {
	return func(policy *policy) {
		policy.environment, policy.instance = &environment, &instance
	}
}

func rule(t *testing.T, scope uuid.UUID, settings generated.LoopSettings, options ...option) policy {
	t.Helper()

	complete, err := completeLoop(settings)

	if err != nil {
		t.Fatal(err)
	}

	made := policy{id: uuid.New(), version: 1, kind: generated.PolicyLoop, scope: scope}
	made.settings.Loop = &complete

	for _, apply := range options {
		apply(&made)
	}

	return made
}

func modes(mode generated.LoopMode, drift generated.LoopDrift) generated.LoopSettings {
	return generated.LoopSettings{Mode: &mode, Drift: &drift}
}

func TestLoopPoliciesCombine(t *testing.T) {
	c := chain{
		root: uuid.New(), group: uuid.New(), application: uuid.New(),
		live: uuid.New(), test: uuid.New(), instance: uuid.New(),
	}

	direct := modes(generated.LoopDirect, generated.DriftTolerate)
	propose := modes(generated.LoopProposal, generated.DriftRestore)
	observe := modes(generated.LoopObserve, generated.DriftTolerate)
	enforce := modes(generated.LoopAuthoritative, generated.DriftRestore)
	settled := func(settings generated.LoopSettings, seconds int) generated.LoopSettings {
		settings.SettleSeconds = &seconds

		return settings
	}
	limited := func(settings generated.LoopSettings, hours int, action generated.LoopResponse, minutes int) generated.LoopSettings {
		settings.FreshnessHours = &hours
		settings.Noncompliance = &generated.LoopNoncompliance{Action: action, AfterMinutes: &minutes}

		return settings
	}

	type outcome struct {
		mode      generated.LoopMode
		drift     generated.LoopDrift
		settle    int
		freshness int
		response  generated.LoopResponse
		mandatory bool
	}

	plain := func(mode generated.LoopMode, drift generated.LoopDrift) *outcome {
		return &outcome{mode, drift, 3, 24, generated.NoncomplianceContinue, false}
	}
	fixed := func(mode generated.LoopMode, drift generated.LoopDrift, settle int) *outcome {
		return &outcome{mode, drift, settle, 24, generated.NoncomplianceContinue, true}
	}

	for _, test := range []struct {
		name     string
		policies []policy
		path     string
		want     *outcome
	}{
		{"no policy", nil, "a.yml", nil},
		{"only another path", []policy{rule(t, c.root, direct, onPath("plugins/**"))}, "a.yml", nil},
		{"only another environment", []policy{rule(t, c.root, direct, inside(c.test))}, "a.yml", nil},
		{"application over group over root", []policy{
			rule(t, c.root, direct), rule(t, c.application, observe), rule(t, c.group, propose),
		}, "a.yml", plain(generated.LoopObserve, generated.DriftTolerate)},
		{"deeper scope over a narrower one above", []policy{
			rule(t, c.group, direct, inside(c.live), onPath("a.yml")), rule(t, c.application, observe),
		}, "a.yml", plain(generated.LoopObserve, generated.DriftTolerate)},
		{"instance over environment", []policy{
			rule(t, c.application, direct, inside(c.live)), rule(t, c.application, propose, toInstance(c.live, c.instance)),
		}, "a.yml", plain(generated.LoopProposal, generated.DriftRestore)},
		{"instance over environment and path", []policy{
			rule(t, c.application, direct, inside(c.live), onPath("a.yml")),
			rule(t, c.application, propose, toInstance(c.live, c.instance)),
		}, "a.yml", plain(generated.LoopProposal, generated.DriftRestore)},
		{"environment over path", []policy{
			rule(t, c.application, direct, onPath("a.yml")), rule(t, c.application, propose, inside(c.live)),
		}, "a.yml", plain(generated.LoopProposal, generated.DriftRestore)},
		{"longer path over shorter", []policy{
			rule(t, c.root, direct, onPath("**")), rule(t, c.root, propose, onPath("config/**")),
		}, "config/a.yml", plain(generated.LoopProposal, generated.DriftRestore)},
		{"the rest of the paths keeps the wider policy", []policy{
			rule(t, c.root, direct), rule(t, c.root, propose, onPath("config/**")),
		}, "a.yml", plain(generated.LoopDirect, generated.DriftTolerate)},
		{"mandatory fixes and leaves the rest", []policy{
			rule(t, c.root, enforce, mandatory), rule(t, c.application, settled(direct, 99)),
		}, "a.yml", fixed(generated.LoopAuthoritative, generated.DriftRestore, 99)},
		{"outermost mandatory wins", []policy{
			rule(t, c.root, enforce, mandatory), rule(t, c.group, direct, mandatory),
			rule(t, c.application, settled(observe, 99)),
		}, "a.yml", fixed(generated.LoopAuthoritative, generated.DriftRestore, 99)},
		{"mandatory below does not reach up", []policy{
			rule(t, c.root, settled(observe, 7)), rule(t, c.group, settled(direct, 8), mandatory),
		}, "a.yml", fixed(generated.LoopDirect, generated.DriftTolerate, 8)},
		{"mandatory path fixes its part", []policy{
			rule(t, c.root, enforce, mandatory, onPath("plugins/**")), rule(t, c.application, settled(direct, 99)),
		}, "plugins/a.yml", fixed(generated.LoopAuthoritative, generated.DriftRestore, 99)},
		{"mandatory path leaves the rest", []policy{
			rule(t, c.root, enforce, mandatory, onPath("plugins/**")), rule(t, c.application, direct),
		}, "a.yml", plain(generated.LoopDirect, generated.DriftTolerate)},
		{"overlapping paths", []policy{
			rule(t, c.root, enforce, mandatory, onPath("**/*.yml")),
			rule(t, c.application, settled(direct, 99), onPath("plugins/**")),
		}, "plugins/deep/a.yml", fixed(generated.LoopAuthoritative, generated.DriftRestore, 99)},
		{"beside the overlap", []policy{
			rule(t, c.root, enforce, mandatory, onPath("**/*.yml")), rule(t, c.application, direct, onPath("plugins/**")),
		}, "plugins/deep/a.txt", plain(generated.LoopDirect, generated.DriftTolerate)},
		{"mandatory policies cap whole instances", []policy{
			rule(t, c.root, limited(direct, 4, generated.NoncomplianceEscalate, 30), mandatory),
			rule(t, c.group, limited(direct, 6, generated.NoncomplianceShutdown, 60), mandatory),
			rule(t, c.application, limited(direct, 48, generated.NoncomplianceEscalate, 10)),
		}, "a.yml", &outcome{generated.LoopDirect, generated.DriftTolerate, 3, 4, generated.NoncomplianceShutdown, true}},
		{"a path policy does not decide for the instance", []policy{
			rule(t, c.root, limited(direct, 48, generated.NoncomplianceEscalate, 10)),
			rule(t, c.application, limited(observe, 2, generated.NoncomplianceShutdown, 10), onPath("a.yml")),
		}, "a.yml", &outcome{generated.LoopObserve, generated.DriftTolerate, 3, 48, generated.NoncomplianceEscalate, false}},
	} {
		t.Run(test.name, func(t *testing.T) {
			book := rulebook{
				lineages: map[uuid.UUID][]uuid.UUID{c.application: {c.root, c.group, c.application}},
				policies: test.policies,
			}

			// The order in which the database returns policies must not matter.
			for range 2 {
				slices.Reverse(book.policies)

				combined := combineLoop(book.coverPlace(generated.PolicyLoop, c.application, &c.live, &c.instance))
				found, matched := combined.Match(test.path)

				if !matched || test.want == nil {
					if matched != (test.want != nil) {
						t.Fatalf("matched = %t, rules %+v", matched, combined.Rules)
					}

					continue
				}

				settings := found.Settings
				got := outcome{
					*settings.Mode, *settings.Drift, *settings.SettleSeconds, *settings.FreshnessHours,
					settings.Noncompliance.Action, found.Mandatory,
				}

				if got != *test.want {
					t.Fatalf("got %+v, want %+v", got, *test.want)
				}
			}
		})
	}
}
