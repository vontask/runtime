package protocol

import (
	"slices"
	"time"

	"github.com/vontask/runtime/internal/release"
)

const (
	// KindReinstall runs the installation procedure of the active release again and replaces what it produced before.
	KindReinstall Kind = "reinstall"

	// KindTakeover gives a stopped instance a volume that a removed one left on the same agent.
	KindTakeover Kind = "takeover"

	// ActionExchange reports that an instance took over the volume of a removed one.
	ActionExchange = "instance.volume_exchanged"

	// ActionProcedure is followed by the name of a procedure that ran.
	ActionProcedure = "procedure."

	// KindErase deletes the data that a removed instance left on its agent.
	KindErase Kind = "erase"

	// KindRestore replaces an instance's data with a verified backup, or accepts the replaced data's removal.
	KindRestore Kind = "restore"

	// ActionCrash reports that an application exited by itself.
	ActionCrash = "instance.crashed"

	// ActionExceed reports an application that was stopped because it stored more than its workload allows.
	ActionExceed = "instance.limit_exceeded"

	// ActionImage reports images that the agent had pulled and removed again because nothing used them.
	ActionImage = "image.removed"

	// ActionRetain reports that the data of a relocation was set aside on its former machine.
	ActionRetain = "instance.data_retained"

	// ActionMovedErase reports that moved data was deleted on its former machine.
	ActionMovedErase = "instance.moved_data_erased"
)

const (
	// ProcedureStarted marks the agent's report that an installation or upgrade procedure began.
	ProcedureStarted = "started"

	// ProcedureOutput marks a chunk of output written by an installation or upgrade procedure.
	ProcedureOutput = "output"

	// ProcedureSucceeded marks the agent's report that a procedure completed successfully.
	ProcedureSucceeded = "succeeded"

	// ProcedureFailed marks the agent's report that a procedure failed.
	ProcedureFailed = "failed"
)

const (
	// CapabilityVolumes keeps directories that belong to an instance and not to a release, and deletes them on request.
	CapabilityVolumes Capability = "volumes"

	// CapabilityBrowsing opens file sessions in volumes. An agent without it would use the live directory instead.
	CapabilityBrowsing Capability = "volumes.files"

	// CapabilityTakeover moves a retained volume to another instance.
	CapabilityTakeover Capability = "volumes.takeover"

	// CapabilityCrashes restarts applications as their crash policy says and records every crash.
	CapabilityCrashes Capability = "crashes"

	// CapabilityProcedures runs installation and upgrade procedures in containers of their own.
	CapabilityProcedures Capability = "procedures"

	// CapabilityRequests asks an application to stop with a line for its console or with a signal of its own.
	CapabilityRequests Capability = "stop.requests"

	// CapabilityPatterns waits for a line of an application's output before it counts as ready.
	CapabilityPatterns Capability = "readiness.console"

	// CapabilitySettings changes values in an application's own files before every start.
	CapabilitySettings Capability = "settings"

	// CapabilityAddresses publishes a port on one address of the machine. An agent without it would use every address.
	CapabilityAddresses Capability = "ports.address"

	// The capabilities below depend on the machine as well as on the provider. One that is missing means that the limit
	// would have no effect there.

	CapabilityMemoryLimit Capability = "limits.memory"

	CapabilityProcessorLimit Capability = "limits.cpu"

	CapabilityProcessLimit Capability = "limits.processes"

	CapabilityTrafficLimit Capability = "limits.io"

	CapabilityDiskLimit Capability = "limits.disk"
)

const (
	// CrashLimit is the most crashes one report may carry. The agent keeps the others for the next.
	CrashLimit = 10

	// OutputLimit bounds the output kept with a crash, in bytes.
	OutputLimit = 16 << 10
)

// Registry is the access to one image registry. It is a secret as a whole and must never be logged or stored.
type Registry struct {
	// Host is what the image reference begins with, or docker.io for a reference that names none.
	Host string `json:"host"`

	Username string `json:"username"`

	Password string `json:"password"`
}

// Crash is one exit that nobody asked for.
type Crash struct {
	// ID is the same whenever the same exit is reported again.
	ID string `json:"id"`

	InstanceID string `json:"instanceId"`

	Placement int64 `json:"placement"`

	ReleaseID string `json:"releaseId,omitempty"`

	StartedAt *time.Time `json:"startedAt,omitempty"`

	At time.Time `json:"at"`

	ExitCode int `json:"exitCode"`

	// MemoryExhausted is true when the engine reported that the kernel killed the application at its memory limit.
	// Docker sometimes loses that report, so false together with exit code 137 leaves the cause open.
	MemoryExhausted bool `json:"memoryExhausted,omitempty"`

	// Restarted is false when the crash policy left the application stopped.
	Restarted bool `json:"restarted"`

	// Output is the end of what the application wrote. Values of the release's secrets have been replaced.
	Output string `json:"output,omitempty"`
}

