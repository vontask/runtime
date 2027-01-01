package agent

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

// TestMain lets the test binary stand in for a program that a hook runs.
func TestMain(m *testing.M) {
	switch os.Getenv("RUNTIME_HOOK_PHASE") {
	case "":
		code := m.Run()
		cleanupTestImages()
		os.Exit(code)
	case release.PhaseValidate:
		time.Sleep(time.Minute)
	default:
		for _, variable := range os.Environ() {
			if !strings.HasPrefix(strings.ToUpper(variable), "PATH") {
				fmt.Println(variable)
			}
		}
		fmt.Println(strings.Join(os.Args[1:], "|"))
	}
}

// balancer answers HTTP hooks and remembers them in order.
type balancer struct {
	mutex  sync.Mutex
	server *httptest.Server
	log    []string
	answer func(phase string, request *http.Request) (int, string)
}

func newBalancer(r *rig) *balancer {
	fake := &balancer{}
	fake.server = httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		phase := strings.TrimPrefix(request.URL.Path, "/")
		fake.mutex.Lock()
		fake.log = append(fake.log, phase)
		answer := fake.answer
		fake.mutex.Unlock()
		status, body := http.StatusOK, "done"
		if answer != nil {
			status, body = answer(phase, request)
		}
		writer.WriteHeader(status)
		_, _ = io.WriteString(writer, body)
	}))
	r.t.Cleanup(fake.server.Close)
	r.destinations = []Destination{{Prefix: netip.MustParsePrefix("127.0.0.1/32")}}

	return fake
}

func (fake *balancer) respond(answer func(phase string, request *http.Request) (int, string)) {
	fake.mutex.Lock()
	defer fake.mutex.Unlock()
	fake.answer = answer
}

func (fake *balancer) take() []string {
	fake.mutex.Lock()
	defer fake.mutex.Unlock()
	taken := fake.log
	fake.log = nil

	return taken
}

func (fake *balancer) hooks(prefix string) release.Hooks {
	hook := func(phase string) *release.Hook {
		return &release.Hook{Kind: release.HookHTTP, URL: fake.server.URL + "/" + prefix + phase, TimeoutSeconds: 3600}
	}

	return release.Hooks{Drain: hook("drain"), Validate: hook("validate"), Restore: hook("restore")}
}

func failing(phases ...string) func(string, *http.Request) (int, string) {
	return func(phase string, _ *http.Request) (int, string) {
		if slices.Contains(phases, phase) {
			return http.StatusTeapot, "refused hunter2"
		}

		return http.StatusOK, ""
	}
}

func (r *rig) hooked(id, image, content string, hooks release.Hooks) *protocol.Release {
	r.t.Helper()
	source := r.release(id, image, content)
	source.Manifest.Format = release.FormatHooks
	source.Manifest.Workload.Hooks = hooks
	var err error
	if _, source.Digest, err = release.EncodeManifest(source.Manifest); err != nil {
		r.t.Fatal(err)
	}

	return source
}

func (r *rig) act(id string, kind protocol.Kind) protocol.Result {
	r.t.Helper()
	r.push(protocol.Operation{ID: id, Kind: kind})

	return r.result(id)
}

func passages(result protocol.Result) []string {
	var found []string
	for _, event := range result.Events {
		if event.Hook != nil && event.Hook.State != protocol.PassageStarted {
			found = append(found, fmt.Sprintf("%s %s %s %d", event.Hook.Phase, event.Hook.State, event.Hook.Code, event.Hook.Try))
		}
	}

	return found
}

func equal(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("%s = %q, want %q", what, got, want)
	}
}

