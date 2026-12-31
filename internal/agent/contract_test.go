package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

// bench is what the contract needs to know about one provider.
type bench struct {
	provider Provider
	// other is the same provider for a second agent, or nil when a provider keeps no records of its own.
	other Provider
	// manifest describes an HTTP server on the instance's files. A variant differs only in what needs a new object.
	manifest func(variant string) release.Manifest
	// directory holds the files of a provider that does not supply any.
	directory string
	// settled ends caches of observed state.
	settled time.Duration
}

// testContract runs every rule that applies to the capabilities a provider declares. Each provider must pass it.
func testContract(t *testing.T, b bench) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	t.Cleanup(cancel)
	provider := b.provider
	if b.other == nil {
		b.other = provider
	}
	_, supplies := provider.(Supplier)
	_, holds := provider.(Holder)
	_, adopts := provider.(Adopter)
	_, speaks := provider.(Console)
	_, tells := provider.(Teller)
	_, oversees := provider.(Overseer)
	_, performs := provider.(Performer)
	for capability, able := range map[protocol.Capability]bool{
		protocol.CapabilityDirectory: supplies, protocol.CapabilityHold: holds,
		protocol.CapabilityAdoption: adopts, protocol.CapabilityConsole: speaks,
		protocol.CapabilityOutput: tells, protocol.CapabilityCrashes: oversees,
		protocol.CapabilityProcedures: performs,
	} {
		if hasCapability(provider, capability) != able {
			t.Errorf("the %s capability does not agree with the methods", capability)
		}
	}
	instance := fmt.Sprintf("contract-%d", time.Now().UnixNano())
	provider.Attach("one-" + instance)
	if _, err := provider.Probe(ctx); err != nil {
		t.Fatal(err)
	}
	if !hasCapability(provider, protocol.CapabilityLifecycle) {
		testUnsupported(ctx, t, provider, instance)

		return
	}

	invalid := b.manifest("")
	invalid.Workload.Readiness = release.Readiness{Kind: "tcp", Port: "missing"}
	unmounted := b.manifest("")
	unmounted.Workload.Mount = "/"
	stopped, over := context.WithCancel(ctx)
	over()
	for _, manifest := range []release.Manifest{invalid, unmounted, {}} {
		if err := provider.Check(manifest); !errors.Is(err, ErrWorkload) {
			t.Errorf("check = %v", err)
		}
	}
	if err := provider.Check(b.manifest("")); err != nil {
		t.Fatal(err)
	}
	if err := provider.Stop(stopped, instance); err == nil {
		t.Error("a cancelled stop succeeded")
	}

	observe := func() Observation {
		t.Helper()
		observation, err := provider.Observe(ctx, instance)
		if err != nil {
			t.Fatal(err)
		}

		return observation
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	if observation := observe(); observation.Exists || observation.State != protocol.StateStopped {
		t.Errorf("an unknown instance was observed as %+v", observation)
	}
	must(provider.Stop(ctx, instance))
	must(provider.Remove(ctx, instance))

	describe := func(owner, variant string) Spec {
		t.Helper()
		manifest := b.manifest(variant)
		directory := filepath.Join(b.directory, instance)
		workload := manifest.Workload
		if supplies {
			supplier := provider.(Supplier)
			ports, err := supplier.Provision(ctx, instance, "contract", manifest)
			must(err)
			again, err := supplier.Provision(ctx, instance, "contract", manifest)
			must(err)
			if len(ports) != len(workload.Ports) || again["web"] != ports["web"] {
				t.Fatalf("ports = %v and %v", ports, again)
			}
			for index := range workload.Ports {
				workload.Ports[index].Host = ports[workload.Ports[index].Name]
			}
			directory, err = supplier.Locate(ctx, instance)
			must(err)
		} else {
			must(os.MkdirAll(directory, 0o777))
		}
		must(os.WriteFile(filepath.Join(directory, "index.html"), []byte("hello"), 0o666))
		must(os.Chmod(filepath.Join(directory, "index.html"), 0o666))

		return Spec{Instance: instance, Owner: owner, Name: "contract", Directory: directory, Workload: workload}
	}
	t.Cleanup(func() {
		b.other.Attach("two-" + instance)
		theirs := b.other.Remove(context.Background(), instance)
		provider.Attach("one-" + instance)
		if err := errors.Join(theirs, provider.Remove(context.Background(), instance)); err != nil {
			t.Errorf("clean up: %v", err)
		}
	})
	await := func(spec Spec) Observation {
		t.Helper()
		var err error
		for limit := time.Now().Add(time.Minute); time.Now().Before(limit); time.Sleep(50 * time.Millisecond) {
			observation := observe()
			if err = provider.Ready(ctx, spec, observation); err == nil {
				return observation
			}
		}
		t.Fatalf("not ready: %v", err)

		return Observation{}
	}

	one, two := "one-"+instance, "two-"+instance
	spec := describe(one, "")
	digest, err := spec.Digest()
	must(err)
	must(provider.Prepare(ctx, spec))
	must(provider.Prepare(ctx, spec))
	must(provider.Ensure(ctx, spec))
	must(provider.Ensure(ctx, spec))
	if observation := observe(); !observation.Exists || observation.running() || observation.Digest != digest || observation.Owner != one {
		t.Fatalf("a new instance was observed as %+v", observation)
	}
	if err := provider.Ready(ctx, spec, observe()); err == nil {
		t.Error("a stopped instance was ready")
	}
	must(provider.Start(ctx, instance))
	first := await(spec)
	must(provider.Start(ctx, instance))
	must(provider.Ensure(ctx, spec))
	if again := observe(); again.Process != first.Process || first.Process == "" || first.Ports[0].Host == 0 {
		t.Fatalf("repeating changed %+v to %+v", first, again)
	}
	listed, err := provider.List(ctx)
	must(err)
	if listed[instance].Process != first.Process {
		t.Fatalf("listed = %+v", listed[instance])
	}

	must(provider.Stop(ctx, instance))
	must(provider.Stop(ctx, instance))
	if observe().running() {
		t.Fatal("a stopped instance is running")
	}
	must(provider.Start(ctx, instance))
	if second := await(spec); second.Process == first.Process {
		t.Error("a new process has the identity of the old one")
	}

	changed := describe(one, "changed")
	must(provider.Prepare(ctx, changed))
	if !observe().running() {
		t.Error("preparing stopped the application")
	}
	must(provider.Ensure(ctx, changed))
	if observation := observe(); observation.running() || observation.Digest == digest || observation.Digest == "" {
		t.Fatalf("a changed definition was observed as %+v", observation)
	}

	if holds {
		holder := provider.(Holder)
		must(holder.Hold(ctx, instance))
		must(holder.Hold(ctx, instance))
		must(holder.Release(ctx, instance))
		must(holder.Release(ctx, instance))
		must(holder.Hold(ctx, instance))
		must(provider.Prepare(ctx, changed))
		must(provider.Ensure(ctx, changed))
	}
	must(provider.Start(ctx, instance))
	running := await(changed)

	if adopts {
		testAdoption(ctx, t, b, changed, running, one, two)
	}

	must(provider.Remove(ctx, instance))
	must(provider.Remove(ctx, instance))
	if observation := observe(); observation.Exists {
		t.Fatalf("a removed instance was observed as %+v", observation)
	}
	if supplies {
		if _, err := provider.(Supplier).Locate(ctx, instance); !errors.Is(err, ErrAbsent) {
			t.Errorf("locate = %v", err)
		}
	}
}

