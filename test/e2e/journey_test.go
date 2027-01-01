//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const (
	application = "storefront/web"

	// environment is deliberately not a conventional name, because names must not carry behaviour.
	environment = "harbour-trial"

	firstSecret  = "e2e-first-secret-value-91c4"
	secondSecret = "e2e-second-secret-value-57ab"
)

// journey is one application taken through its whole life.
type journey struct {
	*stack

	workspace string
	instance  string
	directory string
}

// workload counts its own starts in a file Runtime does not manage, which shows whether a step was repeated. It answers
// every line that it receives on its console.
func workload(delay int) map[string]any {
	const serve = `httpd -f -p 8080 -h /data & while read -r line; do echo "heard $line"; done; wait`

	command := fmt.Sprintf("echo started >> /data/starts.log; sleep %d; %s", delay, serve)

	return map[string]any{
		"image":       image,
		"command":     []string{"sh", "-c", command},
		"mount":       "/data",
		"ports":       []any{map[string]any{"name": "web", "container": 8080}},
		"environment": map[string]string{"API_KEY": "${api.key}"},
		"readiness":   map[string]any{"kind": "http", "port": "web", "path": "/index.txt", "timeoutSeconds": 60},
		"stopSeconds": 1,
	}
}

func TestApplicationLifecycle(t *testing.T) {
	parallel(t)

	stack := newStack(t, false)

	stack.administer()

	app := &journey{stack: stack, workspace: "/workspaces/" + stack.must("", "workspace", "get").text("id")}
	events := app.listen()

	app.configure()
	app.enrol()

	first := app.launch()

	app.maintain()

	second := app.change()

	app.fail(second)
	app.rollback(first)
	app.interrupt()
	app.refuse()

	app.verify(events)
	app.search()
}

// administer creates the first administrator through the client, signs in again, and issues an API token.
func (stack *stack) administer() {
	t := stack.t

	t.Helper()

	if stack.must("", "setup", "status")["required"] != true {
		t.Fatal("a new installation does not ask for setup")
	}

	if result := stack.run("wrong\n"+password+"\n", "setup", "--email", email, "--name", "Ada"); result.code == 0 {
		t.Fatal("setup accepted a wrong token")
	}

	stack.must(setup+"\n"+password+"\n", "setup", "--email", email, "--name", "Ada")

	if result := stack.run(setup+"\n"+password+"\n", "setup", "--email", email, "--name", "Eve"); result.code == 0 {
		t.Fatal("setup ran twice")
	}

	if result := stack.run("not-the-password\n", "login", "--email", email); result.code != 3 {
		t.Fatalf("a wrong password exited %d", result.code)
	}

	stack.must(password+"\n", "login", "--email", email)
	stack.must("", "workspace", "create", "tidewater", "--name", "Tidewater")
	stack.token = stack.issue("automation", "admin")
}

// issue creates a token through the client without recording its value, which is shown on purpose.
func (stack *stack) issue(name, role string) string {
	t := stack.t

	t.Helper()

	recorded := stack.journals["client"]
	stack.journals["client"] = &journal{}
	value := stack.must("", "token", "create", name).text("value")
	stack.journals["client"] = recorded

	if value == "" {
		t.Fatal("a new token has no value")
	}

	stack.must("", "grant", "create", "--role", role, "--scope", ".", "--api-token", name)

	return value
}

// listen follows the workspace's event stream through the client until the test ends.
func (app *journey) listen() *journal {
	stream := &journal{}
	command := exec.CommandContext(app.ctx, app.program("runtime"), "events", "-o", "json")

	command.Env = append(
		clean(), "RUNTIME_CONFIG="+filepath.Join(app.stack.directory, "client.json"), "RUNTIME_SERVER="+app.address,
	)
	command.Stdout = stream
	command.Stderr = app.journals["client"]

	if err := command.Start(); err != nil {
		app.t.Fatal(err)
	}

	app.t.Cleanup(func() { kill(command) })

	return stream
}

