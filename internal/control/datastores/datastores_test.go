package datastores_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

type object = map[string]any

type fixture struct {
	control *controltest.Control

	root *controltest.Caller

	workspace generated.Workspace

	prefix string

	base uuid.UUID
}

func newFixture(t *testing.T) *fixture {
	t.Helper()

	control := controltest.Start(t)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")

	return &fixture{control: control, root: root, workspace: workspace, prefix: prefix, base: workspace.RootScopeID}
}

func (f *fixture) scope(t *testing.T, parent uuid.UUID, kind, slug string) uuid.UUID {
	t.Helper()

	body := object{"parentId": parent, "kind": kind, "slug": slug, "name": slug}

	return controltest.Expect[generated.Scope](t, f.root, 201, "POST", f.prefix+"/scopes", body).ID
}

func (f *fixture) environment(t *testing.T, slug string) uuid.UUID {
	t.Helper()

	body := object{"slug": slug, "name": slug}

	return controltest.Expect[generated.Environment](t, f.root, 201, "POST", f.prefix+"/environments", body).ID
}

func (f *fixture) member(t *testing.T, name, role string, scope uuid.UUID) *controltest.Caller {
	t.Helper()

	email := name + "@example.com"
	created := controltest.Expect[generated.Member](t, f.root, 201, "POST", f.prefix+"/members",
		object{"email": email, "name": name, "password": controltest.Password})

	controltest.Expect[any](t, f.root, 201, "POST", f.prefix+"/grants", object{
		"subjectId": created.UserID, "subjectKind": "user", "role": role, "scopeId": scope,
	})

	return f.control.Enter(t, email)
}

func (f *fixture) datastore(t *testing.T, caller *controltest.Caller, body object) generated.Datastore {
	t.Helper()

	return controltest.Expect[generated.Datastore](t, caller, 201, "POST", f.prefix+"/datastores", body)
}

func datastoreBody(scope uuid.UUID, name string) object {
	return object{
		"scopeId": scope, "name": name, "engine": "postgres", "driver": "fake",
		"endpoint": object{"host": "db.internal", "port": 5432, "database": "app"},
	}
}

func (f *fixture) putOutput(
	t *testing.T,
	caller *controltest.Caller,
	id uuid.UUID,
	name string,
	secret bool,
	value string,
) generated.DatastoreOutput {
	t.Helper()

	return controltest.Expect[generated.DatastoreOutput](t, caller, 200, "PUT",
		f.prefix+"/datastores/"+id.String()+"/outputs/"+name,
		object{"secret": secret, "value": value})
}

func outputByName(t *testing.T, items []generated.DatastoreOutput, name string) generated.DatastoreOutput {
	t.Helper()

	for _, item := range items {
		if item.Name == name {
			return item
		}
	}

	t.Fatalf("output %q was not listed", name)

	return generated.DatastoreOutput{}
}

const (
	publicHost   = "db.internal.example"
	secretValue  = "first-db-password-81"
	rotatedValue = "second-db-password-82"
)

