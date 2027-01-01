//go:build e2e

package e2e

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const live = "playwright.live.config.ts"

// TestGovernance takes a running application from a workspace without policies to one where a second person decides.
func TestGovernance(t *testing.T) {
	parallel(t)

	stack := newStack(t, true)

	stack.administer()

	app := &journey{stack: stack, workspace: "/workspaces/" + stack.must("", "workspace", "get").text("id")}

	// Without a policy, both publish and deploy in one step.
	app.configure()
	app.enrol()
	app.launch()

	before := app.starts()

	stack.web("playwright", "test", "--config", live, "management")

	app.wait("the restart from the browser", func() (bool, error) { return app.starts() == before+1, nil })
	app.managed()

	greeting := app.contest()

	app.withhold()

	checkpoint := app.record("checkpoint.json", "audit", "checkpoint", "-o", "json")
	before = app.starts()

	stack.web("playwright", "test", "--config", live, "governance")

	if state := app.must("", "proposal", "get", greeting).text("state"); state != "cancelled" {
		t.Errorf("the outdated proposal is %q", state)
	}

	// The override published another greeting, which nobody deployed.
	app.expect("approved in the browser, ashore\nkey=" + firstSecret + "\n")

	if count := app.starts(); count != before+1 {
		t.Errorf("one approved deployment started the application %d times", count-before)
	}

	app.attest(checkpoint)
	stack.web("playwright", "test", "--config", live, "administration")
	app.search()
}

// reviewer runs a task as the second person, who has a session of their own.
func (stack *stack) reviewer(task func()) {
	stack.client = "reviewer.json"

	defer func() { stack.client = "client.json" }()

	task()
}

// managed checks outside the browser what the management pages did.
func (app *journey) managed() {
	t := app.t

	t.Helper()

	environments := app.must("", "environment", "list").list("items")

	if !slices.ContainsFunc(environments, func(environment document) bool {
		return environment.text("name") == "Dry dock" && environment.text("slug") == "spare-berth"
	}) {
		t.Errorf("the environments are %v", environments)
	}

	if scope := app.must("", "scope", "get", "storefront/signage"); scope.text("name") != "Signage" {
		t.Errorf("the moved application is %v", scope)
	}

	var members []string

	for _, member := range app.must("", "member", "list").list("items") {
		members = append(members, member.text("name"))
	}

	slices.Sort(members)

	if !slices.Equal(members, []string{"Ada", "Ben"}) {
		t.Errorf("the members are %v", members)
	}

	if kinds := len(app.must("", "policy", "list").list("items")); kinds != 2 {
		t.Errorf("there are %d policies, want 2", kinds)
	}
}

// contest tries every way around the publication policy, and returns a proposal whose approval has stopped counting.
func (app *journey) contest() string {
	t := app.t

	t.Helper()

	app.reviewer(func() {
		app.must(reviewerPassword+"\n", "login", "--email", reviewerEmail, "--workspace", "tidewater")
	})

	draft := app.must("", "draft", "create", "Harbour greeting").text("id")

	app.must("", "draft", "set", "variable", draft, "storefront", "greeting", "--value", "refused")

	if app.must("", "draft", "readiness", draft)["ready"] != false {
		t.Error("the draft does not say that it needs approval")
	}

	app.refused("approval_required", "draft", "publish", draft)
	app.deny("approval_required", "/drafts/"+draft+"/publish", map[string]string{"message": "Skip the review"})

	app.refused("--reason is required", "proposal", "submit", draft)

	if status, _ := app.call(
		http.MethodPost, app.workspace+"/proposals", map[string]string{"draftId": draft, "reason": ""},
	); status < 400 || status >= 500 {
		t.Errorf("a proposal without a reason got %d", status)
	}

	proposal := app.must("", "proposal", "submit", draft, "--reason", "Greet harbour visitors")
	id, digests := proposal.text("id"), proposal.object("readiness")

	app.refused("approval_required", "proposal", "publish", id)
	app.refused("approval_not_counted", "proposal", "approve", id,
		"--content", digests.text("content"), "--impact", digests.text("impact"))
	app.deny("approval_not_counted", "/proposals/"+id+"/approve",
		map[string]string{"content": digests.text("content"), "impact": digests.text("impact")})

	app.reviewer(func() {
		app.refused("proposal_changed", "proposal", "approve", id,
			"--content", digests.text("impact"), "--impact", digests.text("content"))
	})

	app.approve(id)

	if app.must("", "proposal", "get", id).object("readiness")["ready"] != true {
		t.Error("the reviewer's approval does not make the proposal ready")
	}

	app.must("", "draft", "create", "Ashore")
	app.must("${greeting}, ashore\nkey=${api.key}\n",
		"draft", "set", "file", "Ashore", application, "index.txt", "-f", "-", "--template")

	other := app.must("", "proposal", "submit", "Ashore", "--reason", "Say where visitors are").text("id")

	app.approve(other)

	if state := app.must("", "proposal", "publish", other).text("state"); state != "published" {
		t.Errorf("the approved proposal is %q", state)
	}

	if app.must("", "proposal", "get", id).object("readiness")["ready"] != false {
		t.Error("an approval still counts after its effect changed")
	}

	app.refused("approval_required", "proposal", "publish", id)

	return id
}

