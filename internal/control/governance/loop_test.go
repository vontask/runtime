package governance_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/governance"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// loops returns the settings of a loop policy.
func loops(loop object, options ...object) object {
	return merge(object{
		"mandatory": false, "approvals": 0, "separateAuthors": false, "separatePublisher": false, "loop": loop,
	}, options...)
}

var enforced = object{"mandatory": true}

func discovers(rules ...object) object {
	return object{"discovery": object{"rules": rules}}
}

func TestLoopSettingsAreCompleteAndConsistent(t *testing.T) {
	f := newFixture(t)
	path := f.prefix + "/policies"

	found := f.policy(t, "loop", f.base, loops(object{"mode": "authoritative"})).Settings.Loop
	content, _ := json.Marshal(found)

	const want = `{"apply":"manual","assets":false,"churn":{"changes":5,"quietMinutes":30,"windowMinutes":60},` +
		`"credentials":"protect","destination":"environment","drift":"restore","followUp":"escalate","freshnessHours":24,` +
		`"loss":{"files":5,"percent":50},"mode":"authoritative","noncompliance":{"action":"continue"},` +
		`"representation":"patch","settleSeconds":3,"volatile":[]}`

	if string(content) != want {
		t.Fatalf("settings = %s", content)
	}

	refuse(t, f.root, "policy_exists", post, path, policyBody("loop", f.base, loops(object{})))

	volatile := func(rule object) object { return object{"volatile": []object{rule}} }

	for _, test := range []struct {
		settings object
		message  string
	}{
		{loops(object{"toleranceMinutes": 5}), "needs a followUp"},
		{loops(object{"toleranceMinutes": 5, "followUp": "restore", "drift": "escalate"}), "Only drift tolerate"},
		{loops(object{"toleranceMinutes": 0, "followUp": "restore"}), "toleranceMinutes"},
		{loops(object{"mode": "authoritative", "drift": "tolerate"}), "always restores"},
		{loops(object{"mode": "disabled", "drift": "restore"}), "detects nothing"},
		{loops(object{"noncompliance": object{"action": "shutdown"}}), "grace period"},
		{loops(volatile(object{"path": "a.yml", "key": []string{"seen"}, "reason": " "})), "needs a reason"},
		{loops(volatile(object{"path": "a.yml", "key": []string{"seen"}})), "reason"},
		{loops(volatile(object{"path": "a.yml", "key": []string{"*"}, "reason": "Because"})), "whole files"},
		{loops(volatile(object{"path": "../a.yml", "key": []string{"seen"}, "reason": "Because"})), "path pattern"},
		{loops(discovers(object{"pattern": "plugins/["})), "discovery pattern"},
		{loops(discovers(object{"pattern": "a", "exclude": true, "content": true})), "leaves out"},
		{loops(discovers(object{"pattern": "a", "adopt": true})), "Only a policy limited"},
		{loops(object{"credentials": "adopt"}), "adopt credentials"},
		{loops(object{"mode": "sometimes"}), "mode"},
		{loops(object{}, object{"approvals": 1}), "asks for no approvals"},
		{asks(0, object{"separateAuthors": false}), "needs its live change settings"},
	} {
		failure := refuse(t, f.root, "invalid_request", post, path, policyBody("loop", f.app, test.settings))

		if !strings.Contains(failure.Message, test.message) {
			t.Errorf("%v: %q does not explain %q", test.settings, failure.Message, test.message)
		}
	}

	searching := loops(discovers(object{"pattern": "plugins/**"}))

	refuse(t, f.root, "invalid_request", post, path, policyBody("loop", f.app, searching, object{"path": "plugins/**"}))
	refuse(t, f.root, "invalid_request", post, path, policyBody("publication", f.app, loops(object{})))
	refuse(t, f.root, "invalid_request", post, path, policyBody("loop", f.app, loops(object{}), object{"path": "/a"}))
}

func TestLoopPolicyKeepsVersions(t *testing.T) {
	f := newFixture(t)
	policy := f.policy(t, "loop", f.app, loops(object{"settleSeconds": 20}), only(f.preview), object{"path": "config/**"})
	path := f.prefix + "/policies/" + policy.ID.String()

	expect[any](t, f.root, 200, put, path, object{"version": 1, "settings": loops(object{"settleSeconds": 40})})
	refuse(t, f.root, "policy_changed", put, path, object{"version": 1, "settings": loops(object{})})
	expect[any](t, f.root, 204, remove, path, nil)

	var settled []int

	for _, version := range expect[generated.PolicyVersionPage](t, f.root, 200, get, path+"/versions", nil).Items {
		settled = append(settled, *version.Settings.Loop.SettleSeconds)
	}

	if !slices.Equal(settled, []int{40, 40, 20}) {
		t.Fatalf("versions = %v", settled)
	}

	const recorded = `SELECT count(*) FROM audits WHERE resource_id = $1
		AND action IN ('policy.created', 'policy.updated', 'policy.deleted') AND details->'settings'->'loop' IS NOT NULL`

	if f.count(t, recorded, policy.ID) != 3 {
		t.Fatal("not every version was audited with its settings")
	}
}

