//go:build e2e

// Package e2e runs the built server, agent, and command-line client against PostgreSQL and Docker.
package e2e

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
)

const (
	// image serves files from its mount with a shell to vary how it starts.
	image = "busybox:1.37.0"

	label = "com.vontask.runtime.e2e"

	// exported is the file of audit records that the browser saves.
	exported = "exported.ndjson"

	// held is the file that keeps the file jobs of every agent unfinished while it exists.
	held = "held"

	email    = "ada@example.com"
	password = "correct-horse-battery-staple-e2e"
	setup    = "setup-token-for-end-to-end-tests"

	reviewerEmail    = "ben@example.com"
	reviewerPassword = "correct-horse-battery-staple-ben"

	// patience bounds one wait. Reissuing a lost lease takes up to a minute.
	patience = 2 * time.Minute

	// preparation bounds building the shared programs and starting the shared database.
	preparation = 10 * time.Minute
)

const (
	parallelDefault = 2
	parallelMost    = 3
	agentMost       = 3
	portFirst       = 20000
	portWidth       = 1000
	portStep        = portWidth * agentMost
)

var (
	buildOnce       sync.Once
	buildOutput     []byte
	buildError      error
	dashboardOnce   sync.Once
	dashboardOutput []byte
	dashboardError  error
	postgresOnce    sync.Once
	postgresServer  *postgres.PostgresContainer
	postgresError   error
	sharedOnce      sync.Once
	sharedDirectory string
	sharedError     error
	parallelSlots   = make(chan struct{}, parallelLimit())
	portBlocks      = make(chan int, parallelMost)
	portMutex       sync.Mutex
)

// journal collects everything a component made visible, so that it can be searched for secrets at the end.
type journal struct {
	mutex   sync.Mutex
	content bytes.Buffer
}

func (journal *journal) Write(content []byte) (int, error) {
	journal.mutex.Lock()

	defer journal.mutex.Unlock()

	return journal.content.Write(content)
}

func (journal *journal) text() string {
	journal.mutex.Lock()

	defer journal.mutex.Unlock()

	return journal.content.String()
}

// stack is one installation with its own database, processes, ports, and directory.
type stack struct {
	t            *testing.T
	ctx          context.Context
	root         string
	directory    string
	name         string
	portBase     int
	agentRanges  map[string]string
	address      string
	token        string
	database     *postgres.PostgresContainer
	databaseName string
	server       *exec.Cmd
	agent        *exec.Cmd

	// serving is the server's environment, which a restart uses again.
	serving []string

	// extra adds settings to the agent's environment.
	extra []string

	// client names the settings file of whoever is using the command-line client, and so their session.
	client string

	// journals holds the output of each component. The names say which one leaked.
	journals map[string]*journal
}

// outcome is what one run of the command-line client did.
type outcome struct {
	code   int
	output string
	errors string
}

// parallelLimit reads how many top-level tests may run at once, defaulting to parallelDefault and never exceeding the
// three blocks of host ports that stacks partition.
func parallelLimit() int {
	limit := parallelDefault

	if value := os.Getenv("RUNTIME_TEST_E2E_PARALLEL"); value != "" {
		if parsed, err := strconv.Atoi(value); err == nil && parsed > 0 {
			limit = min(parsed, parallelMost)
		}
	}

	return limit
}

func TestMain(main *testing.M) {
	for slot := range parallelMost {
		portBlocks <- portFirst + slot*portStep
	}

	code := main.Run()

	if postgresServer != nil {
		ctx, cancel := context.WithTimeout(context.Background(), patience)
		err := testcontainers.TerminateContainer(postgresServer, testcontainers.StopContext(ctx))

		cancel()

		if err != nil {
			fmt.Fprintf(os.Stderr, "stop PostgreSQL: %v\n", err)

			if code == 0 {
				code = 1
			}
		}
	}

	if sharedDirectory != "" {
		err := eventually(context.Background(), 20*time.Second, func() (bool, error) {
			return os.RemoveAll(sharedDirectory) == nil, nil
		})

		if err != nil {
			fmt.Fprintf(os.Stderr, "remove shared build directory: %v\n", err)

			if code == 0 {
				code = 1
			}
		}
	}

	os.Exit(code)
}

