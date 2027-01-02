package agent

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

var (
	// ErrUnsupported reports an action outside a provider's capabilities.
	ErrUnsupported = errors.New("what the instance runs with does not support this action")

	// ErrWorkload reports a workload the provider can never run as defined.
	ErrWorkload = errors.New("invalid workload")

	// ErrForeign reports an object that belongs to another agent. An operator has to adopt it before it may change.
	ErrForeign = errors.New("another owner holds the instance and must be replaced by adoption")

	// ErrAbsent reports an instance whose object no longer exists, so that its files are gone too.
	ErrAbsent = errors.New("what the instance runs with no longer has the instance")
)

// Provider runs instances. Every method is safe to repeat and safe for concurrent use on different instances. A
// provider refuses what it cannot do with an error and never ignores it. Methods that change an instance act only on
// objects of the attached agent.
type Provider interface {
	Name() string

	// Capabilities never changes. A capability with an interface of its own is declared only together with it.
	Capabilities() []protocol.Capability

	// Attach names the agent that owns what the provider creates. The agent calls it before any other method that
	// takes a context, and once more after enrolling. The ID is empty until the agent has one.
	Attach(owner string)

	// Check refuses a workload that the provider could never apply. It contacts nothing and runs before any other work
	// on a release. Environment values and hooks still hold variable references.
	Check(manifest release.Manifest) error

	// Probe checks that the provider can be reached and returns what the machine offers, where it knows.
	Probe(ctx context.Context) (release.Resources, error)

	// List finds every instance from the provider's own labels. It returns an error instead of a partial answer.
	List(ctx context.Context) (map[string]Observation, error)

	Observe(ctx context.Context, instance string) (Observation, error)

	// Prepare validates the workload and acquires what it needs without affecting a running instance.
	Prepare(ctx context.Context, spec Spec) error

	// Ensure makes the instance exist as described and removes any other object with its identity. An instance that
	// already matches is left alone. A new one is not started.
	Ensure(ctx context.Context, spec Spec) error

	Start(ctx context.Context, instance string) error

	// Stop returns once the application has exited. The provider must not restart it until Start is called, even after
	// the machine reboots.
	Stop(ctx context.Context, instance string) error

	// Ready makes one attempt at the workload's readiness check and explains a failure.
	Ready(ctx context.Context, spec Spec, observation Observation) error

	// Remove deletes the instance's object. An object that is already gone counts as removed.
	Remove(ctx context.Context, instance string) error
}

// Supplier is implemented by a provider that declares the directory capability, because it decides where an instance's
// files are. Such an instance has to exist before its files can be written.
type Supplier interface {
	// Provision makes the instance exist without starting it, and waits until its files may be written. It returns the
	// host port for each named port. After any failure, including a lost response, a repeated call finds the same object.
	Provision(ctx context.Context, instance, name string, manifest release.Manifest) (map[string]int, error)

	// Locate returns the absolute path of the live files as this process sees it. It works while the provider cannot
	// be reached, and returns ErrAbsent only when the instance is known to be gone.
	Locate(ctx context.Context, instance string) (string, error)
}

// Holder is implemented by a provider that declares the hold capability, because others can start its instances.
type Holder interface {
	// Hold keeps everyone from starting the instance or changing its files until Start or Release. The application must
	// be stopped. The hold is recorded first, so that it can be released after a crash.
	Hold(ctx context.Context, instance string) error

	// Release ends only a hold that this agent placed.
	Release(ctx context.Context, instance string) error
}

// Enforcer is implemented by a provider that limits what an application uses while it runs.
type Enforcer interface {
	// Enforce returns the limits that have an effect on this machine. They depend on its kernel and engine.
	Enforce(ctx context.Context) ([]protocol.Capability, error)
}

// Layered is implemented by a provider whose applications can write outside their files and volumes.
type Layered interface {
	// Weigh returns how many bytes such files take up.
	Weigh(ctx context.Context, instance string) (int64, error)
}

// Performer is implemented by a provider that declares the procedures capability. A procedure runs beside the
// application's own object and is never observed as the application.
type Performer interface {
	// Equip acquires what a procedure needs, before anything is stopped for it.
	Equip(ctx context.Context, spec Spec, procedure release.Procedure) error

	// Perform runs a procedure to its end and passes its output on, which may contain secrets. What is left of the run
	// stays until Discard, so that a restarted agent finds its outcome. That is also the case after ctx has ended.
	Perform(ctx context.Context, spec Spec, run Run, tell func(line protocol.Line) error) (Ending, error)

	// Discard ends and removes the runs of one procedure, or of all when name is empty.
	Discard(ctx context.Context, instance, name string) error
}

// Run is one use of a procedure.
type Run struct {
	// Name is the procedure's name.
	Name string

	// Key is the same whenever the same run is meant.
	Key string

	// Resume forbids a new run. Without anything left of an earlier one, Perform returns errVanished.
	Resume bool

	Procedure release.Procedure

	// Directory is the absolute path of what appears at the procedure's mount.
	Directory string

	Volumes []release.Volume
}