func TestHooksSurroundEveryStop(t *testing.T) {
	r := newRig(t)
	balancer := newBalancer(r)
	r.start()
	var states []string
	balancer.respond(func(phase string, request *http.Request) (int, string) {
		if request.Header.Get("Runtime-Hook-Phase") != phase || request.Header.Get("Runtime-Instance-Id") != "i1" ||
			!strings.HasPrefix(request.Header.Get("Runtime-Operation-Id"), "o") {
			t.Errorf("the %s request does not identify its instance: %v", phase, request.Header)
		}
		r.engine.with(func() { states = append(states, fmt.Sprint(phase, " ", r.engine.processes["i1"].running)) })

		return http.StatusOK, "password=hunter2 " + base64.StdEncoding.EncodeToString([]byte("hunter2"))
	})
	first := r.deploy("o1", r.hooked("r1", "one", "first", balancer.hooks("")))
	succeed(t, first)
	equal(t, "hooks of the first deployment", balancer.take(), []string{"validate", "restore"})
	equal(t, "passages", passages(first), []string{"validate succeeded  1", "restore succeeded  1"})
	succeed(t, r.deploy("o2", r.hooked("r2", "two", "second", balancer.hooks(""))))
	equal(t, "hooks of an update", balancer.take(), []string{"drain", "validate", "restore"})
	succeed(t, r.act("o3", protocol.KindRestart))
	equal(t, "hooks of a restart", balancer.take(), []string{"drain", "validate", "restore"})
	succeed(t, r.act("o4", protocol.KindStop))
	succeed(t, r.act("o5", protocol.KindStart))
	equal(t, "hooks of a stop and a start", balancer.take(), []string{"drain", "validate", "restore"})
	succeed(t, r.act("o6", protocol.KindStart))
	equal(t, "hooks of an unnecessary start", balancer.take(), nil)
	removed := r.act("o7", protocol.KindRemove)
	succeed(t, removed)
	equal(t, "hooks of a removal", balancer.take(), []string{"drain"})
	if slices.ContainsFunc(states, func(state string) bool { return strings.HasSuffix(state, "false") }) {
		t.Fatalf("a hook ran while the application was stopped: %v", states)
	}
	encoded := base64.StdEncoding.EncodeToString([]byte("hunter2"))
	if text := fmt.Sprintf("%+v %+v", first, removed) + r.logs.String(); strings.Contains(text, "hunter2") || strings.Contains(text, encoded) || !strings.Contains(text, "password=[redacted]") {
		t.Fatalf("output was not redacted: %s", text)
	}
}

func TestFailedDrainLeavesTheApplicationRunning(t *testing.T) {
	r := newRig(t)
	balancer := newBalancer(r)
	r.start()
	succeed(t, r.deploy("o1", r.hooked("r1", "one", "first", balancer.hooks(""))))
	history := r.engine.history()
	balancer.take()
	balancer.respond(failing("drain"))
	for id, kind := range map[string]protocol.Kind{"o2": protocol.KindRestart, "o3": protocol.KindStop} {
		result := r.act(id, kind)
		if result.Status != protocol.StatusFailed || result.Code != codeDrain || !result.Instance.Ready || strings.Contains(result.Message, "hunter2") {
			t.Fatalf("result = %+v", result)
		}
		equal(t, "hooks", balancer.take(), []string{"drain", "restore"})
	}
	result := r.deploy("o4", r.hooked("r2", "two", "second", balancer.hooks("")))
	if result.Code != codeDrain || result.Instance.ReleaseID != "r1" || !result.Instance.Ready {
		t.Fatalf("result = %+v", result)
	}
	equal(t, "history", r.engine.history(), history)
	balancer.take()

	// A release with a working hook replaces one whose hook is broken, and a tolerated failure does not stop anything.
	succeed(t, r.deploy("o5", r.hooked("r3", "three", "third", balancer.hooks("new-"))))
	equal(t, "hooks of the repair", balancer.take(), []string{"new-drain", "new-validate", "new-restore"})
	balancer.respond(failing("drain"))
	lenient := balancer.hooks("")
	lenient.Drain.OnFailure = release.FailureContinue
	succeed(t, r.deploy("o6", r.hooked("r4", "four", "fourth", lenient)))
	succeed(t, r.deploy("o7", r.hooked("r5", "five", "fifth", balancer.hooks("new-"))))
	balancer.respond(failing("new-drain"))
	succeed(t, r.act("o8", protocol.KindRemove))
}

