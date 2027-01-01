package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"

	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

const (
	labelInstance = "com.vontask.runtime.instance"

	labelDigest = "com.vontask.runtime.digest"

	labelPorts = "com.vontask.runtime.ports"

	// labelSupervised marks a container that only the agent restarts, because its workload has a crash policy.
	labelSupervised = "com.vontask.runtime.supervised"

	// labelStop holds the line that asks the application to stop. The container has to know it, because it is stopped
	// for releases that no longer say it.
	labelStop = "com.vontask.runtime.stop"
)

var unsafeName = regexp.MustCompile(`[^a-zA-Z0-9_.-]+`)

// Docker runs one container for each instance through the Docker Engine API.
type Docker struct {
	engine *client.Client
	prober *prober

	// owner is the agent whose objects this provider may change.
	owner string

	// ranges are divided into one network for each instance, avoiding whatever routes returns.
	ranges []netip.Prefix
	routes func() ([]netip.Prefix, error)

	// resolvers answer the name lookups of new containers. The engine's own choice applies when there are none.
	resolvers []netip.Addr

	// mutex is held from choosing a range until its network exists.
	mutex sync.Mutex

	shelf shelf

	bounds bounds

	hearing hearing
}

// NewDocker reads the standard Docker environment variables and does not contact the engine. Instance networks come
// from ranges. Readiness is probed at address, or where the engine's ports turn out to be when it is empty. The caller
// must close the provider.
func NewDocker(ranges []netip.Prefix, address string) (*Docker, error) {
	if err := CheckNetworks(ranges); err != nil {
		return nil, err
	}

	engine, err := client.New(client.FromEnv)

	if err != nil {
		return nil, fmt.Errorf("configure docker client: %w", err)
	}

	return &Docker{
		engine: engine,
		prober: newProber(engine, address),
		ranges: ranges,
		routes: readRoutes,
	}, nil
}

// Close releases connections to the engine.
func (docker *Docker) Close() error {
	return docker.engine.Close()
}

// Name returns the identifier used in operations.
func (docker *Docker) Name() string {
	return "docker"
}

// Capabilities lists everything a container engine provides.
func (docker *Docker) Capabilities() []protocol.Capability {
	return []protocol.Capability{
		protocol.CapabilityFiles,
		protocol.CapabilityLifecycle,
		protocol.CapabilityReadiness,
		protocol.CapabilityResources,
		protocol.CapabilityPorts,
		protocol.CapabilityAdoption,
		protocol.CapabilityConsole,
		protocol.CapabilityOutput,
		protocol.CapabilityVolumes,
		protocol.CapabilityBrowsing,
		protocol.CapabilityTakeover,
		protocol.CapabilityCrashes,
		protocol.CapabilityProcedures,
		protocol.CapabilityRequests,
		protocol.CapabilityPatterns,
		protocol.CapabilitySettings,
		protocol.CapabilityQuarantine,
		protocol.CapabilityAddresses,
	}
}

// Probe returns the memory and processors available to containers.
func (docker *Docker) Probe(ctx context.Context) (release.Resources, error) {
	return docker.assess(ctx)
}

// List returns the agent's newest container for each instance label.
func (docker *Docker) List(ctx context.Context) (map[string]Observation, error) {
	return docker.collect(ctx, client.Filters{}.Add("label", labelInstance))
}

// Observe returns an empty stopped observation when no container exists.
func (docker *Docker) Observe(ctx context.Context, instance string) (Observation, error) {
	observations, err := docker.collect(ctx, client.Filters{}.Add("label", labelInstance+"="+instance))

	if err != nil {
		return Observation{}, err
	}

	if observation, exists := observations[instance]; exists {
		return observation, nil
	}

	return Observation{State: protocol.StateStopped}, nil
}

// Attach limits every later change to objects that carry the agent's label, or none.
func (docker *Docker) Attach(owner string) {
	docker.owner = owner
}

// Consult gives every container created from now on these name servers. It must run before the provider is used.
func (docker *Docker) Consult(resolvers []netip.Addr) {
	docker.resolvers = resolvers
}

// Check validates everything that needs no engine.
func (docker *Docker) Check(manifest release.Manifest) error {
	workload := manifest.Workload

	if _, _, err := convertPorts(workload.Ports); err != nil {
		return err
	}

	if workload.Image == "" {
		return fmt.Errorf("%w: an image is required", ErrWorkload)
	}

	if target := workload.Mount; !path.IsAbs(target) || path.Clean(target) == "/" {
		return fmt.Errorf("%w: mount must be an absolute directory other than /", ErrWorkload)
	}

	if !release.ValidUser(workload.User) {
		return fmt.Errorf("%w: user must be a numeric user or user:group", ErrWorkload)
	}

	if err := checkVolumes(manifest); err != nil {
		return err
	}

	return checkReadiness(workload)
}

