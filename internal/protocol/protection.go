package protocol

import (
	"path"
	"strings"
)

const CapabilityProtection Capability = "files.protected"

// Protection lists literal roots the caller may not access. Compare without case on every host so that both
// participants make the same decision even when their filesystems differ.
type Protection []string

func (roots Protection) Blocks(name string, recursive bool) bool {
	if len(roots) == 0 {
		return false
	}

	name = path.Clean(name)

	for _, root := range roots {
		if beneath(name, root) || (recursive && beneath(root, name)) {
			return true
		}
	}

	return false
}

func beneath(name string, root string) bool {
	for {
		if strings.EqualFold(name, root) {
			return true
		}

		parent := path.Dir(name)

		if parent == name {
			return false
		}

		name = parent
	}
}

func (roots Protection) Refuses(request FileRequest) bool {
	if request.Path != "" && roots.Blocks(request.Path, request.Action != FileList) {
		return true
	}

	if request.Target != "" && roots.Blocks(request.Target, true) {
		return true
	}

	for _, name := range request.Paths {
		if roots.Blocks(name, true) {
			return true
		}
	}

	return false
}
