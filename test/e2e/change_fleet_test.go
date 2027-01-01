//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
)

// recorder answers change hooks and notes which instance called which rule.
type recorder struct {
	mutex sync.Mutex

	url     string
	calls   []string
	refused string
}

func newRecorder(t *testing.T) *recorder {
	recorder := &recorder{}
	server := httptest.NewServer(recorder)

	t.Cleanup(server.Close)

	recorder.url = server.URL

	return recorder
}

func (recorder *recorder) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	recorder.mutex.Lock()
	defer recorder.mutex.Unlock()

	instance := request.Header.Get("Runtime-Instance-Id")

	if instance == recorder.refused {
		writer.WriteHeader(http.StatusInternalServerError)

		return
	}

	recorder.calls = append(recorder.calls, request.URL.Path+" "+instance)
}

// take returns the calls since the last time, in a stable order.
func (recorder *recorder) take() []string {
	recorder.mutex.Lock()
	defer recorder.mutex.Unlock()

	taken := recorder.calls
	recorder.calls = nil

	slices.Sort(taken)

	return taken
}

func (recorder *recorder) refuse(instance string) {
	recorder.mutex.Lock()
	defer recorder.mutex.Unlock()

	recorder.refused = instance
}

// calls is what the recorder holds after each of these instances ran the rule once.
func calls(rule string, instances ...string) []string {
	var expected []string

	for _, instance := range instances {
		expected = append(expected, "/"+rule+" "+instance)
	}

	slices.Sort(expected)

	return expected
}

// TestChangeHooksAcrossAgents changes a file of an application whose instances run on two agents.
func TestChangeHooksAcrossAgents(t *testing.T) {
	stack := newStack(t, false)
	hooks := newRecorder(t)

	stack.administer()
	delete(stack.journals, "agent")

	app := &journey{stack: stack, workspace: "/workspaces/" + stack.must("", "workspace", "get").text("id")}

	app.configure()

	recorded := stack.journals["client"]
	stack.journals["client"] = &journal{}
	tokens := []string{
		app.must("", "enrolment", "create", "--name", "agent-1").text("token"),
		app.must("", "enrolment", "create", "--name", "agent-2").text("token"),
	}
	stack.journals["client"] = recorded

	// The machines share one Docker host here, so they must not offer the same ports.
	for index, token := range tokens {
		first := 21000 + index*1000

		stack.attach(fmt.Sprintf("agent-%d", index+1), token, "RUNTIME_HOOK_DESTINATIONS=127.0.0.1/32",
			fmt.Sprintf("RUNTIME_PORT_RANGE=%d-%d", first, first+999))
	}

	app.wait("every agent to report", func() (bool, error) {
		online := 0

		for _, agent := range app.get(app.workspace + "/agents").list("items") {
			if agent.text("state") == "online" && len(agent.list("providers")) == 2 {
				online++
			}
		}

		return online == len(tokens), nil
	})

	rule := func(name, pattern string) map[string]any {
		return map[string]any{
			"kind": "http", "method": "POST", "url": hooks.url + "/" + name, "paths": []string{pattern},
		}
	}

	index := rule("index", "index.txt")
	hooked := workload(0)
	hooked["hooks"] = map[string]any{"changes": map[string]any{
		"mode":  "automatic",
		"rules": map[string]any{"index": index, "other": rule("other", "other/**")},
	}}

	app.declare("Reloadable", hooked, "first\n")
	app.must("", "target", "set", application, "--env", environment, "--provider", "docker", "--replicas", "3",
		"--label", "region=au")

	if _, result := app.deploy("deploy", application); result.code != 0 {
		t.Fatalf("the first deployment exited %d: %s", result.code, result.errors)
	}

	var instances []string

	machines := map[string]bool{}

	for _, instance := range app.must("", "instance", "list", "--app", application, "--env", environment).list("items") {
		instances = append(instances, instance.text("id"))
		machines[instance.text("agentId")] = true
	}

	if len(instances) != 3 || len(machines) != 2 {
		t.Fatalf("%d instances are on %d agents", len(instances), len(machines))
	}

	if found := hooks.take(); len(found) != 0 {
		t.Fatalf("starting ran change hooks: %q", found)
	}

	app.declare("Changed", nil, "changed\n")

	if _, result := app.deploy("deploy", application, "--live"); result.code != 0 {
		t.Fatalf("the live deployment exited %d: %s", result.code, result.errors)
	}

	if found := hooks.take(); !slices.Equal(found, calls("index", instances...)) {
		t.Fatalf("the change ran %q", found)
	}

	app.holds(instances, "changed\n")
	app.sweep(hooks, instances)

	index["onFailure"] = "rollback"
	app.declare("Refused", hooked, "refused\n")
	hooks.refuse(instances[1])

	deployment, result := app.deploy("deploy", application, "--live")

	if result.code != 7 || deployment.text("state") != "failed" {
		t.Fatalf("the deployment is %q and exited %d: %s", deployment.text("state"), result.code, result.errors)
	}

	app.holds(instances[1:2], "deferred\n")

	if found := hooks.take(); slices.Contains(found, "/index "+instances[1]) {
		t.Errorf("a refused hook was recorded: %q", found)
	}
}

