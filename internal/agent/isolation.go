package agent

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/moby/moby/api/types/container"
)

// processes limits the processes and threads of one container, so that a fork bomb cannot take the machine down.
const processes = 2048

// privileges is what the entrypoint of an image that starts as root commonly needs to prepare its files, change to
// another user, and stop its children. An image or workload with another user gets none of them.
var privileges = []string{"CHOWN", "DAC_OVERRIDE", "FOWNER", "KILL", "SETGID", "SETUID"}

// isolate applies the restrictions that every container gets. Changing them needs a new isolation revision, so that
// existing containers are replaced.
func (docker *Docker) isolate(ctx context.Context, spec Spec, host *container.HostConfig) error {
	user := spec.Workload.User

	if user == "" {
		image, err := docker.engine.ImageInspect(ctx, spec.Workload.Image)

		if err != nil {
			return fmt.Errorf("inspect image %s: %w", spec.Workload.Image, err)
		}

		if image.Config != nil {
			user = image.Config.User
		}
	}

	limit := int64(processes)

	host.PidsLimit = &limit
	host.CapDrop = []string{"ALL"}
	host.SecurityOpt = []string{"no-new-privileges:true"}

	if isRoot(user) {
		host.CapAdd = privileges
	}

	return nil
}

// isRoot reads an image's or workload's user. An empty one means root, and a name that cannot be resolved here does not.
func isRoot(user string) bool {
	name, _, _ := strings.Cut(user, ":")
	number, err := strconv.ParseUint(name, 10, 32)

	return name == "" || name == "root" || (err == nil && number == 0)
}
