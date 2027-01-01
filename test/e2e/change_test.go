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
	stack := newStack(t, false)

	var mutex sync.Mutex

	var received []string

	listener := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		mutex.Lock()
		defer mutex.Unlock()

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
}
