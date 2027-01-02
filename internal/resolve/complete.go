package resolve

import "github.com/vontask/runtime/internal/release"

// ProviderFiles only writes files, so an application that it serves needs no image.
const ProviderFiles = "files"

// CheckImage returns the violation of a workload that a target with this provider cannot run. Resolution itself
// requires no image, because a group, a template, or an application without a target may leave it out.
func CheckImage(workload release.Workload, provider string) []Violation {
	if workload.Image != "" || provider == "" || provider == ProviderFiles {
		return nil
	}

	message := "Incomplete workload: image is required by what instances run with " + provider + "."

	return []Violation{{Code: CodeIncomplete, Path: WorkloadPath, Message: message}}
}
