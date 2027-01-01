package protections_test

import (
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

const (
	get    = http.MethodGet
	post   = http.MethodPost
	put    = http.MethodPut
	remove = http.MethodDelete
)

type object = map[string]any

type fixture struct {
	control  *controltest.Control
	root     *controltest.Caller
	prefix   string
	space    generated.Workspace
	group    uuid.UUID
	app      uuid.UUID
	other    uuid.UUID
	stage    uuid.UUID
	instance uuid.UUID
}

func newFixture(t *testing.T) *fixture {
	t.Helper()

	control := controltest.Start(t)
	root := control.Setup(t)
	space, prefix := controltest.Tenant(t, root, "main")
	f := &fixture{control: control, root: root, prefix: prefix, space: space}

	scope := func(parent uuid.UUID, kind, slug string) uuid.UUID {
		return controltest.Expect[generated.Scope](t, root, 201, post, prefix+"/scopes",
			object{"parentId": parent, "kind": kind, "slug": slug, "name": slug}).ID
	}

	f.group = scope(space.RootScopeID, "group", "games")
	f.app = scope(f.group, "application", "lobby")
	f.other = scope(space.RootScopeID, "application", "other")
	f.stage = controltest.Expect[generated.Environment](t, root, 201, post, prefix+"/environments",
		object{"slug": "live", "name": "live"}).ID

	for _, application := range []uuid.UUID{f.app, f.other} {
		controltest.Expect[any](t, root, 200, put,
			prefix+"/applications/"+application.String()+"/targets/"+f.stage.String(),
			object{"replicas": 0, "provider": "docker"})
	}

	f.instance = uuid.New()

	if _, err := control.Pool.Exec(t.Context(), `
		WITH made AS (
			INSERT INTO instances (id, workspace_id, application_id, environment_id, ordinal, name, provider)
			VALUES ($1, $2, $3, $4, 0, 'lobby-1', 'docker') RETURNING id
		)
		UPDATE targets SET replicas = 1 FROM made
		WHERE workspace_id = $2 AND application_id = $3 AND environment_id = $4`,
		f.instance, space.ID, f.app, f.stage); err != nil {
		t.Fatal(err)
	}

	return f
}

func (f *fixture) member(t *testing.T, name, role string, scope uuid.UUID) *controltest.Caller {
	t.Helper()

	email := name + "@example.com"
	created := controltest.Expect[generated.Member](t, f.root, 201, post, f.prefix+"/members",
		object{"email": email, "name": name, "password": controltest.Password})

	controltest.Expect[any](t, f.root, 201, post, f.prefix+"/grants",
		object{"subjectId": created.UserID, "subjectKind": "user", "role": role, "scopeId": scope})

	return f.control.Enter(t, email)
}

func (f *fixture) template(t *testing.T) uuid.UUID {
	t.Helper()

	definition := object{
		"workload": object{
			"image": "busybox:1.37.0", "mount": "/data",
			"settings": []object{{
				"path":  "server.properties",
				"patch": object{"operations": []object{{"op": "set", "path": []string{"motd"}, "value": "hi"}}},
			}},
			"volumes": []object{{"name": "worlds", "mount": "/worlds"}},
		},
		"protected": []object{{"path": "secret/*.pem"}},
	}

	created := controltest.Expect[generated.Template](t, f.root, 201, post, f.prefix+"/templates",
		object{"scopeId": f.group, "name": "paper", "definition": definition})

	draft := controltest.Expect[generated.Draft](t, f.root, 201, post, f.prefix+"/drafts",
		object{"title": "pin"}).ID.String()
	controltest.Expect[any](t, f.root, 200, put, f.prefix+"/drafts/"+draft+"/template",
		object{"scopeId": f.app, "templateId": created.ID})
	controltest.Expect[any](t, f.root, 201, post, f.prefix+"/drafts/"+draft+"/publish", object{})

	return created.ID
}

// protect creates a protected policy and returns its identifier.
func (f *fixture) protect(t *testing.T, place object) uuid.UUID {
	t.Helper()

	return controltest.Protect(t, f.root, f.prefix, place).ID
}

// effective returns the sources of the rules that cover an instance, by volume and path, and those that are lifted.
func (f *fixture) effective(t *testing.T, caller *controltest.Caller, instance uuid.UUID) (map[string]string, []string) {
	t.Helper()

	sources := map[string]string{}
	lifted := []string{}

	for _, item := range controltest.Expect[generated.EffectiveProtectedPathList](t, caller, 200, get,
		f.prefix+"/instances/"+instance.String()+"/protected-paths", nil).Items {
		name := item.Volume + ":" + item.Path
		sources[name] = item.Source

		if item.Lifted {
			lifted = append(lifted, name)
		}

		if (item.PolicyID != nil) != strings.HasPrefix(item.Source, "policy ") {
			t.Errorf("the rule names its policy wrongly: %+v", item)
		}
	}

	slices.Sort(lifted)

	return sources, lifted
}

func TestEffectiveProtectionCombinesPoliciesAndTemplates(t *testing.T) {
	f := newFixture(t)
	template := "template " + f.template(t).String() + " version 1"
	operator := f.member(t, "olive", "operator", f.group)
	lead := f.member(t, "lena", "admin", f.app)
	root := f.protect(t, object{"scopeId": f.space.RootScopeID, "path": "root.txt", "volume": "", "note": "root secret"})
	group := f.protect(t, object{"scopeId": f.group, "volume": "worlds", "path": "level.dat"})
	app := f.protect(t, object{"scopeId": f.app, "path": "config/*.yml"})
	single := f.protect(t, object{"scopeId": f.app, "instanceId": f.instance, "path": "instance.txt"})

	expected := map[string]string{
		":root.txt":          "policy " + root.String(),
		"worlds:level.dat":   "policy " + group.String(),
		"*:config/*.yml":     "policy " + app.String(),
		"*:instance.txt":     "policy " + single.String(),
		":server.properties": template,
		"worlds:":            template,
		":secret/*.pem":      template,
	}

	found, lifted := f.effective(t, operator, f.instance)

	if !maps.Equal(found, expected) || len(lifted) != 0 {
		t.Errorf("rules = %v, lifted = %v", found, lifted)
	}

	// The administrator of the application is free of its rules, and not of those above it.
	_, lifted = f.effective(t, lead, f.instance)

	if !slices.Equal(lifted, []string{"*:config/*.yml", "*:instance.txt", ":secret/*.pem", ":server.properties", "worlds:"}) {
		t.Errorf("lifted for the application's administrator = %v", lifted)
	}

	if _, lifted = f.effective(t, f.root, f.instance); len(lifted) != len(expected) {
		t.Errorf("lifted for the workspace's administrator = %v", lifted)
	}

	// The other application has only what the whole workspace protects.
	other := uuid.New()

	if _, err := f.control.Pool.Exec(t.Context(), `
		WITH made AS (
			INSERT INTO instances (id, workspace_id, application_id, environment_id, ordinal, name, provider)
			VALUES ($1, $2, $3, $4, 0, 'other-1', 'docker') RETURNING id
		)
		UPDATE targets SET replicas = 1 FROM made
		WHERE workspace_id = $2 AND application_id = $3 AND environment_id = $4`,
		other, f.space.ID, f.other, f.stage); err != nil {
		t.Fatal(err)
	}

	if found, _ := f.effective(t, f.root, other); !maps.Equal(found, map[string]string{":root.txt": expected[":root.txt"]}) {
		t.Errorf("rules of the other application = %v", found)
	}

	// A group that includes the instance adds its rules for as long as it does.
	event := controltest.Expect[generated.Scope](t, f.root, 201, post, f.prefix+"/scopes",
		object{"parentId": f.space.RootScopeID, "kind": "group", "slug": "event", "name": "event"}).ID
	f.protect(t, object{"scopeId": event, "path": "event.txt"})

	controltest.Expect[any](t, f.root, 200, http.MethodPatch, f.prefix+"/scopes/"+event.String()+"/contents",
		object{"version": 1, "includeInstanceIds": []uuid.UUID{other}})

	if found, _ := f.effective(t, f.root, other); found["*:event.txt"] == "" {
		t.Errorf("rules after the inclusion = %v", found)
	}

	controltest.Expect[any](t, f.root, 204, remove, f.prefix+"/policies/"+single.String(), nil)

	if found, _ := f.effective(t, operator, f.instance); found["*:instance.txt"] != "" {
		t.Error("the deleted policy still applies")
	}
}

func TestProtectedPoliciesRefuseInvalidPlaces(t *testing.T) {
	f := newFixture(t)
	policies := f.prefix + "/policies"
	place := object{"scopeId": f.app, "path": "root.txt"}

	f.protect(t, place)
	controltest.Refuse(t, f.root, "policy_exists", post, policies, controltest.Protected(place))
	f.protect(t, object{"scopeId": f.app, "path": "root.txt", "volume": "worlds"})
	f.protect(t, object{"scopeId": f.app, "path": ".", "volume": "worlds"})

	for name, place := range map[string]object{
		"escape":      {"scopeId": f.app, "path": "../escape"},
		"double star": {"scopeId": f.app, "path": "a/**"},
		"volume":      {"scopeId": f.app, "path": "x", "volume": "Bad Name"},
	} {
		t.Run(name, func(t *testing.T) {
			controltest.Refuse(t, f.root, "protected_path_invalid", post, policies, controltest.Protected(place))
		})
	}

	for name, place := range map[string]object{
		"no path":      {"scopeId": f.app},
		"control note": {"scopeId": f.app, "path": "ok", "note": "bad\x00note"},
	} {
		t.Run(name, func(t *testing.T) {
			if response := f.root.Send(t, post, policies, controltest.Protected(place)); response.Status < 400 {
				t.Errorf("accepted: %s", response.Body)
			}
		})
	}

	body := controltest.Protected(object{"scopeId": f.app, "path": "a", "volume": "worlds"})
	body["kind"] = "publication"

	controltest.Refuse(t, f.root, "invalid_request", post, policies, body)
}

func TestEffectiveProtectionIsolatesWorkspaces(t *testing.T) {
	f := newFixture(t)
	other, prefix := controltest.Tenant(t, f.root, "other")
	member := controltest.Expect[generated.Member](t, f.root, 201, post, prefix+"/members",
		object{"email": "outsider@example.com", "name": "Outsider", "password": controltest.Password})

	controltest.Expect[any](t, f.root, 201, post, prefix+"/grants",
		object{"subjectId": member.UserID, "subjectKind": "user", "role": "admin", "scopeId": other.RootScopeID})

	stranger := f.control.Enter(t, "outsider@example.com")
	address := "/instances/" + f.instance.String() + "/protected-paths"

	controltest.Refuse(t, stranger, "not_found", get, f.prefix+address, nil)
	controltest.Refuse(t, stranger, "not_found", get, prefix+address, nil)
	controltest.Refuse(t, f.control.Anonymous(), "unauthenticated", get, f.prefix+address, nil)
}

func TestProtectedPoliciesNeedApproval(t *testing.T) {
	f := newFixture(t)
	reviewer := f.member(t, "rita", "admin", f.space.RootScopeID)
	proposals := f.prefix + "/proposals"

	controltest.Expect[any](t, f.root, 201, post, f.prefix+"/policies", object{
		"kind": "administration", "scopeId": f.space.RootScopeID,
		"settings": object{"mandatory": false, "approvals": 1, "separateAuthors": true, "separatePublisher": false},
	})

	// carry has the change approved by somebody else and then makes it.
	carry := func(change object) {
		t.Helper()

		proposal := controltest.Expect[generated.Proposal](t, f.root, 201, post, proposals,
			object{"reason": "Protect the data", "change": change})
		location := proposals + "/" + proposal.ID.String()
		read := controltest.Expect[generated.Proposal](t, reviewer, 200, get, location, nil)

		controltest.Expect[any](t, reviewer, 200, post, location+"/approve",
			object{"content": *read.Readiness.Content, "impact": *read.Readiness.Impact})
		controltest.Expect[any](t, f.root, 200, post, location+"/publish", nil)
	}

	body := controltest.Protected(object{"scopeId": f.app, "path": "secret.txt", "volume": "worlds", "note": "world"})

	controltest.Refuse(t, f.root, "approval_required", post, f.prefix+"/policies", body)
	carry(object{"action": "policy.create", "policy": body})

	found, _ := f.effective(t, f.root, f.instance)
	id := strings.TrimPrefix(found["worlds:secret.txt"], "policy ")

	if id == "" {
		t.Fatalf("rules after the proposal = %v", found)
	}

	controltest.Refuse(t, f.root, "approval_required", remove, f.prefix+"/policies/"+id, nil)
	carry(object{"action": "policy.delete", "resourceId": id})

	if found, _ := f.effective(t, f.root, f.instance); len(found) != 0 {
		t.Errorf("rules after the removal = %v", found)
	}
}

func TestDraftsCannotRemoveProtectedPolicies(t *testing.T) {
	f := newFixture(t)

	f.template(t)
	policy := f.protect(t, object{"scopeId": f.app, "path": "secret/*.pem"})

	draft := controltest.Expect[generated.Draft](t, f.root, 201, post, f.prefix+"/drafts",
		object{"title": "remove pin"}).ID.String()

	controltest.Expect[any](t, f.root, 200, put, f.prefix+"/drafts/"+draft+"/changes", object{
		"scopeId": f.app, "kind": "workload", "path": "workload",
		"workload": object{"template": nil, "image": "busybox:1.37.0"},
	})
	controltest.Expect[any](t, f.root, 201, post, f.prefix+"/drafts/"+draft+"/publish", object{})

	found, _ := f.effective(t, f.root, f.instance)

	if !maps.Equal(found, map[string]string{"*:secret/*.pem": "policy " + policy.String()}) {
		t.Errorf("rules after removing the template = %v", found)
	}
}
