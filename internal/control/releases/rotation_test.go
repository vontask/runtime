package releases_test

import (
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

func (f *fixture) path(suffix string) string {
	return f.prefix + "/secrets/" + f.secret.String() + suffix
}

func (f *fixture) renew(t *testing.T, value string) {
	t.Helper()

	controltest.Expect[any](t, f.root, 201, "POST", f.path("/versions"), object{"value": value})
}

func (f *fixture) usage(t *testing.T) generated.SecretUsage {
	t.Helper()

	page := controltest.Expect[generated.SecretUsagePage](t, f.root, 200, "GET", f.path("/usage"), nil)

	if len(page.Items) != 1 {
		t.Fatalf("got %+v", page)
	}

	return page.Items[0]
}

func (f *fixture) release(t *testing.T, caller *controltest.Caller) []generated.SecretRelease {
	t.Helper()

	return controltest.Expect[generated.SecretReleasePage](t, caller, 200, "POST", f.path("/releases"), nil).Items
}

// deploy marks a release as the running one, as a finished rollout does.
func (f *fixture) deploy(t *testing.T, release uuid.UUID) {
	t.Helper()

	_, err := f.control.Pool.Exec(t.Context(), `
		INSERT INTO targets (id, workspace_id, application_id, environment_id, replicas, provider, active_release_id)
		VALUES (gen_random_uuid(), $1, $2, $3, 1, 'docker', $4)`, f.workspace.ID, f.application, f.environment, release)

	if err != nil {
		t.Fatal(err)
	}
}

func TestRotationReleasesAffectedApplications(t *testing.T) {
	f := newFixture(t)
	_, first, _ := f.create(t, "", f.body(2))

	f.deploy(t, first.ID)

	if used := f.usage(t); used.State != "current" || used.Version != 1 || !used.Deployed || used.ReleaseID != first.ID {
		t.Fatalf("got %+v", used)
	}

	// Something else was published since. The release for the secret must not carry it along.
	f.publish(t, object{"scopeId": f.application, "kind": "file", "path": "c.txt", "file": object{"text": "later"}})
	f.renew(t, "second-value")

	if used := f.usage(t); used.State != "outdated" || used.PendingReleaseID != nil {
		t.Fatalf("got %+v", used)
	}

	var group sync.WaitGroup

	results := make([][]generated.SecretRelease, 4)

	for index := range results {
		group.Go(func() {
			results[index] = f.release(t, f.root)
		})
	}

	group.Wait()

	var created []generated.SecretRelease

	for _, result := range results {
		created = append(created, result...)
	}

	if len(created) != 1 || created[0].Release == nil || created[0].Release.Revision != 2 {
		t.Fatalf("got %+v", created)
	}

	if used := f.usage(t); used.State != "released" || *used.PendingReleaseID != created[0].Release.ID {
		t.Fatalf("got %+v", used)
	}

	if f.count(t, "deployments") != 0 || f.count(t, "operations") != 0 || f.count(t, "releases") != 2 {
		t.Error("the rotation did more than create one release")
	}

	if again := f.release(t, f.root); len(again) != 0 {
		t.Errorf("got %+v", again)
	}

	if _, err := f.control.Pool.Exec(t.Context(), "UPDATE targets SET active_release_id = $1", created[0].Release.ID); err != nil {
		t.Fatal(err)
	}

	if used := f.usage(t); used.State != "current" || used.Version != 2 {
		t.Errorf("got %+v", used)
	}
}

func TestRotationReportsWhatItCannotRelease(t *testing.T) {
	f := newFixture(t)

	f.publish(t, object{"scopeId": f.application, "kind": "variable", "path": "token",
		"variable": object{"secret": object{"id": f.secret, "version": 1}}})
	f.create(t, "", f.body(3))
	f.renew(t, "second-value")

	if used := f.usage(t); used.State != "pinned" || used.Deployed {
		t.Fatalf("got %+v", used)
	}

	if got := f.release(t, f.root); len(got) != 1 || got[0].Release != nil || got[0].Code == nil || *got[0].Code != "version_pinned" {
		t.Fatalf("got %+v", got)
	}

	if f.count(t, "releases") != 1 {
		t.Error("a pinned application was released")
	}
}

func TestRotationNeedsPermissions(t *testing.T) {
	f := newFixture(t)

	f.create(t, "", f.body(2))
	f.renew(t, "second-value")

	enter := func(name string) *controltest.Caller {
		member := controltest.Expect[generated.Member](t, f.root, 201, "POST", f.prefix+"/members",
			object{"email": name + "@example.com", "name": name, "password": controltest.Password})

		if name != "stranger" {
			controltest.Expect[any](t, f.root, 201, "POST", f.prefix+"/grants", object{
				"subjectId": member.UserID, "subjectKind": "user", "role": name, "scopeId": f.workspace.RootScopeID,
			})
		}

		return f.control.Enter(t, name+"@example.com")
	}

	stranger, viewer, developer := enter("stranger"), enter("viewer"), enter("developer")

	controltest.Refuse(t, stranger, "not_found", "GET", f.path("/usage"), nil)
	controltest.Refuse(t, stranger, "not_found", "POST", f.path("/releases"), nil)
	controltest.Expect[any](t, viewer, 200, "GET", f.path("/usage"), nil)

	if got := f.release(t, viewer); len(got) != 1 || got[0].Release != nil || got[0].Code == nil || *got[0].Code != "forbidden" {
		t.Errorf("a viewer got %+v", got)
	}

	if got := f.release(t, developer); len(got) != 1 || got[0].Release == nil {
		t.Errorf("a developer got %+v", got)
	}
}

// Releases and rotations of an old revision keep the home that the application had at it.
func TestReleasesKeepTheTreeOfTheirRevision(t *testing.T) {
	f := newFixture(t)
	group := controltest.Expect[generated.Scope](t, f.root, 201, "POST", f.prefix+"/scopes",
		object{"parentId": f.workspace.RootScopeID, "kind": "group", "slug": "group", "name": "Group"}).ID

	f.publish(t, object{"scopeId": group, "kind": "file", "path": "group.txt", "file": object{"text": "group"}})

	_, first, _ := f.create(t, "", f.body(3))

	f.deploy(t, first.ID)

	path := f.prefix + "/scopes/" + f.application.String()

	controltest.Expect[any](t, f.root, 200, "PATCH", path, object{"parentId": group})
	controltest.Expect[any](t, f.root, 200, "PATCH", path, object{"slug": "renamed", "name": "Renamed"})

	if _, second, _ := f.create(t, "", f.body(3)); second.Digest != first.Digest {
		t.Errorf("revision 3 released %s before the move and %s after it", first.Digest, second.Digest)
	}

	_, moved, _ := f.create(t, "", f.body(4))

	if moved.Digest == first.Digest || moved.FileCount != first.FileCount+1 {
		t.Errorf("the move released %+v", moved)
	}

	// No slug reaches a release, so renaming everything above and including the application alters nothing.
	controltest.Expect[any](t, f.root, 200, "PATCH", path, object{"slug": "again"})
	controltest.Expect[any](t, f.root, 200, "PATCH", f.prefix+"/scopes/"+group.String(), object{"slug": "other"})

	if _, renamed, _ := f.create(t, "", f.body(4)); renamed.Digest != moved.Digest {
		t.Errorf("a rename changed the release from %s to %s", moved.Digest, renamed.Digest)
	}

	f.renew(t, "second-value")

	rotated := f.release(t, f.root)

	if len(rotated) != 1 || rotated[0].Release == nil || rotated[0].Release.Revision != 3 ||
		rotated[0].Release.FileCount != first.FileCount {
		t.Errorf("rotated %+v", rotated)
	}
}
