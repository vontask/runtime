package governance_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/settings"
)

const (
	get    = http.MethodGet
	post   = http.MethodPost
	put    = http.MethodPut
	patch  = http.MethodPatch
	remove = http.MethodDelete
)

type object = map[string]any

// person is a member with a session.
type person struct {
	*controltest.Caller

	id    uuid.UUID
	grant uuid.UUID
}

// fixture is a workspace with groups left and right, applications left/app and right/far, two environments, an
// administrator, and three developers.
type fixture struct {
	control   *controltest.Control
	root      *person
	workspace generated.Workspace
	prefix    string

	base, left, right, app, far uuid.UUID
	preview, production         uuid.UUID

	ada, ben, cat *person
}

func newFixture(t *testing.T) *fixture {
	t.Helper()

	return buildFixture(t)
}

func buildFixture(t *testing.T, options ...func(*settings.Settings)) *fixture {
	t.Helper()

	control := controltest.Start(t, options...)
	f := &fixture{control: control, root: &person{Caller: control.Setup(t)}}
	f.root.id = controltest.Expect[generated.Principal](t, f.root.Caller, 200, get, "/me", nil).ID
	f.workspace, f.prefix = controltest.Tenant(t, f.root.Caller, "main")
	f.base = f.workspace.RootScopeID
	f.left = f.scope(t, f.base, "group", "left")
	f.right = f.scope(t, f.base, "group", "right")
	f.app = f.scope(t, f.left, "application", "app")
	f.far = f.scope(t, f.right, "application", "far")
	f.preview = f.environment(t, "preview")
	f.production = f.environment(t, "production")
	f.ada = f.member(t, "ada", "developer", f.base, nil)
	f.ben = f.member(t, "ben", "developer", f.base, nil)
	f.cat = f.member(t, "cat", "developer", f.base, nil)

	return f
}

func (f *fixture) scope(t *testing.T, parent uuid.UUID, kind, slug string) uuid.UUID {
	t.Helper()

	return expect[generated.Scope](t, f.root, 201, post, f.prefix+"/scopes",
		object{"parentId": parent, "kind": kind, "slug": slug, "name": slug}).ID
}

func (f *fixture) environment(t *testing.T, slug string) uuid.UUID {
	t.Helper()

	return expect[generated.Environment](t, f.root, 201, post, f.prefix+"/environments", object{"slug": slug, "name": slug}).ID
}

func (f *fixture) member(t *testing.T, name, role string, scope uuid.UUID, environment *uuid.UUID) *person {
	t.Helper()

	email := name + "@example.com"
	created := expect[generated.Member](t, f.root, 201, post, f.prefix+"/members",
		object{"email": email, "name": name, "password": controltest.Password})
	grant := expect[generated.Grant](t, f.root, 201, post, f.prefix+"/grants", grantBody(created.UserID, role, scope, environment))

	return &person{Caller: f.control.Enter(t, email), id: created.UserID, grant: grant.ID}
}

func grantBody(user uuid.UUID, role string, scope uuid.UUID, environment *uuid.UUID) object {
	body := object{"subjectId": user, "subjectKind": "user", "role": role, "scopeId": scope}

	if environment != nil {
		body["environmentId"] = *environment
	}

	return body
}

// token returns a caller for a token that the administrator hands to the owner. Only its owner_id decides who it is.
func (f *fixture) token(t *testing.T, owner *person, role string) *person {
	t.Helper()

	name := "token-" + uuid.NewString()
	created := expect[generated.TokenCreated](t, f.root, 201, post, f.prefix+"/tokens", object{"name": name})
	f.execute(t, "UPDATE tokens SET owner_id = $1 WHERE id = $2", owner.id, created.Token.ID)

	body := object{"subjectId": created.Token.ID, "subjectKind": "token", "role": role, "scopeId": f.base}
	expect[any](t, f.root, 201, post, f.prefix+"/grants", body)

	return &person{Caller: f.control.Bearer(created.Value), id: created.Token.ID}
}

func (f *fixture) execute(t *testing.T, statement string, arguments ...any) {
	t.Helper()

	if _, err := f.control.Pool.Exec(t.Context(), statement, arguments...); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) count(t *testing.T, query string, arguments ...any) int {
	t.Helper()

	var count int

	if err := f.control.Pool.QueryRow(t.Context(), query, arguments...).Scan(&count); err != nil {
		t.Fatal(err)
	}

	return count
}

