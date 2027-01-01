//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// member is one instance behind the balancer.
type member struct {
	address string
	busy    int
	open    bool
}

// balancer sends requests to the instances in turn. The hooks of a release tell it which ones to use.
type balancer struct {
	mutex   sync.Mutex
	server  *httptest.Server
	client  *http.Client
	members map[string]*member
	turn    int

	// drains counts drain requests by operation.
	drains map[string]int

	// held receives the operation of a drain that then waits until its caller gives up.
	held chan string

	// poisoned is content that passes validation on only one instance.
	poisoned string
	spread   int

	served   map[string]int
	failures []string
}

func newBalancer(t *testing.T) *balancer {
	t.Helper()

	balancer := &balancer{
		client:  &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 20 * time.Second},
		members: map[string]*member{},
		drains:  map[string]int{},
		served:  map[string]int{},
	}

	routes := http.NewServeMux()

	routes.HandleFunc("POST /hooks/drain", balancer.drain)
	routes.HandleFunc("POST /hooks/validate", balancer.validate)
	routes.HandleFunc("POST /hooks/restore", balancer.restore)

	balancer.server = httptest.NewServer(routes)

	t.Cleanup(balancer.server.Close)

	return balancer
}

func (balancer *balancer) drain(writer http.ResponseWriter, request *http.Request) {
	id := request.Header.Get("Runtime-Instance-Id")
	operation := request.Header.Get("Runtime-Operation-Id")

	balancer.mutex.Lock()

	balancer.drains[operation]++

	if member := balancer.members[id]; member != nil {
		member.open = false
	}

	held := balancer.held
	balancer.held = nil

	balancer.mutex.Unlock()

	// The server notices that the caller has gone only after the body has been read.
	_, _ = io.Copy(io.Discard, request.Body)

	if held != nil {
		held <- operation

		<-request.Context().Done()

		return
	}

	err := eventually(request.Context(), 20*time.Second, func() (bool, error) {
		balancer.mutex.Lock()

		defer balancer.mutex.Unlock()

		member := balancer.members[id]

		return member == nil || member.busy == 0, nil
	})

	if err != nil {
		http.Error(writer, "requests are still running", http.StatusServiceUnavailable)

		return
	}

	// The release sends a secret here. An answer that repeats it must not leave the agent's machine.
	fmt.Fprintf(writer, "drained for %s", request.Header.Get("Authorization"))
}

func locate(id string) (string, error) {
	container, err := exec.Command("docker", "ps", "--quiet", "--filter", filter(id)).Output()

	if err != nil {
		return "", err
	}

	port, err := exec.Command("docker", "port", strings.TrimSpace(string(container)), "8080/tcp").Output()

	if err != nil {
		return "", err
	}

	address := strings.TrimSpace(strings.Split(string(port), "\n")[0])

	return "http://" + strings.Replace(address, "0.0.0.0", "127.0.0.1", 1), nil
}

func (balancer *balancer) validate(writer http.ResponseWriter, request *http.Request) {
	var content string

	address, err := locate(request.Header.Get("Runtime-Instance-Id"))

	if err == nil {
		content, err = balancer.fetch(address)
	}

	if err != nil {
		http.Error(writer, err.Error(), http.StatusBadGateway)

		return
	}

	balancer.mutex.Lock()

	defer balancer.mutex.Unlock()

	if content != balancer.poisoned {
		return
	}

	balancer.spread++

	if balancer.spread > 1 {
		http.Error(writer, "the page is wrong", http.StatusConflict)
	}
}

func (balancer *balancer) restore(writer http.ResponseWriter, request *http.Request) {
	id := request.Header.Get("Runtime-Instance-Id")
	address, err := locate(id)

	if err != nil {
		http.Error(writer, err.Error(), http.StatusBadGateway)

		return
	}

	balancer.mutex.Lock()

	defer balancer.mutex.Unlock()

	balancer.members[id] = &member{address: address, open: true}
}

func (balancer *balancer) fetch(address string) (string, error) {
	response, err := balancer.client.Get(address + "/cgi-bin/page")

	if err != nil {
		return "", err
	}

	defer response.Body.Close()

	content, err := io.ReadAll(response.Body)

	if err == nil && response.StatusCode != http.StatusOK {
		err = fmt.Errorf("status %d", response.StatusCode)
	}

	return strings.TrimSpace(string(content)), err
}

func (balancer *balancer) choose() *member {
	balancer.mutex.Lock()

	defer balancer.mutex.Unlock()

	var open []string

	for id, member := range balancer.members {
		if member.open {
			open = append(open, id)
		}
	}

	if len(open) == 0 {
		return nil
	}

	slices.Sort(open)

	balancer.turn++
	chosen := balancer.members[open[balancer.turn%len(open)]]
	chosen.busy++

	return chosen
}

