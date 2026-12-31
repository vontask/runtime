package agent

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"

	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

func amount(value int64) *int64 { return &value }

func span(value time.Duration) *time.Duration { return &value }

func TestRatesNeedTwoSamplesOfTheSameProcess(t *testing.T) {
	origin := time.Now()
	earlier := Sample{Process: "a", Taken: origin, Processor: span(time.Second), Received: amount(100), Sent: amount(50)}
	current := Sample{
		Process: "a", Taken: origin.Add(10 * time.Second), Processor: span(6 * time.Second), Received: amount(1100), Sent: amount(50),
	}

	processor, received, sent := current.since(earlier)
	if *processor != 500 || *received != 100 || *sent != 0 {
		t.Fatalf("got %d, %d, and %d", *processor, *received, *sent)
	}

	restarted := current
	restarted.Process = "b"
	reset := current
	reset.Processor, reset.Received = span(0), amount(1)
	backwards := current
	backwards.Taken = origin.Add(-time.Second)
	for name, pair := range map[string][2]Sample{
		"first sample": {current, {}}, "other process": {restarted, earlier}, "clock went back": {backwards, earlier},
	} {
		if processor, received, sent := pair[0].since(pair[1]); processor != nil || received != nil || sent != nil {
			t.Errorf("%s: a rate was invented", name)
		}
	}
	if processor, received, sent := reset.since(earlier); processor != nil || received != nil || sent == nil {
		t.Error("counters that went back must be unknown on their own")
	}
}

func TestContainerStatisticsKeepUnknownApart(t *testing.T) {
	if sample := convertStats("a", container.StatsResponse{}); sample.Processor != nil || sample.Memory != nil || sample.Received != nil {
		t.Fatalf("got %+v from an empty answer", sample)
	}

	stats := container.StatsResponse{OSType: "linux", Networks: map[string]container.NetworkStats{"a": {RxBytes: 1, TxBytes: 2}, "b": {RxBytes: 3}}}
	stats.CPUStats.CPUUsage.TotalUsage = 5
	stats.MemoryStats.Usage = 100
	stats.MemoryStats.Stats = map[string]uint64{"inactive_file": 30}
	sample := convertStats("a", stats)
	if *sample.Memory != 70 || *sample.Processor != 5 || *sample.Received != 4 || *sample.Sent != 2 {
		t.Fatalf("got %+v", sample)
	}

	stats.OSType, stats.MemoryStats.Stats = "windows", nil
	stats.MemoryStats.PrivateWorkingSet = 40
	if sample := convertStats("a", stats); *sample.Processor != 500 || *sample.Memory != 40 {
		t.Fatalf("got %+v from Windows", sample)
	}
}