func (f *fixture) policy(t *testing.T, kind string, scope uuid.UUID, settings object, options ...object) generated.Policy {
	t.Helper()

	return expect[generated.Policy](t, f.root, 201, post, f.prefix+"/policies", policyBody(kind, scope, settings, options...))
}

func policyBody(kind string, scope uuid.UUID, settings object, options ...object) object {
	return merge(object{"kind": kind, "scopeId": scope, "settings": settings}, options...)
}

// asks returns settings that need approvals from people other than the authors.
func asks(approvals int, options ...object) object {
	return merge(object{
		"mandatory": false, "approvals": approvals, "separateAuthors": true, "separatePublisher": false,
	}, options...)
}

func merge(target object, options ...object) object {
	for _, option := range options {
		for name, value := range option {
			target[name] = value
		}
	}

	return target
}

func file(scope uuid.UUID, path, text string, options ...object) object {
	return merge(object{"scopeId": scope, "kind": "file", "path": path, "file": object{"text": text}}, options...)
}

func only(environment uuid.UUID) object {
	return object{"environmentId": environment}
}

func (f *fixture) draft(t *testing.T, author *person, changes ...object) uuid.UUID {
	t.Helper()

	draft := expect[generated.Draft](t, author, 201, post, f.prefix+"/drafts", object{"title": "Draft"})

	for _, change := range changes {
		expect[any](t, author, 200, put, f.draftPath(draft.ID)+"/changes", change)
	}

	return draft.ID
}

func (f *fixture) draftPath(id uuid.UUID) string {
	return f.prefix + "/drafts/" + id.String()
}

func (f *fixture) publish(t *testing.T, author *person, changes ...object) {
	t.Helper()

	expect[any](t, author, 201, post, f.draftPath(f.draft(t, author, changes...))+"/publish", object{})
}

func (f *fixture) submit(t *testing.T, author *person, changes ...object) string {
	t.Helper()

	return f.propose(t, author, object{"draftId": f.draft(t, author, changes...), "reason": "Because", "tickets": []string{"OPS-1"}})
}

func (f *fixture) request(t *testing.T, author *person, change object) string {
	t.Helper()

	return f.propose(t, author, object{"change": change, "reason": "Because"})
}

func (f *fixture) propose(t *testing.T, author *person, body object) string {
	t.Helper()

	return f.prefix + "/proposals/" + expect[generated.Proposal](t, author, 201, post, f.prefix+"/proposals", body).ID.String()
}

func read(t *testing.T, caller *person, proposal string) generated.Proposal {
	t.Helper()

	return expect[generated.Proposal](t, caller, 200, get, proposal, nil)
}

func digests(readiness *generated.ApprovalReadiness) object {
	return object{"content": *readiness.Content, "impact": *readiness.Impact}
}

func approve(t *testing.T, reviewer *person, proposal string) generated.Proposal {
	t.Helper()

	return expect[generated.Proposal](t, reviewer, 200, post, proposal+"/approve", digests(read(t, reviewer, proposal).Readiness))
}

func references(requirements []generated.Requirement) []object {
	named := []object{}

	for _, requirement := range requirements {
		if !requirement.Met {
			named = append(named, object{"policyId": requirement.PolicyID, "version": requirement.Version})
		}
	}

	return named
}

func (f *fixture) history(t *testing.T, proposal string) []string {
	t.Helper()

	actions := []string{}

	for _, decision := range expect[generated.DecisionPage](t, f.root, 200, get, proposal+"/decisions", nil).Items {
		actions = append(actions, string(decision.Action))
	}

	return actions
}

func expect[Result any](t *testing.T, caller *person, status int, method, path string, body any) Result {
	t.Helper()

	return controltest.Expect[Result](t, caller.Caller, status, method, path, body)
}

func refuse(t *testing.T, caller *person, code, method, path string, body any) generated.ErrorDetail {
	t.Helper()

	return controltest.Refuse(t, caller.Caller, code, method, path, body)
}

func same(t *testing.T, found []string, wanted ...string) {
	t.Helper()

	if !slices.Equal(found, wanted) {
		t.Fatalf("got %s, want %s", strings.Join(found, " "), strings.Join(wanted, " "))
	}
}

func (person *person) principal() access.Principal {
	return access.Principal{Kind: access.KindUser, ID: person.id, Name: "Somebody"}
}