func (balancer *balancer) visit() {
	chosen := balancer.choose()

	if chosen == nil {
		balancer.mutex.Lock()

		defer balancer.mutex.Unlock()

		balancer.failures = append(balancer.failures, "no instance takes traffic")

		return
	}

	content, err := balancer.fetch(chosen.address)

	balancer.mutex.Lock()

	defer balancer.mutex.Unlock()

	chosen.busy--

	if err != nil {
		balancer.failures = append(balancer.failures, err.Error())

		return
	}

	balancer.served[content]++
}

// load sends requests from several callers without a pause until the returned function is called.
func (balancer *balancer) load() func() {
	var callers sync.WaitGroup

	done := make(chan struct{})

	for range 6 {
		callers.Go(func() {
			for {
				select {
				case <-done:
					return
				default:
					balancer.visit()
				}
			}
		})
	}

	return sync.OnceFunc(func() {
		close(done)
		callers.Wait()
	})
}

// hold makes the next drain wait and returns where its operation arrives.
func (balancer *balancer) hold() chan string {
	balancer.mutex.Lock()

	defer balancer.mutex.Unlock()

	balancer.held = make(chan string, 1)

	return balancer.held
}

func (balancer *balancer) open() int {
	balancer.mutex.Lock()

	defer balancer.mutex.Unlock()

	count := 0

	for _, member := range balancer.members {
		if member.open {
			count++
		}
	}

	return count
}

// expect requires that no request failed since the last call and that some returned the content.
func (balancer *balancer) expect(t *testing.T, step, content string) {
	t.Helper()

	balancer.mutex.Lock()

	defer balancer.mutex.Unlock()

	total := 0

	for _, count := range balancer.served {
		total += count
	}

	t.Logf("%s: %d requests answered, %d failed", step, total, len(balancer.failures))

	if len(balancer.failures) > 0 {
		t.Errorf("%s: requests failed: %q", step, balancer.failures[:min(5, len(balancer.failures))])
	}

	if balancer.served[content] == 0 {
		t.Errorf("%s: nobody was served %q: %v", step, content, balancer.served)
	}

	balancer.failures = nil
	balancer.served = map[string]int{}
}

// balanced serves a page slowly enough that stopping an instance without draining it would break requests.
func (balancer *balancer) balanced() map[string]any {
	script := strings.Join([]string{
		// On Linux the container's root owns what it creates, and the test must still be able to delete it.
		"umask 0",
		"mkdir -p /data/cgi-bin",
		`printf '#!/bin/sh\nsleep 0.2\nprintf "Content-Type: text/plain\\r\\n\\r\\n"\ncat /data/index.txt\n' ` +
			"> /data/cgi-bin/page",
		"chmod 755 /data/cgi-bin/page",
		"exec httpd -f -p 8080 -h /data",
	}, "; ")

	hook := func(phase string, extra map[string]any) map[string]any {
		value := map[string]any{
			"kind": "http", "method": "POST", "url": balancer.server.URL + "/hooks/" + phase, "timeoutSeconds": 120,
		}

		for name, content := range extra {
			value[name] = content
		}

		return value
	}

	return map[string]any{
		"image":       image,
		"command":     []string{"sh", "-c", script},
		"mount":       "/data",
		"ports":       []any{map[string]any{"name": "web", "container": 8080}},
		"readiness":   map[string]any{"kind": "http", "port": "web", "path": "/index.txt", "timeoutSeconds": 60},
		"stopSeconds": 1,
		"hooks": map[string]any{
			"drain":    hook("drain", map[string]any{"headers": map[string]string{"Authorization": "Bearer ${api.key}"}}),
			"validate": hook("validate", nil),
			"restore":  hook("restore", map[string]any{"repeatable": true, "retries": 2}),
		},
	}
}

func TestRolloutKeepsServing(t *testing.T) {
	parallel(t)

	stack := newStack(t, false)
	balancer := newBalancer(t)
	stack.extra = []string{"RUNTIME_HOOK_DESTINATIONS=127.0.0.1/32"}

	stack.administer()

	app := &journey{stack: stack, workspace: "/workspaces/" + stack.must("", "workspace", "get").text("id")}

	app.prepare(balancer)
	app.enrol()
	app.must("", "target", "set", application, "--env", environment, "--provider", "docker", "--replicas", "3",
		"--max-unavailable", "1", "--label", "region=au")

	if _, result := app.deploy("deploy", application); result.code != 0 {
		t.Fatalf("the first deployment exited %d: %s", result.code, result.errors)
	}

	app.instance = app.members()[0].text("id")

	if count := balancer.open(); count != 3 {
		t.Fatalf("%d instances take traffic, want 3", count)
	}

	halt := balancer.load()

	t.Cleanup(halt)

	good := app.advance(balancer)

	app.stall(balancer)
	app.revert(balancer, good)
	app.abandon(balancer)
	app.withdraw(balancer, good)
	app.reconnect(balancer)

	halt()
	app.search()
}