func prepareShared(root string) (string, error) {
	sharedOnce.Do(func() {
		parent := filepath.Join(root, ".data", "e2e")

		if err := os.MkdirAll(parent, 0o700); err != nil {
			sharedError = err

			return
		}

		directory, err := os.MkdirTemp(parent, "shared-")

		if err != nil {
			sharedError = err

			return
		}

		sharedDirectory = directory
	})

	return sharedDirectory, sharedError
}

func newStack(t *testing.T, browser bool) *stack {
	t.Helper()

	// Processes must be stopped before the test binary's own time limit ends it without running cleanup.
	limit := 15 * time.Minute

	if deadline, limited := t.Deadline(); limited {
		limit = time.Until(deadline) - 30*time.Second
	}

	ctx, cancel := context.WithTimeout(context.Background(), limit)

	t.Cleanup(cancel)

	root, err := filepath.Abs(filepath.Join("..", ".."))

	if err != nil {
		t.Fatal(err)
	}

	// Docker must be able to mount this directory, and the system drive may be small.
	parent := filepath.Join(root, ".data", "e2e")

	if err := os.MkdirAll(parent, 0o700); err != nil {
		t.Fatal(err)
	}

	directory, err := os.MkdirTemp(parent, "run-")

	if err != nil {
		t.Fatal(err)
	}

	base := <-portBlocks

	t.Cleanup(func() { portBlocks <- base })

	stack := &stack{
		t: t, ctx: ctx, root: root, directory: directory, name: t.Name(), portBase: base,
		agentRanges: map[string]string{}, client: "client.json",
		journals: map[string]*journal{"server": {}, "agent": {}, "client": {}, "api": {}},
	}

	t.Cleanup(func() {
		if t.Failed() {
			for _, name := range stack.components() {
				lines := slices.DeleteFunc(strings.Split(stack.journals[name].text(), "\n"), func(line string) bool {
					return strings.Contains(line, `"status":2`)
				})

				t.Logf("%s:\n%s", name, strings.Join(lines[max(0, len(lines)-80):], "\n"))
			}
		}

		// Windows keeps a program's file locked for a moment after the process ends.
		err := eventually(context.Background(), 20*time.Second, func() (bool, error) {
			return os.RemoveAll(directory) == nil, nil
		})

		if err != nil {
			t.Errorf("remove %s: %v", directory, os.RemoveAll(directory))
		}
	})

	// Cleanup runs in reverse, so the agent has already been killed and cannot create another container.
	t.Cleanup(stack.discard)

	stack.build()

	var dashboard string

	if browser {
		stack.journals["browser"] = &journal{}
		dashboard = stack.dashboard()
	}

	stack.start(dashboard)

	return stack
}

// components returns the server and every agent that was started, by the names of their journals.
func (stack *stack) components() []string {
	return slices.DeleteFunc(slices.Sorted(maps.Keys(stack.journals)), func(name string) bool {
		return name != "server" && !strings.HasPrefix(name, "agent")
	})
}

func (stack *stack) build() {
	stack.t.Helper()

	buildOnce.Do(func() {
		shared, err := prepareShared(stack.root)

		if err != nil {
			buildError = err

			return
		}

		directory := filepath.Join(shared, "bin")

		if err := os.MkdirAll(directory, 0o700); err != nil {
			buildError = err

			return
		}

		ctx, cancel := context.WithTimeout(context.Background(), preparation)
		defer cancel()

		command := exec.CommandContext(
			ctx, "go", "build", "-tags=e2e", "-o", directory+string(filepath.Separator),
			"./cmd/runtime-server", "./cmd/runtime-agent", "./cmd/runtime",
		)

		command.Dir = stack.root

		buildOutput, buildError = command.CombinedOutput()
	})

	if buildError != nil {
		stack.t.Fatalf("build: %v\n%s", buildError, buildOutput)
	}
}

