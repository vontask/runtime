package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"maps"
	"net"
	"net/url"
	"strconv"
	"sync"
	"time"

	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/resolve"
)

var errPorts = errors.New("no host port is free in the agent's range")

// Range is the host ports an agent may give to instances, including both ends.
type Range struct {
	First int

	Last int
}

// registry remembers which host ports belong to which instance. An allocation lasts until the instance is removed, so
// that a rollback finds its ports again.
type registry struct {
	limits Range

	// taken reports whether something else on the machine uses a port.
	taken func(port release.Port) bool

	mutex sync.Mutex
	held  map[string]map[string]int
}

// assign gives every port without a fixed host port one of its own. A port already published for the instance stays.
func (registry *registry) assign(id string, ports, published []release.Port) (map[string]int, error) {
	registry.mutex.Lock()

	defer registry.mutex.Unlock()

	used := make(map[int]bool)

	for _, allocation := range registry.held {
		for _, number := range allocation {
			used[number] = true
		}
	}

	for _, port := range ports {
		used[port.Host] = true
	}

	allocation := maps.Clone(registry.held[id])

	if allocation == nil {
		allocation = make(map[string]int)
	}

	for _, port := range ports {
		if port.Host != 0 {
			continue
		}

		port.Host = allocation[port.Name]

		if port.Host != 0 && (publishes(published, port) || !registry.taken(port)) {
			continue
		}

		if !registry.choose(id, &port, used) {
			return nil, errPorts
		}

		used[port.Host] = true
		allocation[port.Name] = port.Host
	}

	registry.held[id] = allocation

	return maps.Clone(allocation), nil
}

// choose begins at a place that depends on the instance, so a port is rarely reused soon after its instance is gone.
func (registry *registry) choose(id string, port *release.Port, used map[int]bool) bool {
	size := registry.limits.Last - registry.limits.First + 1
	digest := fnv.New32a()

	_, _ = digest.Write([]byte(id + "/" + port.Name))

	start := int(digest.Sum32() % uint32(size))

	for step := range size {
		port.Host = registry.limits.First + (start+step)%size

		if !used[port.Host] && !registry.taken(*port) {
			return true
		}
	}

	return false
}

func (registry *registry) restore(id string, allocation map[string]int) {
	registry.mutex.Lock()

	defer registry.mutex.Unlock()

	registry.held[id] = maps.Clone(allocation)
}

func (registry *registry) release(id string) {
	registry.mutex.Lock()

	defer registry.mutex.Unlock()

	delete(registry.held, id)
}

func publishes(published []release.Port, port release.Port) bool {
	for _, candidate := range published {
		if candidate.Name == port.Name && candidate.Host == port.Host {
			return true
		}
	}

	return false
}

// occupied asks only on the loopback address, because listening elsewhere makes some firewalls ask the user.
func occupied(port release.Port) bool {
	address := net.JoinHostPort(loopback, strconv.Itoa(port.Host))

	if port.Protocol == "udp" {
		connection, err := net.ListenPacket("udp4", address)

		if err != nil {
			return true
		}

		return connection.Close() != nil
	}

	// Windows allows a second listener beside one that uses every address, so a successful one proves nothing there.
	if connection, err := net.DialTimeout("tcp4", address, time.Second); err == nil {
		_ = connection.Close()

		return true
	}

	listener, err := net.Listen("tcp4", address)

	if err != nil {
		return true
	}

	return listener.Close() != nil
}

// supply returns the values that only this agent knows about the instance, and the host ports it allocated.
func (task *errand) supply(source release.Workload) (map[string]string, map[string]int, error) {
	var allocation map[string]int

	if _, able := task.provider.(Supplier); able {
		allocation = task.ports
	} else if hasCapability(task.provider, protocol.CapabilityPorts) {
		observation, err := task.provider.Observe(task.soft, task.item.id)

		if err != nil {
			return nil, nil, task.interpret(codeProvider, err)
		}

		var published []release.Port

		if observation.running() {
			published = observation.Ports
		}

		allocation, err = task.agent.ports.assign(task.item.id, source.Ports, published)

		if err != nil {
			return nil, nil, fail(codePorts, err)
		}
	}

	agent := task.agent
	values := map[string]string{
		resolve.InstanceID:      task.operation.InstanceID,
		resolve.InstanceName:    task.operation.Name,
		resolve.InstanceOrdinal: strconv.Itoa(task.operation.Ordinal),
		resolve.AgentID:         agent.id,
		resolve.AgentName:       agent.name,
	}

	if address := agent.locate(task.soft); address != "" {
		values[resolve.MachineAddress] = address
	}

	for _, port := range source.Ports {
		if number := cmp.Or(port.Host, allocation[port.Name]); number != 0 {
			values[resolve.PortPrefix+port.Name] = strconv.Itoa(number)
		}
	}

	return values, allocation, nil
}

// locate returns the configured address of this machine, or the one it uses to reach the control plane. Connecting a
// datagram socket chooses a route without sending anything.
func (agent *Agent) locate(ctx context.Context) string {
	if agent.settings.Location != "" {
		return agent.settings.Location
	}

	address, err := url.Parse(agent.client.address)

	if err != nil {
		return ""
	}

	dialer := net.Dialer{Timeout: probing}
	port := cmp.Or(address.Port(), "443")
	connection, err := dialer.DialContext(ctx, "udp", net.JoinHostPort(address.Hostname(), port))

	if err != nil {
		agent.logger.Warn("The machine's address could not be detected.", "error", err)

		return ""
	}

	defer connection.Close()

	host, _, _ := net.SplitHostPort(connection.LocalAddr().String())

	return host
}

func (limits Range) check() error {
	if limits.First < 1 || limits.Last > 65535 || limits.First > limits.Last {
		return fmt.Errorf("the port range %d-%d is invalid", limits.First, limits.Last)
	}

	return nil
}
