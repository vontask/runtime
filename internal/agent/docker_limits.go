package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/system"
	"github.com/moby/moby/client"

	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

// bounds is what the engine last said about the machine. Its processors stay zero until it has.
type bounds struct {
	mutex sync.Mutex

	enforced []protocol.Capability

	resources release.Resources

	// weighted is true after a trial with a disk weight, and weightless after one that the kernel refused.
	weighted bool

	weightless bool
}

// assess asks the engine what the machine offers and which limits have an effect there.
func (docker *Docker) assess(ctx context.Context) (release.Resources, error) {
	result, err := docker.engine.Info(ctx, client.InfoOptions{})

	if err != nil {
		return release.Resources{}, fmt.Errorf("reach docker engine: %w", err)
	}

	resources := release.Resources{MemoryBytes: result.Info.MemTotal, CPUMillis: int64(result.Info.NCPU) * 1000}

	docker.bounds.mutex.Lock()

	defer docker.bounds.mutex.Unlock()

	docker.bounds.resources = resources
	docker.bounds.enforced = listEnforced(result.Info)

	return resources, nil
}

// Enforce asks the engine only when nothing has done so yet.
func (docker *Docker) Enforce(ctx context.Context) ([]protocol.Capability, error) {
	docker.bounds.mutex.Lock()

	known := docker.bounds.resources.CPUMillis > 0

	docker.bounds.mutex.Unlock()

	if !known {
		if _, err := docker.assess(ctx); err != nil {
			return nil, err
		}
	}

	docker.bounds.mutex.Lock()

	defer docker.bounds.mutex.Unlock()

	enforced := slices.Clone(docker.bounds.enforced)

	if docker.bounds.weightless {
		enforced = slices.DeleteFunc(enforced, func(limit protocol.Capability) bool {
			return limit == protocol.CapabilityTrafficLimit
		})
	}

	return enforced, nil
}

// rehearse finds out whether the kernel applies disk weights. Some engines claim so, accept one, and then fail to start
// the container, by which time the application would have been stopped. The trial names a program that does not exist, so
// nothing in the image ever runs. The kernel applies the weight before it looks for the program.
func (docker *Docker) rehearse(ctx context.Context, workload release.Workload) error {
	const name = "vontask-runtime-trial"

	docker.bounds.mutex.Lock()

	defer docker.bounds.mutex.Unlock()

	if workload.Limits.IOWeight == 0 || docker.bounds.weighted {
		return nil
	}

	if docker.bounds.weightless {
		return fmt.Errorf("%w: the kernel applies no disk weights", ErrUnsupported)
	}

	created, err := docker.engine.ContainerCreate(ctx, client.ContainerCreateOptions{
		Name:   name + "-" + docker.owner,
		Config: &container.Config{Image: workload.Image, Entrypoint: []string{"/" + name}},
		HostConfig: &container.HostConfig{
			NetworkMode: "none", Resources: container.Resources{BlkioWeight: uint16(workload.Limits.IOWeight)},
		},
	})

	// An agent that stopped during a trial left the container.
	if errdefs.IsConflict(err) {
		if err := docker.erase(ctx, name+"-"+docker.owner); err != nil {
			return err
		}

		return errors.New("an earlier trial of disk weights was interrupted and has been cleared")
	}

	if err != nil {
		return fmt.Errorf("try disk weights: %w", err)
	}

	_, failure := docker.engine.ContainerStart(ctx, created.ID, client.ContainerStartOptions{})

	if err := docker.erase(context.WithoutCancel(ctx), created.ID); err != nil {
		return err
	}

	switch {
	case failure == nil || strings.Contains(failure.Error(), name+`": stat`):
		docker.bounds.weighted = true

		return nil
	case strings.Contains(failure.Error(), "io.weight") || strings.Contains(failure.Error(), "blkio"):
		docker.bounds.weightless = true

		return fmt.Errorf("%w: the kernel applies no disk weights", ErrUnsupported)
	default:
		return fmt.Errorf("try disk weights: %w", failure)
	}
}

