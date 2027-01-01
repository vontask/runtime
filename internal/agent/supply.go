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
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/resolve"
)

var (
	errPorts = errors.New("no host port is free in the agent's range")

	errConflict = errors.New("a host port is not free")
)

const (
	// vacating is how long an instance waits for its own port, which the engine may hold for a moment after the
	// container has stopped.
	vacating = 5 * time.Second

	// glancing separates looks at such a port.
	glancing = 100 * time.Millisecond
)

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

	// fixed holds the ports that releases name themselves, and held the ones allocated for each name.
	mutex sync.Mutex
	held  map[string]map[string]int
	fixed map[string][]release.Port
}

func newRegistry(limits Range) *registry {
	return &registry{
		limits: limits,
		taken:  occupied,
		held:   make(map[string]map[string]int),
		fixed:  make(map[string][]release.Port),
	}
}

// assign gives every port without a fixed host port one of its own. A port already published for the instance stays. A
// fixed port that something else has is refused here, because the application would otherwise be stopped for nothing.
func (registry *registry) assign(id string, ports, published []release.Port) (map[string]int, error) {
	registry.mutex.Lock()

	defer registry.mutex.Unlock()

	used := make(map[int]bool)

	for owner, allocation := range registry.held {
		for _, number := range allocation {
			used[number] = true
		}

		if owner != id {
			for _, port := range ports {
				if port.Host != 0 && slices.Contains(slices.Collect(maps.Values(allocation)), port.Host) {
					return nil, fmt.Errorf("%w: %d is allocated to another instance", errConflict, port.Host)
				}
			}
		}
	}

	for owner, reserved := range registry.fixed {
		for _, port := range reserved {
			used[port.Host] = true

			if owner != id && overlaps(ports, port) {
				return nil, fmt.Errorf("%w: %d belongs to another instance", errConflict, port.Host)
			}
		}
	}

	reserved := slices.Clone(registry.fixed[id])

	for _, port := range ports {
		if port.Host == 0 {
			continue
		}

		used[port.Host] = true

		if !overlaps(published, port) && registry.taken(port) {
			return nil, fmt.Errorf("%w: something else on this machine uses %d", errConflict, port.Host)
		}

		if !overlaps(reserved, port) {
			reserved = append(reserved, port)
		}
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
	registry.fixed[id] = reserved

	return maps.Clone(allocation), nil
}

// owned returns the ports that already belong to the instance and that its container does not publish now.
func (registry *registry) owned(id string, ports, published []release.Port) []release.Port {
	registry.mutex.Lock()

	defer registry.mutex.Unlock()

	var owned []release.Port

	for _, port := range ports {
		if port.Host == 0 {
			port.Host = registry.held[id][port.Name]
		} else if !overlaps(registry.fixed[id], port) {
			continue
		}

		if port.Host != 0 && !overlaps(published, port) {
			owned = append(owned, port)
		}
	}

	return owned
}

// vacate waits until the instance's own ports are free. One that stays in use belongs to something else by now, which
// assign settles.
func (agent *Agent) vacate(ctx context.Context, id string, ports, published []release.Port) {
	limit := agent.clock.Elapsed() + vacating

	for _, port := range agent.ports.owned(id, ports, published) {
		for agent.ports.taken(port) && agent.clock.Elapsed() < limit {
			if !pause(ctx, agent.clock, glancing) {
				return
			}
		}
	}
}

// reserved returns the fixed ports of an instance, including those of the release that it is replacing.
func (registry *registry) reserved(id string) []release.Port {
	registry.mutex.Lock()

	defer registry.mutex.Unlock()

	return slices.Clone(registry.fixed[id])
}

// settle gives up the fixed ports that the accepted release no longer names.
func (registry *registry) settle(id string, ports []release.Port) []release.Port {
	registry.mutex.Lock()

	defer registry.mutex.Unlock()

	kept := slices.DeleteFunc(slices.Clone(registry.fixed[id]), func(port release.Port) bool {
		return !overlaps(ports, port)
	})

	registry.fixed[id] = kept

	return slices.Clone(kept)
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

func (registry *registry) restore(id string, settled settlement) {
	registry.mutex.Lock()

	defer registry.mutex.Unlock()

	registry.held[id] = maps.Clone(settled.Ports)
	registry.fixed[id] = slices.Clone(settled.Reserved)
}

func (registry *registry) release(id string) {
	registry.mutex.Lock()

	defer registry.mutex.Unlock()

	delete(registry.held, id)
	delete(registry.fixed, id)
}

// overlaps reports whether one of the ports listens where port does.
func overlaps(ports []release.Port, port release.Port) bool {
	return slices.ContainsFunc(ports, func(candidate release.Port) bool {
		apart := candidate.Address != "" && port.Address != "" && candidate.Address != port.Address

		return !apart && candidate.Host == port.Host &&
			cmp.Or(candidate.Protocol, "tcp") == cmp.Or(port.Protocol, "tcp")
	})
}

func publishes(published []release.Port, port release.Port) bool {
	for _, candidate := range published {
		if candidate.Name == port.Name && candidate.Host == port.Host {
			return true
		}
	}

	return false
}

// occupied asks only on the loopback address, because listening elsewhere makes some firewalls ask the user. A port with
// an address of its own may be free there while something else uses it on another address, so only that one counts.
func occupied(port release.Port) bool {
	host := cmp.Or(port.Address, loopback)

	// An agent in a network of its own cannot listen on the machine's addresses, so the engine finds out instead.
	if host != loopback && !attached(host) {
		return false
	}

	address := net.JoinHostPort(host, strconv.Itoa(port.Host))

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

// attached reports whether an address belongs to a network that this process can use.
func attached(host string) bool {
	addresses, err := net.InterfaceAddrs()

	return err == nil && slices.ContainsFunc(addresses, func(candidate net.Addr) bool {
		network, _, err := net.ParseCIDR(candidate.String())

		return err == nil && network.String() == host
	})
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

		// A release can arrive before the application that it replaces has stopped, as in a migration from a panel.
		// The engine refuses the start while something else still uses a port.
		if !task.operation.Running {
			published = append(slices.Clone(published), source.Ports...)
		}

		task.agent.vacate(task.soft, task.item.id, source.Ports, published)

		allocation, err = task.agent.ports.assign(task.item.id, source.Ports, published)

		if errors.Is(err, errConflict) {
			return nil, nil, fail(codeConflict, err)
		}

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

	if limit := source.MemoryLimit(); limit > 0 {
		values[resolve.MemoryLimit] = strconv.FormatInt(limit>>20, 10)
	}

	for _, port := range source.Ports {
		if number := cmp.Or(port.Host, allocation[port.Name]); number != 0 {
			values[resolve.PortPrefix+port.Name] = strconv.Itoa(number)
		}
	}

	task.describePanel(source, allocation, values)

	return values, allocation, nil
}

// describePanel adds the values that applications for Pterodactyl and Pelican expect.
func (task *errand) describePanel(source release.Workload, allocation map[string]int, values map[string]string) {
	maps.Copy(values, resolve.PanelValues(source))

	values[resolve.PanelUUID] = cmp.Or(task.operation.ServerUUID, task.operation.InstanceID)
	values[resolve.PanelLocation] = task.agent.settings.Labels["location"]
	values[resolve.PanelTimezone] = task.agent.zone

	// A panel does not translate ports, so the application listens on its allocation.
	if _, able := task.provider.(Supplier); able {
		port := resolve.PrimaryPort(source.Ports)

		if number := cmp.Or(port.Host, allocation[port.Name]); number != 0 {
			values[resolve.PanelPort] = strconv.Itoa(number)
		}
	}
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