// approve lets the reviewer approve exactly what they read.
func (app *journey) approve(proposal string) {
	app.t.Helper()

	app.reviewer(func() {
		digests := app.must("", "proposal", "get", proposal).object("readiness")

		app.must("", "proposal", "approve", proposal,
			"--content", digests.text("content"), "--impact", digests.text("impact"))
	})
}

// deny sends a request with the administrator's own token, which must be refused like the administrator.
func (app *journey) deny(code, path string, body any) {
	app.t.Helper()

	status, result := app.call(http.MethodPost, app.workspace+path, body)

	if status != http.StatusForbidden || result.object("error").text("code") != code {
		app.t.Errorf("POST %s with a token got %d %v, want %s", path, status, result, code)
	}
}

// withhold requests a deployment with the administrator's token, and checks that nothing happens without approval.
func (app *journey) withhold() {
	t := app.t

	t.Helper()

	before := app.starts()
	release := app.must("", "target", "get", application, "--env", environment).text("activeReleaseId")

	status, deployment := app.call(
		http.MethodPost, app.workspace+"/deployments", map[string]string{"releaseId": release},
	)

	if status != http.StatusCreated || deployment.text("state") != "awaiting_approval" {
		t.Fatalf("a governed deployment got %d %v", status, deployment)
	}

	id := deployment.text("id")
	readiness := app.must("", "deployment", "approval", id).object("readiness")
	owner := app.get("/me").text("ownerId")

	if authors, _ := readiness["authors"].([]any); len(authors) != 1 || authors[0] != owner {
		t.Errorf("the authors are %v, want the token's owner %s", authors, owner)
	}

	app.refused("approval_not_counted", "deployment", "approve", id,
		"--content", readiness.text("content"), "--impact", readiness.text("impact"))
	app.refused("approval_required", "deployment", "start", id)

	if operations := app.must("", "operation", "list", "--deployment", id).list("items"); len(operations) != 0 {
		t.Errorf("a waiting deployment has %d operations", len(operations))
	}

	app.expect("first\nkey=" + firstSecret + "\n")

	if app.starts() != before {
		t.Error("a waiting deployment restarted the application")
	}

	app.must("", "deployment", "cancel", id)
}

// record saves what the client prints and returns the file.
func (app *journey) record(name string, arguments ...string) string {
	t := app.t

	t.Helper()

	result := app.run("", arguments...)
	path := filepath.Join(app.stack.directory, name)

	if result.code != 0 {
		t.Fatalf("runtime %v exited %d: %s", arguments, result.code, result.errors)
	}

	if err := os.WriteFile(path, []byte(result.output), 0o600); err != nil {
		t.Fatal(err)
	}

	return path
}

// attest verifies the audit chain on the server, and then the browser's export without one.
func (app *journey) attest(checkpoint string) {
	t := app.t

	t.Helper()

	if app.must("", "audit", "verify", "--checkpoint", checkpoint)["valid"] != true {
		t.Error("the audit chain is not intact")
	}

	key := app.record("audit.key", "audit", "key", "-o", "name")
	path := filepath.Join(app.stack.directory, exported)
	content, err := os.ReadFile(path)

	if err != nil {
		t.Fatal(err)
	}

	address := app.address

	// Nothing listens on this port, so any attempt to reach a server fails.
	app.address = "http://127.0.0.1:1"

	defer func() { app.address = address }()

	report := app.must("", "audit", "verify-file", path, "--key-file", key, "--checkpoint", checkpoint)

	if report["valid"] != true || report["complete"] != true || report.number("records") == 0 {
		t.Errorf("the exported file is %v", report)
	}

	for _, action := range []string{
		`"policy.created"`, `"proposal.approved"`, `"deployment.held"`, `"governance.overridden"`, `"approval_required"`,
	} {
		if !strings.Contains(string(content), action) {
			t.Errorf("the exported file has no %s", action)
		}
	}

	lines := strings.SplitAfter(string(content), "\n")

	for name, altered := range map[string]string{
		"altered.ndjson": strings.Replace(string(content), `"governance.overridden"`, `"governance.approved"`, 1),
		"shorter.ndjson": strings.Join(slices.Delete(slices.Clone(lines), 5, 6), ""),
	} {
		forged := filepath.Join(app.stack.directory, name)

		if err := os.WriteFile(forged, []byte(altered), 0o600); err != nil {
			t.Fatal(err)
		}

		if result := app.run("", "audit", "verify-file", forged, "--key-file", key); result.code != 7 {
			t.Errorf("verifying %s exited %d: %s", name, result.code, result.errors)
		}
	}
}