func TestFailedValidationRollsBackWithoutTraffic(t *testing.T) {
	r := newRig(t)
	balancer := newBalancer(r)
	r.start()
	succeed(t, r.deploy("o1", r.hooked("r1", "one", "first", balancer.hooks("old-"))))
	balancer.take()
	balancer.respond(failing("new-validate"))
	result := r.deploy("o2", r.hooked("r2", "two", "second", balancer.hooks("new-")))
	if result.Code != codeValidate || !result.RolledBack || result.Instance.ReleaseID != "r1" || !result.Instance.Ready {
		t.Fatalf("result = %+v", result)
	}
	equal(t, "hooks", balancer.take(), []string{"new-drain", "new-validate", "old-restore"})

	// The restored release has no hooks of its own, so the ones that took the traffic away return it.
	balancer.respond(nil)
	succeed(t, r.deploy("o3", r.release("r3", "three", "third")))
	equal(t, "hooks", balancer.take(), nil)
	balancer.respond(failing("new-validate"))
	result = r.deploy("o4", r.hooked("r4", "four", "fourth", balancer.hooks("new-")))
	if !result.RolledBack || result.Instance.ReleaseID != "r3" || !result.Instance.Ready {
		t.Fatalf("result = %+v", result)
	}
	equal(t, "hooks", balancer.take(), []string{"new-drain", "new-validate", "new-restore"})
}

func TestFailedRestoreWithholdsReadiness(t *testing.T) {
	r := newRig(t)
	balancer := newBalancer(r)
	r.start()
	succeed(t, r.deploy("o1", r.hooked("r1", "one", "first", balancer.hooks(""))))
	balancer.take()
	balancer.respond(failing("restore"))
	result := r.act("o2", protocol.KindRestart)
	if result.Code != codeRestore || result.Instance.Ready || result.Instance.State != protocol.StateRunning || result.Instance.Message == "" {
		t.Fatalf("result = %+v", result)
	}
	r.pass(4 * protocol.ReportInterval)
	equal(t, "hooks", balancer.take(), []string{"drain", "validate", "restore"})
	r.latest(func(report protocol.Report) bool { return len(report.Instances) == 1 && !report.Instances[0].Ready })

	balancer.respond(nil)
	succeed(t, r.act("o3", protocol.KindStart))
	equal(t, "hooks", balancer.take(), []string{"validate", "restore"})
	r.latest(func(report protocol.Report) bool { return report.Instances[0].Ready })
	if count(r.engine.history(), "stop one") != 1 {
		t.Fatalf("history = %v", r.engine.history())
	}
}

func TestRepeatableHookIsRetried(t *testing.T) {
	r := newRig(t)
	balancer := newBalancer(r)
	r.start()
	hooks := balancer.hooks("")
	hooks.Validate.Repeatable, hooks.Validate.Retries = true, 2
	attempts := 0
	balancer.respond(func(phase string, _ *http.Request) (int, string) {
		if phase == "validate" {
			if attempts++; attempts < 3 {
				return http.StatusServiceUnavailable, ""
			}
		}

		return http.StatusOK, ""
	})
	result := r.deploy("o1", r.hooked("r1", "one", "first", hooks))
	succeed(t, result)
	equal(t, "passages", passages(result), []string{
		"validate failed hook_failed 1", "validate failed hook_failed 2", "validate succeeded  3", "restore succeeded  1",
	})
}

func TestCancellationDuringDrainReturnsTraffic(t *testing.T) {
	r := newRig(t)
	balancer := newBalancer(r)
	r.start()
	succeed(t, r.deploy("o1", r.hooked("r1", "one", "first", balancer.hooks(""))))
	balancer.take()
	reached := make(chan struct{}, 1)
	balancer.respond(func(phase string, request *http.Request) (int, string) {
		if phase == "drain" {
			reached <- struct{}{}
			<-request.Context().Done()
		}

		return http.StatusOK, ""
	})
	r.push(protocol.Operation{ID: "o2", Kind: protocol.KindDeploy, Running: true, Release: r.hooked("r2", "two", "second", balancer.hooks(""))})
	r.until("the drain hook runs", arrived(reached))
	r.plane.with(func() { r.plane.cancel["o2"] = true })
	result := r.result("o2")
	if result.Status != protocol.StatusCancelled || !result.Instance.Ready || result.Instance.ReleaseID != "r1" {
		t.Fatalf("result = %+v", result)
	}
	equal(t, "hooks", balancer.take(), []string{"drain", "restore"})
	if slices.Contains(r.engine.history(), "stop one") {
		t.Fatalf("history = %v", r.engine.history())
	}
}

