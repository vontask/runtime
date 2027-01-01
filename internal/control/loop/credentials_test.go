package loop_test

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
)

const login = `{"op":"set","path":["mail","password"],"value":"REF"}`

// credentials lists what can be decided about a change.
func (f *fixture) credentials(t *testing.T, caller *person, change uuid.UUID) generated.LoopCredentialList {
	t.Helper()

	return expect[generated.LoopCredentialList](t, caller, 200, get, fmt.Sprintf(
		"%s/loop/changes/%s/credentials", f.prefix, change), nil)
}

// pick decides about one listed credential.
func pick(list generated.LoopCredentialList, index int, decision string, details ...object) object {
	item := object{
		"changeId": list.ChangeID, "digest": list.Digest, "key": list.Items[index].Key, "decision": decision,
	}

	for _, more := range details {
		for name, value := range more {
			item[name] = value
		}
	}

	return item
}

func (f *fixture) choose(
	t *testing.T,
	caller *person,
	action string,
	items ...object,
) []generated.LoopCredentialVerdict {
	t.Helper()

	return expect[generated.LoopCredentialResult](t, caller, 200, post, f.prefix+"/loop/credentials/decisions",
		object{"action": action, "reason": "Because", "items": items}).Items
}

func verdictOf(verdict generated.LoopCredentialVerdict) string {
	switch {
	case verdict.Code != nil:
		return *verdict.Code
	case verdict.State != nil:
		return string(*verdict.State)
	}

	return ""
}

func (f *fixture) answers(t *testing.T, caller *person, want, action string, items ...object) []generated.LoopCredentialVerdict {
	t.Helper()

	verdicts := f.choose(t, caller, action, items...)

	for _, verdict := range verdicts {
		if got := verdictOf(verdict); got != want || verdict.Accepted != (want == "done" || want == "waiting") {
			shown, _ := json.Marshal(verdict)
			t.Fatalf("verdict %s, want %s\n%s", shown, want, f.control.Logs.String())
		}
	}

	return verdicts
}

// concluded waits until the decision about the first credential has a result.
func (f *fixture) concluded(t *testing.T, change uuid.UUID) generated.LoopCredentialOutcome {
	t.Helper()

	for range 200 {
		if latest := f.credentials(t, f.root, change).Items[0].Latest; latest != nil && latest.State != "waiting" {
			return *latest
		}

		time.Sleep(50 * time.Millisecond)
	}

	t.Fatalf("the decision is still waiting\n%s", f.control.Logs.String())

	return generated.LoopCredentialOutcome{}
}

func (f *fixture) refused(t *testing.T, change uuid.UUID, code string) {
	t.Helper()

	if latest := f.concluded(t, change); latest.State != "refused" || latest.Code == nil || *latest.Code != code {
		shown, _ := json.Marshal(latest)
		t.Fatalf("outcome %s, want %s\n%s", shown, code, f.control.Logs.String())
	}
}

// protected reports an edit with a credential where policy protects it.
func (f *fixture) protected(t *testing.T, instance int) (generated.LoopChange, generated.LoopCredentialList) {
	t.Helper()

	change := f.credential(t, instance, "config.yml", login, "mail", "password")

	f.reach(t, change.ID, generated.LoopHeld, "credential")

	return change, f.credentials(t, f.root, change.ID)
}

func (f *fixture) token(t *testing.T, name, role string) (*person, string) {
	t.Helper()

	created := expect[generated.TokenCreated](t, f.root, 201, post, f.prefix+"/tokens", object{"name": name})

	expect[any](t, f.root, 201, post, f.prefix+"/grants", object{
		"subjectId": created.Token.ID, "subjectKind": "token", "role": role, "scopeId": f.app,
	})

	return &person{Caller: f.control.Bearer(created.Value), id: created.Token.ID}, f.prefix + "/tokens/" + created.Token.ID.String()
}

