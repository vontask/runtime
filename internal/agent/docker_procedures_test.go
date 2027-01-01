package agent

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"

	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

// engineImage runs a second engine, whose restart affects nothing else.
const engineImage = "docker:29-dind"

func (s *site) operating(id, script string, change func(*release.Workload)) *protocol.Release {
	source := s.script(id, script, change)
	source.Manifest.Format = release.FormatOperating
	var err error
	if _, source.Digest, err = release.EncodeManifest(source.Manifest); err != nil {
		s.t.Fatal(err)
	}

	return source
}

func (s *site) send(id string, attempt int, source *protocol.Release) {
	s.push(protocol.Operation{ID: id, Attempt: attempt, InstanceID: s.instance, Kind: protocol.KindDeploy, Running: true, Release: source})
}

func (s *site) finished(id string) (result protocol.Result) {
	s.t.Helper()
	s.wait("operation "+id+" ends", func() (found bool) {
		s.plane.with(func() { result, found = s.plane.results[id] })

		return found
	})

	return result
}

func (s *site) traces() []container.Summary {
	s.t.Helper()
	items, err := s.docker.traces(s.t.Context(), s.instance, "")
	if err != nil {
		s.t.Fatal(err)
	}

	return items
}

func (s *site) contains(name, text string) func() bool {
	return func() bool { return strings.Contains(s.live(s.instance, name), text) }
}