// Prepare creates the instance's network and pulls the image when they are absent.
func (docker *Docker) Prepare(ctx context.Context, spec Spec) error {
	if err := docker.Check(release.Manifest{Workload: spec.Workload}); err != nil {
		return err
	}

	if _, err := docker.own(ctx, spec.Instance); err != nil {
		return err
	}

	// Without a free address range, the release must fail before the running one is stopped.
	if _, err := docker.connect(ctx, spec); err != nil {
		return err
	}

	if err := docker.admit(ctx, spec.Workload); err != nil {
		return err
	}

	if err := docker.acquire(ctx, spec, spec.Workload.Image); err != nil {
		return err
	}

	return docker.rehearse(ctx, spec.Workload)
}

// Ensure recreates the container when its definition changed. Everything worth keeping is in the mounted directory.
func (docker *Docker) Ensure(ctx context.Context, spec Spec) error {
	digest, err := spec.Digest()

	if err != nil {
		return err
	}

	existing, err := docker.own(ctx, spec.Instance)

	if err != nil {
		return err
	}

	name, err := docker.connect(ctx, spec)

	if err != nil {
		return err
	}

	matched := false

	for _, item := range existing {
		// A stopped container cannot start again once somebody has removed its network.
		if !matched && item.Labels[labelDigest] == digest && item.State != container.StateDead &&
			item.HostConfig.NetworkMode == name {
			matched = true

			continue
		}

		if err := docker.halt(ctx, item); err != nil {
			return err
		}

		if err := docker.erase(ctx, item.ID); err != nil {
			return err
		}
	}

	if matched {
		return nil
	}

	exposed, bindings, err := convertPorts(spec.Workload.Ports)

	if err != nil {
		return err
	}

	ports, err := json.Marshal(spec.Workload.Ports)

	if err != nil {
		return err
	}

	workload := spec.Workload
	settings := &container.Config{
		Image:        workload.Image,
		User:         workload.User,
		Cmd:          workload.Command,
		ExposedPorts: exposed,
		// Commands from people and hooks arrive there.
		OpenStdin: true,
		Labels:    map[string]string{labelInstance: spec.Instance, labelDigest: digest, labelPorts: string(ports)},
	}

	if spec.Owner != "" {
		settings.Labels[labelOwner] = spec.Owner
	}

	for _, name := range slices.Sorted(maps.Keys(workload.Environment)) {
		settings.Env = append(settings.Env, name+"="+workload.Environment[name])
	}

	if workload.StopSeconds > 0 {
		settings.StopTimeout = &workload.StopSeconds
	}

	settings.StopSignal = workload.Stop.Signal

	if workload.Stop.Input != "" {
		settings.Labels[labelStop] = workload.Stop.Input
	}

	host := &container.HostConfig{
		NetworkMode:  container.NetworkMode(name),
		PortBindings: bindings,
		// Start enables restarts, so a container that was only created stays down after a reboot.
		RestartPolicy: container.RestartPolicy{Name: container.RestartPolicyDisabled},
		Mounts:        []mount.Mount{{Type: mount.TypeBind, Source: spec.Directory, Target: workload.Mount}},
		LogConfig:     engineLog,
		DNS:           docker.resolvers,
	}

	for _, volume := range workload.Volumes {
		host.Mounts = append(host.Mounts, mount.Mount{
			Type: mount.TypeBind, Source: filepath.Join(spec.Storage, volume.Name), Target: volume.Mount,
		})
	}

	if workload.Crash != nil {
		settings.Labels[labelSupervised] = "true"
	}

	if err := docker.isolate(ctx, spec, host); err != nil {
		return err
	}

	confineResources(workload, host)

	options := client.ContainerCreateOptions{Config: settings, HostConfig: host, Name: containerName(spec)}
	created, err := docker.engine.ContainerCreate(ctx, options)

	if err != nil {
		return fmt.Errorf("create container: %w", err)
	}

	if err := inspectWarnings(workload, created.Warnings); err != nil {
		return errors.Join(err, docker.erase(ctx, created.ID))
	}

	if err := docker.introduce(ctx, created.ID, workload); err != nil {
		return errors.Join(err, docker.erase(ctx, created.ID))
	}

	return nil
}