func TestPeopleAdoptCredentials(t *testing.T) {
	f := newFixture(t)
	f.policy(t, generated.LoopDirect)

	change, list := f.protected(t, 0)
	item := list.Items[0]

	if len(list.Items) != 1 || !slices.Equal(item.Key, []string{"mail", "password"}) || item.Name == nil ||
		*item.Name != "config.mail.password" || list.Digest != *change.Digest ||
		!slices.Equal(item.Decisions, []generated.LoopCredentialChoice{"adopt", "map", "except"}) {
		shown, _ := json.Marshal(list)
		t.Fatalf("list %s", shown)
	}

	if f.stages(t) != 0 {
		t.Fatal("a value was requested without a decision")
	}

	before := f.revisions(t)

	adopted := pick(list, 0, "adopt", object{"name": "smtp.login", "place": object{"scopeId": f.group}})

	f.answers(t, f.root, "waiting", "publish", adopted)
	f.answers(t, f.root, "waiting", "publish", adopted)

	wanted := f.wanted(t, 0)

	if len(wanted) != 1 || !wanted[0].Decided {
		t.Fatalf("wanted %+v", wanted)
	}

	other := pick(list, 0, "adopt", object{"name": "another"})

	f.answers(t, f.root, "decision_pending", "publish", other)
	f.reach(t, change.ID, generated.LoopPending, "credential_requested")

	if status := f.deliver(t, 0, wanted[0].Request, planted); status != 204 {
		t.Fatalf("deliver: %d", status)
	}

	f.reach(t, change.ID, generated.LoopPublished, "")

	found := f.secrets(t)

	if len(found) != 1 || found[0].Name != "smtp.login" || found[0].ScopeID != f.group || found[0].EnvironmentID != nil ||
		found[0].LatestVersion != 1 || f.reveal(t, found[0]) != planted {
		t.Fatalf("secrets %+v", found)
	}

	// Repeating the request gives the result again and does nothing.
	if verdict := f.answers(t, f.root, "done", "publish", adopted)[0]; verdict.Revision == nil {
		t.Error("the result has no revision")
	}

	f.answers(t, f.root, "change_closed", "publish", other)

	if content := f.build(t)["config.yml"]; !strings.Contains(content, "${smtp.login}") {
		t.Errorf("content %s", content)
	}

	records := query[int](t, f, "SELECT count(*) FROM audits WHERE action = 'loop.credential_decided' AND actor_id = $1", f.root.id)

	if records != 1 || f.stages(t) != 0 || len(f.secrets(t)) != 1 || f.revisions(t) != before+1 {
		t.Errorf("%d records, %d stages, %d revisions", records, f.stages(t), f.revisions(t))
	}

	shown, _ := json.Marshal(f.credentials(t, f.root, change.ID))

	if strings.Contains(string(shown), planted) {
		t.Error("the list shows the credential")
	}

	f.conceals(t, planted)
}

func TestCredentialDecisionsNeedPermissions(t *testing.T) {
	f := newFixture(t)
	f.policy(t, generated.LoopDirect)

	_, list := f.protected(t, 0)
	viewer := f.member(t, "viewer", "viewer", f.app, nil)
	developer := f.member(t, "developer", "developer", f.app, nil)
	operator := f.member(t, "operator", "operator", f.app, nil)
	stranger := f.member(t, "stranger", "operator", f.app, &f.production)
	secret := expect[generated.Secret](t, f.root, 201, post, f.prefix+"/secrets",
		object{"scopeId": f.app, "name": "known", "value": "value-one"})
	hidden := expect[generated.Secret](t, f.root, 201, post, f.prefix+"/secrets",
		object{"scopeId": f.base, "name": "hidden", "value": "value-two"})

	f.credentials(t, viewer, list.ChangeID)
	refuse(t, stranger, "not_found", get, fmt.Sprintf("%s/loop/changes/%s/credentials", f.prefix, list.ChangeID), nil)

	adopted := pick(list, 0, "adopt")
	above := pick(list, 0, "adopt", object{"place": object{"scopeId": f.group}})
	elsewhere := pick(list, 0, "adopt", object{"place": object{"scopeId": f.app, "environmentId": f.production}})
	mapped := pick(list, 0, "map", object{"secretId": secret.ID})

	f.answers(t, stranger, "not_found", "publish", adopted)
	f.answers(t, viewer, "forbidden", "publish", mapped)
	f.answers(t, viewer, "forbidden", "propose", mapped)
	f.answers(t, developer, "forbidden", "publish", adopted)
	f.answers(t, operator, "forbidden", "publish", pick(list, 0, "except"))
	f.answers(t, f.root, "invalid_place", "publish", elsewhere)
	f.answers(t, f.root, "invalid_request", "publish", pick(list, 0, "map"))
	f.answers(t, f.root, "invalid_request", "publish", pick(list, 0, "adopt", object{"name": "Not valid"}))
	f.answers(t, f.root, "decision_unavailable", "publish", pick(list, 0, "rotate"))
	f.answers(t, f.root, "credential_unknown", "publish", pick(list, 0, "adopt", object{"key": []string{"mail"}}))

	for name, item := range map[string]object{
		"a secret above the grant": pick(list, 0, "map", object{"secretId": hidden.ID}),
		"an unknown secret":        pick(list, 0, "map", object{"secretId": uuid.New()}),
		"a place above the grant":  above,
	} {
		caller := developer

		if item["decision"] == "adopt" {
			caller = operator
		}

		verdict := f.choose(t, caller, "publish", item)[0]

		if verdict.Accepted || verdictOf(verdict) != "not_found" && verdictOf(verdict) != "forbidden" {
			t.Errorf("%s: %+v", name, verdictOf(verdict))
		}
	}

	if count := query[int](t, f, "SELECT count(*) FROM credential_decisions"); count != 0 || f.stages(t) != 0 {
		t.Fatalf("%d decisions and %d requests were kept", count, f.stages(t))
	}

	f.answers(t, developer, "done", "publish", mapped)
}