func TestSumFilesDoesNotFollowLinks(t *testing.T) {
	directory, outside := t.TempDir(), t.TempDir()
	for path, size := range map[string]int{
		filepath.Join(directory, "a"): 10, filepath.Join(directory, "sub", "b"): 5, filepath.Join(outside, "c"): 1000,
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Windows needs a privilege for links.
	_ = os.Symlink(outside, filepath.Join(directory, "link"))

	if total, err := sumFiles(context.Background(), directory, weightLimit); err != nil || total != 15 {
		t.Fatalf("got %d and %v", total, err)
	}
	if _, err := sumFiles(context.Background(), filepath.Join(directory, "missing"), weightLimit); err == nil {
		t.Fatal("a missing directory has no size")
	}
	stopped, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := sumFiles(stopped, directory, weightLimit); err == nil {
		t.Fatal("an interrupted walk has no size")
	}
}

func TestReportsCarryMeasurementsAndUnknowns(t *testing.T) {
	r := newRig(t)
	r.start()
	succeed(t, r.deploy("op-1", r.release("one", "image:1", "one")))

	var machine, instance *protocol.Usage
	r.latest(func(report protocol.Report) bool {
		for _, item := range report.Usage {
			if item.InstanceID == "" {
				machine = &item
			} else {
				instance = &item
			}
		}

		// The first measurement can precede the deployment, when there is nothing to weigh yet.
		return instance != nil && instance.DiskBytes != nil && *instance.DiskBytes > 0 && machine.CPUMillis != nil
	})
	if instance == nil || instance.DiskBytes == nil || *instance.DiskBytes == 0 || instance.Source != "docker" {
		t.Fatalf("got %+v for the instance", instance)
	}
	// This provider has no counters.
	if instance.CPUMillis != nil || instance.MemoryBytes != nil || instance.ReceivedRate != nil {
		t.Fatalf("got %+v from a provider that measures nothing", instance)
	}
	if machine == nil || machine.MemoryTotal == nil || machine.DiskTotal == nil || *machine.MemoryBytes > *machine.MemoryTotal ||
		machine.CPUMillis == nil || machine.Source != protocol.SourceMachine {
		t.Fatalf("got %+v for the machine", machine)
	}
}

func TestMetricsNameNoInstance(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	listener.Close()

	r := newRig(t)
	r.metrics = address
	r.start()
	succeed(t, r.deploy("op-1", r.release("one", "image:1", "one")))
	r.latest(func(report protocol.Report) bool {
		return len(report.Instances) == 1 && report.Instances[0].State == protocol.StateRunning
	})

	response, err := http.Get("http://" + address + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	content, _ := io.ReadAll(response.Body)
	for _, line := range []string{
		"runtime_agent_connected 1", `runtime_agent_instances{state="running"} 1`,
		`runtime_agent_operations_total{kind="deploy",status="succeeded"} 1`, `runtime_agent_provider_available{provider="docker"} 1`,
	} {
		if !strings.Contains(string(content), line+"\n") {
			t.Errorf("the metrics lack %q:\n%s", line, content)
		}
	}
	for _, name := range []string{"op-1", "\"agent\"", "\"host\"", "image:1"} {
		if strings.Contains(string(content), name) {
			t.Errorf("the metrics name %s", name)
		}
	}
}

func TestDockerMeasuresRunningContainers(t *testing.T) {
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
	docker.Attach("usage-test")
	spec := Spec{
		Instance: "usage-test", Owner: "usage-test", Name: "usage-test", Directory: t.TempDir(),
		Workload: release.Workload{
			Image: testImage, Mount: "/data", Command: []string{"sh", "-c", "while true; do :; done"},
			Resources: release.Resources{MemoryBytes: 64 << 20, CPUMillis: 500}, StopSeconds: 1,
		},
	}
	t.Cleanup(func() {
		if err := docker.Remove(ctx, spec.Instance); err != nil {
			t.Error(err)
		}
	})
	if err := docker.Prepare(ctx, spec); err != nil {
		t.Fatal(err)
	}
	if err := docker.Ensure(ctx, spec); err != nil {
		t.Fatal(err)
	}
	if samples, err := docker.Measure(ctx); err != nil || samples[spec.Instance].Processor != nil {
		t.Fatalf("a stopped container was measured: %+v %v", samples, err)
	}
	if err := docker.Start(ctx, spec.Instance); err != nil {
		t.Fatal(err)
	}

	read := func() Sample {
		t.Helper()
		samples, err := docker.Measure(ctx)
		if err != nil {
			t.Fatal(err)
		}

		return samples[spec.Instance]
	}
	earlier := read()
	time.Sleep(3 * time.Second)
	current := read()
	processor, received, sent := current.since(earlier)
	// The loop uses all of the half core it may have.
	if processor == nil || *processor < 250 || *processor > 750 {
		t.Fatalf("got %v, want about 500 thousandths of a core", processor)
	}
	if current.Memory == nil || *current.Memory < 1 || *current.Memory > 64<<20 || received == nil || sent == nil {
		t.Fatalf("got %+v", current)
	}

	other, err := NewDocker(testRanges, "")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	other.Attach("somebody-else")
	if samples, err := other.Measure(ctx); err != nil || samples[spec.Instance].Taken != (time.Time{}) {
		t.Fatalf("another agent's container was measured: %+v %v", samples, err)
	}
}