// Start enables restarts before starting, so a crash in between cannot leave a running container that stays down after
// its first failure. The agent restarts a container with a crash policy, so the engine must not.
func (docker *Docker) Start(ctx context.Context, instance string) error {
	items, err := docker.mine(ctx, instance)

	if err != nil {
		return err
	}

	if len(items) == 0 {
		return errors.New("the instance has no container")
	}

	id := items[0].ID
	mode := container.RestartPolicyUnlessStopped

	if items[0].Labels[labelSupervised] != "" {
		mode = container.RestartPolicyDisabled
	}

	if err := docker.restrict(ctx, id, mode); err != nil {
		return err
	}

	if _, err := docker.engine.ContainerStart(ctx, id, client.ContainerStartOptions{}); err != nil {
		return fmt.Errorf("start container: %w", err)
	}

	return nil
}

// Stop disables restarts first. The engine would otherwise restart a crashing container, or one that was still running
// when the machine lost power. A procedure that is still running for the instance ends too.
func (docker *Docker) Stop(ctx context.Context, instance string) error {
	items, err := docker.mine(ctx, instance)

	if err != nil {
		return err
	}

	for _, item := range items {
		if err := docker.halt(ctx, item); err != nil {
			return err
		}
	}

	return docker.Discard(ctx, instance, "")
}

// Ready checks the published port from outside the container, or what the application has written since it started.
func (docker *Docker) Ready(ctx context.Context, spec Spec, observation Observation) error {
	if spec.Workload.Readiness.Kind == release.ReadyConsole {
		return docker.hear(ctx, spec, observation)
	}

	return docker.prober.check(ctx, spec.Workload, observation, "")
}

// Reach returns where the machine publishes the port.
func (docker *Docker) Reach(ctx context.Context, _ string, port string, observation Observation) (string, error) {
	return docker.prober.reach(ctx, port, observation, "")
}

// Remove stops and deletes every container and network with the instance's identity.
func (docker *Docker) Remove(ctx context.Context, instance string) error {
	items, err := docker.mine(ctx, instance)

	if err != nil {
		return err
	}

	for _, item := range items {
		if err := docker.halt(ctx, item); err != nil {
			return err
		}

		if err := docker.erase(ctx, item.ID); err != nil {
			return err
		}
	}

	if err := docker.Discard(ctx, instance, ""); err != nil {
		return err
	}

	docker.hearing.forget(instance)

	return docker.disconnect(ctx, instance)
}

// find returns containers with the newest first.
func (docker *Docker) find(ctx context.Context, filters client.Filters) ([]container.Summary, error) {
	result, err := docker.engine.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: filters})

	if err != nil {
		return nil, fmt.Errorf("list containers: %w", err)
	}

	slices.SortStableFunc(result.Items, func(first, second container.Summary) int {
		return int(second.Created - first.Created)
	})

	return result.Items, nil
}

// mine returns the containers of an instance that this provider may change.
func (docker *Docker) mine(ctx context.Context, instance string) ([]container.Summary, error) {
	items, err := docker.find(ctx, client.Filters{}.Add("label", labelInstance+"="+instance))

	if err != nil {
		return nil, err
	}

	return slices.DeleteFunc(items, func(item container.Summary) bool { return docker.foreign(item.Labels) }), nil
}

// own fails when another agent's container has the instance's identity, because two of them could run at once.
func (docker *Docker) own(ctx context.Context, instance string) ([]container.Summary, error) {
	items, err := docker.find(ctx, client.Filters{}.Add("label", labelInstance+"="+instance))

	if err != nil {
		return nil, err
	}

	for _, item := range items {
		if docker.foreign(item.Labels) {
			return nil, fmt.Errorf("%w: container %s belongs to agent %s",
				ErrForeign, item.ID[:min(len(item.ID), 12)], item.Labels[labelOwner])
		}
	}

	return items, nil
}

func (docker *Docker) foreign(labels map[string]string) bool {
	return docker.owner != "" && labels[labelOwner] != "" && labels[labelOwner] != docker.owner
}

func (docker *Docker) collect(ctx context.Context, filters client.Filters) (map[string]Observation, error) {
	items, err := docker.find(ctx, filters)

	if err != nil {
		return nil, err
	}

	observations := make(map[string]Observation, len(items))

	for _, item := range items {
		instance := item.Labels[labelInstance]

		if _, exists := observations[instance]; exists || docker.foreign(item.Labels) {
			continue
		}

		result, err := docker.engine.ContainerInspect(ctx, item.ID, client.ContainerInspectOptions{})

		if errdefs.IsNotFound(err) {
			// It was removed after the listing, which says nothing about the others.
			continue
		}

		if err != nil {
			return nil, fmt.Errorf("inspect container: %w", err)
		}

		observations[instance] = describeContainer(result.Container)
	}

	return observations, nil
}