func TestHookTimeoutEndsTheHook(t *testing.T) {
	r := newRig(t)
	r.commands = map[string]string{"check": os.Args[0]}
	r.start()
	hooks := release.Hooks{Validate: &release.Hook{Kind: release.HookCommand, Command: []string{"check"}, TimeoutSeconds: 2}}
	began := time.Now()
	result := r.deploy("o1", r.hooked("r1", "one", "first", hooks))
	if result.Code != codeValidate || result.Instance.State != protocol.StateStopped {
		t.Fatalf("result = %+v", result)
	}
	equal(t, "passages", passages(result), []string{"validate failed hook_timed_out 1"})
	if time.Since(began) > 30*time.Second {
		t.Fatal("the program outlived its timeout")
	}
}

func TestCommandHookRunsOnlyWhatTheAgentAllows(t *testing.T) {
	t.Setenv("RUNTIME_ENROLMENT_TOKEN", "agent-only")
	hooks := release.Hooks{Restore: &release.Hook{Kind: release.HookCommand, Command: []string{"attach", "a b", "$HOME", "${password}"}}}

	r := newRig(t)
	r.start()
	result := r.deploy("o1", r.hooked("r1", "one", "first", hooks))
	if result.Code != codeRefused || len(r.engine.history()) != 0 {
		t.Fatalf("result = %+v", result)
	}

	r = newRig(t)
	r.commands = map[string]string{"attach": os.Args[0]}
	r.start()
	result = r.deploy("o1", r.hooked("r1", "one", "first", hooks))
	succeed(t, result)
	text := fmt.Sprintf("%+v", result.Events)
	for _, wanted := range []string{"RUNTIME_INSTANCE_ID=i1", "RUNTIME_OPERATION_ID=o1", "RUNTIME_INSTANCE_NAME=lobby", "a b|$HOME|[redacted]"} {
		if !strings.Contains(text, wanted) {
			t.Errorf("%q is missing from %s", wanted, text)
		}
	}
	if strings.Contains(text, "agent-only") || strings.Contains(text, "hunter2") {
		t.Fatalf("the program saw the agent's environment, or a secret leaked: %s", text)
	}
}

// crash runs an update whose hook is interrupted, restarts the agent, and returns the second attempt's result.
func crash(t *testing.T, r *rig, balancer *balancer, phase string, hooks release.Hooks) (protocol.Result, []string) {
	t.Helper()
	var mutex sync.Mutex
	dead := false
	r.fault = func(step string) error {
		mutex.Lock()
		defer mutex.Unlock()
		if step == "hook:"+phase && len(balancer.peek()) > 0 {
			dead = true
		}
		if dead {
			return errors.New("the process has ended")
		}

		return nil
	}
	stop := r.start()
	succeed(t, r.deploy("o1", r.hooked("r1", "one", "first", release.Hooks{})))
	balancer.note("armed")
	source := r.hooked("r2", "two", "second", hooks)
	r.push(protocol.Operation{ID: "o2", Kind: protocol.KindDeploy, Running: true, Release: source})
	r.until("the hook is interrupted", func() bool {
		mutex.Lock()
		defer mutex.Unlock()

		return dead
	})
	stop()
	r.plane.with(func() { delete(r.plane.results, "o2") })
	if err := os.RemoveAll(filepath.Join(r.directory, "outbox")); err != nil {
		t.Fatal(err)
	}
	balancer.take()
	r.fault = nil
	r.start()
	r.push(protocol.Operation{ID: "o2", Attempt: 2, Kind: protocol.KindDeploy, Running: true, Release: source})

	return r.result("o2"), balancer.take()
}

func (fake *balancer) peek() []string {
	fake.mutex.Lock()
	defer fake.mutex.Unlock()

	return slices.Clone(fake.log)
}

