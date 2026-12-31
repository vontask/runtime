package agent

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

// patrolling is how often storage is compared with its limits. An application can exceed one for about that long.
const patrolling = time.Minute

var errExceeded = errors.New("the instance stores more than its workload allows")

// storage returns the directory that holds the volumes of an instance. It is outside the instance's own directory, so
// that neither a release nor a removal can touch it.
func (agent *Agent) storage(id string) string {
	return filepath.Join(agent.settings.Directory, "volumes", id)
}

// furnish creates the directories of volumes that do not exist yet. Applications run as users that this machine may not
// know, so every one of them may write. The directory above is private.
func (agent *Agent) furnish(spec Spec) error {
	for _, volume := range spec.Workload.Volumes {
		if !release.ValidVolume(volume.Name) {
			return fmt.Errorf("%w: volume %q is invalid", ErrWorkload, volume.Name)
		}

		if err := agent.trip("volume:create"); err != nil {
			return err
		}

		if err := os.MkdirAll(spec.Storage, 0o700); err != nil {
			return fmt.Errorf("create volume: %w", err)
		}

		path := filepath.Join(spec.Storage, volume.Name)
		err := os.Mkdir(path, 0o700)

		if err == nil {
			err = os.Chmod(path, 0o777)
		}

		if err != nil && !errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("create volume: %w", err)
		}
	}

	return nil
}

// survey returns the size of every volume directory of an instance. One that could not be measured is nil.
func (agent *Agent) survey(ctx context.Context, id string) (map[string]*int64, error) {
	entries, err := os.ReadDir(agent.storage(id))

	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, err
	}

	sizes := make(map[string]*int64, len(entries))

	for _, entry := range entries {
		if !entry.IsDir() || !release.ValidVolume(entry.Name()) {
			continue
		}

		sizes[entry.Name()] = nil

		if bytes, err := sumFiles(ctx, filepath.Join(agent.storage(id), entry.Name()), weightLimit); err == nil {
			sizes[entry.Name()] = &bytes
		}
	}

	return sizes, nil
}

// leftovers lists what removed instances left on this machine.
func (agent *Agent) leftovers() ([]protocol.Retained, error) {
	kept := make(map[string]protocol.Retained)

	for _, source := range []string{"volumes", "retired"} {
		entries, err := os.ReadDir(filepath.Join(agent.settings.Directory, source))

		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}

		for _, entry := range entries {
			id := entry.Name()

			if source == "retired" {
				_, id, _ = strings.Cut(id, "-")
			}

			if !entry.IsDir() || !identifier.MatchString(id) || agent.present(id) {
				continue
			}

			found, exists := kept[id]

			if !exists {
				found = protocol.Retained{InstanceID: id, Volumes: agent.itemise(id)}
			}

			found.Files = found.Files || source == "retired"
			kept[id] = found
		}
	}

	listed := make([]protocol.Retained, 0, len(kept))

	for _, found := range kept {
		listed = append(listed, found)
	}

	slices.SortFunc(listed, func(first, second protocol.Retained) int {
		return strings.Compare(first.InstanceID, second.InstanceID)
	})

	return listed, nil
}

// itemise lists the volumes of a removed instance with the sizes that were last measured.
func (agent *Agent) itemise(id string) []protocol.Storage {
	listed := []protocol.Storage{}
	entries, _ := os.ReadDir(agent.storage(id))

	agent.meter.mutex.Lock()

	defer agent.meter.mutex.Unlock()

	for _, entry := range entries {
		if entry.IsDir() && release.ValidVolume(entry.Name()) {
			listed = append(listed, protocol.Storage{Name: entry.Name(), Bytes: agent.meter.volumes[id][entry.Name()]})
		}
	}

	return listed
}

// patrol stops applications that store more than they may. Counting works on every filesystem, unlike quotas of the
// kernel, and takes effect only afterwards.
func (agent *Agent) patrol(ctx context.Context) {
	for {
		for _, item := range agent.snapshot() {
			if ctx.Err() != nil {
				return
			}

			if err := agent.police(ctx, item); err != nil && ctx.Err() == nil {
				agent.logger.Error("Checking an instance's storage failed.", "instance", item.id, "error", err)
			}
		}

		if !pause(ctx, agent.clock, patrolling) {
			return
		}
	}
}

func (agent *Agent) police(ctx context.Context, item *instance) error {
	settled := item.settlement()
	provider := agent.providers[settled.Provider]

	if provider == nil || !hasCapability(provider, protocol.CapabilityVolumes) || !item.attempt() {
		return nil
	}

	// Stopping it failed before.
	if settled.Halted == haltStorage {
		defer item.free()

		item.mutex.Lock()

		running := item.observed.running()

		item.mutex.Unlock()

		if !running {
			return nil
		}

		return provider.Stop(ctx, item.id)
	}

	spec, err := agent.outline(item)

	item.free()

	if err != nil || !settled.Running || settled.Interrupted {
		return err
	}

	// An operation must not wait for this, because counting can take minutes.
	excess := agent.assay(ctx, provider, spec)

	if !errors.Is(excess, errExceeded) {
		return excess
	}

	if !item.attempt() {
		return nil
	}

	defer item.free()

	current, err := agent.outline(item)
	settled = item.settlement()

	if err != nil || !settled.Running || settled.Interrupted || current.Workload.Limits != spec.Workload.Limits ||
		!slices.Equal(current.Workload.Volumes, spec.Workload.Volumes) {
		return err
	}

	agent.logger.Warn("An application is stopped because of its storage.", "instance", item.id, "reason", excess)

	settled.Running = false
	settled.Halted = haltStorage

	if err := item.persist(settled); err != nil {
		return err
	}

	record := protocol.Record{Action: protocol.ActionExceed, InstanceID: item.id, ReleaseID: item.active()}

	defer notify(agent.changed)

	return agent.witness(record, codeProvider, func() error { return provider.Stop(ctx, item.id) })
}

