package releases_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/releases"
	"github.com/vontask/runtime/internal/release"
)

type object = map[string]any

// fixture is an application with a published template that uses a secret.
type fixture struct {
	control                          *controltest.Control
	root                             *controltest.Caller
	workspace                        generated.Workspace
	prefix                           string
	application, environment, secret uuid.UUID
}

func newFixture(t *testing.T) *fixture {
	t.Helper()

	control := controltest.Start(t)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")
	f := &fixture{control: control, root: root, workspace: workspace, prefix: prefix}

	f.application = controltest.Expect[generated.Scope](t, root, 201, "POST", prefix+"/scopes",
		object{"parentId": workspace.RootScopeID, "kind": "application", "slug": "app", "name": "App"}).ID
	f.environment = controltest.Expect[generated.Environment](t, root, 201, "POST", prefix+"/environments",
		object{"slug": "preview", "name": "Preview"}).ID
	f.secret = controltest.Expect[generated.Secret](t, root, 201, "POST", prefix+"/secrets",
		object{"scopeId": f.application, "name": "token", "value": "first"}).ID

	f.publish(t,
		object{"scopeId": f.application, "kind": "file", "path": "a.txt",
			"file": object{"text": "${token}", "template": true}},
		object{"scopeId": f.application, "kind": "variable", "path": "token",
			"variable": object{"secret": object{"id": f.secret}}},
		object{"scopeId": f.application, "kind": "file", "path": "b.json", "file": object{"text": `{"a": 1}`}},
	)
	f.publish(t, object{"scopeId": f.application, "environmentId": f.environment, "kind": "patch", "path": "b.json",
		"patch": object{"operations": []object{{"op": "set", "path": []string{"a"}, "value": 2}}}})

	return f
}

func (f *fixture) publish(t *testing.T, changes ...object) {
	t.Helper()

	draft := controltest.Expect[generated.Draft](t, f.root, 201, "POST", f.prefix+"/drafts", object{"title": "Draft"})
	path := f.prefix + "/drafts/" + draft.ID.String()

	for _, change := range changes {
		controltest.Expect[any](t, f.root, 200, "PUT", path+"/changes", change)
	}

	controltest.Expect[any](t, f.root, 201, "POST", path+"/publish", object{})
}

func (f *fixture) create(t *testing.T, key string, body object) (int, generated.Release, []byte) {
	t.Helper()

	encoded, _ := json.Marshal(body)
	path := f.control.URL + "/api/v1" + f.prefix + "/releases"
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, path, bytes.NewReader(encoded))

	if err != nil {
		t.Fatal(err)
	}

	f.root.Authorise(request)

	if key != "" {
		request.Header.Set("Idempotency-Key", key)
	}

	response, err := http.DefaultClient.Do(request)

	if err != nil {
		t.Fatal(err)
	}

	defer response.Body.Close()

	content, err := io.ReadAll(response.Body)

	if err != nil {
		t.Fatal(err)
	}

	var created generated.Release

	if response.StatusCode == http.StatusCreated {
		if err := json.Unmarshal(content, &created); err != nil {
			t.Fatal(err)
		}
	}

	return response.StatusCode, created, content
}

func (f *fixture) body(revision int64) object {
	return object{"applicationId": f.application, "environmentId": f.environment, "revision": revision}
}

func (f *fixture) count(t *testing.T, table string) int {
	t.Helper()

	var count int

	if err := f.control.Pool.QueryRow(t.Context(), "SELECT count(*) FROM "+table).Scan(&count); err != nil {
		t.Fatal(err)
	}

	return count
}