// configure defines the application with inherited, patched, templated, and secret configuration.
func (app *journey) configure() {
	app.t.Helper()

	app.must("", "environment", "create", environment, "--name", "Harbour trial")
	app.must("", "scope", "create", "storefront", "--kind", "group")
	app.must("", "scope", "create", application, "--kind", "application")
	app.must(firstSecret+"\n", "secret", "create", "api-key", "--scope", application, "--env", environment)

	app.must("", "draft", "create", "First release")

	set := func(input string, arguments ...string) {
		app.t.Helper()

		app.must(input, append([]string{"draft", "set"}, arguments...)...)
	}

	set("title: Storefront\nlimits:\n  players: 20\n", "file", "First release", "storefront", "settings.yaml", "-f", "-")
	set(`{"operations":[{"op":"set","path":["limits","players"],"value":50}]}`,
		"patch", "First release", application, "settings.yaml", "-f", "-", "--env", environment)
	set("${greeting}\nkey=${api.key}\n", "file", "First release", application, "index.txt", "-f", "-", "--template")
	set("", "variable", "First release", "storefront", "greeting", "--value", "first")
	set("", "variable", "First release", application, "api.key", "--secret", "api-key", "--env", environment)

	definition, err := json.Marshal(workload(0))

	if err != nil {
		app.t.Fatal(err)
	}

	set(string(definition), "workload", "First release", application, "-f", "-")

	if len(app.must("", "draft", "preview", "First release").list("items")) != 1 {
		app.t.Error("the preview does not name the one affected application")
	}

	if number := app.must("", "draft", "publish", "First release").number("number"); number != 1 {
		app.t.Errorf("the first revision is number %d", number)
	}
}

func (app *journey) enrol() {
	app.t.Helper()

	recorded := app.journals["client"]
	app.journals["client"] = &journal{}
	created := app.must("", "enrolment", "create", "--name", "harbour-1")
	app.journals["client"] = recorded

	app.connect(created.text("token"))

	app.wait("the agent to report", func() (bool, error) {
		agents := app.get(app.workspace + "/agents").list("items")

		return len(agents) == 1 && agents[0].text("state") == "online" && len(agents[0].list("providers")) == 2, nil
	})
}

// deploy runs a deployment to its end through the client.
func (app *journey) deploy(arguments ...string) (document, outcome) {
	app.t.Helper()

	result := app.run("", append(arguments, "--env", environment, "--wait", "-o", "json")...)

	if result.output == "" {
		app.t.Fatalf("runtime %v exited %d without a deployment: %s", arguments, result.code, result.errors)
	}

	return decode(app.t, []byte(result.output)), result
}

func (app *journey) launch() string {
	t := app.t

	t.Helper()

	app.must("", "target", "set", application, "--env", environment, "--provider", "docker", "--replicas", "1",
		"--label", "region=au")

	deployment, result := app.deploy("deploy", application)

	if result.code != 0 || deployment.text("state") != "succeeded" {
		t.Fatalf("the first deployment exited %d: %s", result.code, result.errors)
	}

	instances := app.must("", "instance", "list", "--app", application, "--env", environment).list("items")

	if len(instances) != 1 {
		t.Fatalf("there are %d instances, want 1", len(instances))
	}

	app.instance = instances[0].text("id")
	app.directory = filepath.Join(app.stack.directory, "agent", "instances", app.instance, "files")

	app.expect("first\nkey=" + firstSecret + "\n")

	if settings := app.fetch("settings.yaml"); settings != "title: Storefront\nlimits:\n  players: 50\n" {
		t.Errorf("the patched file is %q", settings)
	}

	if key := app.docker("exec", app.container(app.instance), "printenv", "API_KEY"); key != firstSecret {
		t.Error("the workload environment does not hold the secret")
	}

	release := deployment.text("releaseId")

	app.settled(release)

	operations := app.must("", "operation", "list", "--deployment", deployment.text("id")).list("items")

	if len(operations) != 1 {
		t.Fatalf("the deployment has %d operations, want 1", len(operations))
	}

	operation := app.must("", "operation", "get", operations[0].text("id"))

	var stages []string

	for _, event := range operation.list("events") {
		stages = append(stages, event.text("stage"))
	}

	if joined := strings.Join(stages, " "); joined != "prepare promote promote start ready" {
		t.Errorf("the operation's stages are %q", joined)
	}

	return release
}

// settled waits for the agent's report and checks desired against observed state through both the API and the client.
func (app *journey) settled(release string) {
	app.t.Helper()

	app.wait("the instance to report its release", func() (bool, error) {
		instance := app.get(app.workspace + "/instances/" + app.instance)
		observed := instance.object("observed")

		return observed["ready"] == true && observed.text("state") == "running" &&
			observed.text("releaseId") == release && instance.object("desired").text("releaseId") == release, nil
	})

	target := app.must("", "target", "get", application, "--env", environment)

	if target.text("activeReleaseId") != release || target.object("status").number("ready") != 1 {
		app.t.Errorf("the target is %v, want active release %s", target, release)
	}
}