// dashboard builds the dashboard once and returns the shared bundle directory.
func (stack *stack) dashboard() string {
	stack.t.Helper()

	dashboardOnce.Do(func() {
		shared, err := prepareShared(stack.root)

		if err != nil {
			dashboardError = err

			return
		}

		directory := filepath.Join(shared, "dashboard")

		ctx, cancel := context.WithTimeout(context.Background(), preparation)
		defer cancel()

		command := exec.CommandContext(
			ctx, "pnpm", "exec", "vite", "build", "--logLevel", "warn", "--emptyOutDir", "--outDir", directory,
		)

		command.Dir = filepath.Join(stack.root, "web")
		command.Env = clean()
		dashboardOutput, dashboardError = command.CombinedOutput()

		if dashboardError == nil && len(dashboardOutput) > 0 {
			_, _ = os.Stderr.Write(dashboardOutput)
			_, _ = stack.journals["browser"].Write(dashboardOutput)
		}
	})

	if dashboardError != nil {
		stack.t.Fatalf("build dashboard: %v\n%s", dashboardError, dashboardOutput)
	}

	return filepath.Join(sharedDirectory, "dashboard")
}

// web runs a tool of the dashboard's workspace.
func (stack *stack) web(arguments ...string) {
	t := stack.t

	t.Helper()

	screenshots := filepath.Join(stack.root, ".data", "screenshots", "live", stack.name)
	results := filepath.Join(stack.root, ".data", "playwright-live", stack.name)

	for _, directory := range []string{screenshots, results} {
		if err := os.MkdirAll(directory, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	command := exec.CommandContext(stack.ctx, "pnpm", append([]string{"exec"}, arguments...)...)

	command.Dir = filepath.Join(stack.root, "web")
	command.Env = append(
		clean(), "LIVE_ADDRESS="+stack.address, "LIVE_EMAIL="+email, "LIVE_PASSWORD="+password,
		"LIVE_SETUP_TOKEN="+setup, "LIVE_REVIEWER_EMAIL="+reviewerEmail, "LIVE_REVIEWER_PASSWORD="+reviewerPassword,
		"LIVE_EXPORT="+filepath.Join(stack.directory, exported),
		"LIVE_HOLD="+filepath.Join(stack.directory, held),
		"LIVE_OUTPUT="+results, "LIVE_SCREENSHOTS="+screenshots,
	)

	output := io.MultiWriter(os.Stderr, stack.journals["browser"])

	command.Stdout = output
	command.Stderr = output

	if err := command.Run(); err != nil {
		printSnapshots(t, results)
		t.Fatalf("%v: %v", arguments, err)
	}
}

// printSnapshots writes the page snapshot of every failed live browser test to the test output.
func printSnapshots(t *testing.T, directory string) {
	t.Helper()

	err := filepath.WalkDir(directory, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if entry.IsDir() || entry.Name() != "error-context.md" {
			return nil
		}

		content, err := os.ReadFile(path)

		if err != nil {
			return err
		}

		relative, err := filepath.Rel(directory, path)

		if err != nil {
			return err
		}

		t.Logf("Playwright page snapshot %s:\n%s", relative, content)

		return nil
	})

	if err != nil {
		t.Logf("could not read Playwright page snapshots: %v", err)
	}
}

func (stack *stack) program(name string) string {
	if runtime.GOOS == "windows" {
		name += ".exe"
	}

	return filepath.Join(sharedDirectory, "bin", name)
}

// start gives the server an empty database, so that it applies every migration itself.
func (stack *stack) start(dashboard string) {
	t := stack.t

	t.Helper()

	postgresOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), preparation)

		defer cancel()

		postgresServer, postgresError = postgres.Run(
			ctx, "postgres:18-alpine", postgres.WithDatabase("runtime"), postgres.WithUsername("runtime"),
			postgres.WithPassword("test-only"), postgres.BasicWaitStrategies(),
			testcontainers.WithLabels(map[string]string{label: "true"}),
		)
	})

	if postgresError != nil {
		t.Fatalf("start PostgreSQL: %v", postgresError)
	}

	database := postgresServer
	suffix := make([]byte, 8)

	if _, err := rand.Read(suffix); err != nil {
		t.Fatal(err)
	}

	stack.database = database
	stack.databaseName = fmt.Sprintf("runtime_%x", suffix)

	if code, output, err := database.Exec(
		stack.ctx, []string{"createdb", "--username", "runtime", stack.databaseName},
	); err != nil {
		var content []byte

		if output != nil {
			content, _ = io.ReadAll(output)
		}

		t.Fatalf("create database %s: %v (exit %d)\n%s", stack.databaseName, err, code, content)
	}

	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), patience)

		defer cancel()

		if code, output, err := database.Exec(
			ctx, []string{"dropdb", "--username", "runtime", "--force", "--if-exists", stack.databaseName},
		); err != nil {
			var content []byte

			if output != nil {
				content, _ = io.ReadAll(output)
			}

			t.Errorf("drop database %s: %v (exit %d)\n%s", stack.databaseName, err, code, content)
		}
	})

	location, err := database.ConnectionString(stack.ctx, "sslmode=disable")

	if err != nil {
		t.Fatal(err)
	}

	parsed, err := url.Parse(location)

	if err != nil {
		t.Fatal(err)
	}

	parsed.Path = "/" + stack.databaseName
	location = parsed.String()

	master := make([]byte, 32)

	if _, err := rand.Read(master); err != nil {
		t.Fatal(err)
	}

	key := filepath.Join(stack.directory, "master.key")

	if err := os.WriteFile(key, []byte(base64.StdEncoding.EncodeToString(master)), 0o600); err != nil {
		t.Fatal(err)
	}

	listen := vacant(t)

	stack.address = "http://" + listen

	stack.serving = []string{
		"RUNTIME_DATABASE_URL=" + location,
		"RUNTIME_LISTEN=" + listen,
		"RUNTIME_PUBLIC_URL=" + stack.address,
		"RUNTIME_MASTER_KEY_FILE=" + key,
		"RUNTIME_SETUP_TOKEN=" + setup,
		"RUNTIME_LOG_LEVEL=debug",
		"RUNTIME_DASHBOARD_DIR=" + dashboard,
		"RUNTIME_ASSET_DIRECTORY=" + filepath.Join(stack.directory, "assets"),
	}

	stack.serve()
}