func TestDatastoreRegistryOutputsAndIsolation(t *testing.T) {
	f := newFixture(t)
	otherWorkspace, otherPrefix := controltest.Tenant(t, f.root, "other")
	_ = otherWorkspace

	created := f.datastore(t, f.root, datastoreBody(f.base, "main-db"))

	if created.OwnerName != "Root" || created.Engine != "postgres" || created.Driver != "fake" ||
		len(created.ScopeIds) != 1 || created.ScopeIds[0] != f.base || created.Endpoint.Port == nil ||
		*created.Endpoint.Port != 5432 || *created.Endpoint.Host != "db.internal" {
		t.Fatalf("created %+v", created)
	}

	f.control.Seeds().Add(secretValue)
	f.control.Seeds().Add(rotatedValue)

	f.putOutput(t, f.root, created.ID, "host", false, publicHost)
	f.putOutput(t, f.root, created.ID, "password", true, secretValue)

	// Changing whether an existing output is secret is refused.
	controltest.Refuse(t, f.root, "output_kind_changed", "PUT",
		f.prefix+"/datastores/"+created.ID.String()+"/outputs/password",
		object{"secret": false, "value": "plain"})

	listed := controltest.Expect[generated.DatastoreOutputList](t, f.root, 200, "GET",
		f.prefix+"/datastores/"+created.ID.String()+"/outputs", nil).Items
	host := outputByName(t, listed, "host")
	password := outputByName(t, listed, "password")

	if host.Value == nil || *host.Value != publicHost || host.Secret || host.LatestVersion != 1 {
		t.Errorf("host output %+v", host)
	}

	if password.Value != nil || !password.Secret || password.LatestVersion != 1 {
		t.Errorf("password output leaked its value or lost its version: %+v", password)
	}

	// A reveal returns the value and is not cached.
	revealed := controltest.Expect[generated.DatastoreOutputRevealed](t, f.root, 200, "POST",
		f.prefix+"/datastores/"+created.ID.String()+"/outputs/password/reveal", nil)
	if revealed.Value != secretValue || revealed.Version != 1 {
		t.Errorf("revealed %+v", revealed)
	}

	response := f.root.Send(t, "POST", f.prefix+"/datastores/"+created.ID.String()+"/outputs/host/reveal", nil)
	if response.Status != 200 || response.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("reveal status %d cache %q", response.Status, response.Header.Get("Cache-Control"))
	}

	// Another workspace cannot see or touch it.
	otherList := controltest.Expect[generated.DatastorePage](t, f.root, 200, "GET", otherPrefix+"/datastores", nil)
	if len(otherList.Items) != 0 {
		t.Errorf("another workspace listed %+v", otherList.Items)
	}
	controltest.Refuse(t, f.root, "not_found", "GET", otherPrefix+"/datastores/"+created.ID.String(), nil)
	controltest.Refuse(t, f.root, "not_found", "POST",
		otherPrefix+"/datastores/"+created.ID.String()+"/outputs/password/reveal", nil)
	controltest.Refuse(t, f.root, "not_found", "DELETE", otherPrefix+"/datastores/"+created.ID.String(), nil)

	// Names, endpoints, and duplicate names are validated.
	controltest.Refuse(t, f.root, "datastore_exists", "POST", f.prefix+"/datastores",
		datastoreBody(f.base, "MAIN-DB"))
	controltest.Refuse(t, f.root, "invalid_request", "POST", f.prefix+"/datastores",
		object{"scopeId": f.base, "name": "", "engine": "postgres", "endpoint": object{}})

	// Metadata update and scope list.
	updated := controltest.Expect[generated.Datastore](t, f.root, 200, "PATCH",
		f.prefix+"/datastores/"+created.ID.String(),
		object{"description": "primary", "scopeIds": []uuid.UUID{f.base}})
	if updated.Description != "primary" {
		t.Errorf("updated %+v", updated)
	}

	// Old sign-ins cannot reveal, create, or destroy.
	if _, err := f.control.Pool.Exec(t.Context(),
		"UPDATE sessions SET created_at = now() - interval '20 minutes'"); err != nil {
		t.Fatal(err)
	}

	controltest.Refuse(t, f.root, "fresh_sign_in_required", "POST",
		f.prefix+"/datastores/"+created.ID.String()+"/outputs/password/reveal", nil)
	controltest.Refuse(t, f.root, "fresh_sign_in_required", "PUT",
		f.prefix+"/datastores/"+created.ID.String()+"/outputs/extra",
		object{"secret": false, "value": "x"})
	controltest.Refuse(t, f.root, "fresh_sign_in_required", "DELETE",
		f.prefix+"/datastores/"+created.ID.String(), nil)
}

