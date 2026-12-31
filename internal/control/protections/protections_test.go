package protections_test

import (
	"net/http"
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
		INSERT INTO instances (id, workspace_id, application_id, environment_id, ordinal, name, provider)
		VALUES ($1, $2, $3, $4, 0, 'lobby-1', 'docker')`, f.instance, space.ID, f.app, f.stage); err != nil {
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

func (f *fixture) protect(t *testing.T, caller *controltest.Caller, body object) generated.ProtectedPath {
	t.Helper()

	return controltest.Expect[generated.ProtectedPath](t, caller, 201, post, f.prefix+"/protected-paths", body)
}

func TestEffectiveProtectionCombinesAdministratorAndTemplateRules(t *testing.T) {
	f := newFixture(t)
	templateID := f.template(t)
	operator := f.member(t, "olive", "operator", f.group)

	rootRule := f.protect(t, f.root, object{"scopeId": f.space.RootScopeID, "path": "root.txt", "note": "root secret"})
	groupRule := f.protect(t, f.root, object{
		"scopeId": f.group, "volume": "worlds", "path": "level.dat", "note": "world data",
	})
	f.protect(t, f.root, object{"scopeId": f.app, "path": "config/*.yml"})
	instanceRule := f.protect(t, f.root, object{"instanceId": f.instance, "path": "instance.txt"})

	if groupRule.Volume != "worlds" || groupRule.ScopeID == nil || *groupRule.ScopeID != f.group {
		t.Fatalf("group rule = %+v", groupRule)
	}

	// A duplicate at the same target is refused rather than replacing the first rule.
	controltest.Refuse(t, f.root, "protected_path_exists", post, f.prefix+"/protected-paths",
		object{"scopeId": f.space.RootScopeID, "path": "root.txt"})

	for name, body := range map[string]object{
		"both targets": {"scopeId": f.space.RootScopeID, "instanceId": f.instance, "path": "x"},
		"no target":    {"path": "x"},
		"bad pattern":  {"scopeId": f.space.RootScopeID, "path": "../escape"},
		"double star":  {"scopeId": f.space.RootScopeID, "path": "a/**"},
		"bad volume":   {"scopeId": f.space.RootScopeID, "volume": "Bad Name", "path": "x"},
		"control note": {"scopeId": f.space.RootScopeID, "path": "ok", "note": "bad\x00note"},
	} {
		response := f.root.Send(t, post, f.prefix+"/protected-paths", body)
		if response.Status < 400 {
			t.Errorf("%s was accepted: %s", name, response.Body)
		}
	}

	controltest.Refuse(t, f.root, "not_found", post, f.prefix+"/protected-paths",
		object{"scopeId": uuid.New(), "path": "x"})
	controltest.Refuse(t, f.root, "not_found", post, f.prefix+"/protected-paths",
		object{"instanceId": uuid.New(), "path": "x"})

	effective := controltest.Expect[generated.EffectiveProtectedPathPage](t, operator, 200, get,
		f.prefix+"/instances/"+f.instance.String()+"/protected-paths", nil)

	found := map[string]string{}
	for _, item := range effective.Items {
		found[item.Volume+":"+item.Path] = item.Source
		if item.RuleID != nil && item.Source == "" {
			t.Errorf("administrator rule lacks source: %+v", item)
		}
	}

	expected := map[string]string{
		":root.txt":          "administrator rule " + rootRule.ID.String(),
		"worlds:level.dat":   "administrator rule " + groupRule.ID.String(),
		":config/*.yml":      "administrator rule ",
		":instance.txt":      "administrator rule " + instanceRule.ID.String(),
		":server.properties": "template " + templateID.String() + " version 1",
		"worlds:":            "template " + templateID.String() + " version 1",
		":secret/*.pem":      "template " + templateID.String() + " version 1",
	}

	for name, want := range expected {
		got, ok := found[name]
		if !ok {
			t.Errorf("effective rules lack %s: %+v", name, effective.Items)
			continue
		}

		if want == "administrator rule " {
			if !strings.HasPrefix(got, want) {
				t.Errorf("source of %s = %q", name, got)
			}

			continue
		}

		if got != want {
			t.Errorf("source of %s = %q, want %q", name, got, want)
		}
	}

	if len(effective.Items) < len(expected) {
		t.Errorf("effective items = %+v", effective.Items)
	}

	// The other application does not inherit the group's or lobby's rules.
	otherInstance := uuid.New()

	if _, err := f.control.Pool.Exec(t.Context(), `
		INSERT INTO instances (id, workspace_id, application_id, environment_id, ordinal, name, provider)
		VALUES ($1, $2, $3, $4, 0, 'other-1', 'docker')`, otherInstance, f.space.ID, f.other, f.stage); err != nil {
		t.Fatal(err)
	}

	other := controltest.Expect[generated.EffectiveProtectedPathPage](t, f.root, 200, get,
		f.prefix+"/instances/"+otherInstance.String()+"/protected-paths", nil)

	for _, item := range other.Items {
		if item.Path == "level.dat" || item.Path == "instance.txt" || item.Path == "server.properties" {
			t.Errorf("other application inherited %+v", item)
		}
	}

	// Administrator rules list only for policy.manage holders.
	listed := controltest.Expect[generated.ProtectedPathPage](t, f.root, 200, get, f.prefix+"/protected-paths", nil)

	if len(listed.Items) != 4 {
		t.Errorf("listed %d administrator rules", len(listed.Items))
	}

	controltest.Refuse(t, operator, "forbidden", get, f.prefix+"/protected-paths", nil)
	controltest.Refuse(t, operator, "forbidden", post, f.prefix+"/protected-paths",
		object{"scopeId": f.app, "path": "denied.txt"})
	controltest.Refuse(t, operator, "forbidden", remove,
		f.prefix+"/protected-paths/"+instanceRule.ID.String(), nil)

	// Deleting an administrator rule removes only that rule.
	controltest.Expect[any](t, f.root, 204, remove, f.prefix+"/protected-paths/"+instanceRule.ID.String(), nil)
	controltest.Refuse(t, f.root, "not_found", remove, f.prefix+"/protected-paths/"+instanceRule.ID.String(), nil)

	after := controltest.Expect[generated.EffectiveProtectedPathPage](t, operator, 200, get,
		f.prefix+"/instances/"+f.instance.String()+"/protected-paths", nil)

	for _, item := range after.Items {
		if item.Path == "instance.txt" {
			t.Error("deleted rule still applies")
		}
	}

	for _, action := range []string{"protection.created", "protection.deleted"} {
		var count int
		if err := f.control.Pool.QueryRow(t.Context(),
			"SELECT count(*) FROM audits WHERE action = $1", action).Scan(&count); err != nil || count == 0 {
			t.Errorf("%s audits = %d, %v", action, count, err)
		}

		if err := f.control.Pool.QueryRow(t.Context(),
			"SELECT count(*) FROM events WHERE type = $1", action).Scan(&count); err != nil || count == 0 {
			t.Errorf("%s events = %d, %v", action, count, err)
		}
	}

	// The same rule may be added again after deletion.
	readded := f.protect(t, f.root, object{"instanceId": f.instance, "path": "instance.txt"})
	if readded.ID == instanceRule.ID {
		t.Error("re-created rule reused the old ID")
	}
}

func TestProtectionEndpointsIsolateWorkspaces(t *testing.T) {
	f := newFixture(t)
	rule := f.protect(t, f.root, object{"instanceId": f.instance, "path": "secret.txt"})

	other, otherPrefix := controltest.Tenant(t, f.root, "other")
	email := "outsider@example.com"
	outsider := controltest.Expect[generated.Member](t, f.root, 201, post, otherPrefix+"/members",
		object{"email": email, "name": "Outsider", "password": controltest.Password})
	controltest.Expect[any](t, f.root, 201, post, otherPrefix+"/grants",
		object{"subjectId": outsider.UserID, "subjectKind": "user", "role": "admin", "scopeId": other.RootScopeID})
	stranger := f.control.Enter(t, email)

	controltest.Refuse(t, stranger, "not_found", get, f.prefix+"/protected-paths", nil)
	controltest.Refuse(t, stranger, "not_found", post, f.prefix+"/protected-paths",
		object{"instanceId": f.instance, "path": "stolen.txt"})
	controltest.Refuse(t, stranger, "not_found", remove,
		f.prefix+"/protected-paths/"+rule.ID.String(), nil)
	controltest.Refuse(t, stranger, "not_found", get,
		f.prefix+"/instances/"+f.instance.String()+"/protected-paths", nil)

	controltest.Refuse(t, f.control.Anonymous(), "unauthenticated", get, f.prefix+"/protected-paths", nil)
	controltest.Refuse(t, f.control.Anonymous(), "unauthenticated", post, f.prefix+"/protected-paths",
		object{"instanceId": f.instance, "path": "anonymous.txt"})
	controltest.Refuse(t, f.control.Anonymous(), "unauthenticated", remove,
		f.prefix+"/protected-paths/"+rule.ID.String(), nil)

	// An identifier from the first workspace cannot be used through the outsider's own workspace.
	controltest.Refuse(t, stranger, "not_found", remove,
		otherPrefix+"/protected-paths/"+rule.ID.String(), nil)
	controltest.Refuse(t, stranger, "not_found", post, otherPrefix+"/protected-paths",
		object{"scopeId": f.space.RootScopeID, "path": "cross.txt"})
	controltest.Refuse(t, stranger, "not_found", post, otherPrefix+"/protected-paths",
		object{"instanceId": f.instance, "path": "cross.txt"})
	controltest.Refuse(t, stranger, "not_found", get,
		otherPrefix+"/instances/"+f.instance.String()+"/protected-paths", nil)
}

func TestProtectionChangesHonourAdministrationPolicies(t *testing.T) {
	f := newFixture(t)
	reviewer := f.member(t, "rita", "admin", f.space.RootScopeID)

	controltest.Expect[any](t, f.root, 201, post, f.prefix+"/policies", object{
		"kind": "administration", "scopeId": f.space.RootScopeID,
		"settings": object{
			"mandatory": false, "approvals": 1, "separateAuthors": true, "separatePublisher": false,
		},
	})

	body := object{"scopeId": f.app, "path": "secret.txt", "note": "needs approval"}
	controltest.Refuse(t, f.root, "approval_required", post, f.prefix+"/protected-paths", body)

	proposalPath := f.prefix + "/proposals"
	proposal := controltest.Expect[generated.Proposal](t, f.root, 201, post, proposalPath,
		object{"reason": "Protect the data", "change": object{"action": "protection.create", "protection": body}})

	location := proposalPath + "/" + proposal.ID.String()

	read := controltest.Expect[generated.Proposal](t, reviewer, 200, get, location, nil)

	if read.Readiness == nil || read.Readiness.Content == nil || read.Readiness.Impact == nil {
		t.Fatalf("readiness = %+v", read.Readiness)
	}

	controltest.Expect[generated.Proposal](t, reviewer, 200, post, location+"/approve",
		object{"content": *read.Readiness.Content, "impact": *read.Readiness.Impact})

	controltest.Expect[any](t, f.root, 200, post, location+"/publish", nil)

	var count int
	if err := f.control.Pool.QueryRow(t.Context(),
		"SELECT count(*) FROM protected_paths WHERE path = 'secret.txt'").Scan(&count); err != nil || count != 1 {
		t.Fatalf("protected paths after proposal = %d, %v", count, err)
	}

	// The same governance covers deletion.
	listed := controltest.Expect[generated.ProtectedPathPage](t, f.root, 200, get, f.prefix+"/protected-paths", nil)

	if len(listed.Items) != 1 {
		t.Fatalf("listed = %+v", listed.Items)
	}

	id := listed.Items[0].ID

	controltest.Refuse(t, f.root, "approval_required", remove, f.prefix+"/protected-paths/"+id.String(), nil)

	removal := controltest.Expect[generated.Proposal](t, f.root, 201, post, proposalPath,
		object{"reason": "No longer needed", "change": object{"action": "protection.delete", "resourceId": id}})

	removePath := proposalPath + "/" + removal.ID.String()
	readRemoval := controltest.Expect[generated.Proposal](t, reviewer, 200, get, removePath, nil)

	controltest.Expect[generated.Proposal](t, reviewer, 200, post, removePath+"/approve",
		object{"content": *readRemoval.Readiness.Content, "impact": *readRemoval.Readiness.Impact})
	controltest.Expect[any](t, f.root, 200, post, removePath+"/publish", nil)

	if err := f.control.Pool.QueryRow(t.Context(),
		"SELECT count(*) FROM protected_paths").Scan(&count); err != nil || count != 0 {
		t.Fatalf("protected paths after removal = %d, %v", count, err)
	}
}

func TestTemplateEditsAndDraftsCannotRemoveAdministratorRules(t *testing.T) {
	f := newFixture(t)
	templateID := f.template(t)
	rule := f.protect(t, f.root, object{"scopeId": f.app, "path": "secret/*.pem"})

	// Publish a draft that removes the template pin and tries to replace the service settings. The administrator's
	// rule remains because it lives apart from configuration.
	draft := controltest.Expect[generated.Draft](t, f.root, 201, post, f.prefix+"/drafts",
		object{"title": "remove pin"}).ID.String()

	controltest.Expect[any](t, f.root, 200, put, f.prefix+"/drafts/"+draft+"/changes", object{
		"scopeId": f.app, "kind": "workload", "path": "workload",
		"workload": object{"template": nil, "image": "busybox:1.37.0"},
	})
	controltest.Expect[any](t, f.root, 201, post, f.prefix+"/drafts/"+draft+"/publish", object{})

	effective := controltest.Expect[generated.EffectiveProtectedPathPage](t, f.root, 200, get,
		f.prefix+"/instances/"+f.instance.String()+"/protected-paths", nil)

	var maintained bool
	var templateRules int

	for _, item := range effective.Items {
		if item.Path == "secret/*.pem" && item.Source == "administrator rule "+rule.ID.String() {
			maintained = true
		}

		if strings.HasPrefix(item.Source, "template "+templateID.String()) {
			templateRules++
		}
	}

	if !maintained {
		t.Errorf("administrator rule disappeared: %+v", effective.Items)
	}

	if templateRules != 0 {
		t.Errorf("template rules remained after removing the pin: %+v", effective.Items)
	}
}
