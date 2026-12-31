package configuration_test

import (
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

const (
	get    = http.MethodGet
	post   = http.MethodPost
	put    = http.MethodPut
	patch  = http.MethodPatch
	remove = http.MethodDelete
)

type object = map[string]any

// fixture is a workspace with groups left and right, applications left/app, left/other, and right/far, and two
// environments.
type fixture struct {
	control   *controltest.Control
	root      *controltest.Caller
	workspace generated.Workspace
	prefix    string

	base, left, right uuid.UUID
	app, other, far   uuid.UUID

	preview, production uuid.UUID
}

func newFixture(t *testing.T) *fixture {
	t.Helper()

	control := controltest.Start(t)
	root := control.Setup(t)

	return newWorkspace(t, control, root, "main")
}

func newWorkspace(t *testing.T, control *controltest.Control, root *controltest.Caller, slug string) *fixture {
	t.Helper()

	workspace, prefix := controltest.Tenant(t, root, slug)
	f := &fixture{control: control, root: root, workspace: workspace, prefix: prefix, base: workspace.RootScopeID}

	f.left = f.scope(t, f.base, "group", "left")
	f.right = f.scope(t, f.base, "group", "right")
	f.app = f.scope(t, f.left, "application", "app")
	f.other = f.scope(t, f.left, "application", "other")
	f.far = f.scope(t, f.right, "application", "far")
	f.preview = f.environment(t, "preview")
	f.production = f.environment(t, "production")

	return f
}

func (f *fixture) scope(t *testing.T, parent uuid.UUID, kind string, slug string) uuid.UUID {
	t.Helper()

	body := object{"parentId": parent, "kind": kind, "slug": slug, "name": slug}

	return controltest.Expect[generated.Scope](t, f.root, 201, post, f.prefix+"/scopes", body).ID
}

func (f *fixture) environment(t *testing.T, slug string) uuid.UUID {
	t.Helper()

	body := object{"slug": slug, "name": slug}

	return controltest.Expect[generated.Environment](t, f.root, 201, post, f.prefix+"/environments", body).ID
}

// member creates a user with one grant.
func (f *fixture) member(t *testing.T, name, role string, scope uuid.UUID, environment *uuid.UUID) *controltest.Caller {
	t.Helper()

	email := name + "@example.com"
	created := controltest.Expect[generated.Member](t, f.root, 201, post, f.prefix+"/members",
		object{"email": email, "name": name, "password": controltest.Password})

	body := object{"subjectId": created.UserID, "subjectKind": "user", "role": role, "scopeId": scope}

	if environment != nil {
		body["environmentId"] = *environment
	}

	controltest.Expect[any](t, f.root, 201, post, f.prefix+"/grants", body)

	return f.control.Enter(t, email)
}

func (f *fixture) draft(t *testing.T, caller *controltest.Caller, changes ...object) string {
	t.Helper()

	draft := controltest.Expect[generated.Draft](t, caller, 201, post, f.prefix+"/drafts", object{"title": "Draft"})
	path := f.prefix + "/drafts/" + draft.ID.String()

	for _, change := range changes {
		controltest.Expect[generated.Change](t, caller, 200, put, path+"/changes", change)
	}

	return path
}

func (f *fixture) publish(t *testing.T, caller *controltest.Caller, changes ...object) generated.Revision {
	t.Helper()

	return publish(t, caller, f.draft(t, caller, changes...))
}

func publish(t *testing.T, caller *controltest.Caller, draft string) generated.Revision {
	t.Helper()

	return controltest.Expect[generated.Revision](t, caller, 201, post, draft+"/publish", object{})
}

func (f *fixture) secret(t *testing.T, scope uuid.UUID, environment *uuid.UUID, name, value string) uuid.UUID {
	t.Helper()

	body := object{"scopeId": scope, "name": name, "value": value}

	if environment != nil {
		body["environmentId"] = *environment
	}

	return controltest.Expect[generated.Secret](t, f.root, 201, post, f.prefix+"/secrets", body).ID
}

func (f *fixture) effectivePath(application, environment uuid.UUID) string {
	return f.prefix + "/applications/" + application.String() + "/effective?environmentId=" + environment.String()
}

func (f *fixture) content(
	t *testing.T,
	caller *controltest.Caller,
	application, environment uuid.UUID,
	path string,
) string {
	t.Helper()

	response := caller.Send(t, get, f.prefix+"/applications/"+application.String()+"/effective/content?environmentId="+
		environment.String()+"&path="+path, nil)

	if response.Status != 200 {
		t.Fatalf("read %s: status %d: %s", path, response.Status, response.Body)
	}

	return string(response.Body)
}

func file(scope uuid.UUID, path string, text string, options ...object) object {
	return merge(object{"scopeId": scope, "kind": "file", "path": path, "file": object{"text": text}}, options...)
}

func template(scope uuid.UUID, path string, text string) object {
	return object{"scopeId": scope, "kind": "file", "path": path, "file": object{"text": text, "template": true}}
}

func variable(scope uuid.UUID, name string, source object, options ...object) object {
	return merge(object{"scopeId": scope, "kind": "variable", "path": name, "variable": source}, options...)
}

func merge(target object, options ...object) object {
	for _, option := range options {
		for name, value := range option {
			target[name] = value
		}
	}

	return target
}

func read[Result any](t *testing.T, caller *controltest.Caller, path string) Result {
	t.Helper()

	return controltest.Expect[Result](t, caller, 200, get, path, nil)
}

func refuse(t *testing.T, caller *controltest.Caller, code, method, path string, body any) generated.ErrorDetail {
	t.Helper()

	return controltest.Refuse(t, caller, code, method, path, body)
}