// A decision ends with the access of whoever made it.
func TestWaitingDecisionsCheckTheirAuthorAgain(t *testing.T) {
	f := newFixture(t)
	f.policy(t, generated.LoopDirect)

	token, address := f.token(t, "automation", "operator")
	change, list := f.protected(t, 0)
	before := f.revisions(t)

	f.answers(t, token, "waiting", "publish", pick(list, 0, "adopt"))

	request := f.wanted(t, 0)[0].Request

	expect[any](t, f.root, 204, "DELETE", address, nil)

	if status := f.deliver(t, 0, request, planted); status != 204 {
		t.Fatalf("deliver: %d", status)
	}

	f.refused(t, change.ID, "author_unusable")
	f.reach(t, change.ID, generated.LoopHeld, "credential")

	operator := f.member(t, "operator", "operator", f.app, nil)

	f.answers(t, operator, "waiting", "publish", pick(list, 0, "adopt"))

	request = f.wanted(t, 0)[0].Request

	f.execute(t, "DELETE FROM grants WHERE subject_id = $1", operator.id)

	if status := f.deliver(t, 0, request, planted); status != 204 {
		t.Fatalf("deliver: %d", status)
	}

	f.refused(t, change.ID, "not_found")

	if f.stages(t) != 0 || len(f.secrets(t)) != 0 || f.revisions(t) != before {
		t.Errorf("%d stages, %d revisions", f.stages(t), f.revisions(t))
	}

	refusals := query[int](t, f, "SELECT count(*) FROM audits WHERE action = 'loop.credential_refused'")

	if refusals != 2 {
		t.Errorf("%d records of refusals", refusals)
	}

	f.conceals(t, planted)
}

func TestCredentialDecisionsConcernOneContent(t *testing.T) {
	f := newFixture(t)
	f.policy(t, generated.LoopDirect)

	change, list := f.protected(t, 0)

	f.answers(t, f.root, "content_changed", "publish", pick(list, 0, "adopt", object{"digest": strings.Repeat("0", 64)}))
	f.answers(t, f.root, "waiting", "publish", pick(list, 0, "adopt"))

	request := f.wanted(t, 0)[0].Request

	later, _ := f.protected(t, 0)

	if later.ID == change.ID {
		t.Fatal("the newer content did not replace the change")
	}

	if status := f.deliver(t, 0, request, planted); status != 404 {
		t.Errorf("answer for replaced content: %d", status)
	}

	f.refused(t, change.ID, "change_closed")
	f.answers(t, f.root, "change_closed", "publish", pick(list, 0, "adopt"))

	_, list = f.protected(t, 1)

	f.answers(t, f.root, "waiting", "publish", pick(list, 0, "adopt"))

	request = f.wanted(t, 1)[0].Request

	f.execute(t, "UPDATE instances SET placement = 2 WHERE id = $1", f.instances[1])

	if status := f.deliver(t, 1, request, planted); status != 404 {
		t.Errorf("answer from the former machine: %d", status)
	}

	f.touch(t)
	f.refused(t, list.ChangeID, "change_closed")

	if f.stages(t) != 0 || len(f.secrets(t)) != 0 {
		t.Errorf("%d stages", f.stages(t))
	}
}