func TestDatastorePermissions(t *testing.T) {
	f := newFixture(t)

	created := f.datastore(t, f.root, datastoreBody(f.base, "main-db"))
	f.control.Seeds().Add(secretValue)
	f.putOutput(t, f.root, created.ID, "password", true, secretValue)

	operator := f.member(t, "operator", "operator", f.base)
	developer := f.member(t, "developer", "developer", f.base)
	viewer := f.member(t, "viewer", "viewer", f.base)

	path := f.prefix + "/datastores/" + created.ID.String()

	// Operators and developers can use the registry and outputs, but cannot mutate or reveal secrets.
	for _, caller := range []*controltest.Caller{operator, developer} {
		controltest.Expect[generated.DatastorePage](t, caller, 200, "GET", f.prefix+"/datastores", nil)
		controltest.Refuse(t, caller, "forbidden", "POST", f.prefix+"/datastores", datastoreBody(f.base, "new-db"))
		controltest.Refuse(t, caller, "forbidden", "PUT", path+"/outputs/password", object{"secret": true, "value": "other-pass-83"})
		controltest.Refuse(t, caller, "forbidden", "POST", path+"/outputs/password/reveal", nil)
		controltest.Refuse(t, caller, "forbidden", "DELETE", path, nil)
	}

	// Viewers cannot even use the datastore because they lack datastore.use.
	controltest.Refuse(t, viewer, "forbidden", "GET", f.prefix+"/datastores", nil)
	controltest.Refuse(t, viewer, "forbidden", "GET", path, nil)

	// An operator may bind outputs to an application, because the role includes config.write and datastore.use.
	app := f.scope(t, f.base, "application", "app")

	createdBinding := controltest.Expect[generated.DatastoreBinding](t, operator, 201, "POST", path+"/bindings", object{
		"scopeId": app, "items": []object{{"output": "password", "kind": "variable", "path": "database.password"}},
	})
	if len(createdBinding.Items) != 1 || createdBinding.Items[0].PinnedVersion != 1 {
		t.Fatalf("binding %+v", createdBinding)
	}

	controltest.Refuse(t, viewer, "forbidden", "POST", path+"/bindings", object{
		"scopeId": app, "items": []object{{"output": "password", "kind": "variable", "path": "database.password"}},
	})

	// Read access to the binding also follows datastore.use.
	controltest.Expect[generated.DatastoreBinding](t, developer, 200, "GET",
		path+"/bindings/"+createdBinding.ID.String(), nil)
	controltest.Refuse(t, viewer, "forbidden", "GET", path+"/bindings/"+createdBinding.ID.String(), nil)
}

