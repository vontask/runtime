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

// TestChangeHooksDashboard chooses in a browser how hooks run, and follows them against a real server and agent.
func TestChangeHooksDashboard(t *testing.T) {
	parallel(t)

	stack := newStack(t, true)

	var mutex sync.Mutex

	var received []string

	listener := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		mutex.Lock()
		defer mutex.Unlock()

		received = append(received, request.URL.Path)

		if request.URL.Path == "/notes" {
			writer.WriteHeader(http.StatusInternalServerError)
		}
	}))
	t.Cleanup(listener.Close)

	stack.extra = []string{"RUNTIME_HOOK_DESTINATIONS=127.0.0.1/32"}
	stack.administer()

	app := &journey{stack: stack, workspace: "/workspaces/" + stack.must("", "workspace", "get").text("id")}

	app.configure()
	app.enrol()
	app.launch()

	hooked := workload(0)
	rules := map[string]any{}

	for _, name := range []string{"index", "notes"} {
		rules[name] = map[string]any{
			"kind": "http", "method": "POST", "url": listener.URL + "/" + name, "paths": []string{name + ".txt"},
		}
	}

	hooked["hooks"] = map[string]any{"changes": map[string]any{"mode": "automatic", "rules": rules}}

	definition, err := json.Marshal(hooked)

	if err != nil {
		t.Fatal(err)
	}

	app.must("", "draft", "create", "Reloadable")
	app.must(string(definition), "draft", "set", "workload", "Reloadable", application, "-f", "-")
	app.must("one\n", "draft", "set", "file", "Reloadable", application, "notes.txt", "-f", "-")
	app.must("", "draft", "publish", "Reloadable")

	if _, result := app.deploy("deploy", application); result.code != 0 {
		t.Fatalf("the deployment exited %d: %s", result.code, result.errors)
	}

	app.must("", "draft", "create", "Changed")

	for _, path := range []string{"index.txt", "notes.txt"} {
		app.must("changed\n", "draft", "set", "file", "Changed", application, path, "-f", "-")
	}

	app.must("", "draft", "publish", "Changed")

	mutex.Lock()
	received = nil
	mutex.Unlock()

	stack.web("playwright", "test", "--config", "playwright.live.config.ts", "hooks.spec")
	app.expect("changed\n")

	mutex.Lock()
	defer mutex.Unlock()

	slices.Sort(received)

	if !slices.Equal(slices.Compact(received), []string{"/index", "/notes"}) {
		t.Errorf("the hooks received %q", received)
	}
}