// Loop publishes with the authority of a direct policy, so only somebody who holds that authority may give it.
func TestDirectPolicyNeedsPublication(t *testing.T) {
	f := newFixture(t)
	path := f.prefix + "/policies"
	keeper := f.role(t, "Keeper", "config.read", "policy.manage", "proposal.review")

	f.execute(t, "DELETE FROM grants WHERE user_id = $1", f.ada.id)

	body := grantBody(f.ada.id, "custom", f.left, nil)
	body["roleId"] = keeper.ID

	expect[any](t, f.root, 201, post, f.prefix+"/grants", body)

	direct := loops(object{"mode": "direct"})

	refuse(t, f.ada, "forbidden", post, path, policyBody("loop", f.app, direct))
	refuse(t, f.ada, "not_found", post, path, policyBody("loop", f.far, loops(object{})))

	refuse(t, f.ada, "forbidden", post, path,
		policyBody("loop", f.app, loops(discovers(object{"pattern": "a", "adopt": true})), only(f.preview)))

	refuse(t, f.ada, "forbidden", post, path,
		policyBody("loop", f.app, loops(object{"credentials": "adopt"}), only(f.preview)))

	mine := expect[generated.Policy](t, f.ada, 201, post, path, policyBody("loop", f.app, loops(object{})))
	theirs := f.policy(t, "loop", f.left, direct)

	refuse(t, f.ada, "forbidden", put, path+"/"+mine.ID.String(), object{"version": 1, "settings": direct})
	refuse(t, f.ada, "forbidden", put, path+"/"+theirs.ID.String(), object{"version": 1, "settings": loops(object{})})
	refuse(t, f.ada, "forbidden", post, f.prefix+"/proposals",
		object{"reason": "Because", "change": object{"action": "policy.create", "policy": policyBody("loop", f.app, direct, only(f.preview))}})

	// Approval does not replace the permission when the proposal is carried out.
	f.policy(t, "administration", f.left, asks(1))

	proposal := f.request(t, f.root, object{
		"action": "policy.update", "resourceId": mine.ID, "update": object{"version": 1, "settings": direct},
	})

	approve(t, f.ben, proposal)
	refuse(t, f.ada, "forbidden", post, proposal+"/publish", nil)
	expect[any](t, f.root, 200, post, proposal+"/publish", nil)

	found := expect[generated.Policy](t, f.root, 200, get, path+"/"+mine.ID.String(), nil)

	if found.Version != 2 || *found.Settings.Loop.Mode != generated.LoopDirect {
		t.Fatalf("policy = %+v", found)
	}
}

func TestMandatoryLoopPolicyIsNotWeakened(t *testing.T) {
	f := newFixture(t)
	path := f.prefix + "/policies"
	early := f.policy(t, "loop", f.far, loops(object{"mode": "observe", "settleSeconds": 33}))
	floor := f.policy(t, "loop", f.base, loops(object{
		"mode": "authoritative", "freshnessHours": 12, "noncompliance": object{"action": "escalate", "afterMinutes": 30},
	}, enforced))
	allowed := object{
		"mode": "authoritative", "freshnessHours": 6, "settleSeconds": 60,
		"noncompliance": object{"action": "escalate", "afterMinutes": 10},
	}

	for _, test := range []struct {
		loop   object
		fields []any
	}{
		{object{"mode": "direct"}, []any{"mode", "drift"}},
		{object{}, []any{"mode", "drift"}},
		{merge(object{}, allowed, object{"followUp": "restore"}), []any{"followUp"}},
		{merge(object{}, allowed, object{"freshnessHours": 13}), []any{"freshnessHours"}},
		{merge(object{}, allowed, object{"noncompliance": object{"action": "continue"}}), []any{"noncompliance"}},
		{merge(object{}, allowed, object{"noncompliance": object{"action": "escalate", "afterMinutes": 31}}), []any{"noncompliance"}},
	} {
		failure := refuse(t, f.root, "mandatory_policy", post, path, policyBody("loop", f.app, loops(test.loop)))

		if failure.Details == nil {
			t.Fatalf("%v: no details", test.loop)
		}

		details := *failure.Details

		if details["policyId"] != floor.ID.String() || !slices.Equal(details["fields"].([]any), test.fields) {
			t.Errorf("%v: details = %v", test.loop, details)
		}
	}

	f.policy(t, "loop", f.app, loops(allowed))

	// The policy that was there first keeps its other settings and gives way in what the floor fixes.
	effective := expect[generated.EffectivePolicy](t, f.root, 200, get,
		f.prefix+"/effective-policy?kind=loop&scopeId="+f.far.String()+"&environmentId="+f.preview.String(), nil)

	if *effective.Loop.Mode != generated.LoopAuthoritative || *effective.Loop.SettleSeconds != 33 ||
		*effective.Loop.FreshnessHours != 12 || len(effective.Sources) != 2 ||
		effective.Sources[0].Policy.ID != early.ID || effective.Sources[1].Reason != generated.ReasonMandatory {
		t.Fatalf("effective = %+v", effective)
	}
}

