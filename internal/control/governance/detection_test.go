package governance_test

import (
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/governance"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

func detects(detection object, options ...object) object {
	return merge(object{
		"mandatory": false, "approvals": 0, "separateAuthors": false, "separatePublisher": false, "detection": detection,
	}, options...)
}

func treats(treatment string, pattern string, key ...string) object {
	rule := object{"pattern": pattern, "treatment": treatment, "reason": "Because"}

	if len(key) > 0 {
		rule["key"] = key
	}

	return rule
}

func TestDetectionRulesAccumulate(t *testing.T) {
	f := newFixture(t)

	f.policy(t, "detection", f.app, detects(object{
		"rules": []object{treats("ordinary", "app.yml", "database", "password"), treats("ordinary", "app.yml", "title")},
	}), only(f.preview))
	f.policy(t, "detection", f.base, detects(object{
		"rules": []object{
			merge(treats("secret", "**", "**", "password"), object{"variable": "app.password"}), treats("ordinary", "a.txt"),
		},
	}, enforced))
	f.policy(t, "detection", f.app, detects(object{"intake": "warn", "rules": []object{treats("secret", "b.txt")}}))

	covered := governance.LoopPlace{Application: f.app, Environment: f.preview, Instance: uuid.New()}
	everywhere := governance.LoopPlace{Application: f.app}
	elsewhere := governance.LoopPlace{Application: f.far, Environment: f.preview}
	places := []governance.LoopPlace{covered, everywhere, elsewhere}

	source := &counter{Source: f.control.Pool}
	found, err := governance.ResolveDetection(t.Context(), source, f.workspace.ID, places)

	if err != nil {
		t.Fatal(err)
	}

	if source.queries > 3 {
		t.Errorf("took %d queries", source.queries)
	}

	for place, want := range map[governance.LoopPlace][]string{
		covered:    {"a.txt", "b.txt", "app.yml", "app.yml", "**"},
		everywhere: {"a.txt", "b.txt", "**"},
		elsewhere:  {"a.txt", "**"},
	} {
		var patterns []string

		rules := found[place].Rules

		for _, rule := range rules {
			patterns = append(patterns, rule.Pattern)
		}

		if !slices.Equal(patterns, want) {
			t.Fatalf("%+v: %q, want %q", place, patterns, want)
		}

		final := rules[len(rules)-1]

		if !slices.Equal(final.Key, []string{"**", "password"}) || final.Variable != "app.password" ||
			!final.Mandatory || final.Ordinary || !rules[0].Ordinary {
			t.Errorf("rules = %+v", rules)
		}
	}

	if found[covered].Intake != generated.IntakeWarn || found[elsewhere].Intake != generated.IntakeProtect {
		t.Errorf("intake = %s and %s", found[covered].Intake, found[elsewhere].Intake)
	}

	effective := expect[generated.EffectivePolicy](t, f.root, 200, get,
		f.prefix+"/effective-policy?kind=detection&scopeId="+f.app.String()+"&environmentId="+f.preview.String(), nil)

	if len(*effective.Detection.Rules) != 5 || *effective.Detection.Intake != generated.IntakeWarn {
		t.Errorf("effective = %+v", effective.Detection)
	}

	for _, source := range effective.Sources {
		if !source.Applies {
			t.Errorf("%s does not apply", source.Policy.ID)
		}
	}
}

func TestDetectionPolicyIsChecked(t *testing.T) {
	f := newFixture(t)
	path := f.prefix + "/policies"

	f.policy(t, "detection", f.base, detects(object{"intake": "protect"}, enforced))

	rules := func(rule object) object { return detects(object{"rules": []object{rule}}) }
	secret := treats("secret", "a.yml", "token")

	refuse(t, f.root, "mandatory_policy", post, path, policyBody("detection", f.app, detects(object{"intake": "warn"})))

	for _, settings := range []object{
		detects(object{}),
		detects(object{"intake": "protect"}, object{"approvals": 1}),
		rules(treats("secret", "../a")),
		rules(merge(object{}, secret, object{"reason": " "})),
		rules(merge(object{}, secret, object{"variable": "Not Valid"})),
		rules(merge(treats("ordinary", "a.yml", "token"), object{"variable": "a"})),
		loops(object{}),
	} {
		refuse(t, f.root, "invalid_request", post, path, policyBody("detection", f.app, settings))
	}

	refuse(t, f.root, "invalid_request", post, path, policyBody("detection", f.app, rules(secret), object{"path": "a"}))
	refuse(t, f.root, "invalid_request", post, path, policyBody("loop", f.app, merge(loops(object{}), rules(secret))))

	f.execute(t, "DELETE FROM grants WHERE user_id = $1", f.ada.id)

	body := grantBody(f.ada.id, "custom", f.left, nil)
	body["roleId"] = f.role(t, "Keeper", "config.read", "policy.manage").ID

	expect[any](t, f.root, 201, post, f.prefix+"/grants", body)

	mine := expect[generated.Policy](t, f.ada, 201, post, path, policyBody("detection", f.app, rules(secret)))
	exempt := object{"version": 1, "settings": rules(treats("ordinary", "a.yml", "token"))}

	refuse(t, f.ada, "forbidden", put, path+"/"+mine.ID.String(), exempt)
	expect[any](t, f.root, 200, put, path+"/"+mine.ID.String(), exempt)
}
