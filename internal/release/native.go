package release

import (
	"cmp"
	"regexp"
	"strings"
)

// FormatNative adds limits, volumes, and crash policies, which an agent that does not know them must refuse instead of
// leaving out. Such a manifest may also have hooks and name assets.
const FormatNative = 4

// VolumeLimit is the most volumes one workload may have.
const VolumeLimit = 16

const (
	// CrashPeriod is the period of a crash policy that names none.
	CrashPeriod = 600

	// ProcessLimit applies to a workload that names no limit of its own.
	ProcessLimit = 2048
)

var volumeName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// Limits are what the machine enforces while the application runs. Placement ignores them. Zero means that the field
// sets no limit of its own.
type Limits struct {
	// MemoryBytes replaces the reservation as the most memory the application may use.
	MemoryBytes int64 `json:"memoryBytes,omitempty"`

	// SwapBytes is allowed in addition to MemoryBytes, which it needs. Without it, the application may not swap.
	SwapBytes int64 `json:"swapBytes,omitempty"`

	// CPUMillis replaces the reservation as the most processor time the application may use.
	CPUMillis int64 `json:"cpuMillis,omitempty"`

	// Processes counts threads too.
	Processes int64 `json:"processes,omitempty"`

	// IOWeight is the share of disk time under contention, from 10 to 1000.
	IOWeight int `json:"ioWeight,omitempty"`

	// DiskBytes covers the files, the volumes, and everything the application writes elsewhere in its container.
	DiskBytes int64 `json:"diskBytes,omitempty"`
}

// Volume is a directory that belongs to one instance and that no release ever changes.
type Volume struct {
	Name string `json:"name"`

	// Mount is the absolute path where the volume appears inside the application.
	Mount string `json:"mount"`

	// SizeBytes is the most the volume may hold. Zero sets no limit.
	SizeBytes int64 `json:"sizeBytes,omitempty"`
}

// Crash decides what happens after the application exits by itself. A workload without one is restarted every time.
type Crash struct {
	// Restarts is how many times the application is started again within the period. The next exit leaves it stopped.
	Restarts int `json:"restarts"`

	// PeriodSeconds is CrashPeriod when it is zero.
	PeriodSeconds int `json:"periodSeconds,omitempty"`

	// IgnoreClean leaves an application stopped that exits with code zero, and does not count that as a crash.
	IgnoreClean bool `json:"ignoreClean,omitempty"`
}

// ValidVolume accepts names that are safe as a directory on every supported filesystem.
func ValidVolume(name string) bool {
	return volumeName.MatchString(name)
}

// MemoryLimit returns the most memory the application may use, or zero for no limit.
func (workload Workload) MemoryLimit() int64 {
	return cmp.Or(workload.Limits.MemoryBytes, workload.Resources.MemoryBytes)
}

// ProcessorLimit returns the most processor time the application may use, or zero for no limit.
func (workload Workload) ProcessorLimit() int64 {
	return cmp.Or(workload.Limits.CPUMillis, workload.Resources.CPUMillis)
}

// FindHidden returns the first file that a volume would hide from the application, with the name of that volume. A
// volume may be mounted inside the files, which is how a directory such as a game's world leaves the release.
func (manifest Manifest) FindHidden() (string, string) {
	workload := manifest.Workload

	for _, volume := range workload.Volumes {
		inside, found := strings.CutPrefix(volume.Mount, workload.Mount+"/")

		if workload.Mount == "" || !found {
			continue
		}

		for _, file := range manifest.Files {
			// Some filesystems ignore case.
			if strings.HasPrefix(strings.ToLower(file.Path)+"/", strings.ToLower(inside)+"/") {
				return file.Path, volume.Name
			}
		}
	}

	return "", ""
}

// UsesNative reports whether the workload needs FormatNative.
func (workload Workload) UsesNative() bool {
	return workload.Limits != (Limits{}) || len(workload.Volumes) > 0 || workload.Crash != nil
}

// ImageHost returns the registry that an image reference names, or docker.io when it names none.
func ImageHost(image string) string {
	const fallback = "docker.io"

	host, _, found := strings.Cut(image, "/")

	if !found || (!strings.ContainsAny(host, ".:") && host != "localhost") {
		return fallback
	}

	if host == "index.docker.io" || host == "registry-1.docker.io" {
		return fallback
	}

	return strings.ToLower(host)
}