func (app *journey) prepare(balancer *balancer) {
	t := app.t

	t.Helper()

	app.must("", "environment", "create", environment, "--name", "Harbour trial")
	app.must("", "scope", "create", "storefront", "--kind", "group")
	app.must("", "scope", "create", application, "--kind", "application")
	app.must(firstSecret+"\n", "secret", "create", "api-key", "--scope", application, "--env", environment)
	app.must("", "draft", "create", "First release")

	definition, err := json.Marshal(balancer.balanced())

	if err != nil {
		t.Fatal(err)
	}

	set := []string{"draft", "set"}

	app.must("one\n", append(set, "file", "First release", application, "index.txt", "-f", "-")...)
	app.must("", append(set, "variable", "First release", application, "api.key", "--secret", "api-key", "--env",
		environment)...)
	app.must(string(definition), append(set, "workload", "First release", application, "-f", "-")...)
	app.must("", "draft", "publish", "First release")
}

func (app *journey) members() []document {
	app.t.Helper()

	return app.must("", "instance", "list", "--app", application, "--env", environment).list("items")
}

// advance updates every instance and then restarts them all.
func (app *journey) advance(balancer *balancer) string {
	t := app.t

	t.Helper()

	app.must("two\n", "apply", application, "index.txt", "-f", "-")

	deployment, result := app.deploy("deploy", application)

	if result.code != 0 {
		t.Fatalf("the update exited %d: %s", result.code, result.errors)
	}

	balancer.expect(t, "update", "two")

	operation := app.must("", "operation", "list", "--deployment", deployment.text("id")).list("items")[0]

	var passed []string

	for _, event := range app.must("", "operation", "get", operation.text("id")).list("events") {
		if hook := event.object("hook"); hook.text("state") == "succeeded" {
			passed = append(passed, hook.text("phase"))
		}
	}

	if strings.Join(passed, " ") != "drain validate restore" {
		t.Errorf("the update recorded the hooks %v", passed)
	}

	restarted, result := app.deploy("restart", application)

	if result.code != 0 || restarted.text("kind") != "restart" || restarted.object("progress").number("succeeded") != 3 {
		t.Fatalf("the restart exited %d: %v %s", result.code, restarted, result.errors)
	}

	balancer.expect(t, "restart", "two")

	return deployment.text("releaseId")
}

// stall deploys a release that never becomes ready.
func (app *journey) stall(balancer *balancer) {
	t := app.t

	t.Helper()

	app.must(`{"command":["sleep","600"],"readiness":{"timeoutSeconds":4}}`,
		"apply", application, "workload", "--kind", "workload", "-f", "-", "--env", environment)

	deployment, result := app.deploy("deploy", application)

	if result.code != 7 || deployment.text("state") != "failed" {
		t.Fatalf("a release that never becomes ready is %q and exited %d", deployment.text("state"), result.code)
	}

	if tried := app.must("", "operation", "list", "--deployment", deployment.text("id")).list("items"); len(tried) != 1 {
		t.Errorf("a release that never becomes ready reached %d instances, want 1", len(tried))
	}

	balancer.expect(t, "stalled release", "two")

	app.must("", "draft", "create", "Withdraw")
	app.must("", "draft", "delete", "Withdraw", application, "workload", "--kind", "workload", "--env", environment)
	app.must("", "draft", "publish", "Withdraw")
}