// RC-SEN-10: choosing an existing secret never fetches the live value, and never tells whether both are the same.
func TestMappedCredentialsRevealNothing(t *testing.T) {
	f := newFixture(t)
	f.policy(t, generated.LoopDirect)

	change, list := f.protected(t, 0)
	secret := expect[generated.Secret](t, f.root, 201, post, f.prefix+"/secrets",
		object{"scopeId": f.group, "name": "shared", "value": planted})

	verdicts := f.answers(t, f.root, "done", "publish", pick(list, 0, "map", object{"secretId": secret.ID}))

	f.reach(t, change.ID, generated.LoopPublished, "")

	if found := f.secrets(t); len(found) != 1 || found[0].LatestVersion != 1 || f.stages(t) != 0 {
		t.Errorf("secrets %+v", found)
	}

	if content := f.build(t)["config.yml"]; !strings.Contains(content, "${config.mail.password}") {
		t.Errorf("content %s", content)
	}

	shown, _ := json.Marshal([]any{verdicts, f.credentials(t, f.root, change.ID)})

	if strings.Contains(string(shown), planted) {
		t.Error("the answer shows the value")
	}

	f.conceals(t, planted)
}

func (f *fixture) detection(t *testing.T, scope uuid.UUID, mandatory bool, rules ...object) generated.Policy {
	t.Helper()

	return expect[generated.Policy](t, f.root, 201, post, f.prefix+"/policies", object{
		"kind": "detection", "scopeId": scope, "settings": object{
			"mandatory": mandatory, "approvals": 0, "separateAuthors": false, "separatePublisher": false,
			"detection": object{"rules": rules},
		},
	})
}

func TestExceptionsBecomeExactRules(t *testing.T) {
	f := newFixture(t)
	f.policy(t, generated.LoopDirect)

	change, list := f.protected(t, 0)
	excepted := pick(list, 0, "except")
	first := f.answers(t, f.root, "done", "publish", excepted)[0]

	if first.PolicyID == nil || first.ProposalID != nil {
		t.Fatalf("verdict %+v", first)
	}

	policy := expect[generated.Policy](t, f.root, 200, get, f.prefix+"/policies/"+first.PolicyID.String(), nil)
	rules := *policy.Settings.Detection.Rules

	if len(rules) != 1 || rules[0].Pattern != "config.yml" || !slices.Equal(*rules[0].Key, []string{"mail", "password"}) ||
		rules[0].Treatment != "ordinary" || rules[0].Reason != "Because" || policy.ScopeID != f.app ||
		policy.EnvironmentID == nil || *policy.EnvironmentID != f.preview {
		t.Fatalf("policy %+v", policy)
	}

	// Another decision at the same place changes nothing, and one about another key extends the policy.
	f.answers(t, f.root, "done", "publish", excepted)

	other := f.credential(t, 1, "config.yml", `{"op":"set","path":["token"],"value":"REF"}`, "token")

	f.reach(t, other.ID, generated.LoopConflict, "instances_diverge")
	f.answers(t, f.root, "done", "publish", pick(f.credentials(t, f.root, other.ID), 0, "except"))

	policy = expect[generated.Policy](t, f.root, 200, get, f.prefix+"/policies/"+first.PolicyID.String(), nil)

	if len(*policy.Settings.Detection.Rules) != 2 || policy.Version != 2 {
		t.Errorf("policy %+v", policy)
	}

	// The agent now reports the text itself, which the checks of configuration accept as well.
	f.decide(t, f.root, "keep", other.ID)

	open := f.observe(t, 0, protocol.Change{
		Path: "config.yml", Form: protocol.FormPatch,
		Patch: json.RawMessage(`{"operations":[{"op":"set","path":["mail"],"value":{"password":"public-Word-77"}}]}`),
	})

	f.reach(t, open.ID, generated.LoopPublished, "")

	if content := f.build(t)["config.yml"]; !strings.Contains(content, "public-Word-77") {
		t.Errorf("content %s", content)
	}

	if latest := f.credentials(t, f.root, change.ID).Items[0].Latest; latest == nil || latest.Decision != "except" {
		t.Errorf("latest %+v", latest)
	}
}

