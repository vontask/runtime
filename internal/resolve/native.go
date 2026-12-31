package resolve

import (
	"fmt"
	"strings"

	"github.com/vontask/runtime/internal/release"
)

const (
	// minMemory is the least a container engine accepts.
	minMemory = 6 << 20

	maxProcesses = 1 << 20

	maxRestarts = 100
)

func checkLimitRules(workload release.Workload) []string {
	var problems []string

	limits := workload.Limits
	resources := workload.Resources

	if min(limits.MemoryBytes, limits.SwapBytes, limits.CPUMillis, limits.Processes, limits.DiskBytes) < 0 {
		problems = append(problems, "limits must not be negative")
	}

	if limits.MemoryBytes > 0 && limits.MemoryBytes < max(minMemory, resources.MemoryBytes) {
		problems = append(
			problems,
			fmt.Sprintf("limits.memoryBytes must be at least %d and no less than resources.memoryBytes", minMemory),
		)
	}

	if limits.SwapBytes > 0 && limits.MemoryBytes == 0 {
		problems = append(problems, "limits.swapBytes needs limits.memoryBytes")
	}

	if limits.CPUMillis > 0 && limits.CPUMillis < max(10, resources.CPUMillis) {
		problems = append(problems, "limits.cpuMillis must be at least 10 and no less than resources.cpuMillis")
	}

	if limits.Processes > maxProcesses {
		problems = append(problems, fmt.Sprintf("limits.processes must be at most %d", maxProcesses))
	}

	if weight := limits.IOWeight; weight != 0 && (weight < 10 || weight > 1000) {
		problems = append(problems, "limits.ioWeight must be between 10 and 1000")
	}

	return problems
}

func checkVolumeRules(workload release.Workload) []string {
	var problems []string

	names := map[string]bool{}
	mounts := []string{}

	if len(workload.Volumes) > release.VolumeLimit {
		problems = append(problems, fmt.Sprintf("volumes must have at most %d items", release.VolumeLimit))
	}

	for index, volume := range workload.Volumes {
		report := func(reason string) {
			problems = append(problems, fmt.Sprintf("volumes.%d %s", index, reason))
		}

		if !release.ValidVolume(volume.Name) {
			report("needs a name of lowercase letters, digits, and hyphens")
		} else if names[volume.Name] {
			report("repeats the name of another volume")
		}

		if !validMountPath(volume.Mount) {
			report("needs an absolute, normalised mount below the root")
		} else if overlapsMount(volume.Mount, mounts) {
			report("must not be mounted inside or around another volume")
		} else if strings.HasPrefix(workload.Mount+"/", volume.Mount+"/") {
			report("must not be mounted around the files")
		}

		if volume.SizeBytes < 0 {
			report("must not have a negative size")
		}

		names[volume.Name] = true
		mounts = append(mounts, volume.Mount)
	}

	return problems
}

func overlapsMount(mount string, others []string) bool {
	for _, other := range others {
		if strings.HasPrefix(mount+"/", other+"/") || strings.HasPrefix(other+"/", mount+"/") {
			return true
		}
	}

	return false
}

func checkCrashRules(crash *release.Crash) []string {
	var problems []string

	if crash == nil {
		return nil
	}

	if crash.Restarts < 0 || crash.Restarts > maxRestarts {
		problems = append(problems, fmt.Sprintf("crash.restarts must be between 0 and %d", maxRestarts))
	}

	if !withinTimeRange(crash.PeriodSeconds) {
		problems = append(problems, fmt.Sprintf("crash.periodSeconds must be between 0 and %d", maxSeconds))
	}

	return problems
}