// outline describes the active release, or nothing for an instance that has none. The caller must hold busy.
func (agent *Agent) outline(item *instance) (Spec, error) {
	item.mutex.Lock()

	sound := item.recovered && item.damage == "" && item.release != ""

	item.mutex.Unlock()

	if !sound {
		return Spec{}, nil
	}

	engine, err := agent.open(item)

	if err != nil {
		return Spec{}, err
	}

	defer engine.Close()

	return agent.specify(item, engine)
}

// assay returns errExceeded with the limit that is exceeded. It reads nothing when the workload has none.
func (agent *Agent) assay(ctx context.Context, provider Provider, spec Spec) error {
	const unlimited = 1 << 62

	workload := spec.Workload
	total := int64(0)

	for _, volume := range workload.Volumes {
		if volume.SizeBytes == 0 && workload.Limits.DiskBytes == 0 {
			continue
		}

		bytes, err := sumFiles(ctx, filepath.Join(spec.Storage, volume.Name), unlimited)

		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("measure volume %s: %w", volume.Name, err)
		}

		if volume.SizeBytes > 0 && bytes > volume.SizeBytes {
			return fmt.Errorf(
				"%w: volume %s holds %d bytes and may hold %d", errExceeded, volume.Name, bytes, volume.SizeBytes,
			)
		}

		total += bytes
	}

	if workload.Limits.DiskBytes == 0 {
		return nil
	}

	bytes, err := sumFiles(ctx, spec.Directory, unlimited)

	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("measure files: %w", err)
	}

	total += bytes

	if layered, able := provider.(Layered); able {
		bytes, err := layered.Weigh(ctx, spec.Instance)

		if err != nil {
			return err
		}

		total += bytes
	}

	if total > workload.Limits.DiskBytes {
		return fmt.Errorf("%w: it uses %d bytes and may use %d", errExceeded, total, workload.Limits.DiskBytes)
	}

	return nil
}

// erase deletes the volumes and retained files of a removed instance. Repeating it finds less to delete.
func (task *errand) erase() error {
	if !hasCapability(task.provider, protocol.CapabilityVolumes) {
		return fail(codeUnsupported, ErrUnsupported)
	}

	if task.agent.present(task.item.id) {
		return fail(codePresent, errors.New("the instance still exists on this machine, so its data was left alone"))
	}

	if task.agent.claimed(task.item.id) {
		return fail(codePresent, errors.New("another instance is taking over a volume of this one, so its data was left alone"))
	}

	if err := task.begin(); err != nil {
		return err
	}

	task.journey.record("erase", "Deleting the data that the removed instance left.")

	retired, err := task.agent.retired(task.item.id)

	if err != nil {
		return fail(codeInternal, err)
	}

	for _, target := range []struct {
		directory string

		names []string
	}{{"volumes", []string{task.item.id}}, {"retired", retired}} {
		if err := task.agent.obliterate(target.directory, target.names); err != nil {
			return fail(codeInternal, err)
		}
	}

	task.agent.forget(task.item)

	return nil
}

// obliterate deletes entries of one of the agent's own directories. A symbolic link is deleted and never followed.
func (agent *Agent) obliterate(directory string, names []string) error {
	root, err := os.OpenRoot(filepath.Join(agent.settings.Directory, directory))

	if err != nil {
		return err
	}

	defer root.Close()

	for _, name := range names {
		if err := agent.trip("erase:" + directory); err != nil {
			return err
		}

		if err := root.RemoveAll(name); err != nil {
			return fmt.Errorf("delete retained data: %w", err)
		}
	}

	return nil
}

// curate removes images that this agent pulled and that no kept release needs. It gives up when any instance cannot be
// read, because that instance may need one.
func (agent *Agent) curate(ctx context.Context) error {
	if agent.settings.Idle < 0 {
		return nil
	}

	needed := make(map[string]bool)

	for _, item := range agent.snapshot() {
		if !item.attempt() {
			return nil
		}

		err := agent.require(item, needed)

		item.free()

		if err != nil {
			return fmt.Errorf("read the images of instance %s: %w", item.id, err)
		}
	}

	limit := time.Now().Add(-agent.settings.Idle)

	var failures []error

	for _, provider := range agent.providers {
		curator, able := provider.(Curator)

		if !able {
			continue
		}

		removed, err := curator.Curate(ctx, needed, limit)

		failures = append(failures, err)

		if len(removed) == 0 {
			continue
		}

		agent.logger.Info("Removed unused images.", "images", removed)

		agent.note(protocol.Record{
			Action: protocol.ActionImage, Phase: protocol.PhaseObserved, Count: len(removed),
		}, ordinary)
	}

	return errors.Join(failures...)
}

// require adds the images of every release that the instance could still return to. The caller must hold busy.
func (agent *Agent) require(item *instance, needed map[string]bool) error {
	if _, err := os.Lstat(item.directory); errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	engine, err := agent.open(item)

	if errors.Is(err, ErrAbsent) {
		return nil
	}

	if err != nil {
		return err
	}

	defer engine.Close()

	images, err := engine.Images()

	for _, image := range images {
		needed[image] = true
	}

	return err
}