func TestExceptionsObeyPolicies(t *testing.T) {
	f := newFixture(t)
	f.policy(t, generated.LoopDirect)

	_, list := f.protected(t, 0)
	floor := f.detection(t, f.base, true, object{"pattern": "**", "key": []string{"**", "password"}, "treatment": "secret", "reason": "Ours"})

	f.answers(t, f.root, "mandatory_policy", "publish", pick(list, 0, "except"))
	expect[any](t, f.root, 204, "DELETE", f.prefix+"/policies/"+floor.ID.String(), nil)

	strict := f.detection(t, f.app, false, object{"pattern": "config.yml", "treatment": "secret", "reason": "Ours"})
	above := pick(list, 0, "except", object{"place": object{"scopeId": f.group}})

	f.answers(t, f.root, "exception_overridden", "publish", above)
	expect[any](t, f.root, 204, "DELETE", f.prefix+"/policies/"+strict.ID.String(), nil)

	expect[any](t, f.root, 201, post, f.prefix+"/policies", object{
		"kind": "administration", "scopeId": f.base, "settings": object{
			"mandatory": false, "approvals": 1, "separateAuthors": false, "separatePublisher": false,
		},
	})

	f.answers(t, f.root, "approval_required", "publish", pick(list, 0, "except"))

	proposed := f.answers(t, f.root, "done", "propose", pick(list, 0, "except"))[0]

	if proposed.ProposalID == nil || proposed.PolicyID != nil {
		t.Fatalf("verdict %+v", proposed)
	}

	proposal := expect[generated.Proposal](t, f.root, 200, get, f.prefix+"/proposals/"+proposed.ProposalID.String(), nil)

	if proposal.Kind != "administration" || proposal.State != "open" {
		t.Errorf("proposal %+v", proposal)
	}
}

func TestPeopleRotateSharedSecrets(t *testing.T) {
	f := newFixture(t)
	secret := f.secret(t, "the-first-value")

	f.policy(t, generated.LoopDirect)
	f.publish(t, f.root, object{
		"scopeId": f.group, "kind": "variable", "path": "other.password",
		"variable": object{"secret": object{"id": expect[generated.Secret](t, f.root, 201, post, f.prefix+"/secrets",
			object{"scopeId": f.group, "name": "unrelated", "value": "unrelated-value"}).ID}},
	})

	change := f.observe(t, 0, changedSecret())
	list := f.credentials(t, f.root, change.ID)

	if !slices.Equal(list.Items[0].Decisions, []generated.LoopCredentialChoice{"rotate", "map"}) ||
		list.Items[0].Confirmation != nil || list.Items[0].Secret == nil || *list.Items[0].Secret.SecretID != secret.ID {
		shown, _ := json.Marshal(list)
		t.Fatalf("list %s", shown)
	}

	second := f.scope(t, f.group, "application", "second")

	f.publish(t, f.root, object{
		"scopeId": f.app, "environmentId": f.preview, "kind": "variable", "path": "again",
		"variable": object{"secret": object{"id": secret.ID}},
	})

	list = f.credentials(t, f.root, change.ID)

	if list.Items[0].Confirmation == nil || len(*list.Items[0].Uses) == 0 {
		t.Fatalf("list %+v of %s", list, second)
	}

	f.answers(t, f.root, "confirmation_required", "publish", pick(list, 0, "rotate"))

	confirmed := pick(list, 0, "rotate", object{"confirmation": *list.Items[0].Confirmation})

	f.answers(t, f.root, "waiting", "publish", confirmed)

	if status := f.deliver(t, 0, f.wanted(t, 0)[0].Request, planted); status != 204 {
		t.Fatalf("deliver: %d", status)
	}

	if outcome := f.concluded(t, change.ID); outcome.State != "done" {
		t.Fatalf("outcome %+v: %s", outcome, *outcome.Code)
	}

	found := f.secrets(t)
	index := slices.IndexFunc(found, func(item generated.Secret) bool { return item.ID == secret.ID })

	if found[index].LatestVersion != 2 || f.reveal(t, found[index]) != planted {
		t.Errorf("secrets %+v", found)
	}

	f.conceals(t, planted)
}

