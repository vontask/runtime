//go:build e2e

package e2e

import "testing"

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

	app.search()
}
