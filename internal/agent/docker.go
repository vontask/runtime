package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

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
)

// loopback is where published ports are probed. The agent runs on the same machine as the engine.
const loopback = "127.0.0.1"

// probing bounds one readiness attempt.
const probing = 2 * time.Second

var unsafeName = regexp.MustCompile(`[^a-zA-Z0-9_.-]+`)

// Docker runs one container for each instance through the Docker Engine API.
type Docker struct {
	engine *client.Client
	http   *http.Client

	// ranges are divided into one network for each instance, avoiding whatever routes returns.
	ranges []netip.Prefix
	routes func() ([]netip.Prefix, error)

	// mutex is held from choosing a range until its network exists.
	mutex sync.Mutex
}

// NewDocker reads the standard Docker environment variables and does not contact the engine. Instance networks come
// from ranges. The caller must close the provider.
func NewDocker(ranges []netip.Prefix) (*Docker, error) {
	if err := CheckNetworks(ranges); err != nil {
		return nil, err
	}

	engine, err := client.New(client.FromEnv)

	if err != nil {
		return nil, fmt.Errorf("configure docker client: %w", err)
	}

	refuse := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	transport := &http.Transport{DisableKeepAlives: true}

	return &Docker{
		engine: engine,
		http:   &http.Client{Transport: transport, CheckRedirect: refuse, Timeout: probing},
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
	}
}

// Probe returns the memory and processors available to containers.
func (docker *Docker) Probe(ctx context.Context) (release.Resources, error) {
	result, err := docker.engine.Info(ctx, client.InfoOptions{})

	if err != nil {
		return release.Resources{}, fmt.Errorf("reach docker engine: %w", err)
	}

	return release.Resources{MemoryBytes: result.Info.MemTotal, CPUMillis: int64(result.Info.NCPU) * 1000}, nil
}

// List returns the newest container for each instance label.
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

// Prepare creates the instance's network and pulls the image when they are absent.
func (docker *Docker) Prepare(ctx context.Context, spec Spec) error {
	if _, _, err := convertPorts(spec.Workload.Ports); err != nil {
		return err
	}

	image := spec.Workload.Image

	if image == "" {
		return fmt.Errorf("%w: an image is required", ErrWorkload)
	}

	if target := spec.Workload.Mount; !path.IsAbs(target) || path.Clean(target) == "/" {
		return fmt.Errorf("%w: mount must be an absolute directory other than /", ErrWorkload)
	}

	if user := spec.Workload.User; !release.ValidUser(user) {
		return fmt.Errorf("%w: user must be a numeric user or user:group", ErrWorkload)
	}

	if err := checkReadiness(spec.Workload); err != nil {
		return err
	}

	// Without a free address range, the release must fail before the running one is stopped.
	if _, err := docker.connect(ctx, spec); err != nil {
		return err
	}

	_, err := docker.engine.ImageInspect(ctx, image)

	if err == nil {
		return nil
	}

	if !errdefs.IsNotFound(err) {
		return fmt.Errorf("inspect image %s: %w", image, err)
	}

	response, err := docker.engine.ImagePull(ctx, image, client.ImagePullOptions{})

	if err != nil {
		return fmt.Errorf("pull image %s: %w", image, err)
	}

	defer response.Close()

	if err := response.Wait(ctx); err != nil {
		return fmt.Errorf("pull image %s: %w", image, err)
	}

	return nil
}

