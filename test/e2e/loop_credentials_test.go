//go:build e2e

package e2e

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	adoptedValue = "e2e-adopted-database-value-3d81"
	mappedValue  = "e2e-mapped-gateway-value-60fe"
	rotatedValue = "e2e-rotated-database-value-b27c"

	// harmlessValue looks like a credential, and somebody says that it is none.
	harmlessValue = "e2e-public-session-value-4a19"
)

// TestLoopCredentials takes credentials that a running application received on its machine to secrets, one decision at a
// time. Only the value that somebody declared harmless may ever become visible.
func TestLoopCredentials(t *testing.T) {
	parallel(t)

	stack := newStack(t, false)

	stack.administer()

	app := &journey{stack: stack, workspace: "/workspaces/" + stack.must("", "workspace", "get").text("id")}

	app.configure()
	app.enrol()
	app.launch()
	app.guard()

	const original = "title: Storefront\nlimits:\n  players: 50\n"

	app.write(original + "database:\n  password: " + adoptedValue + "\ngateway:\n  password: " + mappedValue + "\n")

	first := app.credential("database", "password")
	reason := []string{"--reason", "Found on the machine"}

	decide := func(reference string, arguments ...string) []string {
		return append(append([]string{"loop", "credential", reference}, arguments...), reason...)
	}

	outdated := app.run("", decide(
		first[:len(first)-4]+"0000", "--key", "database > password", "--decision", "adopt",
	)...)

	if outdated.code == 0 || !strings.Contains(outdated.output, "content_changed") {
		t.Errorf("a decision about other content exited %d: %s", outdated.code, outdated.output)
	}

	app.must("", decide(
		first, "--key", "database > password", "--decision", "adopt", "--name", "database.password",
	)...)

	app.wait("the agent to deliver the credential", func() (bool, error) {
		return app.versions("database.password") == 1, nil
	})

	app.must("", decide(
		app.credential("gateway", "password"), "--key", "gateway > password", "--decision", "map", "--secret", "api-key",
		"--name", "gateway.password",
	)...)

	app.reach(original + "database:\n  password: " + adoptedValue + "\ngateway:\n  password: " + firstSecret + "\n")

	app.write(original + "database:\n  password: " + rotatedValue + "\ngateway:\n  password: " + firstSecret + "\n")

	app.must("", decide(
		app.credential("database", "password"), "--key", "database > password", "--decision", "rotate",
	)...)

	app.wait("the agent to deliver the new version", func() (bool, error) {
		return app.versions("database.password") == 2, nil
	})

	final := original + "database:\n  password: " + rotatedValue + "\ngateway:\n  password: " + firstSecret +
		"\nsession:\n  password: " + harmlessValue + "\n"

	app.write(final)

	app.must("", decide(
		app.credential("session", "password"), "--key", "session > password", "--decision", "except",
	)...)

	app.wait("the excepted value to be published", func() (bool, error) {
		changes := app.get(app.workspace + "/loop/changes?open=true").list("items")

		return len(changes) == 0, nil
	})

	app.reach(final)

	app.search(adoptedValue, mappedValue, rotatedValue)
}

// guard publishes live changes by themselves, except for credentials.
func (app *journey) guard() {
	app.t.Helper()

	scope := app.must("", "scope", "get", application).text("id")
	stage := app.get(app.workspace + "/environments").list("items")[0].text("id")

	status, result := app.call(http.MethodPost, app.workspace+"/policies", map[string]any{
		"kind": "loop", "scopeId": scope, "environmentId": stage,
		"settings": map[string]any{
			"mandatory": false, "approvals": 0, "separateAuthors": false, "separatePublisher": false,
			"loop": map[string]any{"mode": "direct", "credentials": "protect"},
		},
	})

	if status != http.StatusCreated {
		app.t.Fatalf("the policy returned %d: %v", status, result)
	}
}

// write replaces the live settings as a person on the machine would.
func (app *journey) write(content string) {
	app.t.Helper()

	if err := os.WriteFile(filepath.Join(app.directory, "settings.yaml"), []byte(content), 0o600); err != nil {
		app.t.Fatal(err)
	}
}

// credential waits until a credential can be decided, and returns its change and digest as the client takes them.
func (app *journey) credential(key ...string) string {
	app.t.Helper()

	var reference string

	app.wait("the agent to report the credential", func() (bool, error) {
		for _, change := range app.get(app.workspace + "/loop/changes?open=true").list("items") {
			list := app.get(app.workspace + "/loop/changes/" + change.text("id") + "/credentials")

			for _, item := range list.list("items") {
				found, _ := item["key"].([]any)
				latest := item.object("latest").text("state")

				if len(found) == len(key) && found[0] == key[0] && found[1] == key[1] && latest != "waiting" {
					reference = change.text("id") + "@" + list.text("digest")

					return true, nil
				}
			}
		}

		return false, nil
	})

	return reference
}

// versions returns the latest version of a secret, or zero while there is none.
func (app *journey) versions(name string) int {
	app.t.Helper()

	for _, secret := range app.get(app.workspace + "/secrets").list("items") {
		if secret.text("name") == name {
			return secret.number("latestVersion")
		}
	}

	return 0
}

// reach deploys the configuration and compares the live file with what its references should have become.
func (app *journey) reach(content string) {
	app.t.Helper()

	if _, result := app.deploy("deploy", application); result.code != 0 {
		app.t.Fatalf("the deployment exited %d: %s", result.code, result.errors)
	}

	// The values are secret, so a failure must not print them.
	if app.fetch("settings.yaml") != content {
		app.t.Fatal("the deployed file does not hold the expected values")
	}
}