func TestDiscoveryRulesAddUp(t *testing.T) {
	f := newFixture(t)
	instance := f.provision(t, f.app)

	f.policy(t, "loop", f.app, loops(discovers(object{"pattern": "app/**", "adopt": true})), object{"instanceId": instance})
	f.policy(t, "loop", f.app, loops(discovers(object{"pattern": "cache/**", "exclude": true})), only(f.preview))
	f.policy(t, "loop", f.app, loops(object{}), object{"path": "app/**"})
	f.policy(t, "loop", f.base, loops(discovers(
		object{"pattern": "**/*.key", "exclude": true}, object{"pattern": "**", "content": true},
	), enforced))

	effective := expect[generated.EffectivePolicy](t, f.root, 200, get,
		f.prefix+"/effective-policy?kind=loop&scopeId="+f.app.String()+"&path=app/a&instanceId="+instance.String(), nil)

	var got []string

	for _, rule := range effective.Loop.Discovery.Rules {
		got = append(got, fmt.Sprintf("%s %t %t %t", rule.Pattern, *rule.Exclude, *rule.Content, *rule.Adopt))
	}

	want := []string{"** false true false", "cache/** true false false", "app/** false false true", "**/*.key true false false"}

	if !slices.Equal(got, want) {
		t.Fatalf("rules = %q, want %q", got, want)
	}
}

func TestLoopPolicyForOneInstance(t *testing.T) {
	f := newFixture(t)
	near, far := f.provision(t, f.app), f.provision(t, f.far)
	path := f.prefix + "/policies"
	single := func(instance uuid.UUID) object { return object{"instanceId": instance} }

	refuse(t, f.root, "not_found", post, path, policyBody("loop", f.app, loops(object{}), single(far)))
	refuse(t, f.root, "not_found", post, path, policyBody("loop", f.app, loops(object{}), single(near), only(f.production)))
	refuse(t, f.root, "invalid_request", post, path, policyBody("deployment", f.app, asks(1), single(near)))

	f.policy(t, "loop", f.app, loops(object{"mode": "proposal"}))

	policy := f.policy(t, "loop", f.app, loops(object{"mode": "direct"}), single(near))

	if policy.InstanceID == nil || *policy.InstanceID != near || *policy.EnvironmentID != f.preview {
		t.Fatalf("policy = %+v", policy)
	}

	explain := f.prefix + "/effective-policy?kind=loop&scopeId=" + f.app.String()

	if found := expect[generated.EffectivePolicy](t, f.root, 200, get, explain+"&instanceId="+near.String(), nil); *found.Loop.Mode != generated.LoopDirect {
		t.Fatalf("effective = %+v", found)
	}

	if found := expect[generated.EffectivePolicy](t, f.root, 200, get, explain, nil); *found.Loop.Mode != generated.LoopProposal || len(found.Sources) != 1 {
		t.Fatalf("effective = %+v", found)
	}

	refuse(t, f.root, "not_found", get, explain+"&instanceId="+far.String(), nil)
}

// counter counts the queries that reach the database.
type counter struct {
	database.Source

	queries int
}

func (counter *counter) Query(ctx context.Context, statement string, arguments ...any) (pgx.Rows, error) {
	counter.queries++

	return counter.Source.Query(ctx, statement, arguments...)
}

func (counter *counter) QueryRow(ctx context.Context, statement string, arguments ...any) pgx.Row {
	counter.queries++

	return counter.Source.QueryRow(ctx, statement, arguments...)
}

func (counter *counter) Exec(ctx context.Context, statement string, arguments ...any) (pgconn.CommandTag, error) {
	counter.queries++

	return counter.Source.Exec(ctx, statement, arguments...)
}

func TestLoopResolutionTakesTheSameQueriesForEveryPlace(t *testing.T) {
	f := newFixture(t)

	f.policy(t, "loop", f.base, loops(object{"mode": "proposal"}))
	f.policy(t, "loop", f.app, loops(object{"mode": "direct"}), only(f.preview))

	places := []governance.LoopPlace{{Application: f.app, Environment: f.preview, Instance: uuid.New()}}

	resolve := func() (map[governance.LoopPlace]governance.LoopPolicy, int) {
		source := &counter{Source: f.control.Pool}
		found, err := governance.ResolveLoop(t.Context(), source, f.workspace.ID, places)

		if err != nil {
			t.Fatal(err)
		}

		return found, source.queries
	}

	_, single := resolve()

	for range 5000 {
		places = append(places,
			governance.LoopPlace{Application: f.app, Environment: f.preview, Instance: uuid.New()},
			governance.LoopPlace{Application: f.far, Environment: f.production, Instance: uuid.New()})
	}

	found, many := resolve()

	if single != many || len(found) != len(places) {
		t.Fatalf("%d queries for one place, %d for %d", single, many, len(found))
	}

	for place, policy := range found {
		want := generated.LoopProposal

		if place.Application == f.app {
			want = generated.LoopDirect
		}

		if rule, matched := policy.Match("config/a.yml"); !matched || *rule.Settings.Mode != want {
			t.Fatalf("%+v: %+v", place, policy)
		}
	}
}