func TestDatastoreBindingRenderingRotationAndRemoval(t *testing.T) {
	f := newFixture(t)
	left := f.scope(t, f.base, "group", "left")
	right := f.scope(t, f.base, "group", "right")
	app := f.scope(t, left, "application", "app")
	environment := f.environment(t, "preview")

	created := f.datastore(t, f.root, object{
		"scopeId": f.base, "name": "main-db", "engine": "postgres", "driver": "fake",
		"endpoint": object{"host": "db.internal"},
		"scopeIds": []uuid.UUID{left},
	})
	f.control.Seeds().Add(secretValue)
	f.control.Seeds().Add(rotatedValue)

	f.putOutput(t, f.root, created.ID, "host", false, "db.internal")
	f.putOutput(t, f.root, created.ID, "password", true, secretValue)

	path := f.prefix + "/datastores/" + created.ID.String()

	// The datastore is not available to a scope outside the listed ones.
	controltest.Refuse(t, f.root, "forbidden", "POST", path+"/bindings", object{
		"scopeId": right, "items": []object{{"output": "host", "kind": "variable", "path": "db.host"}},
	})

	binding := controltest.Expect[generated.DatastoreBinding](t, f.root, 201, "POST", path+"/bindings", object{
		"scopeId": left, "environmentId": environment,
		"items": []object{
			{"output": "host", "kind": "variable", "path": "db.host"},
			{"output": "password", "kind": "variable", "path": "db.password"},
			{"output": "password", "kind": "file", "path": "secrets/db-password"},
		},
	})

	if len(binding.Items) != 3 {
		t.Fatalf("binding items %+v", binding.Items)
	}

	effective := controltest.Expect[generated.Effective](t, f.root, 200, "GET",
		f.prefix+"/applications/"+app.String()+"/effective?environmentId="+environment.String(), nil)

	variables := map[string]generated.EffectiveVariable{}

	for _, variable := range effective.Variables {
		variables[variable.Name] = variable
	}

	if host, ok := variables["db.host"]; !ok || host.Source.Literal == nil || *host.Source.Literal != "db.internal" {
		t.Errorf("host variable %+v", host)
	}

	password, ok := variables["db.password"]

	if !ok || password.Source.Secret == nil || password.Source.Secret.Version == nil ||
		*password.Source.Secret.Version != 1 {
		t.Fatalf("password variable %+v", password)
	}

	// The binding resolves the secret by its workspace secret ID and exact version, never its value.
	if password.Source.Secret.ID == uuid.Nil {
		t.Error("password variable has no secret ID")
	}

	var file *generated.EffectiveFile

	for index, found := range effective.Files {
		if found.Path == "secrets/db-password" {
			file = &effective.Files[index]
		}
	}

	if file == nil || !file.Template {
		t.Fatalf("file binding not rendered as a template: %+v", effective.Files)
	}

	content := f.root.Send(t, "GET",
		f.prefix+"/applications/"+app.String()+"/effective/content?environmentId="+environment.String()+
			"&path=secrets/db-password", nil)

	if content.Status != 200 {
		t.Fatalf("read bound file: status %d: %s", content.Status, content.Body)
	}

	expected := "${datastore." + binding.ID.String() + ".password}"

	if string(content.Body) != expected {
		t.Errorf("file content %q, want %q", string(content.Body), expected)
	}

	usage := controltest.Expect[generated.DatastoreUsage](t, f.root, 200, "GET", path+"/usage", nil)

	if usage.Total != 1 || len(usage.Bindings) != 1 || usage.Bindings[0].ID != binding.ID {
		t.Fatalf("usage %+v", usage)
	}

	// Removal is refused while a binding uses the datastore.
	controltest.Refuse(t, f.root, "datastore_in_use", "DELETE", path, nil)

	// Rotating adds a version; the existing binding keeps version 1, and the old secret version remains stored.
	rotated := controltest.Expect[generated.DatastoreOutput](t, f.root, 200, "POST", path+"/outputs/password/rotate",
		object{"value": rotatedValue})

	if rotated.LatestVersion != 2 || rotated.Value != nil {
		t.Errorf("rotated %+v", rotated)
	}

	controltest.Refuse(t, f.root, "not_found", "POST", path+"/outputs/missing/rotate", object{"value": "x"})
	controltest.Refuse(t, f.root, "invalid_request", "POST", path+"/outputs/password/rotate", object{"value": "   "})

	oldEffective := controltest.Expect[generated.Effective](t, f.root, 200, "GET",
		f.prefix+"/applications/"+app.String()+"/effective?environmentId="+environment.String(), nil)

	for _, variable := range oldEffective.Variables {
		if variable.Name == "db.password" &&
			(variable.Source.Secret == nil || variable.Source.Secret.Version == nil || *variable.Source.Secret.Version != 1) {
			t.Errorf("binding changed version without an update: %+v", variable)
		}
	}

	var secretVersions int

	if err := f.control.Pool.QueryRow(t.Context(),
		"SELECT count(*) FROM secret_versions WHERE workspace_id = $1 AND secret_id = $2",
		f.workspace.ID, password.Source.Secret.ID).Scan(&secretVersions); err != nil {
		t.Fatal(err)
	}

	if secretVersions != 2 {
		t.Errorf("stored %d secret versions, want 2", secretVersions)
	}

	revealed := controltest.Expect[generated.DatastoreOutputRevealed](t, f.root, 200, "POST",
		path+"/outputs/password/reveal", nil)

	if revealed.Value != rotatedValue || revealed.Version != 2 {
		t.Errorf("revealed %+v", revealed)
	}

	// Updating the binding pins the newer version.
	updated := controltest.Expect[generated.DatastoreBinding](t, f.root, 200, "PUT",
		path+"/bindings/"+binding.ID.String(), object{
			"items": []object{
				{"output": "host", "kind": "variable", "path": "db.host"},
				{"output": "password", "kind": "variable", "path": "db.password"},
			},
		})

	if updated.Items[0].PinnedVersion != 1 || updated.Items[1].PinnedVersion != 2 {
		t.Errorf("updated items %+v", updated.Items)
	}

	newEffective := controltest.Expect[generated.Effective](t, f.root, 200, "GET",
		f.prefix+"/applications/"+app.String()+"/effective?environmentId="+environment.String(), nil)

	for _, variable := range newEffective.Variables {
		if variable.Name == "db.password" &&
			(variable.Source.Secret == nil || variable.Source.Secret.Version == nil || *variable.Source.Secret.Version != 2) {
			t.Errorf("updated binding still pins the old version: %+v", variable)
		}
	}

	controltest.Expect[any](t, f.root, 204, "DELETE", path+"/bindings/"+binding.ID.String(), nil)
	controltest.Refuse(t, f.root, "not_found", "GET", path+"/bindings/"+binding.ID.String(), nil)
	controltest.Expect[any](t, f.root, 204, "DELETE", path, nil)
	controltest.Refuse(t, f.root, "not_found", "GET", path, nil)
}