func (docker *Docker) halt(ctx context.Context, item container.Summary) error {
	if err := docker.restrict(ctx, item.ID, container.RestartPolicyDisabled); err != nil {
		return err
	}

	if err := docker.request(ctx, item); err != nil {
		return err
	}

	_, err := docker.engine.ContainerStop(ctx, item.ID, client.ContainerStopOptions{})

	if err != nil && !errdefs.IsNotFound(err) {
		return fmt.Errorf("stop container: %w", err)
	}

	return nil
}

func (docker *Docker) erase(ctx context.Context, id string) error {
	_, err := docker.engine.ContainerRemove(ctx, id, client.ContainerRemoveOptions{Force: true, RemoveVolumes: true})

	if err != nil && !errdefs.IsNotFound(err) {
		return fmt.Errorf("remove container: %w", err)
	}

	return nil
}

func (docker *Docker) restrict(ctx context.Context, id string, mode container.RestartPolicyMode) error {
	options := client.ContainerUpdateOptions{RestartPolicy: &container.RestartPolicy{Name: mode}}
	_, err := docker.engine.ContainerUpdate(ctx, id, options)

	if err != nil && !errdefs.IsNotFound(err) {
		return fmt.Errorf("change restart policy: %w", err)
	}

	return nil
}

func convertPorts(ports []release.Port) (network.PortSet, network.PortMap, error) {
	exposed := make(network.PortSet, len(ports))
	bindings := make(network.PortMap, len(ports))

	for _, port := range ports {
		key, err := convertPort(port)

		if err != nil {
			return nil, nil, err
		}

		if port.Host < 0 || port.Host > 65535 {
			return nil, nil, fmt.Errorf("%w: port %q has an invalid host port", ErrWorkload, port.Name)
		}

		address := netip.IPv4Unspecified()

		if port.Address != "" {
			address, err = netip.ParseAddr(port.Address)

			if err != nil || !address.Is4() {
				return nil, nil, fmt.Errorf("%w: port %q has an invalid address", ErrWorkload, port.Name)
			}
		}

		binding := network.PortBinding{HostIP: address}

		if port.Host > 0 {
			binding.HostPort = strconv.Itoa(port.Host)
		}

		exposed[key] = struct{}{}
		bindings[key] = append(bindings[key], binding)
	}

	return exposed, bindings, nil
}

func convertPort(port release.Port) (network.Port, error) {
	kind := network.TCP

	switch port.Protocol {
	case "", "tcp":
	case "udp":
		kind = network.UDP
	default:
		return network.Port{}, fmt.Errorf("%w: port %q has an unknown protocol", ErrWorkload, port.Name)
	}

	if port.Container < 1 || port.Container > 65535 {
		return network.Port{}, fmt.Errorf("%w: port %q has an invalid container port", ErrWorkload, port.Name)
	}

	key, valid := network.PortFrom(uint16(port.Container), kind)

	if !valid {
		return network.Port{}, fmt.Errorf("%w: port %q is invalid", ErrWorkload, port.Name)
	}

	return key, nil
}

func describeContainer(item container.InspectResponse) Observation {
	observation := Observation{Exists: true, State: protocol.StateStopped, Restarts: item.RestartCount}

	if item.Config != nil {
		observation.Digest = item.Config.Labels[labelDigest]
		observation.Owner = item.Config.Labels[labelOwner]

		// A damaged label loses port names, which only makes a readiness check wait.
		_ = json.Unmarshal([]byte(item.Config.Labels[labelPorts]), &observation.Ports)
	}

	if item.NetworkSettings != nil {
		for index := range observation.Ports {
			port := &observation.Ports[index]
			key, err := convertPort(*port)

			if err != nil {
				continue
			}

			for _, binding := range item.NetworkSettings.Ports[key] {
				if number, err := strconv.Atoi(binding.HostPort); err == nil {
					port.Host = number
				}
			}
		}
	}

	describeState(&observation, item.ID, item.State)

	return observation
}

// containerName ends with the random part of the instance's ID. The part before it is a time, which instances created in
// the same minute share.
func containerName(spec Spec) string {
	name := strings.Trim(unsafeName.ReplaceAllString(spec.Name, "-"), "-.")
	suffix := spec.Instance[max(len(spec.Instance)-8, 0):]

	if name == "" {
		return "runtime-" + suffix
	}

	return "runtime-" + name[:min(len(name), 48)] + "-" + suffix
}