// What somebody confirmed is checked again when the value arrives.
func TestRotationStopsWhenUsesChange(t *testing.T) {
	f := newFixture(t)
	secret := f.secret(t, "the-first-value")
	f.policy(t, generated.LoopDirect)

	change := f.observe(t, 0, changedSecret())

	f.answers(t, f.root, "waiting", "publish", pick(f.credentials(t, f.root, change.ID), 0, "rotate"))

	request := f.wanted(t, 0)[0].Request

	f.publish(t, f.root, object{
		"scopeId": f.app, "environmentId": f.preview, "kind": "variable", "path": "again",
		"variable": object{"secret": object{"id": secret.ID}},
	})

	if status := f.deliver(t, 0, request, planted); status != 204 {
		t.Fatalf("deliver: %d", status)
	}

	f.refused(t, change.ID, "confirmation_required")

	if found := f.secrets(t); found[0].LatestVersion != 1 || f.stages(t) != 0 {
		t.Errorf("secrets %+v", found)
	}
}

func TestOneDecisionCoversSeveralInstances(t *testing.T) {
	f := newFixture(t)
	f.policy(t, generated.LoopDirect)

	first, one := f.protected(t, 0)
	second, two := f.protected(t, 1)
	before := f.revisions(t)

	f.answers(t, f.root, "waiting", "publish", pick(one, 0, "adopt"), pick(two, 0, "adopt"))

	for instance, value := range []string{planted, "another-Value-9"} {
		if status := f.deliver(t, instance, f.wanted(t, instance)[0].Request, value); status != 204 {
			t.Fatalf("deliver: %d", status)
		}
	}

	f.refused(t, first.ID, "instances_diverge")
	f.refused(t, second.ID, "instances_diverge")
	f.settled(t)
	f.answers(t, f.root, "waiting", "publish", pick(one, 0, "adopt"), pick(two, 0, "adopt"))

	for instance := range 2 {
		if status := f.deliver(t, instance, f.wanted(t, instance)[0].Request, planted); status != 204 {
			t.Fatalf("deliver: %d", status)
		}
	}

	f.reach(t, first.ID, generated.LoopPublished, "")
	f.reach(t, second.ID, generated.LoopPublished, "")

	if found := f.secrets(t); len(found) != 1 || found[0].LatestVersion != 1 || f.revisions(t) != before+1 {
		t.Errorf("secrets %+v, %d revisions", found, f.revisions(t))
	}

	f.conceals(t, planted)
	f.conceals(t, "another-Value-9")
}

// Every credential of a file is decided by itself, and the others stay where they are.
func TestUndecidedCredentialsStayWithheld(t *testing.T) {
	for _, mode := range []generated.LoopMode{generated.LoopObserve, generated.LoopDirect} {
		t.Run(string(mode), func(t *testing.T) { decideSeparately(t, mode) })
	}
}

func decideSeparately(t *testing.T, mode generated.LoopMode) {
	t.Helper()

	f := newFixture(t)
	f.policy(t, mode)

	operations := strings.NewReplacer("ONE", "${config.mail.password}", "TWO", "${config.token}").Replace(
		`{"op":"set","path":["mail"],"value":{"password":"ONE"}},{"op":"set","path":["token"],"value":"TWO"}`)
	change := f.observe(t, 0, protocol.Change{
		Path: "config.yml", Form: protocol.FormPatch, Template: true,
		Patch: json.RawMessage(`{"operations":[` + operations + `]}`),
		Findings: []protocol.Finding{
			{Kind: "name", Confidence: "possible", Key: []string{"mail", "password"}, Reference: "config.mail.password", Line: 1},
			{Kind: "name", Confidence: "likely", Key: []string{"token"}, Reference: "config.token", Line: 2},
		},
	})

	f.answers(t, f.root, "waiting", "publish", pick(f.credentials(t, f.root, change.ID), 0, "adopt"))

	wanted := f.wanted(t, 0)

	if len(wanted) != 1 || wanted[0].Reference != "config.mail.password" {
		t.Fatalf("wanted %+v", wanted)
	}

	if status := f.deliver(t, 0, wanted[0].Request, planted); status != 204 {
		t.Fatalf("deliver: %d", status)
	}

	if outcome := f.concluded(t, change.ID); outcome.State != "done" || outcome.Revision == nil {
		t.Fatalf("outcome %+v", outcome)
	}

	f.settled(t)

	if state := f.change(t, change.ID).State; state == generated.LoopPublished {
		t.Error("the change is closed although one credential is undecided")
	}

	content := f.build(t)["config.yml"]

	if !strings.Contains(content, "${config.mail.password}") || strings.Contains(content, "token") {
		t.Errorf("content %s", content)
	}

	secret := f.secrets(t)[0]

	f.answers(t, f.root, "done", "publish", pick(f.credentials(t, f.root, change.ID), 1, "map", object{"secretId": secret.ID}))
	f.reach(t, change.ID, generated.LoopPublished, "")

	if content := f.build(t)["config.yml"]; !strings.Contains(content, "${config.token}") {
		t.Errorf("content %s", content)
	}
}