// Retained is what a removed instance left on the machine.
type Retained struct {
	InstanceID string `json:"instanceId"`

	Volumes []Storage `json:"volumes"`

	// Files is true while the instance's files are kept too. Unlike volumes, they expire.
	Files bool `json:"files,omitempty"`
}

// Storage is one volume. Bytes is nil until it was measured.
type Storage struct {
	Name string `json:"name"`

	Bytes *int64 `json:"bytes,omitempty"`
}

// Takeover names a retained volume and the one it becomes.
type Takeover struct {
	// InstanceID is the removed instance.
	InstanceID string `json:"instanceId"`

	// Volume is its volume, and Name the volume of the operation's own instance.
	Volume string `json:"volume"`

	Name string `json:"name"`

	// Replace allows an exchange with a volume that holds data.
	Replace bool `json:"replace,omitempty"`

	// Source is what the control plane knew about the removed instance when it queued the operation.
	Source *TakeoverSource `json:"source,omitempty"`
}

// TakeoverSource is the known origin of a volume that a takeover adopts.
type TakeoverSource struct {
	InstanceName string `json:"instanceName,omitempty"`

	ApplicationID string `json:"applicationId,omitempty"`

	EnvironmentID string `json:"environmentId,omitempty"`

	AgentID string `json:"agentId"`

	Placement int64 `json:"placement"`

	Provider string `json:"provider,omitempty"`

	// CapturedAt is when the control plane recorded this source identity.
	CapturedAt time.Time `json:"capturedAt"`
}

const (
	// VerificationPending means the exchange has not yet been confirmed.
	VerificationPending = "pending"

	// VerificationVerified means the agent confirmed that the exchange completed.
	VerificationVerified = "verified"

	// VerificationUnverified means the outcome ended without that confirmation.
	VerificationUnverified = "unverified"

	// VerificationUnavailable means the source identity could not be established.
	VerificationUnavailable = "unavailable"
)

// VolumeExchange is the provenance an agent journals for one takeover exchange.
type VolumeExchange struct {
	// Volume is the receiving instance's volume that now holds the adopted data.
	Volume string `json:"volume"`

	// SourceInstanceID is the removed instance and SourceVolume its volume.
	SourceInstanceID string `json:"sourceInstanceId"`

	SourceVolume string `json:"sourceVolume"`

	// Source is the identity the control plane recorded when the takeover was queued, when known.
	Source *TakeoverSource `json:"source,omitempty"`

	Verification string `json:"verification"`
}

// ListNeeds returns the capabilities that a workload needs beyond files, ports, and probes. A provider without one
// of them has to refuse the workload.
func ListNeeds(workload release.Workload) []Capability {
	var needed []Capability

	limits := []release.Limits{workload.Limits}
	sized := false

	for _, procedure := range []*release.Procedure{workload.Install, workload.Upgrade} {
		if procedure != nil {
			limits = append(limits, procedure.Limits)
		}
	}

	bound := slices.ContainsFunc(workload.Ports, func(port release.Port) bool { return port.Address != "" })

	limited := func(uses func(limits release.Limits) bool) bool { return slices.ContainsFunc(limits, uses) }

	for _, volume := range workload.Volumes {
		sized = sized || volume.SizeBytes > 0
	}

	for _, need := range []struct {
		capability Capability

		applies bool
	}{
		{CapabilityMemoryLimit, limited(func(limits release.Limits) bool { return limits.MemoryBytes > 0 })},
		{CapabilityProcessorLimit, limited(func(limits release.Limits) bool { return limits.CPUMillis > 0 })},
		{CapabilityProcessLimit, limited(func(limits release.Limits) bool { return limits.Processes > 0 })},
		{CapabilityTrafficLimit, limited(func(limits release.Limits) bool { return limits.IOWeight > 0 })},
		{CapabilityDiskLimit, sized || limited(func(limits release.Limits) bool { return limits.DiskBytes > 0 })},
		{CapabilityVolumes, len(workload.Volumes) > 0},
		{CapabilityCrashes, workload.Crash != nil},
		{CapabilityProcedures, workload.Install != nil || workload.Upgrade != nil},
		{CapabilityRequests, workload.Stop != (release.Halt{})},
		{CapabilityPatterns, workload.Readiness.Kind == release.ReadyConsole},
		{CapabilitySettings, len(workload.Settings) > 0},
		{CapabilityAddresses, bound},
	} {
		if need.applies {
			needed = append(needed, need.capability)
		}
	}

	return needed
}
