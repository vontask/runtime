//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"testing"
)

// TestDashboard drives the built dashboard in a browser, and checks its effects outside the browser.
func TestDashboard(t *testing.T) {
	stack := newStack(t, true)

	stack.web("playwright", "test", "--config", "playwright.live.config.ts", "first-run")

	stack.must(password+"\n", "login", "--email", email, "--workspace", "tidewater")

	stack.token = stack.issue("automation", "admin")

	app := &journey{stack: stack, workspace: "/workspaces/" + stack.must("", "workspace", "get").text("id")}

	app.configure()
	app.enrol()
	app.launch()

	before := app.starts()

	stack.web("playwright", "test", "--config", "playwright.live.config.ts", "release-change")

	app.expect("changed in the browser\nkey=" + firstSecret + "\n")

	if count := app.starts(); count != before+1 {
		t.Errorf("one deployment started the application %d times", count-before)
	}

	stack.web("playwright", "test", "--config", "playwright.live.config.ts", "sessions")
	app.edited()

	stack.web("playwright", "test", "--config", "playwright.live.config.ts", "operations")
	stack.web("playwright", "test", "--config", "playwright.live.config.ts", "templates")
	stack.web("playwright", "test", "--config", "playwright.live.config.ts", "revocation")
	app.survived()

	app.search()
}

// edited checks on the machine what the browser wrote to the live directory.
func (app *journey) edited() {
	app.t.Helper()

	const want = "Berth 4 is free. Ask the pilot."

	content, err := os.ReadFile(filepath.Join(app.directory, "notes.txt"))
	if err != nil {
		app.t.Fatal(err)
	}

	if string(content) != want {
		app.t.Errorf("notes.txt holds %q, want %q", content, want)
	}
}

// survived checks outside the browser that revoking the agent left the application running.
func (app *journey) survived() {
	app.t.Helper()

	instances := app.must("", "instance", "list", "--app", application, "--env", environment).list("items")

	if len(instances) != 1 {
		app.t.Fatalf("there are %d instances, want 1", len(instances))
	}

	running := app.docker("inspect", "--format", "{{.State.Running}}", app.container(instances[0].text("id")))

	if running != "true" {
		app.t.Errorf("the container of a revoked agent is running: %s", running)
	}
}