func TestOneRevisionReproducesItsRelease(t *testing.T) {
	f := newFixture(t)
	_, first, _ := f.create(t, "", f.body(2))
	blobs := f.count(t, "blobs")

	f.publish(t, object{"scopeId": f.application, "kind": "file", "path": "c.txt", "file": object{"text": "later"}})

	blobs++

	_, second, _ := f.create(t, "", f.body(2))

	if first.ID == second.ID || first.Digest != second.Digest || first.Digest == "" {
		t.Fatalf("revision 2 produced %+v and %+v", first, second)
	}

	if found := f.count(t, "blobs"); found != blobs {
		t.Fatalf("an identical release stored %d more blobs", found-blobs)
	}

	_, later, _ := f.create(t, "", f.body(3))

	if later.Digest == first.Digest || later.FileCount != 3 {
		t.Fatalf("revision 3 produced %+v", later)
	}

	if status, _, body := f.create(t, "", f.body(4)); status != 404 {
		t.Fatalf("a missing revision returned %d: %s", status, body)
	}
}

func TestReleasePinsSecretVersions(t *testing.T) {
	f := newFixture(t)
	_, before, _ := f.create(t, "", f.body(2))

	controltest.Expect[any](t, f.root, 201, "POST", f.prefix+"/secrets/"+f.secret.String()+"/versions",
		object{"value": "second"})

	_, after, _ := f.create(t, "", f.body(2))

	if before.Digest == after.Digest {
		t.Fatal("releases with different secret versions share a digest")
	}

	for id, version := range map[uuid.UUID]int{before.ID: 1, after.ID: 2} {
		stored, err := releases.LoadManifest(t.Context(), f.control.Pool, f.workspace.ID, id)

		if err != nil {
			t.Fatal(err)
		}

		references := stored.References()

		if len(references) != 1 || references[0] != (release.Secret{ID: f.secret.String(), Version: version}) {
			t.Fatalf("the release references %+v, want version %d", references, version)
		}

		if _, digest, err := release.EncodeManifest(stored.Manifest); err != nil || digest != stored.Digest {
			t.Fatalf("the stored manifest has digest %s, not %s: %v", digest, stored.Digest, err)
		}
	}
}

func TestReleaseCreationIsIdempotent(t *testing.T) {
	f := newFixture(t)
	_, first, _ := f.create(t, "key", f.body(2))
	status, second, body := f.create(t, "key", f.body(2))

	if status != 201 || first.ID != second.ID || f.count(t, "releases") != 1 {
		t.Fatalf("a repeated request returned %d: %s", status, body)
	}

	if status, _, body := f.create(t, "key", f.body(1)); status != 409 && status != 422 {
		t.Fatalf("a reused key returned %d: %s", status, body)
	}
}

func TestInvalidConfigurationCannotBeReleased(t *testing.T) {
	f := newFixture(t)

	if _, err := f.control.Pool.Exec(t.Context(), "DELETE FROM entry_versions WHERE kind = 'variable'"); err != nil {
		t.Fatal(err)
	}

	if status, _, body := f.create(t, "", f.body(2)); status != 422 || f.count(t, "releases") != 0 {
		t.Fatalf("an invalid configuration returned %d: %s", status, body)
	}
}

func TestBlobsBelongToTheirRelease(t *testing.T) {
	f := newFixture(t)
	_, created, _ := f.create(t, "", f.body(2))
	_, earlier, _ := f.create(t, "", f.body(1))

	patched := release.HashContent([]byte(`{"a":2}`))

	for _, check := range []struct {
		workspace, release uuid.UUID
		digest             string
		owned              bool
	}{
		{f.workspace.ID, created.ID, patched, true},
		{f.workspace.ID, earlier.ID, patched, false},
		{uuid.New(), created.ID, patched, false},
		{f.workspace.ID, uuid.New(), patched, false},
	} {
		owned, err := releases.OwnsBlob(t.Context(), f.control.Pool, check.workspace, check.release, check.digest)

		if err != nil || owned != check.owned {
			t.Errorf("%+v: owned %v, %v", check, owned, err)
		}
	}

	if _, err := releases.LoadManifest(t.Context(), f.control.Pool, uuid.New(), created.ID); err == nil {
		t.Error("another workspace loaded the manifest")
	}

	response := f.root.Send(t, "GET", f.prefix+"/releases/"+created.ID.String()+"/content?path=b.json", nil)

	if string(response.Body) != `{"a":2}` {
		t.Fatalf("the patched file is %s", response.Body)
	}
}