// Ending is how a procedure ended.
type Ending struct {
	Code int

	// Exhausted is true when the procedure reached its memory limit.
	Exhausted bool

	// Resumed is true when an earlier attempt had started the run.
	Resumed bool
}

// Spec describes one instance to a provider. Its workload may contain secrets.
type Spec struct {
	Instance string

	// Owner is the ID of the agent, which marks what the provider creates.
	Owner string

	// Name is readable and never an identity.
	Name string

	// Directory is the absolute path of the instance's live files.
	Directory string

	// Storage is the absolute path of the directory that holds one directory for each volume.
	Storage string

	Workload release.Workload

	// Registry is a secret. It is nil when the image needs none, or when no operation supplied one.
	Registry *protocol.Registry

	// Registries are the same for the images of procedures.
	Registries []protocol.Registry
}

// access returns the access to an image's registry, or nil when there is none.
func (spec Spec) access(image string) *protocol.Registry {
	host := release.ImageHost(image)

	if spec.Registry != nil && spec.Registry.Host == host {
		return spec.Registry
	}

	for index := range spec.Registries {
		if spec.Registries[index].Host == host {
			return &spec.Registries[index]
		}
	}

	return nil
}

// Observation is what a provider found for one instance.
type Observation struct {
	Exists bool

	// Owner is the ID of the agent that created the instance, or empty when that is not recorded.
	Owner string

	State protocol.State

	// Process changes whenever the application is started again.
	Process string

	// Digest identifies the Spec the instance was created from.
	Digest string

	Restarts int

	Started *time.Time

	Ports []release.Port

	Message string
}

func (observation Observation) running() bool {
	return observation.State == protocol.StateRunning
}

// isolation changes whenever a provider creates instances in a new way, which existing ones must then adopt.
const isolation = 2

// Digest covers only what requires the instance to be recreated. Readiness, hooks, procedures, metrics, and names
// may change in place.
func (spec Spec) Digest() (string, error) {
	workload := spec.Workload
	workload.Readiness = release.Readiness{}
	workload.Live = false
	workload.Hooks = release.Hooks{}
	workload.Rollout = release.Rollout{}
	workload.Install = nil
	workload.Upgrade = nil
	workload.Metrics = nil
	workload.Limits.DiskBytes = 0
	workload.Volumes = slices.Clone(workload.Volumes)

	for index := range workload.Volumes {
		workload.Volumes[index].SizeBytes = 0
	}

	// Whether the engine or the agent restarts the application is part of the object. How often is not.
	if workload.Crash != nil {
		workload.Crash = &release.Crash{}
	}

	content, err := json.Marshal(struct {
		Isolation int
		Directory string
		Workload  release.Workload
	}{isolation, spec.Directory, workload})

	return release.HashContent(content), err
}

func hasCapability(provider Provider, capability protocol.Capability) bool {
	return slices.Contains(provider.Capabilities(), capability)
}

// quiesce stops the application and, where others could start it again, holds it until it is started or released.
func quiesce(ctx context.Context, provider Provider, instance string) error {
	if err := provider.Stop(ctx, instance); err != nil {
		return err
	}

	if holder, able := provider.(Holder); able {
		return holder.Hold(ctx, instance)
	}

	return nil
}

// pacify does the same unless a live operation is under way and the application still runs.
func pacify(ctx context.Context, provider Provider, instance string, live bool) error {
	if !live {
		return quiesce(ctx, provider, instance)
	}

	observation, err := provider.Observe(ctx, instance)

	if err != nil || observation.running() {
		return err
	}

	return quiesce(ctx, provider, instance)
}

// Files maintains files for an application that something else runs.
type Files struct{}

// Name returns the identifier used in operations.
func (Files) Name() string {
	return "files"
}

// Capabilities excludes everything that needs a process.
func (Files) Capabilities() []protocol.Capability {
	return []protocol.Capability{protocol.CapabilityFiles}
}

// Attach has nothing to mark.
func (Files) Attach(string) {}

// Check accepts every workload, because the application is somebody else's.
func (Files) Check(release.Manifest) error {
	return nil
}

// Probe always succeeds because there is no engine to reach.
func (Files) Probe(context.Context) (release.Resources, error) {
	return release.Resources{}, nil
}

// List is empty because the agent's own records are the only evidence of these instances.
func (Files) List(context.Context) (map[string]Observation, error) {
	return nil, nil
}

// Observe reports that the files are maintained, not that anything is running.
func (Files) Observe(context.Context, string) (Observation, error) {
	return Observation{Exists: true, State: protocol.StateManaged}, nil
}

// Prepare has nothing to acquire.
func (Files) Prepare(context.Context, Spec) error {
	return nil
}

// Ensure has nothing to create.
func (Files) Ensure(context.Context, Spec) error {
	return nil
}

// Start is unsupported.
func (Files) Start(context.Context, string) error {
	return ErrUnsupported
}

// Stop is unsupported.
func (Files) Stop(context.Context, string) error {
	return ErrUnsupported
}

// Ready is unsupported.
func (Files) Ready(context.Context, Spec, Observation) error {
	return ErrUnsupported
}

// Remove has nothing to delete. The agent retains the files itself.
func (Files) Remove(context.Context, string) error {
	return nil
}