// A real installation is limited, leaves nothing behind when it fails, starts over when the agent is interrupted, and
// becomes live only as a whole.
func TestDockerInstallsAsAWhole(t *testing.T) {
	s := newSite(t)
	install := func(script string) func(*release.Workload) {
		return func(workload *release.Workload) {
			workload.Install = &release.Procedure{
				Script: script, Environment: map[string]string{"TOKEN": "${password}"}, TimeoutSeconds: 60,
				Limits: release.Limits{MemoryBytes: 64 << 20, Processes: 50}, Mount: "/mnt/server",
			}
		}
	}
	application := "cat /data/server.jar >/data/seen; exec sleep 600"
	failed := s.run("o1", protocol.KindDeploy, s.operating("r1", application, install("echo half >server.jar; echo using $TOKEN; exit 4")))
	if failed.Code != codeInstall || !strings.Contains(failed.Message, "code 4") || len(s.traces()) != 0 || s.live(s.instance, "server.jar") != "" {
		t.Fatalf("result = %+v", failed)
	}
	if text := fmt.Sprintf("%+v", failed.Events); strings.Contains(text, "hunter2") || !strings.Contains(text, "using [redacted]") {
		t.Fatalf("events = %s", text)
	}
	link := "ln -s server.jar latest"
	if runtime.GOOS == "windows" {
		// Its programs cannot read the links that a container leaves in a shared directory.
		link = "true"
	}
	// The agent under test may not be root, and then could not delete a folder of the container's root.
	slow := `umask 0; ls -A; echo begun; cat /sys/fs/cgroup/memory.max /sys/fs/cgroup/pids.max >limits; mkdir -p plugins/empty; ` +
		`printf whole >server.jar; ` + link + `; sleep 3; echo ended`
	source := s.operating("r2", application, install(slow))
	s.send("o2", 1, source)
	s.wait("the installation runs", func() bool { return len(s.traces()) == 1 && s.traces()[0].State == container.StateRunning })
	first := s.traces()[0].ID
	s.stop()
	s.launch()
	s.send("o2", 2, source)
	s.wait("the installation starts over", func() bool { items := s.traces(); return len(items) == 1 && items[0].ID != first })
	succeed(t, s.finished("o2"))
	if s.live(s.instance, "server.jar") != "whole" || s.live(s.instance, "limits") != "67108864\n50\n" || len(s.traces()) != 0 {
		t.Fatalf("limits = %q, traces = %v", s.live(s.instance, "limits"), s.traces())
	}
	s.wait("the application sees its files", s.contains("seen", "whole"))
	files := filepath.Join(s.directory, "instances", s.instance, "files")
	if info, err := os.Stat(filepath.Join(files, "plugins", "empty")); err != nil || !info.IsDir() {
		t.Fatalf("an empty folder is missing: %v", err)
	}
	if err := os.WriteFile(filepath.Join(files, "server.jar"), []byte("broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	succeed(t, s.run("o3", protocol.KindReinstall, nil))
	if s.live(s.instance, "server.jar") != "whole" || !s.inspect().State.Running {
		t.Fatal("a reinstallation did not repair the application")
	}
}

// A procedure container gets its own command, user, and CPU limit, and its result becomes live only after it exits.
func TestDockerProcedureHonoursCommandUserAndCPU(t *testing.T) {
	s := newSite(t)
	const body = "umask 0; id -u > user.txt; printf built > server.jar; sleep 3"
	source := s.operating("r1", "exec sleep 600", func(workload *release.Workload) {
		workload.Install = &release.Procedure{
			Image: testImage, Command: []string{"/bin/sh", "-e"}, Script: body, User: "1000:1000",
			Mount: "/mnt/server", TimeoutSeconds: 60,
			Limits: release.Limits{MemoryBytes: 64 << 20, CPUMillis: 250, Processes: 50},
		}
	})
	s.send("o1", 1, source)
	s.wait("the installation runs", func() bool {
		items := s.traces()

		return len(items) == 1 && items[0].State == container.StateRunning
	})
	items := s.traces()
	if len(items) != 1 {
		t.Fatalf("containers = %v", items)
	}
	inspected, err := s.docker.engine.ContainerInspect(t.Context(), items[0].ID, client.ContainerInspectOptions{})
	if err != nil {
		t.Fatal(err)
	}
	config := inspected.Container.Config
	host := inspected.Container.HostConfig
	if config == nil || config.User != "1000:1000" || !slices.Equal(config.Entrypoint, []string{"/bin/sh"}) ||
		len(config.Cmd) != 3 || config.Cmd[0] != "-e" || config.Cmd[1] != "-c" || config.Cmd[2] != body {
		t.Fatalf("container config = %+v", config)
	}
	if host == nil || host.NanoCPUs != 250_000_000 || host.Memory != 64<<20 || host.PidsLimit == nil || *host.PidsLimit != 50 {
		t.Fatalf("host config = %+v", host)
	}
	succeed(t, s.finished("o1"))
	if s.live(s.instance, "user.txt") != "1000\n" || s.live(s.instance, "server.jar") != "built" || len(s.traces()) != 0 {
		t.Fatalf("user = %q, jar = %q, containers = %v",
			s.live(s.instance, "user.txt"), s.live(s.instance, "server.jar"), s.traces())
	}
}

// An upgrade goes on while the agent is away, and the next attempt waits for the same run instead of starting another.
func TestDockerContinuesAnUpgrade(t *testing.T) {
	s := newSite(t)
	s.stop()
	s.grace = time.Millisecond
	s.launch()
	volumes := []release.Volume{{Name: "world", Mount: "/world"}}
	succeed(t, s.run("o1", protocol.KindDeploy, s.operating("r1", "echo old >/world/level; exec sleep 600", func(workload *release.Workload) {
		workload.Volumes = volumes
	})))
	s.wait("the old release has written", func() bool {
		content, _ := os.ReadFile(filepath.Join(s.directory, "volumes", s.instance, "world", "level"))

		return string(content) == "old\n"
	})
	source := s.operating("r2", "cat /world/level >/data/seen; exec sleep 600", func(workload *release.Workload) {
		workload.Volumes = volumes
		workload.Upgrade = &release.Procedure{Script: "echo run >>/world/runs; echo converting; sleep 4; echo new >/world/level", TimeoutSeconds: 60}
	})
	s.send("o2", 1, source)
	s.wait("the upgrade runs", func() bool { return len(s.traces()) == 1 && s.traces()[0].State == container.StateRunning })
	if s.inspect().State.Running {
		t.Fatal("the application runs during its upgrade")
	}
	s.stop()
	s.launch()
	s.send("o2", 2, source)
	result := s.finished("o2")
	succeed(t, result)
	s.wait("the new release reads the converted data", s.contains("seen", "new"))
	runs, _ := os.ReadFile(filepath.Join(s.directory, "volumes", s.instance, "world", "runs"))
	if string(runs) != "run\n" || len(s.traces()) != 0 || !strings.Contains(fmt.Sprintf("%+v", result.Events), "converting") {
		t.Fatalf("runs = %q, events = %+v", runs, result.Events)
	}
}

// The application is ready when it says so, and stops when it is asked to on its own console.
func TestDockerSpeaksTheApplicationsLanguage(t *testing.T) {
	s := newSite(t)
	const script = `printf '\033[33mstarting\033[0m\n'; sleep 2; printf '\033[32mDone (1.2s)!\033[0m For help\n'; ` +
		`trap 'echo signal >/data/end' TERM; while read line; do echo "got $line" >/data/end; [ "$line" = stop ] && exit 0; done`
	began := time.Now()
	succeed(t, s.run("o1", protocol.KindDeploy, s.operating("r1", script, func(workload *release.Workload) {
		workload.StopSeconds = 20
		workload.Stop = release.Halt{Input: "stop"}
		workload.Readiness = release.Readiness{Kind: release.ReadyConsole, Pattern: `^Done \([0-9.]+s\)! For help`, TimeoutSeconds: 30}
	})))
	if waited := time.Since(began); waited < 2*time.Second {
		t.Fatalf("it was ready after %s", waited)
	}
	succeed(t, s.run("o2", protocol.KindStop, nil))
	if end := s.live(s.instance, "end"); end != "got stop\n" || s.inspect().State.ExitCode != 0 {
		t.Fatalf("end = %q", end)
	}
	succeed(t, s.run("o3", protocol.KindDeploy, s.operating("r2", `trap 'echo interrupted >/data/end; exit 0' INT; while :; do sleep 0.1; done`, func(workload *release.Workload) {
		workload.StopSeconds = 20
		workload.Stop = release.Halt{Signal: "SIGINT"}
	})))
	succeed(t, s.run("o4", protocol.KindStop, nil))
	if end := s.live(s.instance, "end"); end != "interrupted\n" {
		t.Fatalf("end = %q", end)
	}
	result := s.run("o5", protocol.KindDeploy, s.operating("r3", "echo nothing; exec sleep 600", func(workload *release.Workload) {
		workload.Readiness = release.Readiness{Kind: release.ReadyConsole, Pattern: "never", TimeoutSeconds: 2}
	}))
	if result.Code != codeStart || !result.RolledBack {
		t.Fatalf("result = %+v", result)
	}
}

// Exits are found afterwards when nobody was there to see them, and stops that were asked for are not among them.
func TestDockerRecordsExitsWhileTheAgentIsAway(t *testing.T) {
	s := newSite(t)
	const script = `while [ ! -e /data/fail ]; do sleep 0.1; done; rm /data/fail; echo giving up; exit 9`
	succeed(t, s.run("o1", protocol.KindDeploy, s.script("r1", script, func(*release.Workload) {})))
	succeed(t, s.run("o2", protocol.KindRestart, nil))
	s.wait("the agent has recorded what it knows", func() bool {
		_, err := os.Stat(filepath.Join(s.directory, "exits.json"))

		return err == nil
	})
	s.stop()
	if err := os.WriteFile(filepath.Join(s.directory, "instances", s.instance, "files", "fail"), nil, 0o666); err != nil {
		t.Fatal(err)
	}
	s.wait("the engine restarts it", func() bool { return s.inspect().RestartCount == 1 })
	s.launch()
	s.wait("the exit is delivered", func() bool { return len(s.crashes()) > 0 })
	for _, crash := range s.crashes() {
		if crash.ID != s.crashes()[0].ID || crash.ExitCode != 9 || !crash.Restarted || crash.Output != "giving up" {
			t.Errorf("crash = %+v", crash)
		}
	}
}

// An engine that restarts stops its containers. That is not a crash, whereas an exit before it is one.
func TestDockerDistinguishesAnEngineRestart(t *testing.T) {
	if testing.Short() {
		t.Skip("needs a Docker engine")
	}
	ctx := t.Context()
	outer, err := NewDocker(testRanges, "")
	if err != nil {
		t.Fatal(err)
	}
	defer outer.Close()
	if _, err := outer.Probe(ctx); err != nil {
		t.Skipf("no Docker engine: %v", err)
	}
	inner := startEngine(ctx, t, outer)
	spec := Spec{Instance: "nested", Directory: "/srv", Workload: release.Workload{
		Image: testImage, Mount: "/data", StopSeconds: 1, Crash: &release.Crash{Restarts: 3},
		Command: []string{"sh", "-c", "trap 'exit 143' TERM; while [ ! -e /data/fail ]; do sleep 0.1; done; rm /data/fail; exit 5"},
	}}
	begin := func() {
		t.Helper()
		for _, step := range []func() error{
			func() error { return inner.Prepare(ctx, spec) }, func() error { return inner.Ensure(ctx, spec) }, func() error { return inner.Start(ctx, spec.Instance) },
		} {
			if err := step(); err != nil {
				t.Fatal(err)
			}
		}
	}
	ended := func() (exit *Exit) {
		t.Helper()
		eventually(t, "the application has exited", func() bool {
			var err error
			exit, err = inner.Examine(ctx, spec.Instance)

			return err == nil && exit != nil
		})

		return exit
	}
	begin()
	created, err := outer.engine.ExecCreate(ctx, engineName(t), client.ExecCreateOptions{Cmd: []string{"touch", "/srv/fail"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := outer.engine.ExecStart(ctx, created.ID, client.ExecStartOptions{Detach: true}); err != nil {
		t.Fatal(err)
	}
	if exit := ended(); exit.Severed || exit.Code != 5 {
		t.Fatalf("a crash was reported as %+v", exit)
	}
	begin()
	if _, err := outer.engine.ContainerRestart(ctx, engineName(t), client.ContainerRestartOptions{}); err != nil {
		t.Fatal(err)
	}
	if exit := ended(); !exit.Severed {
		t.Fatalf("a restart of the engine was reported as %+v", exit)
	}
}

// engineName includes the process, because several checkouts can test against one engine at the same time.
func engineName(t *testing.T) string {
	return fmt.Sprintf("vontask-test-engine-%s-%d", strings.ToLower(t.Name()), os.Getpid())
}

func freePort(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	_, port, _ := net.SplitHostPort(listener.Addr().String())

	return port
}

func eventually(t *testing.T, what string, condition func() bool) {
	t.Helper()
	for limit := time.Now().Add(90 * time.Second); !condition(); time.Sleep(100 * time.Millisecond) {
		if time.Now().After(limit) {
			t.Fatalf("timed out waiting until %s", what)
		}
	}
}

func startEngine(ctx context.Context, t *testing.T, outer *Docker) *Docker {
	t.Helper()
	if _, err := outer.engine.ImageInspect(ctx, engineImage); errdefs.IsNotFound(err) {
		response, err := outer.engine.ImagePull(ctx, engineImage, client.ImagePullOptions{})
		if err == nil {
			err = response.Wait(ctx)
		}
		if err != nil {
			t.Skipf("the image of a second engine is not available: %v", err)
		}
		t.Cleanup(func() {
			_, _ = outer.engine.ImageRemove(context.Background(), engineImage, client.ImageRemoveOptions{})
		})
	}
	port := network.MustParsePort("2375/tcp")
	created, err := outer.engine.ContainerCreate(ctx, client.ContainerCreateOptions{
		Name: engineName(t),
		Config: &container.Config{
			Image: engineImage, Env: []string{"DOCKER_TLS_CERTDIR="}, ExposedPorts: network.PortSet{port: {}},
		},
		// The port stays the same when the container restarts.
		HostConfig: &container.HostConfig{Privileged: true, PortBindings: network.PortMap{port: {{HostPort: freePort(t)}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = outer.engine.ContainerRemove(context.Background(), created.ID, client.ContainerRemoveOptions{Force: true, RemoveVolumes: true})
	})
	if _, err := outer.engine.ContainerStart(ctx, created.ID, client.ContainerStartOptions{}); err != nil {
		t.Fatal(err)
	}
	result, err := outer.engine.ContainerInspect(ctx, created.ID, client.ContainerInspectOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("DOCKER_HOST", "tcp://127.0.0.1:"+result.Container.HostConfig.PortBindings[port][0].HostPort)
	t.Setenv("DOCKER_TLS_VERIFY", "")
	inner, err := NewDocker(testRanges, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = inner.Close() })
	eventually(t, "the second engine answers", func() bool { _, err := inner.Probe(ctx); return err == nil })

	return inner
}