// serve starts the server, which may be repeated after it was killed, and waits until it answers.
func (stack *stack) serve() {
	stack.t.Helper()

	stack.server = stack.spawn("server", "runtime-server", nil, stack.serving)

	stack.wait("the server to become ready", func() (bool, error) {
		response, err := http.Get(stack.address + "/readyz")

		// The server refuses connections until it has migrated the database.
		if err == nil {
			return response.StatusCode == http.StatusNoContent, response.Body.Close()
		}

		return false, stack.ctx.Err()
	})
}

func vacant(t *testing.T) string {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")

	if err != nil {
		t.Fatal(err)
	}

	defer listener.Close()

	return listener.Addr().String()
}

// spawn starts a long-running process that is killed when the test ends.
func (stack *stack) spawn(name, program string, arguments, environment []string) *exec.Cmd {
	stack.t.Helper()

	command := exec.Command(stack.program(program), arguments...)

	command.Env = append(clean(), environment...)
	command.Stdout = stack.journals[name]
	command.Stderr = stack.journals[name]

	if err := command.Start(); err != nil {
		stack.t.Fatalf("start %s: %v", program, err)
	}

	stack.t.Cleanup(func() { kill(command) })

	return command
}

// kill ends a process without letting it finish anything, and may be repeated.
func kill(command *exec.Cmd) {
	if command.ProcessState != nil {
		return
	}

	_ = command.Process.Kill()
	_ = command.Wait()
}

// clean leaves out the developer's own settings.
func clean() []string {
	return slices.DeleteFunc(os.Environ(), func(pair string) bool { return strings.HasPrefix(pair, "RUNTIME_") })
}

// parallel runs independent top-level tests at once, up to the configured limit. The slot is held until every cleanup
// of the test has finished, so the next test does not reuse its host ports or output during cleanup.
func parallel(t *testing.T) {
	t.Helper()

	t.Parallel()

	parallelSlots <- struct{}{}

	t.Cleanup(func() { <-parallelSlots })
}

// ports gives each agent its own range of host ports within the stack's block, so agents on one Docker host never
// compete for the same ports.
func (stack *stack) ports(name string) string {
	stack.t.Helper()

	portMutex.Lock()

	defer portMutex.Unlock()

	if value, found := stack.agentRanges[name]; found {
		return value
	}

	offset := len(stack.agentRanges)

	if offset >= agentMost {
		stack.t.Fatalf("agent %s has no host port range left in this stack", name)
	}

	first := stack.portBase + offset*portWidth
	value := fmt.Sprintf("%d-%d", first, first+portWidth-1)

	stack.agentRanges[name] = value

	return value
}

