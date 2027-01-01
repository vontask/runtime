//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"testing"
)

// TestLoopDashboard writes a policy in the browser, edits a live file, which the agent reports, and decides about the
// change in the browser.
func TestLoopDashboard(t *testing.T) {
	parallel(t)

	stack := newStack(t, true)

	stack.web("playwright", "test", "--config", "playwright.live.config.ts", "first-run")

	stack.must(password+"\n", "login", "--email", email, "--workspace", "tidewater")

	stack.token = stack.issue("automation", "admin")

	app := &journey{stack: stack, workspace: "/workspaces/" + stack.must("", "workspace", "get").text("id")}

	app.configure()
	app.enrol()
	app.launch()

	stack.web("playwright", "test", "--config", "playwright.live.config.ts", "loop-policy")

	app.edit("settings.yaml", "title: Harbour\nlimits:\n  players: 20\n")

	stack.web("playwright", "test", "--config", "playwright.live.config.ts", "loop-decision")

	changes := app.get(app.workspace + "/loop/changes?state=published").list("items")

	if len(changes) != 1 || changes[0].text("path") != "settings.yaml" {
		t.Fatalf("the published changes are %v", changes)
	}

	app.search()
}

// edit writes a live file as a person on the machine would, and waits until the agent has reported the change.
func (app *journey) edit(path, content string) {
	app.t.Helper()

	if err := os.WriteFile(filepath.Join(app.directory, path), []byte(content), 0o600); err != nil {
		app.t.Fatal(err)
	}

	app.wait("the agent to report the edit", func() (bool, error) {
		changes := app.get(app.workspace + "/loop/changes").list("items")

		return len(changes) == 1 && changes[0].text("path") == path, nil
	})
}