func TestProposedCredentialsWaitForReview(t *testing.T) {
	f := newFixture(t)
	f.policy(t, generated.LoopDirect)

	change, list := f.protected(t, 0)

	f.answers(t, f.root, "waiting", "propose", pick(list, 0, "adopt"))

	if status := f.deliver(t, 0, f.wanted(t, 0)[0].Request, planted); status != 204 {
		t.Fatalf("deliver: %d", status)
	}

	proposal := f.reach(t, change.ID, generated.LoopProposed, "").ProposalID

	if proposal == nil || len(f.secrets(t)) != 0 || f.stages(t) != 1 {
		t.Fatalf("proposal %v, %d stages", proposal, f.stages(t))
	}

	f.answers(t, f.root, "done", "propose", pick(list, 0, "adopt"))
	expect[any](t, f.root, 200, post, f.prefix+"/proposals/"+proposal.String()+"/publish", object{})
	f.reach(t, change.ID, generated.LoopPublished, "")

	if found := f.secrets(t); len(found) != 1 || f.reveal(t, found[0]) != planted || f.stages(t) != 0 {
		t.Errorf("secrets %+v", found)
	}

	f.conceals(t, planted)
}

func TestUnansweredDecisionsEnd(t *testing.T) {
	f := newFixture(t)
	f.policy(t, generated.LoopDirect)

	change, list := f.protected(t, 0)

	f.answers(t, f.root, "waiting", "publish", pick(list, 0, "adopt"))
	f.settled(t)
	f.execute(t, "UPDATE credential_decisions SET created_at = created_at - interval '20 minutes'")
	f.touch(t)
	f.refused(t, change.ID, "agent_unanswered")
	f.reach(t, change.ID, generated.LoopHeld, "credential")

	if f.stages(t) != 0 {
		t.Errorf("%d stages", f.stages(t))
	}
}

func TestUnauditedDecisionsDoNotHappen(t *testing.T) {
	f := newFixture(t)
	f.policy(t, generated.LoopDirect)

	_, list := f.protected(t, 0)
	secret := expect[generated.Secret](t, f.root, 201, post, f.prefix+"/secrets",
		object{"scopeId": f.app, "name": "known", "value": "value-one"})

	f.settled(t)

	before := f.revisions(t)

	f.execute(t, `CREATE FUNCTION unaudited() RETURNS trigger LANGUAGE plpgsql AS
		$$ BEGIN RAISE EXCEPTION 'injected failure'; END $$`)
	f.execute(t, `CREATE TRIGGER unaudited BEFORE INSERT ON audits FOR EACH ROW
		WHEN (NEW.action = 'loop.credential_decided') EXECUTE FUNCTION unaudited()`)

	for _, item := range []object{
		pick(list, 0, "adopt"), pick(list, 0, "map", object{"secretId": secret.ID}), pick(list, 0, "except"),
	} {
		response := f.root.Send(t, post, f.prefix+"/loop/credentials/decisions",
			object{"action": "publish", "reason": "Because", "items": []object{item}})

		if response.Status < 500 {
			t.Errorf("%s: %d", item["decision"], response.Status)
		}
	}

	policies := query[int](t, f, "SELECT count(*) FROM policies WHERE kind = 'detection'")
	decisions := query[int](t, f, "SELECT count(*) FROM credential_decisions")

	if policies != 0 || decisions != 0 || f.stages(t) != 0 || f.revisions(t) != before {
		t.Errorf("%d policies, %d decisions, %d stages, %d revisions", policies, decisions, f.stages(t), f.revisions(t))
	}
}
