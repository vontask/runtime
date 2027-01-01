//go:build e2e

package e2e

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
)

// TestChangeHooks applies a file to a running application and expects only the hook that covers it to run.
func TestChangeHooks(t *testing.T) {
	parallel(t)

	stack := newStack(t, false)

	var mutex sync.Mutex

	var received []string

	// refusing makes every hook fail.
	var refusing bool

	listener := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		mutex.Lock()
		defer mutex.Unlock()

		if refusing {
			writer.WriteHeader(http.StatusInternalServerError)

			return
		}

		received = append(received, request.URL.Path)
	}))
	t.Cleanup(listener.Close)

	taken := func() []string {
		mutex.Lock()
		defer mutex.Unlock()

		return slices.Clone(received)
	}

	stack.extra = []string{"RUNTIME_HOOK_DESTINATIONS=127.0.0.1/32"}
	stack.administer()

	app := &journey{stack: stack, workspace: "/workspaces/" + stack.must("", "workspace", "get").text("id")}

	app.configure()
	app.enrol()
	app.launch()

	status, answer := app.call(http.MethodPost, app.workspace+"/policies", map[string]any{
		"kind": "loop", "scopeId": app.must("", "workspace", "get").text("rootScopeId"),
		"settings": map[string]any{
			"mandatory": false, "approvals": 0, "separateAuthors": false, "separatePublisher": false,
			"loop": map[string]any{"apply": "live"},
		},
	})

	if status != http.StatusCreated {
		t.Fatalf("creating the policy returned %d: %v", status, answer)
	}

	policy := app.workspace + "/policies/" + answer.text("id")

	rule := func(name, pattern string) map[string]any {
		return map[string]any{
			"kind": "http", "method": "POST", "url": listener.URL + "/" + name, "paths": []string{pattern},
		}
	}

	hooked := workload(0)
	hooked["hooks"] = map[string]any{"changes": map[string]any{
		"mode":  "automatic",
		"rules": map[string]any{"index": rule("index", "index.txt"), "other": rule("other", "other/**")},
	}}

	definition, err := json.Marshal(hooked)

	if err != nil {
		t.Fatal(err)
	}

	before := app.process()

	app.must("", "draft", "create", "Reloadable")
	app.must(string(definition), "draft", "set", "workload", "Reloadable", application, "-f", "-")
	app.must("changed\n", "draft", "set", "file", "Reloadable", application, "index.txt", "-f", "-")
	app.must("", "draft", "publish", "Reloadable")

	app.wait("the matching hook to run", func() (bool, error) {
		return len(taken()) > 0, nil
	})

	app.expect("changed\n")

	app.wait("the deployment to end", func() (bool, error) {
		return app.must("", "deployment", "list").list("items")[0].text("state") == "succeeded", nil
	})

	if found := taken(); !slices.Equal(found, []string{"/index"}) {
		t.Fatalf("the hooks received %q", found)
	}

	if after := app.process(); after != before || app.starts() != 1 {
		t.Fatalf("the process was %q and is %q after %d starts", before, after, app.starts())
	}

	app.must("", "instance", "run-hooks", app.instance, "--hook", "other")

	app.wait("the named hook to run", func() (bool, error) {
		return slices.Equal(taken(), []string{"/index", "/other"}), nil
	})

	// Without the policy a publication deploys nothing, so the following deployments choose their own mode.
	if status, answer := app.call(http.MethodDelete, policy, nil); status >= http.StatusBadRequest {
		t.Fatalf("deleting the policy returned %d: %v", status, answer)
	}

	app.postpone(taken)

	mutex.Lock()
	refusing = true
	mutex.Unlock()

	app.undo(hooked)

	if after := app.process(); after != before || app.starts() != 1 {
		t.Fatalf("the process was %q and is %q after %d starts", before, after, app.starts())
	}
}

// pending names the change hooks that wait on the instance.
func (app *journey) pending() []string {
	app.t.Helper()

	var names []string

	for _, item := range app.must("", "instance", "get", app.instance).object("observed").list("pendingHooks") {
		names = append(names, item.text("name"))
	}

	return names
}

// postpone deploys a file with its hook deferred, and then runs what waits through a bulk operation.
func (app *journey) postpone(taken func() []string) {
	t := app.t

	t.Helper()

	app.must("", "draft", "create", "Deferred")
	app.must("deferred\n", "draft", "set", "file", "Deferred", application, "index.txt", "-f", "-")
	app.must("", "draft", "publish", "Deferred")

	deployment, result := app.deploy("deploy", application, "--live", "--change-hooks", "deferred")

	if result.code != 0 || deployment.text("state") != "succeeded" {
		t.Fatalf("the deployment exited %d: %s", result.code, result.errors)
	}

	app.expect("deferred\n")

	app.wait("the hook to be reported as pending", func() (bool, error) {
		return slices.Equal(app.pending(), []string{"index"}), nil
	})

	if found := taken(); !slices.Equal(found, []string{"/index", "/other"}) {
		t.Fatalf("a deferred hook ran: %q", found)
	}

	app.must("", "bulk", "run-hooks", "--instance", app.instance, "--yes", "--wait")

	if found := taken(); !slices.Equal(found, []string{"/index", "/other", "/index"}) {
		t.Fatalf("the hooks received %q", found)
	}

	app.wait("no hook to be pending", func() (bool, error) { return len(app.pending()) == 0, nil })
}

// undo deploys a file whose hook fails and expects the agent to put the previous one back.
func (app *journey) undo(hooked map[string]any) {
	t := app.t

	t.Helper()

	changes := hooked["hooks"].(map[string]any)["changes"].(map[string]any)
	changes["rules"].(map[string]any)["index"].(map[string]any)["onFailure"] = "rollback"

	definition, err := json.Marshal(hooked)

	if err != nil {
		t.Fatal(err)
	}

	app.must("", "draft", "create", "Refused")
	app.must(string(definition), "draft", "set", "workload", "Refused", application, "-f", "-")
	app.must("refused\n", "draft", "set", "file", "Refused", application, "index.txt", "-f", "-")
	app.must("", "draft", "publish", "Refused")

	deployment, result := app.deploy("deploy", application, "--live")

	if result.code != 7 || deployment.text("state") != "failed" {
		t.Fatalf("the deployment is %q and exited %d: %s", deployment.text("state"), result.code, result.errors)
	}

	app.expect("deferred\n")
}