func (fake *balancer) note(entry string) {
	fake.mutex.Lock()
	defer fake.mutex.Unlock()
	fake.log = append(fake.log, entry)
}

func TestInterruptedHookRunsAgainOnlyWhenRepeatable(t *testing.T) {
	for _, phase := range []string{release.PhaseDrain, release.PhaseValidate, release.PhaseRestore} {
		for _, repeatable := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s repeatable=%t", phase, repeatable), func(t *testing.T) {
				r := newRig(t)
				balancer := newBalancer(r)
				hooks := balancer.hooks("")
				for _, item := range []*release.Hook{hooks.Drain, hooks.Validate, hooks.Restore} {
					item.Repeatable = repeatable
				}
				result, log := crash(t, r, balancer, phase, hooks)
				if repeated := slices.Contains(log, phase); repeated != repeatable {
					t.Fatalf("repeated = %t, hooks = %v, result = %+v", repeated, log, result)
				}
				if repeatable {
					succeed(t, result)
					if !result.Instance.Ready || result.Instance.ReleaseID != "r2" {
						t.Fatalf("result = %+v", result)
					}

					return
				}
				for _, item := range release.ListPhases() {
					if count(log, item) > 1 {
						t.Fatalf("hooks = %v", log)
					}
				}
				if result.Status != protocol.StatusFailed || result.Instance.ReleaseID != "r1" || result.Instance.State != protocol.StateRunning {
					t.Fatalf("result = %+v", result)
				}
			})
		}
	}
}

// The agent stops between draining and stopping the application, and the control plane does not come back.
func TestTrafficReturnsWithoutTheControlPlane(t *testing.T) {
	r := newRig(t)
	balancer := newBalancer(r)
	stop := r.start()
	succeed(t, r.deploy("o1", r.hooked("r1", "one", "first", balancer.hooks(""))))
	balancer.take()
	wait, reached, _ := gate()
	r.engine.with(func() { r.engine.onStart = func(ctx context.Context, _ string) error { return wait(ctx) } })
	r.push(protocol.Operation{ID: "o2", Kind: protocol.KindRestart})
	r.until("the restart begins", arrived(reached))
	r.plane.with(func() { r.plane.down = true })
	stop()
	equal(t, "hooks", balancer.take(), []string{"drain"})
	r.engine.with(func() { r.engine.onStart = nil })
	r.start()
	var log []string
	r.until("traffic returns", func() bool {
		log = append(log, balancer.take()...)

		return slices.Contains(log, "restore")
	})
	equal(t, "hooks", log, []string{"validate", "restore"})
	r.plane.with(func() { r.plane.down = false })
	r.latest(func(report protocol.Report) bool { return report.Instances[0].Ready })
}

type talker struct {
	*engine
	lines []string
}

func (fake *talker) Capabilities() []protocol.Capability {
	return append(fake.engine.Capabilities(), protocol.CapabilityConsole)
}

func (fake *talker) Send(_ context.Context, _, line string) error {
	fake.with(func() { fake.lines = append(fake.lines, line) })

	return nil
}

func TestConsoleHookNeedsTheCapability(t *testing.T) {
	hooks := release.Hooks{Restore: &release.Hook{Kind: release.HookConsole, Input: "open ${password}"}}
	r := newRig(t)
	r.start()
	if result := r.deploy("o1", r.hooked("r1", "one", "first", hooks)); result.Code != codeRefused {
		t.Fatalf("result = %+v", result)
	}

	r = newRig(t)
	provider := &talker{engine: r.engine}
	r.provider = provider
	r.start()
	succeed(t, r.deploy("o1", r.hooked("r1", "one", "first", hooks)))
	provider.with(func() { equal(t, "lines", provider.lines, []string{"open hunter2"}) })
	hooks.Restore.Input = "open ${password}\nstop"
	if result := r.deploy("o2", r.hooked("r2", "one", "second", hooks)); result.Code != codeRefused || !result.Instance.Ready {
		t.Fatalf("result = %+v", result)
	}
}

