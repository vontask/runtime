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
	ErrUnsupported = errors.New("the provider does not support this action")

	// ErrWorkload reports a workload the provider can never run as defined.
	ErrWorkload = errors.New("invalid workload")
)

// Provider runs instances. Every method is safe to repeat and safe for concurrent use on different instances.
type Provider interface {
	Name() string

	Capabilities() []protocol.Capability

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

	Remove(ctx context.Context, instance string) error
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

	Workload release.Workload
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

// isolation changes whenever a provider restricts instances in a new way, which existing ones must then adopt.
const isolation = 1

// Digest covers only what requires the instance to be recreated. Readiness and names may change in place.
func (spec Spec) Digest() (string, error) {
	workload := spec.Workload
	workload.Readiness = release.Readiness{}
	workload.Live = false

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