// fetch reads a file from the running container over its published port.
func (app *journey) fetch(path string) string {
	t := app.t

	t.Helper()

	address := "http://" + strings.Split(app.docker("port", app.container(app.instance), "8080/tcp"), "\n")[0]
	address = strings.Replace(address, "0.0.0.0", "127.0.0.1", 1)

	response, err := http.Get(address + "/" + path)

	if err != nil {
		t.Fatalf("read %s from the application: %v", path, err)
	}

	defer response.Body.Close()

	content, err := io.ReadAll(response.Body)

	if err != nil || response.StatusCode != http.StatusOK {
		t.Fatalf("read %s from the application: status %d, %v", path, response.StatusCode, err)
	}

	return string(content)
}

func (app *journey) expect(content string) {
	app.t.Helper()

	if served := app.fetch("index.txt"); served != content {
		app.t.Errorf("the application serves %q, want %q", served, content)
	}
}

func (app *journey) starts() int {
	app.t.Helper()

	content, err := os.ReadFile(filepath.Join(app.directory, "starts.log"))

	if err != nil {
		app.t.Fatalf("read the unmanaged file: %v", err)
	}

	return strings.Count(string(content), "started")
}

// maintain deploys to the provider that only writes files.
func (app *journey) maintain() {
	t := app.t

	t.Helper()

	app.must("", "scope", "create", "storefront/assets", "--kind", "application")
	app.must("logo\n", "apply", "storefront/assets", "logo.txt", "-f", "-")
	app.must("", "target", "set", "storefront/assets", "--env", environment, "--provider", "files", "--replicas", "1")

	if deployment, result := app.deploy("deploy", "storefront/assets"); result.code != 0 {
		t.Fatalf("the files deployment is %v: %s", deployment, result.errors)
	}

	instance := app.must("", "instance", "list", "--app", "storefront/assets").list("items")[0]
	path := filepath.Join(app.stack.directory, "agent", "instances", instance.text("id"), "files", "logo.txt")

	if content, err := os.ReadFile(path); err != nil || string(content) != "logo\n" {
		t.Errorf("the maintained file is %q, %v", content, err)
	}

	if state := instance.object("observed").text("state"); state != "managed" {
		t.Errorf("the maintained instance is %q", state)
	}
}

// change publishes a new file and rotates the secret, and expects the container to see both.
func (app *journey) change() string {
	t := app.t

	t.Helper()

	app.must(secondSecret+"\n", "secret", "add-version", "api-key", "--scope", application)
	app.must("", "apply", "storefront", "greeting", "--kind", "variable", "--value", "second", "-m", "Change greeting")
	app.must("news\n", "apply", application, "news.txt", "-f", "-")

	app.expect("first\nkey=" + firstSecret + "\n")

	before := app.starts()
	deployment, result := app.deploy("deploy", application)

	if result.code != 0 {
		t.Fatalf("the second deployment exited %d: %s", result.code, result.errors)
	}

	app.expect("second\nkey=" + secondSecret + "\n")

	if news := app.fetch("news.txt"); news != "news\n" {
		t.Errorf("the added file is %q", news)
	}

	if count := app.starts(); count != before+1 {
		t.Errorf("the application started %d times during one deployment", count-before)
	}

	release := deployment.text("releaseId")

	app.settled(release)

	return release
}

// fail deploys a release that never becomes ready and expects the agent to restore the good one.
func (app *journey) fail(good string) {
	t := app.t

	t.Helper()

	app.must("broken\n", "apply", application, "news.txt", "-f", "-")
	app.must(`{"command":["sleep","600"],"readiness":{"timeoutSeconds":4}}`,
		"apply", application, "workload", "--kind", "workload", "-f", "-", "--env", environment)

	deployment, result := app.deploy("deploy", application)

	if result.code != 7 || deployment.text("state") != "failed" {
		t.Fatalf("a release that never becomes ready is %q and exited %d", deployment.text("state"), result.code)
	}

	operation := app.must("", "operation", "list", "--deployment", deployment.text("id")).list("items")[0]

	if operation.text("state") != "failed" || operation["rolledBack"] != true || operation.text("code") != "start_failed" {
		t.Errorf("the failed operation is %v", operation)
	}

	app.expect("second\nkey=" + secondSecret + "\n")

	if news := app.fetch("news.txt"); news != "news\n" {
		t.Errorf("the restored file is %q", news)
	}

	app.settled(good)

	app.must("", "draft", "create", "Withdraw")
	app.must("", "draft", "delete", "Withdraw", application, "workload", "--kind", "workload", "--env", environment)
	app.must("", "draft", "publish", "Withdraw")
}

