//go:build e2e

package e2e

import (
	"encoding/json"
	"net/http"
	"testing"
)

func (app *journey) process() string {
	return app.docker(
		"inspect", "--format", "{{.Id}} {{.State.Pid}} {{.State.StartedAt}} {{.RestartCount}}",
		app.container(app.instance),
	)
}

// TestLiveApplication changes files of a running application, and leaves a change of its definition to people.
func TestLiveApplication(t *testing.T) {
	parallel(t)

	stack := newStack(t, false)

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

	before := app.process()

	active := func() string {
		return app.must("", "target", "get", application, "--env", environment).text("activeReleaseId")
	}

	first := active()

	app.must("changed\n", "apply", application, "index.txt", "-f", "-")

	app.wait("the revision to be applied", func() (bool, error) {
		return active() != first, nil
	})

	second := active()

	app.settled(second)
	app.expect("changed\n")

	if after := app.process(); after != before || app.starts() != 1 {
		t.Fatalf("the process was %q and is %q after %d starts", before, after, app.starts())
	}

	// The most recent deployment says what it was and who asked for it.
	deployment := app.must("", "deployment", "list").list("items")[0]

	if deployment["live"] != true || deployment.object("author").text("name") != "Runtime Loop" {
		t.Errorf("the deployment is %v", deployment)
	}

	// This revision changes the same file and what the container runs, so neither part of it arrives.
	definition, err := json.Marshal(workload(1))

	if err != nil {
		t.Fatal(err)
	}

	app.must("", "draft", "create", "Slower")
	app.must(string(definition), "draft", "set", "workload", "Slower", application, "-f", "-")
	app.must("refused\n", "draft", "set", "file", "Slower", application, "index.txt", "-f", "-")
	app.must("", "draft", "publish", "Slower")

	app.wait("the revision to be refused", func() (bool, error) {
		live := app.must("", "target", "get", application, "--env", environment).object("live")

		return live.text("state") == "blocked" && live.text("code") == "restart_required", nil
	})

	app.expect("changed\n")

	if after := app.process(); after != before || active() != second {
		t.Fatalf("the process was %q and is %q, with release %s", before, after, active())
	}

	// A person deploys it, which restarts the application as always.
	if _, result := app.deploy("deploy", application); result.code != 0 {
		t.Fatalf("the ordinary deployment exited %d: %s", result.code, result.errors)
	}

	app.expect("refused\n")

	if app.process() == before {
		t.Error("the ordinary deployment did not replace the container")
	}

	app.search()
}