func TestRequestsCannotReachGuardedAddresses(t *testing.T) {
	agent := &Agent{}
	for _, address := range []string{
		"127.0.0.1", "127.9.9.9", "::1", "0.0.0.0", "::", "169.254.169.254", "fe80::1", "fd00:ec2::254", "100.100.100.200",
		"168.63.129.16", "192.0.0.192", "224.0.0.1", "::ffff:127.0.0.1", "64:ff9b::7f00:1", "2002:a9fe:a9fe::1", "255.255.255.255",
	} {
		if err := agent.reach(netip.MustParseAddr(address), "80"); !errors.Is(err, errRefused) {
			t.Errorf("%s: err = %v", address, err)
		}
	}
	for _, address := range []string{"10.1.2.3", "192.168.250.250", "203.0.113.9", "2001:db8::1"} {
		if err := agent.reach(netip.MustParseAddr(address), "80"); err != nil {
			t.Errorf("%s: err = %v", address, err)
		}
	}
	allowed, err := ParseDestinations("127.0.0.1:8080, ::1, 169.254.0.0/16")
	if err != nil {
		t.Fatal(err)
	}
	agent.settings.Destinations = allowed
	for target, permitted := range map[string]bool{"127.0.0.1:8080": true, "127.0.0.1:8081": false, "[::1]:9": true, "169.254.1.1:80": true, "127.0.0.2:8080": false} {
		both := netip.MustParseAddrPort(target)
		if err := agent.reach(both.Addr(), fmt.Sprint(both.Port())); (err == nil) != permitted {
			t.Errorf("%s: err = %v", target, err)
		}
	}
}

func TestRequestChecksNamesAndIgnoresRedirects(t *testing.T) {
	visited := false
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/target" {
			visited = true
		}
		http.Redirect(writer, request, "/target", http.StatusFound)
	}))
	defer server.Close()
	address, _ := url.Parse(server.URL)
	hook := release.Hook{Kind: release.HookHTTP, URL: "http://localhost:" + address.Port() + "/start"}
	agent := &Agent{}
	if err := agent.request(context.Background(), hook, &tail{}); !errors.Is(err, errRefused) {
		t.Fatalf("a name reached loopback: %v", err)
	}
	agent.settings.Destinations, _ = ParseDestinations("127.0.0.0/8,::1")
	if err := agent.request(context.Background(), hook, &tail{}); err == nil || !strings.Contains(err.Error(), "302") || visited {
		t.Fatalf("err = %v, visited = %t", err, visited)
	}
}

func TestOutputIsBoundedAndClean(t *testing.T) {
	output := &tail{}
	secret := "line one\nsecond \"part\""
	_, _ = output.Write([]byte("a\x1b[31m hun\x00ter2 " + url.QueryEscape(secret) + " second \"part\" \xff"))
	if text := output.text([]string{"hunter2", secret}); text != "a[31m [redacted] [redacted] [redacted]" {
		t.Fatalf("text = %q", text)
	}
	output = &tail{}
	content := strings.Repeat("x", capture-3) + "hunter2"
	if written, err := output.Write([]byte(content)); written != len(content) || err != nil {
		t.Fatalf("written = %d, %v", written, err)
	}
	if text := output.text([]string{"hunter2"}); strings.Contains(text, "hun") || len(text) > capture {
		t.Fatalf("a split secret was kept: %q", text[len(text)-10:])
	}
	if text := shorten(strings.Repeat("é", excerpt), excerpt+1); len(text) > excerpt+4 {
		t.Fatalf("length = %d", len(text))
	}
}

func TestCommandConfiguration(t *testing.T) {
	location, err := filepath.Abs("drain")
	if err != nil {
		t.Fatal(err)
	}
	commands, err := ParseCommands(" drain=" + location)
	if err != nil || commands["drain"] != location {
		t.Fatalf("commands = %v, %v", commands, err)
	}
	invalid := []string{"drain", "drain=relative", "Dr ain=" + location, "a=" + location + ",a=" + location}
	if runtime.GOOS == "windows" {
		invalid = append(invalid, "a="+location+".cmd")
	}
	for _, text := range invalid {
		if _, err := ParseCommands(text); err == nil {
			t.Errorf("%q was accepted", text)
		}
	}
}