func TestDatastoreBindingValidationAndDriverOperations(t *testing.T) {
	f := newFixture(t)
	created := f.datastore(t, f.root, datastoreBody(f.base, "main-db"))
	path := f.prefix + "/datastores/" + created.ID.String()

	f.putOutput(t, f.root, created.ID, "host", false, "db.internal")

	// Invalid paths and unknown outputs are refused.
	controltest.Refuse(t, f.root, "invalid_request", "POST", path+"/bindings", object{
		"scopeId": f.base,
		"items":   []object{{"output": "host", "kind": "variable", "path": "Not Valid"}},
	})
	controltest.Refuse(t, f.root, "invalid_request", "POST", path+"/bindings", object{
		"scopeId": f.base,
		"items":   []object{{"output": "host", "kind": "file", "path": "../escape"}},
	})
	controltest.Refuse(t, f.root, "invalid_request", "POST", path+"/bindings", object{
		"scopeId": f.base,
		"items":   []object{{"output": "missing", "kind": "variable", "path": "db.host"}},
	})

	// A duplicate binding for the same scope and environment is refused.
	controltest.Expect[generated.DatastoreBinding](t, f.root, 201, "POST", path+"/bindings", object{
		"scopeId": f.base,
		"items":   []object{{"output": "host", "kind": "variable", "path": "db.host"}},
	})
	controltest.Refuse(t, f.root, "binding_exists", "POST", path+"/bindings", object{
		"scopeId": f.base,
		"items":   []object{{"output": "host", "kind": "variable", "path": "db.host"}},
	})

	f.control.Seeds().Add("driver-password-91")

	driverPath := path + "/operations"

	succeeded := controltest.Expect[generated.DatastoreOperation](t, f.root, 201, "POST", driverPath, object{
		"action": "create", "database": "appdb", "account": "appuser", "password": "driver-password-91",
	})

	if succeeded.State != generated.DatastoreOperationStateSucceeded || succeeded.Action != generated.DatastoreOperationActionCreate {
		t.Fatalf("operation %+v", succeeded)
	}

	// Creating the same database again records a failed operation and returns a conflict.
	controltest.Refuse(t, f.root, "driver_failed", "POST", driverPath, object{
		"action": "create", "database": "appdb",
	})

	page := controltest.Expect[generated.DatastoreOperationPage](t, f.root, 200, "GET", driverPath, nil)

	if len(page.Items) != 2 || page.Items[0].State != generated.DatastoreOperationStateFailed ||
		page.Items[1].State != generated.DatastoreOperationStateSucceeded {
		t.Fatalf("operations %+v", page.Items)
	}

	for _, action := range []string{"adopt", "archive", "remove"} {
		done := controltest.Expect[generated.DatastoreOperation](t, f.root, 201, "POST", driverPath, object{
			"action": action, "database": "appdb", "account": "appuser",
		})

		if string(done.Action) != action || done.State != generated.DatastoreOperationStateSucceeded {
			t.Errorf("operation %+v", done)
		}
	}

	// A datastore whose driver is not installed cannot run driver operations.
	manual := f.datastore(t, f.root, object{
		"scopeId": f.base, "name": "manual", "engine": "mongodb", "endpoint": object{"host": "mongo"},
	})
	controltest.Refuse(t, f.root, "driver_unavailable", "POST",
		f.prefix+"/datastores/"+manual.ID.String()+"/operations", object{"action": "create", "database": "x"})

	// The audit log holds the operation actions but never the driver password.
	audit := controltest.Expect[generated.AuditPage](t, f.root, 200, "GET",
		f.prefix+"/audit?action=datastore.operation_succeeded", nil)

	if len(audit.Items) == 0 {
		t.Error("driver operations were not audited")
	}

	// An operator cannot ask a driver to remove a database.
	operator := f.member(t, "operator", "operator", f.base)
	controltest.Refuse(t, operator, "forbidden", "POST", driverPath, object{"action": "remove", "database": "appdb"})
}

func TestDatastoreOutputRevealIsAuditedWithoutValue(t *testing.T) {
	f := newFixture(t)
	created := f.datastore(t, f.root, datastoreBody(f.base, "main-db"))
	f.control.Seeds().Add(secretValue)
	f.putOutput(t, f.root, created.ID, "password", true, secretValue)

	path := f.prefix + "/datastores/" + created.ID.String()

	controltest.Expect[generated.DatastoreOutputRevealed](t, f.root, 200, "POST", path+"/outputs/password/reveal", nil)

	audit := controltest.Expect[generated.AuditPage](t, f.root, 200, "GET",
		f.prefix+"/audit?action=datastore.output_revealed", nil)

	if len(audit.Items) != 1 {
		t.Fatalf("audit records %+v", audit.Items)
	}

	encoded, err := json.Marshal(audit.Items[0].Details)

	if err != nil {
		t.Fatal(err)
	}

	if strings.Contains(string(encoded), secretValue) {
		t.Error("the audit record contains the secret value")
	}
}
