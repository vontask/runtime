package agent

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"

	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/resolve"
)

// registryImage is removed again when the test had to pull it.
const registryImage = "registry:2.8.3"

// site runs a real agent with a real engine against the control plane held in memory.
type site struct {
	*rig
	docker   *Docker
	instance string
	stop     func()
	grace    time.Duration
}

func newSite(t *testing.T) *site {
	t.Helper()
	if testing.Short() {
		t.Skip("needs a Docker engine")
	}
	docker, err := NewDocker(testRanges, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := docker.Probe(t.Context()); err != nil {
		t.Skipf("no Docker engine: %v", err)
	}
	s := &site{rig: newRig(t), docker: docker, instance: fmt.Sprintf("test-%d", time.Now().UnixNano())}
	ensureTestImage(t, t.Context(), docker.engine, testImage)
	t.Cleanup(func() {
		if s.stop != nil {
			s.stop()
		}
		if err := docker.Remove(context.Background(), s.instance); err != nil {
			t.Error(err)
		}
		_ = docker.Close()
	})
	s.launch()

	return s
}

func (s *site) launch() {
	s.t.Helper()
	agent, err := New(Settings{
		Address: s.plane.server.URL, Token: "token", Directory: s.directory, Providers: []Provider{s.docker}, Substitute: resolve.Substitute, fault: s.trip, Grace: s.grace, Imports: s.imports,
		working: func(delta int) {
			s.working.Add(int32(delta))
			s.signals.notify()
		},
	})
	if err != nil {
		s.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- agent.Run(ctx) }()
	s.stop = func() {
		cancel()
		if err := <-done; err != nil {
			s.t.Error(err)
		}
		s.stop = nil
	}
}

func (s *site) wait(what string, condition func() bool) {
	s.t.Helper()
	for limit := time.Now().Add(90 * time.Second); !condition(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(limit) {
			s.t.Fatalf("timed out waiting until %s", what)
		}
	}
}

func (s *site) run(id string, kind protocol.Kind, source *protocol.Release) (result protocol.Result) {
	s.t.Helper()
	s.push(protocol.Operation{ID: id, InstanceID: s.instance, Kind: kind, Running: true, Release: source})
	s.wait("operation "+id+" ends", func() (found bool) {
		s.plane.with(func() { result, found = s.plane.results[id] })

		return found
	})

	return result
}

func (s *site) inspect() container.InspectResponse {
	s.t.Helper()
	items, err := s.docker.find(s.t.Context(), client.Filters{}.Add("label", labelInstance+"="+s.instance))
	if err != nil || len(items) != 1 {
		s.t.Fatalf("containers = %v, %v", items, err)
	}
	result, err := s.docker.engine.ContainerInspect(s.t.Context(), items[0].ID, client.ContainerInspectOptions{})
	if err != nil {
		s.t.Fatal(err)
	}

	return result.Container
}

func (s *site) script(id, script string, change func(*release.Workload)) *protocol.Release {
	return s.native(id, id, func(workload *release.Workload) {
		workload.Image, workload.StopSeconds = testImage, 1
		workload.Command = []string{"sh", "-c", script}
		change(workload)
	})
}

// Every limit is what the kernel applies to the container, and a volume keeps its content through a release that
// replaces the container and through the removal of the instance.
func TestDockerEnforcesLimitsAndKeepsVolumes(t *testing.T) {
	s := newSite(t)
	offered, err := s.docker.Enforce(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	limits := release.Limits{MemoryBytes: 64 << 20, SwapBytes: 16 << 20, CPUMillis: 750, Processes: 40, DiskBytes: 200 << 20}
	// Either the kernel applies a disk weight, or the release is refused before anything exists.
	if slices.Contains(offered, protocol.CapabilityTrafficLimit) {
		weighted := s.run("o0", protocol.KindDeploy, s.script("r0", "exec sleep 600", func(workload *release.Workload) { workload.Limits.IOWeight = 300 }))
		if weighted.Status == protocol.StatusSucceeded {
			limits.IOWeight = 300
		} else if weighted.Code != codeUnsupported || len(weighted.Events) > 2 {
			t.Fatalf("result = %+v", weighted)
		}
		if offered, err := s.docker.Enforce(t.Context()); err != nil || slices.Contains(offered, protocol.CapabilityTrafficLimit) != (limits.IOWeight > 0) {
			t.Errorf("limits = %v, %v", offered, err)
		}
	}
	const facts = "cd /sys/fs/cgroup && cat memory.max memory.swap.max pids.max cpu.max >/data/facts; "
	result := s.run("o1", protocol.KindDeploy, s.script("r1", facts+"echo saved >/data/world/level; exec sleep 600", func(workload *release.Workload) {
		workload.Limits = limits
		workload.Volumes = []release.Volume{{Name: "world", Mount: "/data/world"}}
	}))
	succeed(t, result)
	host := s.inspect().HostConfig
	if host.Memory != limits.MemoryBytes || host.MemorySwap != limits.MemoryBytes+limits.SwapBytes || host.NanoCPUs != 750_000_000 || *host.PidsLimit != 40 || int(host.BlkioWeight) != limits.IOWeight {
		t.Errorf("host configuration = %+v", host.Resources)
	}
	facts1 := strings.Fields(s.live(s.instance, "facts"))
	if want := []string{"67108864", "16777216", "40", "75000", "100000"}; !slices.Equal(facts1, want) {
		t.Errorf("the kernel applies %v, want %v", facts1, want)
	}
	saved := filepath.Join(s.directory, "volumes", s.instance, "world", "level")
	first := s.inspect().ID
	succeed(t, s.run("o2", protocol.KindDeploy, s.script("r2", "cat /world/level >/data/seen; exec sleep 600", func(workload *release.Workload) {
		workload.Volumes = []release.Volume{{Name: "world", Mount: "/world"}}
	})))
	if got := s.live(s.instance, "seen"); got != "saved\n" || s.inspect().ID == first {
		t.Errorf("the new container saw %q", got)
	}
	succeed(t, s.run("o3", protocol.KindRemove, nil))
	if content, err := os.ReadFile(saved); err != nil || string(content) != "saved\n" {
		t.Fatalf("volume = %q, %v", content, err)
	}
	// The agent restarts while it erases, and the next attempt completes the deletion.
	interrupted := make(chan struct{}, 1)
	s.stop()
	s.fault = func(step string) error {
		if step != "erase:volumes" {
			return nil
		}
		select {
		case interrupted <- struct{}{}:
		default:
		}

		return errors.New("the power failed")
	}
	s.launch()
	if result := s.run("o4", protocol.KindErase, nil); result.Status != protocol.StatusFailed || len(interrupted) != 1 {
		t.Fatalf("result = %+v", result)
	}
	s.stop()
	s.fault = nil
	s.launch()
	succeed(t, s.run("o5", protocol.KindErase, nil))
	if _, err := os.Stat(filepath.Dir(filepath.Dir(saved))); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the volume is still there: %v", err)
	}
}

func TestDockerRefusesMoreProcessorsThanTheMachineHas(t *testing.T) {
	s := newSite(t)
	result := s.run("o1", protocol.KindDeploy, s.script("r1", "exec sleep 600", func(workload *release.Workload) { workload.Limits.CPUMillis = 10_000_000 }))
	if result.Code != codeUnsupported || !strings.Contains(result.Message, "CPU limit") {
		t.Fatalf("result = %+v", result)
	}
}

// The application works until it is asked to fail, then crashes at every start. The agent restarts in the middle of the
// loop, and the application stays stopped after the limit in its policy.
func TestDockerStopsACrashLoop(t *testing.T) {
	s := newSite(t)
	const script = `echo run >>/data/runs; echo "password $P"; while [ ! -e /data/fail ]; do sleep 0.1; done; echo giving up; exit 7`
	succeed(t, s.run("o1", protocol.KindDeploy, s.script("r1", script, func(workload *release.Workload) {
		workload.Crash = &release.Crash{Restarts: 3}
	})))
	if policy := s.inspect().HostConfig.RestartPolicy.Name; policy != container.RestartPolicyDisabled {
		t.Errorf("the engine restarts the container as well: %s", policy)
	}
	runs := func() int { return strings.Count(s.live(s.instance, "runs"), "run") }
	s.stop()
	s.fault = func(step string) error {
		if step == "crash:record" && runs() == 2 {
			return errors.New("the power failed")
		}

		return nil
	}
	s.launch()
	if err := os.WriteFile(filepath.Join(s.directory, "instances", s.instance, "files", "fail"), nil, 0o666); err != nil {
		t.Fatal(err)
	}
	s.wait("the loop reaches the interruption", func() bool { return runs() == 2 && !s.inspect().State.Running })
	s.stop()
	s.fault = nil
	s.launch()
	var last protocol.Instance
	s.wait("the application is given up", func() (failed bool) {
		s.plane.with(func() {
			if report := s.plane.reports[len(s.plane.reports)-1]; len(report.Instances) == 1 {
				last = report.Instances[0]
				failed = last.State == protocol.StateFailed
			}
		})

		return failed && s.settled(s.instance).Halted == haltCrashes
	})
	if runs() != 4 || !strings.Contains(last.Message, "crash policy") {
		t.Errorf("runs = %d, instance = %+v", runs(), last)
	}
	seen := map[string]protocol.Crash{}
	s.wait("every crash is delivered", func() bool {
		for _, crash := range s.crashes() {
			seen[crash.ID] = crash
		}

		return len(seen) == 4
	})
	for _, crash := range seen {
		if crash.ExitCode != 7 || strings.Contains(crash.Output, "hunter2") || !strings.Contains(crash.Output, "password") || !strings.HasSuffix(crash.Output, "giving up") {
			t.Errorf("crash = %+v", crash)
		}
	}
}

func TestDockerReportsMemoryExhaustion(t *testing.T) {
	s := newSite(t)
	const script = `while [ ! -e /data/fail ]; do sleep 0.1; done; exec tail /dev/zero`
	succeed(t, s.run("o1", protocol.KindDeploy, s.script("r1", script, func(workload *release.Workload) {
		workload.Crash = &release.Crash{}
		workload.Limits.MemoryBytes = 32 << 20
	})))
	if err := os.WriteFile(filepath.Join(s.directory, "instances", s.instance, "files", "fail"), nil, 0o666); err != nil {
		t.Fatal(err)
	}
	s.wait("the crash is delivered", func() bool { return len(s.crashes()) == 1 })
	// Docker sometimes loses the kernel's event, so only what it reports can be expected here.
	reported := s.inspect().State.OOMKilled
	if !reported {
		t.Log("the engine did not report that memory was exhausted")
	}
	if crash := s.crashes()[0]; crash.MemoryExhausted != reported || crash.Restarted || crash.ExitCode != killed {
		t.Errorf("crash = %+v", crash)
	}
}

// Without a policy the engine restarts the application, and the exit is recorded all the same.
func TestDockerRecordsExitsThatTheEngineRestarts(t *testing.T) {
	s := newSite(t)
	const script = `while [ ! -e /data/fail ]; do sleep 0.1; done; rm /data/fail; echo giving up; exit 9`
	succeed(t, s.run("o1", protocol.KindDeploy, s.script("r1", script, func(*release.Workload) {})))
	if err := os.WriteFile(filepath.Join(s.directory, "instances", s.instance, "files", "fail"), nil, 0o666); err != nil {
		t.Fatal(err)
	}
	s.wait("the crash is delivered", func() bool { return len(s.crashes()) == 1 })
	if crash := s.crashes()[0]; crash.ExitCode != 9 || !crash.Restarted || crash.Output != "giving up" {
		t.Errorf("crash = %+v", crash)
	}
	s.wait("the engine restarted it", func() bool { return s.inspect().State.Running })
}

// An image comes from a registry that needs a password. Cleanup removes it once nothing uses it, and never an image
// that was already on the machine.
// unusedAddress returns a loopback address that nothing uses. Its port is below those that systems give to connections, one of
// which could otherwise take it before the container does.
func unusedAddress(t *testing.T) string {
	t.Helper()

	for offset := range 1000 {
		address := fmt.Sprintf("127.0.0.1:%d", 21000+(os.Getpid()+offset)%1000)

		if listener, err := net.Listen("tcp", address); err == nil {
			_ = listener.Close()

			return address
		}
	}

	t.Fatal("no port is free")

	return ""
}

func TestDockerPullsFromAPrivateRegistryAndCleansUp(t *testing.T) {
	s := newSite(t)
	s.stop()
	ctx, engine := t.Context(), s.docker.engine
	acquire := func(image string) {
		t.Helper()
		if err := acquireTestImage(ctx, engine, image, true); err != nil {
			t.Fatal(err)
		}
	}
	acquire(registryImage)
	acquire(testImage)
	const password = "registry-hunter2"
	directory := t.TempDir()
	if err := os.WriteFile(filepath.Join(directory, "htpasswd"), []byte("robot:$2a$05$Im.iVR9mpAr09WZ7Nhvs4uyhqE40u.FWjbUP/zLt7wMAqiqirSybe\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// The engine speaks plain HTTP only with its own loopback address, which on a desktop is that of a virtual machine.
	host := unusedAddress(t)
	created, err := engine.ContainerCreate(ctx, client.ContainerCreateOptions{
		Name: "vontask-registry-" + s.instance,
		Config: &container.Config{Image: registryImage, Env: []string{
			"REGISTRY_AUTH=htpasswd", "REGISTRY_AUTH_HTPASSWD_REALM=test", "REGISTRY_AUTH_HTPASSWD_PATH=/auth/htpasswd", "REGISTRY_HTTP_ADDR=" + host,
		}},
		HostConfig: &container.HostConfig{Binds: []string{directory + ":/auth:ro"}, NetworkMode: "host"},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = engine.ContainerRemove(context.Background(), created.ID, client.ContainerRemoveOptions{Force: true, RemoveVolumes: true})
	})
	if _, err := engine.ContainerStart(ctx, created.ID, client.ContainerStartOptions{}); err != nil {
		t.Fatal(err)
	}
	access := &protocol.Registry{Host: host, Username: "robot", Password: password}
	encoded, err := encodeAccess(*access)
	if err != nil {
		t.Fatal(err)
	}
	private := host + "/private/app:1"
	if _, err := engine.ImageTag(ctx, client.ImageTagOptions{Source: testImage, Target: private}); err != nil {
		t.Fatal(err)
	}
	s.wait("the registry accepts the image", func() bool {
		pushed, err := engine.ImagePush(ctx, private, client.ImagePushOptions{RegistryAuth: encoded})

		return err == nil && pushed.Wait(ctx) == nil
	})
	if _, err := engine.ImageRemove(ctx, private, client.ImageRemoveOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = engine.ImageRemove(context.Background(), private, client.ImageRemoveOptions{}) })

	s.launch()
	build := func(id string) *protocol.Release {
		return s.script(id, "exec sleep 600", func(workload *release.Workload) { workload.Image = private })
	}
	deploy := func(id string, source *protocol.Release, access *protocol.Registry) (result protocol.Result) {
		t.Helper()
		s.push(protocol.Operation{ID: id, InstanceID: s.instance, Kind: protocol.KindDeploy, Running: true, Release: source, Registry: access})
		s.wait("operation "+id+" ends", func() (found bool) {
			s.plane.with(func() { result, found = s.plane.results[id] })

			return found
		})

		return result
	}
	if result := deploy("o1", build("r1"), nil); result.Status != protocol.StatusFailed {
		t.Fatalf("result without access = %+v", result)
	}
	wrong := *access
	wrong.Password = "wrong-hunter2"
	if result := deploy("o2", build("r1"), &wrong); result.Status != protocol.StatusFailed || strings.Contains(fmt.Sprint(result), wrong.Password) {
		t.Fatalf("result with the wrong password = %+v", result)
	}
	succeed(t, deploy("o3", build("r1"), access))

	later := time.Now().Add(time.Hour)
	curate := func(needed map[string]bool) []string {
		t.Helper()
		removed, err := s.docker.Curate(ctx, needed, later)
		if err != nil {
			t.Fatal(err)
		}

		return removed
	}
	if removed := curate(nil); len(removed) != 0 {
		t.Errorf("removed %v although a container uses it", removed)
	}
	succeed(t, s.run("o4", protocol.KindRemove, nil))
	if removed := curate(map[string]bool{private: true}); len(removed) != 0 {
		t.Errorf("removed %v although a release needs it", removed)
	}
	if removed, err := s.docker.Curate(ctx, nil, time.Now().Add(-time.Hour)); err != nil || len(removed) != 0 {
		t.Errorf("removed %v too early: %v", removed, err)
	}
	if removed := curate(nil); !slices.Equal(removed, []string{private}) {
		t.Errorf("removed %v", removed)
	}
	if _, err := engine.ImageInspect(ctx, private); !errdefs.IsNotFound(err) {
		t.Errorf("the private image is still there: %v", err)
	}
	if _, err := engine.ImageInspect(ctx, testImage); err != nil {
		t.Errorf("an image that was not Runtime's is gone: %v", err)
	}
	// Somebody pulled the same reference again after its removal, which makes it theirs.
	if _, err := engine.ImageTag(ctx, client.ImageTagOptions{Source: testImage, Target: private}); err != nil {
		t.Fatal(err)
	}
	if removed := curate(nil); len(removed) != 0 {
		t.Errorf("removed %v, which somebody else tagged", removed)
	}
}

// Quarantine withdraws the ports of a running application, which keeps running, and readmission returns them.
func TestDockerQuarantineWithdrawsPorts(t *testing.T) {
	s := newSite(t)
	succeed(t, s.run("o1", protocol.KindDeploy, s.script("r1", "echo up >/data/index.html; exec httpd -f -p 8080 -h /data", func(workload *release.Workload) {
		workload.Ports = []release.Port{{Name: "web", Container: 8080}}
	})))
	before := s.inspect()
	address := ""
	for _, bindings := range before.NetworkSettings.Ports {
		for _, binding := range bindings {
			address = net.JoinHostPort("127.0.0.1", binding.HostPort)
		}
	}
	reachable := func() bool {
		client := http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
		response, err := client.Get("http://" + address)
		if err != nil {
			return false
		}
		defer response.Body.Close()

		return response.StatusCode == http.StatusOK
	}
	s.wait("the port answers", reachable)
	for range 2 {
		if err := s.docker.Quarantine(t.Context(), s.instance); err != nil {
			t.Fatal(err)
		}
	}
	if reachable() {
		t.Fatal("a quarantined instance answers")
	}
	for range 2 {
		if err := s.docker.Readmit(t.Context(), s.instance); err != nil {
			t.Fatal(err)
		}
	}
	s.wait("the port answers again", reachable)
	if after := s.inspect(); after.ID != before.ID || after.State.StartedAt != before.State.StartedAt {
		t.Fatal("the application was restarted")
	}

	// A stopped application is neither withdrawn nor started.
	if err := s.docker.Stop(t.Context(), s.instance); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(s.docker.Quarantine(t.Context(), s.instance), s.docker.Readmit(t.Context(), s.instance)); err != nil {
		t.Fatal(err)
	}
	if s.inspect().State.Running {
		t.Fatal("readmission started the application")
	}
}

func TestDockerPublishesOnOneAddressAndUsesNameServers(t *testing.T) {
	s := newSite(t)
	s.docker.Consult([]netip.Addr{netip.MustParseAddr("10.0.0.53")})
	source := s.release("r1", "r1", "one")
	source.Manifest.Workload = release.Workload{
		Image: testImage, Command: []string{"sleep", "600"}, Mount: "/data",
		Ports: []release.Port{{Name: "game", Container: 8080, Address: "127.0.0.1"}, {Name: "web", Container: 8081}},
	}
	var err error
	if _, source.Digest, err = release.EncodeManifest(source.Manifest); err != nil {
		t.Fatal(err)
	}
	succeed(t, s.run("o1", protocol.KindDeploy, source))
	host := s.inspect().HostConfig
	for name, want := range map[string]string{"8080/tcp": "127.0.0.1", "8081/tcp": "0.0.0.0"} {
		bindings := host.PortBindings[network.MustParsePort(name)]
		if len(bindings) != 1 || bindings[0].HostIP.String() != want {
			t.Errorf("%s is published on %v, want %s", name, bindings, want)
		}
	}
	if len(host.DNS) != 1 || host.DNS[0].String() != "10.0.0.53" {
		t.Errorf("name servers = %v", host.DNS)
	}
	observed, err := s.docker.Observe(t.Context(), s.instance)
	if err != nil || len(observed.Ports) != 2 {
		t.Fatalf("observed = %+v, %v", observed, err)
	}
	address, err := newProber(s.docker.engine, "192.0.2.1").reach(t.Context(), "game", observed, "")
	if want := net.JoinHostPort("127.0.0.1", strconv.Itoa(observed.Ports[0].Host)); err != nil || address != want {
		t.Errorf("address = %s, %v, want %s", address, err, want)
	}
}

// The image has neither user, so their names and homes can only come from Runtime. A user that it has stays as it is.
func TestDockerDescribesTheWorkloadsUser(t *testing.T) {
	s := newSite(t)
	for index, item := range []struct{ user, want string }{
		{"4321:4322", "container:x:4321:4322::/data:/bin/sh"}, {"4323", "container:x:4323:0::/data:/bin/sh"}, {"0:0", "root:x:0:0:root:/root:/bin/sh"},
	} {
		id := strconv.Itoa(index)
		source := s.script("r"+id, "echo \"$(whoami) $(head -n 1 /etc/passwd)\" > /data/user"+id+"; exec sleep 600", func(workload *release.Workload) { workload.User = item.user })
		succeed(t, s.run("o"+id, protocol.KindDeploy, source))
		name, _, _ := strings.Cut(item.want, ":")
		s.wait("the application names its user "+item.want, s.contains("user"+id, name+" "+item.want))
	}
}

func TestStoppedDeploymentNeedsNoFreePort(t *testing.T) {
	s := newSite(t)
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	source := s.script("r1", "exec sleep 600", func(workload *release.Workload) {
		workload.Ports = []release.Port{{Name: "game", Container: 8080, Host: listener.Addr().(*net.TCPAddr).Port, Address: "127.0.0.1"}}
	})
	if result := s.run("o1", protocol.KindDeploy, source); result.Status != protocol.StatusFailed || result.Code != codeConflict {
		t.Fatalf("a running application got a port that is in use: %+v", result)
	}
	s.push(protocol.Operation{ID: "o2", InstanceID: s.instance, Kind: protocol.KindDeploy, Release: source})
	succeed(t, s.finished("o2"))
}
