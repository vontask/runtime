package fleet

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

// demand is what one instance of a release asks of a provider.
type demand struct {
	reservation

	files bool

	probed bool

	// console is whether a hook sends a line to the application.
	console bool

	// native lists what its limits, volumes, and crash policy need.
	native []protocol.Capability

	// owed is what policy asks for one particular instance. It limits where the instance may be placed.
	owed Obligation
}

// reservation is what an instance holds on its agent.
type reservation struct {
	memory int64

	cpu int64

	// ports are fixed host ports, such as tcp/25565.
	ports []string
}

// provider is an agent's own description of one provider.
type provider struct {
	Name string `json:"name"`

	Available bool `json:"available"`

	Message *string `json:"message"`

	Capabilities []string `json:"capabilities"`

	// Limit is the most instances the provider can hold, when the agent knows of one.
	Limit *int `json:"limit"`
}

// machine is an agent as placement sees it.
type machine struct {
	id uuid.UUID

	name string

	labels map[string]string

	cordoned bool

	compatible bool

	fresh bool

	reported *time.Time

	total reservation

	used reservation

	// bound holds the fixed host ports the agent sees in use, including ports it chose itself.
	bound []string

	// load counts every instance on the agent.
	load int

	// held counts them by provider.
	held map[string]int

	providers []provider
}

// reason explains why an agent cannot take an instance.
type reason struct {
	code generated.CapacityReasonCode

	message string
}

func measureManifest(manifest release.Manifest) demand {
	workload := manifest.Workload

	measured := demand{
		reservation: reservation{memory: workload.Resources.MemoryBytes, cpu: workload.Resources.CPUMillis},
		files:       len(manifest.Files) > 0,
		probed:      workload.Readiness.Kind == "tcp" || workload.Readiness.Kind == "http",
		native:      protocol.ListNeeds(workload),
	}

	for _, phase := range release.ListPhases() {
		hook := workload.Hooks.SelectPhase(phase)

		if hook != nil && hook.Kind == release.HookConsole {
			measured.console = true
		}
	}

	if changes := workload.Hooks.Changes; changes != nil {
		for _, rule := range changes.Rules {
			measured.console = measured.console || rule.Kind == release.HookConsole
		}
	}

	for _, port := range workload.Ports {
		if port.Host != 0 {
			measured.ports = append(measured.ports, cmp.Or(port.Protocol, "tcp")+"/"+strconv.Itoa(port.Host))
		}
	}

	return measured
}

// within removes what the provider ignores. A provider that runs no process has nothing to limit or publish.
func (wanted demand) within(chosen provider) reservation {
	if !chosen.offers(protocol.CapabilityLifecycle) {
		return reservation{}
	}

	return wanted.widen(reservation{})
}

func (chosen provider) offers(capability protocol.Capability) bool {
	return slices.Contains(chosen.Capabilities, string(capability))
}

// lacks returns the first capability the demand needs and the provider does not have.
func (chosen provider) lacks(wanted demand) protocol.Capability {
	for _, capability := range wanted.needs(chosen.offers(protocol.CapabilityLifecycle)) {
		if !chosen.offers(capability) {
			return capability
		}
	}

	return ""
}

// needs lists the capabilities the demand uses. A provider that runs no process is only asked for files.
func (wanted demand) needs(running bool) []protocol.Capability {
	needed := []protocol.Capability{}

	for _, need := range []struct {
		capability protocol.Capability

		applies bool
	}{
		{protocol.CapabilityFiles, wanted.files},
		{protocol.CapabilityReadiness, running && wanted.probed},
		{protocol.CapabilityResources, running && (wanted.memory > 0 || wanted.cpu > 0)},
		{protocol.CapabilityPorts, running && len(wanted.ports) > 0},
		{protocol.CapabilityConsole, running && wanted.console},
	} {
		if need.applies {
			needed = append(needed, need.capability)
		}
	}

	if running {
		return append(needed, wanted.native...)
	}

	// Without these the application would lack files or settings, even where Runtime does not start it.
	for _, need := range []protocol.Capability{protocol.CapabilityProcedures, protocol.CapabilitySettings} {
		if slices.Contains(wanted.native, need) {
			needed = append(needed, need)
		}
	}

	return needed
}

// widen covers both reservations, because either release may be running until a rollout settles.
func (held reservation) widen(other reservation) reservation {
	ports := slices.Concat(held.ports, other.ports)

	slices.Sort(ports)

	return reservation{
		memory: max(held.memory, other.memory),
		cpu:    max(held.cpu, other.cpu),
		ports:  slices.Compact(ports),
	}
}