func testUnsupported(ctx context.Context, t *testing.T, provider Provider, instance string) {
	t.Helper()
	observation, err := provider.Observe(ctx, instance)
	if err != nil || observation.State != protocol.StateManaged {
		t.Errorf("observation = %+v, %v", observation, err)
	}
	for name, err := range map[string]error{
		"start": provider.Start(ctx, instance), "stop": provider.Stop(ctx, instance), "ready": provider.Ready(ctx, Spec{}, observation),
	} {
		if !errors.Is(err, ErrUnsupported) {
			t.Errorf("%s = %v", name, err)
		}
	}
	spec := Spec{Instance: instance}
	for range 2 {
		if err := errors.Join(provider.Prepare(ctx, spec), provider.Ensure(ctx, spec), provider.Remove(ctx, instance)); err != nil {
			t.Error(err)
		}
	}
}

// testAdoption checks that another agent neither sees nor touches the instance until it has adopted it.
func testAdoption(ctx context.Context, t *testing.T, b bench, spec Spec, running Observation, one, two string) {
	t.Helper()
	instance := spec.Instance
	stray := func(provider Provider) []Stray {
		t.Helper()
		strays, err := provider.(Adopter).Strays(ctx)
		if err != nil {
			t.Fatal(err)
		}

		return slices.DeleteFunc(strays, func(stray Stray) bool { return stray.Instance != instance })
	}
	if strays := stray(b.provider); len(strays) != 0 {
		t.Fatalf("the owner sees its own instance as %+v", strays)
	}
	provider := b.other
	provider.Attach(two)
	time.Sleep(b.settled)
	theirs := spec
	theirs.Owner = two
	listed, err := provider.List(ctx)
	if _, exists := listed[instance]; exists || err != nil {
		t.Errorf("another agent's instance is listed: %v", err)
	}
	var refusal error
	if supplier, able := provider.(Supplier); able {
		_, refusal = supplier.Provision(ctx, instance, "contract", b.manifest(""))
	} else {
		refusal = provider.Prepare(ctx, theirs)
	}
	if !errors.Is(refusal, ErrForeign) {
		t.Errorf("another agent was answered with %v", refusal)
	}
	if err := errors.Join(provider.Stop(ctx, instance), provider.Remove(ctx, instance)); err != nil {
		t.Error(err)
	}
	strays := stray(provider)
	if len(strays) != 1 || strays[0].Owner != one || strays[0].State != protocol.StateRunning {
		t.Fatalf("strays = %+v", strays)
	}
	provider = b.provider
	provider.Attach(one)
	time.Sleep(b.settled)
	if observation, err := provider.Observe(ctx, instance); err != nil || observation.Process != running.Process {
		t.Fatalf("another agent changed the instance to %+v, %v", observation, err)
	}

	for _, owner := range []string{two, one} {
		provider = map[string]Provider{one: b.provider, two: b.other}[owner]
		provider.Attach(owner)
		adopter := provider.(Adopter)
		if err := adopter.Adopt(ctx, Claim{Instance: instance, Object: "ffffffffffff", Directory: spec.Directory}); err == nil {
			t.Fatal("an unknown object was adopted")
		}
		if err := adopter.Adopt(ctx, Claim{Instance: instance, Directory: spec.Directory}); err != nil {
			t.Fatal(err)
		}
		if err := adopter.Adopt(ctx, Claim{Instance: instance, Directory: spec.Directory}); err == nil {
			t.Error("nothing was left to adopt, and adopting succeeded")
		}
		time.Sleep(b.settled)
		if observation, err := provider.Observe(ctx, instance); err != nil || !observation.running() || observation.Owner != owner {
			t.Fatalf("an adopted instance was observed as %+v, %v", observation, err)
		}
	}
}

func TestFilesContract(t *testing.T) {
	testContract(t, bench{provider: Files{}})
}

func TestDockerContract(t *testing.T) {
	if testing.Short() {
		t.Skip("needs a Docker engine")
	}
	docker, err := NewDocker(testRanges, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = docker.Close() })
	if _, err := docker.Probe(context.Background()); err != nil {
		t.Skipf("no Docker engine: %v", err)
	}
	testContract(t, bench{provider: docker, directory: t.TempDir(), manifest: func(variant string) release.Manifest {
		return release.Manifest{Workload: release.Workload{
			Image: testImage, Command: []string{"httpd", "-f", "-p", "8080", "-h", "/data"}, Mount: "/data",
			Environment: map[string]string{"GREETING": variant}, StopSeconds: 1,
			Ports:     []release.Port{{Name: "web", Container: 8080}},
			Readiness: release.Readiness{Kind: "http", Port: "web", Path: "/index.html"},
		}}
	}})
}