func (app *journey) rollback(first string) {
	app.t.Helper()

	deployment, result := app.deploy("rollback", application)

	if result.code != 0 || deployment.text("releaseId") != first {
		app.t.Fatalf("the rollback exited %d with release %s, want %s: %s",
			result.code, deployment.text("releaseId"), first, result.errors)
	}

	// A release keeps the secret version it was created with.
	app.expect("first\nkey=" + firstSecret + "\n")

	if _, err := os.Stat(filepath.Join(app.directory, "news.txt")); !os.IsNotExist(err) {
		app.t.Errorf("a file the earlier release does not contain is still present: %v", err)
	}

	app.settled(first)
}

// interrupt kills the agent after it has started the application but before it can report, once for a deployment and
// once for a restart. The reissued operation must finish without starting the application again.
func (app *journey) interrupt() {
	t := app.t

	t.Helper()

	definition, err := json.Marshal(workload(8))

	if err != nil {
		t.Fatal(err)
	}

	app.must(string(definition), "apply", application, "workload", "--kind", "workload", "-f", "-")

	before := app.starts()
	deployment := app.must("", "deploy", application, "--env", environment).text("id")

	app.crash(before)

	if result := app.run("", "deployment", "watch", deployment); result.code != 0 {
		t.Fatalf("the interrupted deployment exited %d: %s", result.code, result.errors)
	}

	operation := app.must("", "operation", "list", "--deployment", deployment).list("items")[0]

	app.resumed(operation.text("id"), before)
	app.expect("second\nkey=" + secondSecret + "\n")

	before = app.starts()
	restarted := app.must("", "instance", "restart", app.instance)

	app.crash(before)

	if result := app.run("", "operation", "watch", restarted.text("id")); result.code != 0 {
		t.Fatalf("the interrupted restart exited %d: %s", result.code, result.errors)
	}

	app.resumed(restarted.text("id"), before)
}

// crash kills the agent once the application has started again, then starts a new agent on the same directory.
func (app *journey) crash(before int) {
	app.t.Helper()

	app.wait("the application to start", func() (bool, error) { return app.starts() > before, nil })

	kill(app.agent)

	app.connect("")
}

func (app *journey) resumed(operation string, before int) {
	app.t.Helper()

	result := app.must("", "operation", "get", operation)

	if result.number("attempt") != 2 {
		app.t.Errorf("the interrupted operation finished on attempt %d, want 2", result.number("attempt"))
	}

	if count := app.starts(); count != before+1 {
		app.t.Errorf("the interrupted operation started the application %d times, want 1", count-before)
	}
}

// refuse checks that a viewer can read but not deploy, and that the attempt is recorded.
func (app *journey) refuse() {
	t := app.t

	t.Helper()

	viewer := app.issue("dashboard-wall", "viewer")
	release := app.must("", "target", "get", application, "--env", environment).text("activeReleaseId")

	if status, _ := app.request(viewer, http.MethodGet, app.workspace+"/instances", nil); status != http.StatusOK {
		t.Errorf("a viewer listing instances got %d", status)
	}

	body := map[string]string{"releaseId": release}

	if status, result := app.request(viewer, http.MethodPost, app.workspace+"/deployments", body); status != 403 {
		t.Errorf("a viewer deploying got %d: %v", status, result)
	}
}