// Weigh returns the size of the container's writable layer.
func (docker *Docker) Weigh(ctx context.Context, instance string) (int64, error) {
	items, err := docker.mine(ctx, instance)

	if err != nil || len(items) == 0 {
		return 0, err
	}

	result, err := docker.engine.ContainerInspect(ctx, items[0].ID, client.ContainerInspectOptions{Size: true})

	if err != nil {
		return 0, fmt.Errorf("measure container: %w", err)
	}

	if result.Container.SizeRw == nil {
		return 0, errors.New("the engine did not measure the container")
	}

	return *result.Container.SizeRw, nil
}

// listEnforced returns the limits that the kernel applies. The engine accepts the others and discards them, and says so
// for disk weights only in a warning. The agent itself enforces the disk limit, on any filesystem.
func listEnforced(info system.Info) []protocol.Capability {
	enforced := []protocol.Capability{protocol.CapabilityDiskLimit}

	unweighted := info.OSType != "linux" || slices.ContainsFunc(info.Warnings, func(warning string) bool {
		return strings.HasSuffix(warning, "No io.weight support") || strings.HasSuffix(warning, "No blkio weight support")
	})

	for _, limit := range []struct {
		capability protocol.Capability
		able       bool
	}{
		// Without an account of swap, an application could leave its memory limit by swapping.
		{protocol.CapabilityMemoryLimit, info.MemoryLimit && info.SwapLimit},
		{protocol.CapabilityProcessorLimit, info.CPUCfsPeriod && info.CPUCfsQuota},
		{protocol.CapabilityProcessLimit, info.PidsLimit},
		{protocol.CapabilityTrafficLimit, !unweighted},
	} {
		if limit.able {
			enforced = append(enforced, limit.capability)
		}
	}

	return enforced
}

// admit refuses what the engine would only refuse when it creates the container, after the running one was stopped.
func (docker *Docker) admit(ctx context.Context, workload release.Workload) error {
	if _, err := docker.Enforce(ctx); err != nil {
		return err
	}

	docker.bounds.mutex.Lock()

	offered := docker.bounds.resources.CPUMillis

	docker.bounds.mutex.Unlock()

	if wanted := workload.ProcessorLimit(); wanted > offered {
		return fmt.Errorf("%w: the CPU limit is %d millis and the machine has %d", ErrUnsupported, wanted, offered)
	}

	return nil
}

// confineResources sets every limit that the engine applies.
func confineResources(workload release.Workload, host *container.HostConfig) {
	limits := workload.Limits
	processes := cmp.Or(limits.Processes, release.ProcessLimit)

	host.Memory = workload.MemoryLimit()
	host.NanoCPUs = workload.ProcessorLimit() * 1_000_000
	host.PidsLimit = &processes
	host.BlkioWeight = uint16(limits.IOWeight)

	// The engine would otherwise allow as much swap as memory.
	if limits.MemoryBytes > 0 {
		host.MemorySwap = limits.MemoryBytes + limits.SwapBytes
	}
}

// inspectWarnings catches an engine that discards a limit although it had claimed to apply it.
func inspectWarnings(workload release.Workload, warnings []string) error {
	if workload.Limits == (release.Limits{}) {
		return nil
	}

	for _, warning := range warnings {
		if strings.Contains(strings.ToLower(warning), "discarded") {
			return fmt.Errorf("%w: the engine discarded a limit: %s", ErrUnsupported, warning)
		}
	}

	return nil
}

// checkVolumes repeats the rules that a mistake would turn into lost or shared data.
func checkVolumes(manifest release.Manifest) error {
	for _, volume := range manifest.Workload.Volumes {
		if !release.ValidVolume(volume.Name) || !strings.HasPrefix(volume.Mount, "/") || volume.Mount == "/" {
			return fmt.Errorf("%w: volume %q is invalid", ErrWorkload, volume.Name)
		}
	}

	if path, volume := manifest.FindHidden(); path != "" {
		return fmt.Errorf("%w: volume %s would hide %s", ErrWorkload, volume, path)
	}

	return nil
}
