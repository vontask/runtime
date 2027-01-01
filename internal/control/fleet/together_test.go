package fleet_test

import (
	"net/http"
	"testing"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

func TestReleaseAndDeploymentAreCreatedTogether(t *testing.T) {
	control := controltest.Start(t)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")
	application := controltest.Expect[generated.Scope](t, root, 201, http.MethodPost, prefix+"/scopes",
		object{"parentId": workspace.RootScopeID, "kind": "application", "slug": "app", "name": "App"})
	environment := controltest.Expect[generated.Environment](t, root, 201, http.MethodPost, prefix+"/environments",
		object{"slug": "live", "name": "Live"})
	draft := controltest.Expect[generated.Draft](t, root, 201, http.MethodPost, prefix+"/drafts", object{"title": "Draft"})
	path := prefix + "/drafts/" + draft.ID.String()

	controltest.Expect[any](t, root, 200, http.MethodPut, path+"/changes",
		object{"scopeId": application.ID, "kind": "file", "path": "a.txt", "file": object{"text": "one"}})
	controltest.Expect[any](t, root, 201, http.MethodPost, path+"/publish", object{})

	body := object{"applicationId": application.ID, "environmentId": environment.ID}
	releases := func() []generated.Release {
		return controltest.Expect[generated.ReleasePage](t, root, 200, http.MethodGet, prefix+"/releases", nil).Items
	}
	keyed := func(key string) {
		root.Header = http.Header{"Idempotency-Key": {key}}
	}

	keyed("first")
	controltest.Refuse(t, root, "target_missing", http.MethodPost, prefix+"/release-deployments", body)

	if found := releases(); len(found) != 0 {
		t.Fatalf("a refused deployment left %d releases", len(found))
	}

	controltest.Expect[generated.Target](t, root, 200, http.MethodPut,
		prefix+"/applications/"+application.ID.String()+"/targets/"+environment.ID.String(),
		object{"replicas": 0, "provider": "files"})

	created := controltest.Expect[generated.ReleaseDeployment](t, root, 201, http.MethodPost,
		prefix+"/release-deployments", body)
	repeated := controltest.Expect[generated.ReleaseDeployment](t, root, 201, http.MethodPost,
		prefix+"/release-deployments", body)

	if repeated.Release.ID != created.Release.ID || repeated.Deployment.ID != created.Deployment.ID {
		t.Fatalf("a repeated key created %+v after %+v", repeated, created)
	}

	// An older client created the release on its own, with the suffix.
	keyed("second-release")

	alone := controltest.Expect[generated.Release](t, root, 201, http.MethodPost, prefix+"/releases", body)

	keyed("second")

	joined := controltest.Expect[generated.ReleaseDeployment](t, root, 201, http.MethodPost,
		prefix+"/release-deployments", body)

	if joined.Release.ID != alone.ID || len(releases()) != 2 {
		t.Fatalf("release %s was not reused: %s among %d", alone.ID, joined.Release.ID, len(releases()))
	}
}
