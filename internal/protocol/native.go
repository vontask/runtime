package protocol

import (
	"time"

	"github.com/vontask/runtime/internal/release"
)

const (
	// KindErase deletes the data that a removed instance left on its agent.
	KindErase Kind = "erase"

	// ActionCrash reports that an application exited by itself.
	ActionCrash = "instance.crashed"

	// ActionExceed reports an application that was stopped because it stored more than its workload allows.
	ActionExceed = "instance.limit_exceeded"

	// ActionImage reports images that the agent had pulled and removed again because nothing used them.
	ActionImage = "image.removed"
)

const (
	// CapabilityVolumes keeps directories that belong to an instance and not to a release, and deletes them on request.
	CapabilityVolumes Capability = "volumes"

	// CapabilityCrashes restarts applications as their crash policy says and records every crash.
	CapabilityCrashes Capability = "crashes"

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

	// MemoryExhausted is true when the kernel killed the application at its memory limit.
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

// ListNeeds returns the capabilities that a workload's limits, volumes, and crash policy need. A provider without one of
// them has to refuse the workload.
func ListNeeds(workload release.Workload) []Capability {
	var needed []Capability

	limits := workload.Limits
	sized := false

	for _, volume := range workload.Volumes {
		sized = sized || volume.SizeBytes > 0
	}

	for _, need := range []struct {
		capability Capability

		applies bool
	}{
		{CapabilityMemoryLimit, limits.MemoryBytes > 0},
		{CapabilityProcessorLimit, limits.CPUMillis > 0},
		{CapabilityProcessLimit, limits.Processes > 0},
		{CapabilityTrafficLimit, limits.IOWeight > 0},
		{CapabilityDiskLimit, limits.DiskBytes > 0 || sized},
		{CapabilityVolumes, len(workload.Volumes) > 0},
		{CapabilityCrashes, workload.Crash != nil},
	} {
		if need.applies {
			needed = append(needed, need.capability)
		}
	}

	return needed
}