func (held reservation) equals(other reservation) bool {
	return held.memory == other.memory && held.cpu == other.cpu && slices.Equal(held.ports, other.ports)
}

func (host *machine) find(name string) (provider, bool) {
	for _, offered := range host.providers {
		if offered.Name == name {
			return offered, true
		}
	}

	return provider{}, false
}

// admits reports why a new instance cannot be placed here, or nil when it can.
func (host *machine) admits(name string, labels map[string]string, wanted demand) *reason {
	switch {
	case !host.compatible && host.reported != nil:
		return &reason{generated.CapacityReasonCodeIncompatible, "The agent on this machine uses an unsupported protocol version."}
	case !host.fresh:
		return &reason{generated.CapacityReasonCodeStale, "The agent on this machine has not reported recently."}
	case host.cordoned:
		return &reason{generated.CapacityReasonCodeCordoned, "The machine takes no new instances."}
	}

	if problem := host.supports(name, wanted); problem != nil {
		return problem
	}

	if problem := host.enforces(name, wanted.owed); problem != nil {
		return problem
	}

	if problem := host.differs(labels); problem != nil {
		return problem
	}

	offered, _ := host.find(name)

	if offered.Limit != nil && host.held[name] >= *offered.Limit {
		message := fmt.Sprintf("The machine has room for %d instances with %s, and all are taken.", *offered.Limit, name)

		return &reason{generated.CapacityReasonCodeInstanceLimit, message}
	}

	asked := wanted.within(offered)

	// A reservation says nothing about ports the agent allocated. It keeps those for the instances that have them.
	for _, port := range asked.ports {
		if slices.Contains(host.bound, port) {
			return &reason{
				generated.CapacityReasonCodePortConflict, "Another instance was given host port " + port + ".",
			}
		}
	}

	return host.fits(reservation{}, asked)
}

func (host *machine) differs(labels map[string]string) *reason {
	for key, value := range labels {
		if held, exists := host.labels[key]; !exists || held != value {
			message := fmt.Sprintf("The machine does not have the label %s=%s.", key, value)

			return &reason{generated.CapacityReasonCodeLabelMismatch, message}
		}
	}

	return nil
}

// spare returns how many more instances fit the provider with the least room, or nil when none has a limit.
func (host *machine) spare() *int {
	var least *int

	for _, offered := range host.providers {
		if offered.Limit == nil {
			continue
		}

		if room := max(*offered.Limit-host.held[offered.Name], 0); least == nil || room < *least {
			least = &room
		}
	}

	return least
}

func (host *machine) supports(name string, wanted demand) *reason {
	offered, exists := host.find(name)

	if !exists {
		return &reason{generated.CapacityReasonCodeProviderMissing, "The machine cannot run instances with " + name + "."}
	}

	if !offered.Available {
		return &reason{
			generated.CapacityReasonCodeProviderUnavailable, "The machine cannot use " + name + ".",
		}
	}

	if missing := offered.lacks(wanted); missing != "" {
		message := fmt.Sprintf("Running with %s does not support %s.", name, missing)

		return &reason{generated.CapacityReasonCodeCapabilityMissing, message}
	}

	return nil
}

// fits checks only what grows, so an agent whose capacity shrank can still update what it already runs.
func (host *machine) fits(held reservation, wanted reservation) *reason {
	free := host.total.memory - host.used.memory

	if growth := wanted.memory - held.memory; growth > 0 && growth > free {
		message := fmt.Sprintf("The instance needs %d more bytes of memory and %d are free.", growth, max(free, 0))

		return &reason{generated.CapacityReasonCodeInsufficientMemory, message}
	}

	free = host.total.cpu - host.used.cpu

	if growth := wanted.cpu - held.cpu; growth > 0 && growth > free {
		message := fmt.Sprintf("The instance needs %d more CPU millis and %d are free.", growth, max(free, 0))

		return &reason{generated.CapacityReasonCodeInsufficientCPU, message}
	}

	for _, port := range wanted.ports {
		if !slices.Contains(held.ports, port) && slices.Contains(host.used.ports, port) {
			return &reason{
				generated.CapacityReasonCodePortConflict, "Another instance reserves host port " + port + ".",
			}
		}
	}

	return nil
}

// adjust replaces one instance's reservation. Ports are only added, which is safe until the next load.
func (host *machine) adjust(held reservation, wanted reservation) {
	host.used.memory += wanted.memory - held.memory
	host.used.cpu += wanted.cpu - held.cpu
	host.used.ports = append(host.used.ports, wanted.ports...)
}