// declare publishes the content of the page, and the workload if one is given.
func (app *journey) declare(title string, definition map[string]any, content string) {
	app.t.Helper()

	app.must("", "draft", "create", title)
	app.must(content, "draft", "set", "file", title, application, "index.txt", "-f", "-")

	if definition != nil {
		encoded, err := json.Marshal(definition)

		if err != nil {
			app.t.Fatal(err)
		}

		app.must(string(encoded), "draft", "set", "workload", title, application, "-f", "-")
	}

	app.must("", "draft", "publish", title)
}

// holds fails unless the running containers of these instances have this page.
func (app *journey) holds(instances []string, content string) {
	app.t.Helper()

	for _, instance := range instances {
		found := app.docker("exec", app.container(instance), "cat", "/data/index.txt")

		if found != strings.TrimSpace(content) {
			app.t.Errorf("instance %s holds %q, want %q", instance, found, content)
		}
	}
}

// sweep defers a change and runs it over all instances at once: one is held, one fails, and one succeeds.
func (app *journey) sweep(hooks *recorder, instances []string) {
	t := app.t

	t.Helper()

	app.declare("Deferred", nil, "deferred\n")

	if _, result := app.deploy("deploy", application, "--live", "--change-hooks", "deferred"); result.code != 0 {
		t.Fatalf("the deferred deployment exited %d: %s", result.code, result.errors)
	}

	app.wait("every instance to report the pending hook", func() (bool, error) {
		for _, instance := range instances {
			observed := app.must("", "instance", "get", instance).object("observed")

			if len(observed.list("pendingHooks")) != 1 {
				return false, nil
			}
		}

		return true, nil
	})

	if found := hooks.take(); len(found) != 0 {
		t.Fatalf("deferred hooks ran: %q", found)
	}

	hold := app.must("", "hold", "apply", "--instance", instances[0], "--reason", "investigation").text("id")
	hooks.refuse(instances[1])

	arguments := []string{"bulk", "run-hooks", "--yes", "--wait", "-o", "json"}

	for _, instance := range instances {
		arguments = append(arguments, "--instance", instance)
	}

	result := app.run("", arguments...)

	if result.code != 7 {
		t.Fatalf("the bulk operation exited %d: %s", result.code, result.errors)
	}

	swept := decode(t, []byte(result.output))
	counts := swept.object("counts")

	if counts.number("succeeded") != 1 || counts.number("failed") != 1 || counts.number("skipped") != 1 {
		t.Errorf("the counts are %v", counts)
	}

	if found := hooks.take(); !slices.Equal(found, calls("index", instances[2])) {
		t.Errorf("the sweep ran %q", found)
	}

	hooks.refuse("")
	app.must("", "hold", "release", hold)
	app.must("", "bulk", "retry", swept.text("id"))

	app.wait("the failed instance to run its hook", func() (bool, error) {
		found := app.must("", "instance", "get", instances[1]).object("observed")

		return len(found.list("pendingHooks")) == 0, nil
	})

	if found := hooks.take(); !slices.Equal(found, calls("index", instances[1])) {
		t.Errorf("the repetition ran %q", found)
	}
}