// verify checks that every action so far left an audit record and an event.
func (app *journey) verify(stream *journal) {
	t := app.t

	t.Helper()

	expected := []string{
		"workspace.created succeeded",
		"environment.created succeeded",
		"scope.created succeeded",
		"secret.created succeeded",
		"token.created succeeded",
		"grant.created succeeded",
		"revision.published succeeded",
		"enrolment.created succeeded",
		"agent.enrolled succeeded",
		"target.updated succeeded",
		"release.created succeeded",
		"deployment.created succeeded",
		"deployment.finished failed",
		"operation.finished failed",
		"instance.commanded succeeded",
		"operation.deploy failed",
		"operation.restart succeeded",
		"release.promoted succeeded",
		"release.rolled_back succeeded",
		"deployment.created denied",
	}

	var missing []string

	err := eventually(app.ctx, patience, func() (bool, error) {
		var recorded []string

		for _, record := range app.get(app.workspace + "/audit?limit=200").list("items") {
			recorded = append(recorded, record.text("action")+" "+record.text("outcome"))
		}

		missing = slices.DeleteFunc(slices.Clone(expected), func(entry string) bool {
			return slices.Contains(recorded, entry)
		})

		return len(missing) == 0, nil
	})

	if err != nil {
		t.Errorf("audit records are missing: %v", missing)
	}

	for _, kind := range []string{
		"revision.published", "deployment.created", "deployment.updated", "operation.updated", "instance.updated",
		"agent.enrolled",
	} {
		if !strings.Contains(stream.text(), `"type":"`+kind+`"`) {
			t.Errorf("the event stream has no %s", kind)
		}
	}

	fmt.Fprint(app.journals["client"], stream.text())
}

// search looks for every private value in everything a person or a log collector could read. Further values are private
// in addition to those that every test uses.
func (app *journey) search(further ...string) {
	t := app.t

	t.Helper()

	instance := app.workspace + "/instances/" + app.instance

	for _, path := range []string{
		"/secrets", "/drafts", "/revisions", "/releases", "/deployments", "/operations", "/instances", "/agents",
		"/targets", "/tokens", "/enrolments", "/capacity", "/audit?limit=200",
	} {
		app.get(app.workspace + path)
	}

	app.get(instance)

	for _, release := range app.get(app.workspace + "/releases").list("items") {
		app.get(app.workspace + "/releases/" + release.text("id") + "/manifest")
		app.call(http.MethodGet, app.workspace+"/releases/"+release.text("id")+"/content?path=index.txt", nil)
	}

	for _, operation := range app.get(app.workspace + "/operations").list("items") {
		app.get(app.workspace + "/operations/" + operation.text("id"))
	}

	app.must("", "effective", "show", application, "--env", environment)
	app.run("", "effective", "content", application, "index.txt", "--env", environment)

	planted := make(map[string]string, len(further))

	for index, value := range further {
		planted[fmt.Sprintf("further value %d", index+1)] = value
	}

	app.examine(planted)
}

// examine looks for private values in the database, the journals, and the evidence of every agent. The planted ones are
// named by what they are.
func (stack *stack) examine(planted map[string]string) {
	t := stack.t

	t.Helper()

	// The database holds audit records, events, and logs of operations, all of which must be free of plain values.
	_, dump, err := stack.database.Exec(
		stack.ctx, []string{"pg_dump", "--username", "runtime", stack.databaseName},
	)

	if err != nil {
		t.Fatal(err)
	}

	stored, err := io.ReadAll(dump)

	if err != nil || !strings.Contains(string(stored), "Harbour trial") {
		t.Fatalf("dump the database: %d bytes, %v", len(stored), err)
	}

	sources := map[string]string{"database": string(stored)}

	for name, journal := range stack.journals {
		sources[name] = journal.text()
	}

	kept, err := filepath.Glob(filepath.Join(stack.directory, "agent*", "evidence.journal"))

	if err != nil {
		t.Fatal(err)
	}

	for _, path := range kept {
		// A running agent may hold its journal locked on Windows.
		if evidence, err := os.ReadFile(path); err == nil {
			sources["evidence of "+filepath.Base(filepath.Dir(path))] = string(evidence)
		}
	}

	private := map[string]string{
		"first secret": firstSecret, "second secret": secondSecret, "password": password, "setup token": setup,
		"API token": stack.token, "reviewer password": reviewerPassword,
	}

	maps.Copy(private, planted)

	for source, content := range sources {
		if content == "" {
			t.Errorf("nothing was recorded from the %s", source)
		}

		for name, value := range private {
			if index := strings.Index(content, value); index >= 0 {
				t.Errorf("the %s contains the %s near %q", source, name, content[max(0, index-120):index])
			}
		}
	}

	if err := context.Cause(stack.ctx); err != nil {
		t.Error(err)
	}
}