// connect starts the agent on the same data directory each time.
func (stack *stack) connect(enrolment string) {
	stack.t.Helper()

	stack.agent = stack.attach("agent", enrolment, stack.extra...)
}

// attach starts an agent of its own machine, whose name is that of its data directory and journal and begins with
// "agent".
func (stack *stack) attach(name, enrolment string, settings ...string) *exec.Cmd {
	stack.t.Helper()

	if stack.journals[name] == nil {
		stack.journals[name] = &journal{}
	}

	return stack.spawn(name, "runtime-agent", []string{"run"}, append([]string{
		"RUNTIME_SERVER_URL=" + stack.address,
		"RUNTIME_ENROLMENT_TOKEN=" + enrolment,
		"RUNTIME_DATA_DIRECTORY=" + filepath.Join(stack.directory, name),
		"RUNTIME_AGENT_LABELS=region=au",
		"RUNTIME_PROVIDERS=docker,files",
		"RUNTIME_PORT_RANGE=" + stack.ports(name),
		"RUNTIME_TEST_HOLD=" + filepath.Join(stack.directory, held),
	}, settings...))
}

// run executes the command-line client and records what it printed.
func (stack *stack) run(input string, arguments ...string) outcome {
	stack.t.Helper()

	var output, failures bytes.Buffer

	command := exec.CommandContext(stack.ctx, stack.program("runtime"), arguments...)

	command.Env = append(
		clean(), "RUNTIME_CONFIG="+filepath.Join(stack.directory, stack.client), "RUNTIME_SERVER="+stack.address,
	)
	command.Stdin = strings.NewReader(input)
	command.Stdout = &output
	command.Stderr = &failures

	err := command.Run()

	var exit *exec.ExitError

	if err != nil && !errors.As(err, &exit) {
		stack.t.Fatalf("runtime %v: %v", arguments, err)
	}

	result := outcome{code: command.ProcessState.ExitCode(), output: output.String(), errors: failures.String()}

	fmt.Fprintf(stack.journals["client"], "$ %v\n%s%s", arguments, result.output, result.errors)

	return result
}

// refused runs the client and requires a refusal with a certain code.
func (stack *stack) refused(code string, arguments ...string) {
	stack.t.Helper()

	result := stack.run("", append(arguments, "-o", "json")...)

	if result.code == 0 || !strings.Contains(result.errors, code) {
		stack.t.Errorf("runtime %v exited %d without %s: %s", arguments, result.code, code, result.errors)
	}
}

// must runs the client, requires success, and decodes its JSON output.
func (stack *stack) must(input string, arguments ...string) document {
	stack.t.Helper()

	result := stack.run(input, append(arguments, "-o", "json")...)

	if result.code != 0 {
		stack.t.Fatalf("runtime %v exited %d:\n%s%s", arguments, result.code, result.output, result.errors)
	}

	return decode(stack.t, []byte(result.output))
}

// call sends an API request with the token and records the response.
func (stack *stack) call(method, path string, body any) (int, document) {
	stack.t.Helper()

	return stack.request(stack.token, method, path, body)
}

func (stack *stack) request(token, method, path string, body any) (int, document) {
	t := stack.t

	t.Helper()

	encoded, err := json.Marshal(body)

	if err != nil {
		t.Fatal(err)
	}

	request, err := http.NewRequestWithContext(
		stack.ctx, method, stack.address+"/api/v1"+path, bytes.NewReader(encoded),
	)

	if err != nil {
		t.Fatal(err)
	}

	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")

	response, err := http.DefaultClient.Do(request)

	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}

	defer response.Body.Close()

	content, err := io.ReadAll(response.Body)

	if err != nil {
		t.Fatal(err)
	}

	fmt.Fprintf(stack.journals["api"], "%s %s %d %v\n%s\n", method, path, response.StatusCode, response.Header, content)

	if len(content) == 0 || !strings.HasPrefix(response.Header.Get("Content-Type"), "application/json") {
		return response.StatusCode, document{}
	}

	return response.StatusCode, decode(t, content)
}

// get reads an API resource that must exist.
func (stack *stack) get(path string) document {
	stack.t.Helper()

	status, result := stack.call(http.MethodGet, path, nil)

	if status != http.StatusOK {
		stack.t.Fatalf("GET %s returned %d: %v", path, status, result)
	}

	return result
}