// LockPlacement serialises everything that adds a reservation in a workspace, takes an agent out of use, or changes what
// policies ask of the providers there.
func LockPlacement(ctx context.Context, tx pgx.Tx, workspace uuid.UUID) error {
	const statement = "SELECT pg_advisory_xact_lock(hashtextextended('fleet.placement:' || $1::text, 0))"

	return runStatement(ctx, tx, "lock placement", statement, workspace)
}

// loadMachines returns every agent that has not been revoked, ordered by ID.
func loadMachines(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	now time.Time,
) ([]*machine, error) {
	const statement = `
		SELECT a.id, a.name, a.labels, a.cordoned, a.protocol, a.reported_at, a.memory_bytes, a.cpu_millis,
			` + providerColumn + `, held.memory, held.cpu, held.load,
			ARRAY(SELECT unnest(i.reserved_ports) FROM instances i WHERE i.agent_id = a.id AND i.removed_at IS NULL),
			coalesce((SELECT jsonb_object_agg(counted.provider, counted.number) FROM (
				SELECT i.provider, count(*) AS number FROM instances i
				WHERE i.agent_id = a.id AND i.removed_at IS NULL GROUP BY i.provider) counted), '{}'),
			ARRAY(SELECT coalesce(nullif(port ->> 'protocol', ''), 'tcp') || '/' || (port ->> 'host')
				FROM instance_observations o CROSS JOIN LATERAL jsonb_array_elements(o.ports) port
				WHERE o.agent_id = a.id AND coalesce(port ->> 'host', '0') <> '0')
		FROM agents a
		CROSS JOIN LATERAL (
			SELECT coalesce(sum(i.reserved_memory_bytes), 0)::bigint AS memory,
				coalesce(sum(i.reserved_cpu_millis), 0)::bigint AS cpu, count(*) AS load
			FROM instances i WHERE i.agent_id = a.id AND i.removed_at IS NULL
		) held
		WHERE a.workspace_id = $1 AND a.revoked_at IS NULL ORDER BY a.id`

	scan := func(row pgx.CollectableRow) (*machine, error) {
		var version *int

		host := &machine{}

		err := row.Scan(
			&host.id,
			&host.name,
			&host.labels,
			&host.cordoned,
			&version,
			&host.reported,
			&host.total.memory,
			&host.total.cpu,
			&host.providers,
			&host.used.memory,
			&host.used.cpu,
			&host.load,
			&host.used.ports,
			&host.held,
			&host.bound,
		)

		host.compatible = version != nil && protocol.Accepts(*version)
		host.fresh = host.compatible && host.reported != nil && host.reported.After(freshAfter(now))

		return host, err
	}

	return collectRows(ctx, source, scan, "load agents", statement, workspace)
}

// freshAfter is the oldest receive time that is still trusted.
func freshAfter(now time.Time) time.Time {
	return now.Add(-protocol.ReportDeadline)
}

const (
	// providerColumn describes the providers of agent a.
	providerColumn = `coalesce((
		SELECT jsonb_agg(jsonb_build_object('name', p.name, 'available', p.available, 'message', p.message,
			'capabilities', p.capabilities, 'limit', p.instance_limit) ORDER BY p.name)
		FROM agent_providers p WHERE p.agent_id = a.id), '[]')`

	// observationJoins adds what is known about instance i.
	observationJoins = `
		LEFT JOIN agents a ON a.id = i.agent_id
		LEFT JOIN agent_providers p ON p.agent_id = i.agent_id AND p.name = i.provider
		LEFT JOIN instance_observations o ON o.instance_id = i.id AND o.agent_id = i.agent_id`
)

// protocolCondition is true while this server understands agent a.
func protocolCondition() string {
	return fmt.Sprintf("a.protocol BETWEEN %d AND %d", protocol.Minimum, protocol.Version)
}

// reachCondition is true while an instance's agent reports and its provider answers. The parameter holds the result of
// freshAfter.
func reachCondition(position int) string {
	return "coalesce(a.revoked_at IS NULL AND " + protocolCondition() +
		" AND a.reported_at > $" + strconv.Itoa(position) + " AND p.available, false)"
}

// trustCondition is true while an instance's observation may be believed.
func trustCondition(position int) string {
	return "(o.state IS NOT NULL AND " + reachCondition(position) + ")"
}

// readyCondition counts maintained files as ready because nothing observes the process that uses them.
func readyCondition(position int) string {
	return "coalesce((o.ready OR o.state = 'managed') AND " + reachCondition(position) + ", false)"
}