// revert deploys a release that one instance accepts and the next refuses, and that asks for its predecessor to return.
func (app *journey) revert(balancer *balancer, good string) {
	t := app.t

	t.Helper()

	balancer.mutex.Lock()
	balancer.poisoned = "wrong"
	balancer.mutex.Unlock()

	app.must(`{"rollout":{"rollback":true}}`,
		"apply", application, "workload", "--kind", "workload", "-f", "-", "--env", environment)
	app.must("wrong\n", "apply", application, "index.txt", "-f", "-")

	deployment, result := app.deploy("deploy", application)

	if result.code != 7 || deployment.object("progress").number("succeeded") != 1 {
		t.Fatalf("the refused release exited %d: %v", result.code, deployment)
	}

	var reversal document

	app.wait("the automatic rollback", func() (bool, error) {
		listed := app.must("", "deployment", "list", "--app", application, "--env", environment).list("items")

		index := slices.IndexFunc(listed, func(entry document) bool {
			return entry.text("rollbackOf") == deployment.text("id")
		})

		if index < 0 {
			return false, nil
		}

		reversal = listed[index]

		return reversal.text("finishedAt") != "", nil
	})

	if reversal.text("state") != "succeeded" || reversal.text("releaseId") != good {
		t.Errorf("the automatic rollback is %v, want release %s", reversal, good)
	}

	app.wait("every instance to run the earlier release", func() (bool, error) {
		return !slices.ContainsFunc(app.members(), func(instance document) bool {
			return instance.object("observed").text("releaseId") != good
		}), nil
	})

	balancer.expect(t, "automatic rollback", "two")
}

// catch starts a rollout and returns once its first drain is running.
func (app *journey) catch(balancer *balancer, arguments ...string) (string, string) {
	t := app.t

	t.Helper()

	held := balancer.hold()
	deployment := app.must("", append(arguments, "--env", environment)...).text("id")

	select {
	case operation := <-held:
		return deployment, operation
	case <-time.After(patience):
		t.Fatal("no drain began")

		return "", ""
	}
}

// abandon kills the agent during a drain that must not run twice.
func (app *journey) abandon(balancer *balancer) {
	t := app.t

	t.Helper()

	deployment, operation := app.catch(balancer, "restart", application)

	kill(app.agent)

	app.connect("")

	if result := app.run("", "deployment", "watch", deployment); result.code != 7 {
		t.Errorf("the abandoned restart exited %d: %s", result.code, result.errors)
	}

	finished := app.must("", "operation", "get", operation)

	interrupted := slices.ContainsFunc(finished.list("events"), func(event document) bool {
		return event.object("hook").text("code") == "hook_interrupted"
	})

	if finished.text("state") != "failed" || finished.text("code") != "drain_failed" || !interrupted {
		t.Errorf("the abandoned operation is %v", finished)
	}

	app.returned(balancer, operation)
	balancer.expect(t, "agent crash during a drain", "two")
}

// returned waits until every instance takes traffic, and requires that an operation drained once.
func (app *journey) returned(balancer *balancer, operation string) {
	t := app.t

	t.Helper()

	app.wait("traffic to return", func() (bool, error) { return balancer.open() == 3, nil })

	balancer.mutex.Lock()

	defer balancer.mutex.Unlock()

	if count := balancer.drains[operation]; count != 1 {
		t.Errorf("operation %s drained %d times, want 1", operation, count)
	}
}

// withdraw cancels a deployment while an instance drains.
func (app *journey) withdraw(balancer *balancer, good string) {
	t := app.t

	t.Helper()

	app.must("three\n", "apply", application, "index.txt", "-f", "-")

	deployment, operation := app.catch(balancer, "deploy", application)

	app.must("", "deployment", "cancel", deployment)

	if result := app.run("", "deployment", "watch", deployment); result.code != 7 {
		t.Errorf("the cancelled deployment exited %d: %s", result.code, result.errors)
	}

	if state := app.must("", "deployment", "get", deployment).text("state"); state != "cancelled" {
		t.Errorf("the cancelled deployment is %q", state)
	}

	app.returned(balancer, operation)

	for _, instance := range app.members() {
		if release := instance.object("observed").text("releaseId"); release != good {
			t.Errorf("instance %s runs release %s after the cancellation, want %s", instance.text("id"), release, good)
		}
	}

	balancer.expect(t, "cancellation", "two")
}

// reconnect asks for a restart while the agent is away.
func (app *journey) reconnect(balancer *balancer) {
	t := app.t

	t.Helper()

	kill(app.agent)

	app.wait("the agent to be reported as offline", func() (bool, error) {
		return app.get(app.workspace + "/agents").list("items")[0].text("state") == "offline", nil
	})

	deployment := app.must("", "restart", application, "--env", environment).text("id")

	if finished := app.must("", "deployment", "get", deployment).text("finishedAt"); finished != "" {
		t.Errorf("a restart finished at %s without its agent", finished)
	}

	balancer.expect(t, "agent away", "two")
	app.connect("")

	if result := app.run("", "deployment", "watch", deployment); result.code != 0 {
		t.Errorf("the restart exited %d after the agent returned: %s", result.code, result.errors)
	}

	app.wait("traffic to return", func() (bool, error) { return balancer.open() == 3, nil })

	balancer.expect(t, "agent return", "two")
}