// document is a decoded JSON object. Reading an absent field yields an empty value.
type document map[string]any

func decode(t *testing.T, content []byte) document {
	t.Helper()

	var result document

	if err := json.Unmarshal(content, &result); err != nil {
		t.Fatalf("decode %q: %v", content, err)
	}

	return result
}

func (value document) text(name string) string {
	text, _ := value[name].(string)

	return text
}

func (value document) number(name string) int {
	number, _ := value[name].(float64)

	return int(number)
}

func (value document) object(name string) document {
	object, _ := value[name].(map[string]any)

	return object
}

func (value document) list(name string) []document {
	items, _ := value[name].([]any)
	list := make([]document, len(items))

	for index, item := range items {
		list[index], _ = item.(map[string]any)
	}

	return list
}

func (stack *stack) wait(subject string, check func() (bool, error)) {
	stack.t.Helper()

	if err := eventually(stack.ctx, patience, check); err != nil {
		stack.t.Fatalf("wait for %s: %v", subject, err)
	}
}

func eventually(ctx context.Context, limit time.Duration, check func() (bool, error)) error {
	limited, cancel := context.WithTimeout(ctx, limit)

	defer cancel()

	for {
		done, err := check()

		if err != nil || done {
			return err
		}

		select {
		case <-limited.Done():
			return limited.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// docker runs the Docker client and returns its output.
func (stack *stack) docker(arguments ...string) string {
	stack.t.Helper()

	output, err := exec.CommandContext(stack.ctx, "docker", arguments...).Output()

	if err != nil {
		stack.t.Fatalf("docker %v: %v", arguments, err)
	}

	return strings.TrimSpace(string(output))
}

// container returns the ID of the one container that runs an instance.
func (stack *stack) container(instance string) string {
	stack.t.Helper()

	listed := strings.Fields(stack.docker("ps", "--all", "--quiet", "--filter", filter(instance)))

	if len(listed) != 1 {
		stack.t.Fatalf("instance %s has containers %v, want one", instance, listed)
	}

	return listed[0]
}

func filter(instance string) string {
	return "label=com.vontask.runtime.instance=" + instance
}

// discard removes the containers of every instance that the agents have held and the networks they created, and no
// others.
func (stack *stack) discard() {
	instances, err := filepath.Glob(filepath.Join(stack.directory, "agent*", "instances", "*"))

	if err != nil {
		stack.t.Error(err)
	}

	for _, directory := range instances {
		instance := filepath.Base(directory)
		listed, err := exec.Command("docker", "ps", "--all", "--quiet", "--filter", filter(instance)).Output()

		if err != nil {
			stack.t.Errorf("list containers of %s: %v", instance, err)

			continue
		}

		for _, id := range strings.Fields(string(listed)) {
			if err := exec.Command("docker", "rm", "--force", "--volumes", id).Run(); err != nil {
				stack.t.Errorf("remove container %s: %v", id, err)
			}
		}
	}

	identities, err := filepath.Glob(filepath.Join(stack.directory, "agent*", "identity.json"))

	if err != nil {
		stack.t.Error(err)
	}

	for _, path := range identities {
		stack.disconnect(path)
	}
}

// disconnect removes the networks of the agent whose identity the file holds.
func (stack *stack) disconnect(path string) {
	content, err := os.ReadFile(path)

	var stored struct {
		Identity struct {
			AgentID string `json:"agentId"`
		} `json:"identity"`
	}

	if err := errors.Join(err, json.Unmarshal(content, &stored)); err != nil {
		stack.t.Errorf("read agent identity: %v", err)

		return
	}

	// An agent that never enrolled has created nothing.
	if stored.Identity.AgentID == "" {
		return
	}

	owner := "label=com.vontask.runtime.agent=" + stored.Identity.AgentID
	listed, err := exec.Command("docker", "network", "ls", "--quiet", "--filter", owner).Output()

	if err != nil {
		stack.t.Errorf("list networks: %v", err)
	}

	for _, id := range strings.Fields(string(listed)) {
		if err := exec.Command("docker", "network", "rm", id).Run(); err != nil {
			stack.t.Errorf("remove network %s: %v", id, err)
		}
	}
}
