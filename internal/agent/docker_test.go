package agent

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/resolve"
)

const testImage = "busybox:1.37.0"

func TestSocketProbeRejectsProxyThatCloses(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	hold := make(chan bool, 2)
	hold <- false
	hold <- true
	go func() {
		for keep := range hold {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			if !keep {
				_ = connection.Close()
			}
		}
	}()
	defer close(hold)
	address := listener.Addr().String()
	if probeSocket(context.Background(), address) == nil {
		t.Error("a connection closed at once counted as ready")
	}
	if err := probeSocket(context.Background(), address); err != nil {
		t.Errorf("a silent open connection was rejected: %v", err)
	}
}

func TestWorkloadValidation(t *testing.T) {
	docker := &Docker{}
	port := release.Port{Name: "web", Container: 80}
	for name, workload := range map[string]release.Workload{
		"no image":          {Mount: "/data"},
		"no mount":          {Image: "x"},
		"root mount":        {Image: "x", Mount: "/data/.."},
		"port range":        {Image: "x", Mount: "/data", Ports: []release.Port{{Name: "web", Container: 70000}}},
		"protocol":          {Image: "x", Mount: "/data", Ports: []release.Port{{Name: "web", Container: 80, Protocol: "sctp?"}}},
		"readiness port":    {Image: "x", Mount: "/data", Ports: []release.Port{port}, Readiness: release.Readiness{Kind: "tcp", Port: "other"}},
		"unknown readiness": {Image: "x", Mount: "/data", Readiness: release.Readiness{Kind: "exec"}},
	} {
		if err := docker.Prepare(context.Background(), Spec{Workload: workload}); err == nil || !strings.Contains(err.Error(), ErrWorkload.Error()) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestDockerDeploysAndRollsBack(t *testing.T) {
	if testing.Short() {
		t.Skip("needs a Docker engine")
	}
	docker, err := NewDocker(testRanges, "")
	if err != nil {
		t.Fatal(err)
	}
	defer docker.Close()
	ctx := context.Background()
	if _, err := docker.Probe(ctx); err != nil {
		t.Skipf("no Docker engine: %v", err)
	}
	_, err = docker.engine.ImageInspect(ctx, testImage)
	pulled := errdefs.IsNotFound(err)

	r := newRig(t)
	instance := fmt.Sprintf("test-%d", time.Now().UnixNano())
	agent, err := New(Settings{
		Address: r.plane.server.URL, Token: "token", Directory: r.directory, Providers: []Provider{docker}, Substitute: resolve.Substitute,
	})
	if err != nil {
		t.Fatal(err)
	}
	running, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- agent.Run(running) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
		if err := docker.Remove(ctx, instance); err != nil {
			t.Error(err)
		}
		if pulled {
			_, _ = docker.engine.ImageRemove(ctx, testImage, client.ImageRemoveOptions{})
		}
	})

	build := func(id, content string, serve bool) *protocol.Release {
		source := r.release(id, testImage, content)
		workload := &source.Manifest.Workload
		workload.Command = []string{"sh", "-c", "exec httpd -f -p 8080 -h /data"}
		if !serve {
			workload.Command = []string{"sleep", "600"}
		}
		workload.Ports = []release.Port{{Name: "web", Container: 8080}}
		workload.Readiness = release.Readiness{Kind: "http", Port: "web", Path: "/app.yml", TimeoutSeconds: 20}
		if !serve {
			workload.Readiness.TimeoutSeconds = 4
		}
		workload.Metrics = &release.Metrics{Port: "web", Path: "/app.yml", Values: map[string]release.Metric{"second": {}}}
		source.Manifest.Format = release.FormatMetrics
		workload.StopSeconds = 1
		workload.Resources = release.Resources{MemoryBytes: 64 << 20, CPUMillis: 500}
		_, source.Digest, err = release.EncodeManifest(source.Manifest)
		if err != nil {
			t.Fatal(err)
		}

		return source
	}
	run := func(id string, kind protocol.Kind, source *protocol.Release) protocol.Result {
		t.Helper()
		r.push(protocol.Operation{ID: id, InstanceID: instance, Kind: kind, Running: true, Release: source})
		limit := time.Now().Add(2 * time.Minute)
		for time.Now().Before(limit) {
			var result protocol.Result
			var ok bool
			r.plane.with(func() { result, ok = r.plane.results[id] })
			if ok {
				return result
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("operation %s did not finish", id)

		return protocol.Result{}
	}
	fetch := func(result protocol.Result) string {
		t.Helper()
		if result.Instance == nil || !result.Instance.Ready || len(result.Instance.Ports) != 1 || result.Instance.Ports[0].Host == 0 {
			t.Fatalf("instance = %+v", result.Instance)
		}
		response, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/app.yml", result.Instance.Ports[0].Host))
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		content, _ := io.ReadAll(response.Body)

		return string(content)
	}
	inspect := func() container.InspectResponse {
		t.Helper()
		items, err := docker.find(ctx, client.Filters{}.Add("label", labelInstance+"="+instance))
		if err != nil || len(items) != 1 {
			t.Fatalf("containers = %v, %v", items, err)
		}
		result, err := docker.engine.ContainerInspect(ctx, items[0].ID, client.ContainerInspectOptions{})
		if err != nil {
			t.Fatal(err)
		}

		return result.Container
	}

	first := run("o1", protocol.KindDeploy, build("r1", "first ${password}", true))
	succeed(t, first)
	if got := fetch(first); got != "first hunter2" {
		t.Fatalf("content = %q", got)
	}
	created := inspect()
	if created.HostConfig.RestartPolicy.Name != container.RestartPolicyUnlessStopped || created.HostConfig.Memory != 64<<20 || created.HostConfig.NanoCPUs != 500_000_000 {
		t.Errorf("host configuration = %+v", created.HostConfig)
	}
	if len(created.Mounts) != 1 || created.Mounts[0].Destination != "/data" {
		t.Errorf("mounts = %+v", created.Mounts)
	}
	if !slices.Contains(created.Config.Env, "P=hunter2") {
		t.Error("the environment was not substituted")
	}

	second := run("o2", protocol.KindDeploy, build("r2", "second 7", true))
	succeed(t, second)
	if got := fetch(second); got != "second 7" {
		t.Fatalf("content = %q", got)
	}
	if inspect().ID != created.ID {
		t.Error("a file change recreated the container")
	}
	// The agent reads the port that the machine publishes, with its real clock.
	for limit := time.Now().Add(time.Minute); ; time.Sleep(100 * time.Millisecond) {
		if metrics := agent.figures(); len(metrics) == 1 && metrics[0].Value != nil && *metrics[0].Value == 7 {
			break
		} else if time.Now().After(limit) {
			t.Fatalf("metrics = %+v", metrics)
		}
	}

	third := run("o3", protocol.KindDeploy, build("r3", "third", false))
	if third.Status != protocol.StatusFailed || !third.RolledBack || third.Instance.ReleaseID != "r2" {
		t.Fatalf("result = %+v", third)
	}
	if got := fetch(third); got != "second 7" {
		t.Fatalf("content after rollback = %q", got)
	}

	succeed(t, run("o4", protocol.KindStop, nil))
	stopped := inspect()
	if stopped.State.Running || stopped.HostConfig.RestartPolicy.Name != container.RestartPolicyDisabled {
		t.Errorf("state = %+v, policy = %+v", stopped.State, stopped.HostConfig.RestartPolicy)
	}
	fourth := run("o5", protocol.KindStart, nil)
	succeed(t, fourth)
	if got := fetch(fourth); got != "second 7" {
		t.Fatalf("content after start = %q", got)
	}
	succeed(t, run("o6", protocol.KindRemove, nil))
	if items, err := docker.find(ctx, client.Filters{}.Add("label", labelInstance+"="+instance)); err != nil || len(items) != 0 {
		t.Fatalf("containers = %v, %v", items, err)
	}
}
