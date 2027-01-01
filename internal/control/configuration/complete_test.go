package configuration_test

import (
	"testing"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

func TestAnApplicationWithATargetNeedsAnImage(t *testing.T) {
	f := newFixture(t)
	command := object{"command": []string{"serve"}}

	// Without a target no provider is known, so nothing can be decided yet.
	f.publish(t, f.root, object{"scopeId": f.far, "kind": "workload", "path": "workload", "workload": command})

	for application, provider := range map[string]string{f.app.String(): "docker", f.other.String(): "files"} {
		path := f.prefix + "/applications/" + application + "/targets/" + f.preview.String()

		controltest.Expect[any](t, f.root, 200, put, path, object{"replicas": 1, "provider": provider})
	}

	draft := f.draft(t, f.root,
		object{"scopeId": f.app, "kind": "workload", "path": "workload", "workload": command},
		object{"scopeId": f.other, "kind": "workload", "path": "workload", "workload": command},
	)
	violations := read[generated.Preview](t, f.root, draft+"/preview").Violations

	if len(violations) != 1 || violations[0].Code != "workload_incomplete" || *violations[0].ApplicationID != f.app ||
		!violations[0].Introduced {
		t.Fatalf("violations %+v", violations)
	}

	refuse(t, f.root, "workload_incomplete", post, draft+"/publish", object{})

	f.publish(t, f.root, object{"scopeId": f.other, "kind": "workload", "path": "workload", "workload": command})
	built := controltest.Expect[generated.Release](t, f.root, 201, post, f.prefix+"/releases",
		object{"applicationId": f.app, "environmentId": f.preview})

	refuse(t, f.root, "workload_incomplete", post, f.prefix+"/deployments", object{"releaseId": built.ID})

	// An application that already had no image does not block a publication that leaves it so.
	f.publish(t, f.root, file(f.base, "motd.txt", "welcome"))

	image := object{"image": "example/app:1"}

	f.publish(t, f.root, object{"scopeId": f.base, "kind": "workload", "path": "workload", "workload": image})

	refuse(t, f.root, "workload_incomplete", post,
		f.draft(t, f.root, object{"scopeId": f.base, "kind": "workload", "path": "workload", "workload": object{"stopSeconds": 30}})+"/publish",
		object{})
}