// Ensure recreates the container when its definition changed. Everything worth keeping is in the mounted directory.
func (docker *Docker) Ensure(ctx context.Context, spec Spec) error {
	digest, err := spec.Digest()

	if err != nil {
		return err
	}

	existing, err := docker.find(ctx, client.Filters{}.Add("label", labelInstance+"="+spec.Instance))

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

		if err := docker.halt(ctx, item.ID); err != nil {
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
		Labels:       map[string]string{labelInstance: spec.Instance, labelDigest: digest, labelPorts: string(ports)},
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

	host := &container.HostConfig{
		NetworkMode:  container.NetworkMode(name),
		PortBindings: bindings,
		// Start enables restarts, so a container that was only created stays down after a reboot.
		RestartPolicy: container.RestartPolicy{Name: container.RestartPolicyDisabled},
		Mounts:        []mount.Mount{{Type: mount.TypeBind, Source: spec.Directory, Target: workload.Mount}},
	}

	host.Memory = workload.Resources.MemoryBytes
	host.NanoCPUs = workload.Resources.CPUMillis * 1_000_000

	if err := docker.isolate(ctx, spec, host); err != nil {
		return err
	}

	options := client.ContainerCreateOptions{Config: settings, HostConfig: host, Name: containerName(spec)}

	if _, err := docker.engine.ContainerCreate(ctx, options); err != nil {
		return fmt.Errorf("create container: %w", err)
	}

	return nil
}

// Start enables restarts before starting, so a crash in between cannot leave a running container that stays down after
// its first failure.
func (docker *Docker) Start(ctx context.Context, instance string) error {
	items, err := docker.find(ctx, client.Filters{}.Add("label", labelInstance+"="+instance))

	if err != nil {
		return err
	}

	if len(items) == 0 {
		return errors.New("the instance has no container")
	}

	id := items[0].ID

	if err := docker.restrict(ctx, id, container.RestartPolicyUnlessStopped); err != nil {
		return err
	}

	if _, err := docker.engine.ContainerStart(ctx, id, client.ContainerStartOptions{}); err != nil {
		return fmt.Errorf("start container: %w", err)
	}

	return nil
}

// Stop disables restarts first. The engine would otherwise restart a crashing container, or one that was still running
// when the machine lost power.
func (docker *Docker) Stop(ctx context.Context, instance string) error {
	items, err := docker.find(ctx, client.Filters{}.Add("label", labelInstance+"="+instance))

	if err != nil {
		return err
	}

	for _, item := range items {
		if err := docker.halt(ctx, item.ID); err != nil {
			return err
		}
	}

	return nil
}

// Ready checks the published port from outside the container.
func (docker *Docker) Ready(ctx context.Context, spec Spec, observation Observation) error {
	if !observation.running() {
		return errors.New("the container is not running")
	}

	readiness := spec.Workload.Readiness

	if readiness.Kind == "" || readiness.Kind == "running" {
		return nil
	}

	index := slices.IndexFunc(observation.Ports, func(port release.Port) bool { return port.Name == readiness.Port })

	if index < 0 || observation.Ports[index].Host == 0 {
		return fmt.Errorf("port %s is not published yet", readiness.Port)
	}

	address := net.JoinHostPort(loopback, strconv.Itoa(observation.Ports[index].Host))

	if readiness.Kind == "http" {
		return docker.request(ctx, "http://"+address+"/"+strings.TrimPrefix(readiness.Path, "/"))
	}

	return probeSocket(ctx, address)
}

// Remove stops and deletes every container and network with the instance's identity.
func (docker *Docker) Remove(ctx context.Context, instance string) error {
	items, err := docker.find(ctx, client.Filters{}.Add("label", labelInstance+"="+instance))

	if err != nil {
		return err
	}

	for _, item := range items {
		if err := docker.halt(ctx, item.ID); err != nil {
			return err
		}

		if err := docker.erase(ctx, item.ID); err != nil {
			return err
		}
	}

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

func (docker *Docker) collect(ctx context.Context, filters client.Filters) (map[string]Observation, error) {
	items, err := docker.find(ctx, filters)

	if err != nil {
		return nil, err
	}

	observations := make(map[string]Observation, len(items))

	for _, item := range items {
		instance := item.Labels[labelInstance]

		if _, exists := observations[instance]; exists {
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

func (docker *Docker) halt(ctx context.Context, id string) error {
	if err := docker.restrict(ctx, id, container.RestartPolicyDisabled); err != nil {
		return err
	}

	_, err := docker.engine.ContainerStop(ctx, id, client.ContainerStopOptions{})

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

func (docker *Docker) request(ctx context.Context, address string) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)

	if err != nil {
		return err
	}

	response, err := docker.http.Do(request)

	if err != nil {
		return err
	}

	defer response.Body.Close()

	if response.StatusCode < 200 || response.StatusCode >= 400 {
		return fmt.Errorf("the readiness check returned status %d", response.StatusCode)
	}

	return nil
}

// probeSocket waits briefly after connecting. Docker's own proxy accepts connections before the application listens and
// then closes them, so an accepted connection alone proves nothing.
func probeSocket(ctx context.Context, address string) error {
	dialer := net.Dialer{Timeout: probing}
	connection, err := dialer.DialContext(ctx, "tcp", address)

	if err != nil {
		return err
	}

	defer connection.Close()

	if err := connection.SetReadDeadline(time.Now().Add(probing / 4)); err != nil {
		return err
	}

	_, err = connection.Read(make([]byte, 1))

	if err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		return nil
	}

	if errors.Is(err, io.EOF) {
		return errors.New("the connection was closed before the application answered")
	}

	return err
}

func checkReadiness(workload release.Workload) error {
	readiness := workload.Readiness

	switch readiness.Kind {
	case "", "running":
		return nil
	case "tcp", "http":
		for _, port := range workload.Ports {
			if port.Name == readiness.Port && port.Protocol != "udp" {
				return nil
			}
		}

		return fmt.Errorf("%w: readiness names an unknown tcp port %q", ErrWorkload, readiness.Port)
	default:
		return fmt.Errorf("%w: unknown readiness kind %q", ErrWorkload, readiness.Kind)
	}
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

		binding := network.PortBinding{HostIP: netip.IPv4Unspecified()}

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

	state := item.State

	if state == nil {
		return observation
	}

	if started, err := time.Parse(time.RFC3339Nano, state.StartedAt); err == nil && !started.IsZero() {
		observation.Started = &started
	}

	observation.Process = item.ID + "@" + state.StartedAt

	switch {
	case state.Restarting:
		observation.State = protocol.StateFailed
		observation.Message = fmt.Sprintf("exited with code %d and is restarting", state.ExitCode)
	case state.Dead:
		observation.State = protocol.StateFailed
		observation.Message = "the engine could not remove the container"
	case state.Paused:
		observation.Message = "the container is paused"
	case state.Running:
		observation.State = protocol.StateRunning
	case state.OOMKilled:
		observation.State = protocol.StateFailed
		observation.Message = "the container ran out of memory"
	case state.ExitCode != 0:
		observation.Message = fmt.Sprintf("exited with code %d", state.ExitCode)
	}

	return observation
}

func containerName(spec Spec) string {
	name := strings.Trim(unsafeName.ReplaceAllString(spec.Name, "-"), "-.")
	suffix := spec.Instance[:min(len(spec.Instance), 8)]

	if name == "" {
		return "runtime-" + suffix
	}

	return "runtime-" + name[:min(len(name), 48)] + "-" + suffix
}
