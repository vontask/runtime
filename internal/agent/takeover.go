package agent

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/vontask/runtime/internal/deploy"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

// arriving begins the name of a volume between its two owners. No volume can have such a name, so it is never mounted.
const arriving = ".arriving-"

var (
	errOccupied = errors.New("the instance's own volume holds data, and the request does not allow it to be exchanged")

	errAbsent = errors.New("the removed instance has no such volume on this machine")
)

// exchange is the takeover of one volume. Both places are on one file system, so each step is a single rename.
type exchange struct {
	Operation string `json:"operation"`

	// Source is the removed instance, and Volume its volume.
	Source string `json:"source"`

	Volume string `json:"volume"`

	Name string `json:"name"`

	// Origin is what the control plane knew about the removed instance when it queued the takeover.
	Origin *protocol.TakeoverSource `json:"origin,omitempty"`

	// Claimed is true once the volume has left its former owner. Only then is the instance's own volume moved.
	Claimed bool `json:"claimed,omitempty"`
}

// takeover gives the stopped instance a volume of a removed one. What its own volume held is retained in exchange.
func (task *errand) takeover(engine *deploy.Engine) error {
	request := task.operation.Takeover

	if !hasCapability(task.provider, protocol.CapabilityTakeover) {
		return fail(codeUnsupported, ErrUnsupported)
	}

	if request == nil || !identifier.MatchString(request.InstanceID) || request.InstanceID == task.item.id ||
		!release.ValidVolume(request.Volume) || !release.ValidVolume(request.Name) {
		return fail(codeInvalid, errors.New("the operation does not name a volume to take over"))
	}

	if err := task.healthy(); err != nil {
		return err
	}

	// An earlier attempt was interrupted after it had recorded the takeover, and recovery has finished it.
	if task.item.settlement().Exchanged == task.operation.ID {
		return task.witnessExchange(request, func() error { return nil })
	}

	if err := task.mounts(engine, request.Name); err != nil {
		return err
	}

	observation, err := task.provider.Observe(task.soft, task.item.id)

	if err != nil {
		return task.interpret(codeProvider, err)
	}

	if observation.running() || task.item.settlement().Running {
		return fail(codeRunning, errors.New("the instance has to be stopped before it can use data from a removed instance"))
	}

	// Nothing may erase the volume or deploy to its former owner meanwhile.
	source, err := task.agent.hold(task.soft, request.InstanceID)

	if err != nil {
		return err
	}

	defer source.free()

	if task.agent.present(source.id) {
		return fail(codePresent, errors.New("the instance that owns the volume still exists on this machine"))
	}

	defer task.agent.forget(source)

	if task.agent.claimed(source.id) {
		return fail(codePresent, errors.New("another instance is taking over a volume of the same instance"))
	}

	if err := task.agent.compatible(task.item.id, *request); err != nil {
		return err
	}

	if err := task.begin(); err != nil {
		return err
	}

	settled := task.item.settlement()
	settled.Exchange = exchange{
		Operation: task.operation.ID, Source: source.id, Volume: request.Volume, Name: request.Name,
		Origin: request.Source,
	}

	if err := task.item.persist(settled); err != nil {
		return fail(codeInternal, err)
	}

	task.journey.record("takeover", "Taking over the volume of the removed instance.")

	err = task.witnessExchange(request, func() error {
		return task.agent.transplant(task.item)
	})

	if err != nil {
		// Recovery finishes what has begun before anything else happens to the instance.
		task.item.update(func() { task.item.recovered = false })

		return fail(codeInternal, err)
	}

	return nil
}

// witnessExchange journals what the takeover adopted and records whether the exchange completed.
func (task *errand) witnessExchange(request *protocol.Takeover, act func() error) error {
	record := task.record("")
	record.Action = protocol.ActionExchange
	record.ReleaseID = task.item.active()
	record.Exchange = &protocol.VolumeExchange{
		Volume: request.Name, SourceInstanceID: request.InstanceID, SourceVolume: request.Volume, Source: request.Source,
	}

	return task.agent.witness(record, codeInternal, act)
}

// mounts refuses a volume that the active release does not mount, because its content would seem to be lost.
func (task *errand) mounts(engine *deploy.Engine, name string) error {
	tree, err := engine.Active()

	if err != nil {
		return task.interpret(codeInternal, err)
	}

	workload, err := engine.Workload(tree)

	if err != nil {
		return task.interpret(codeInternal, err)
	}

	declared := slices.ContainsFunc(workload.Volumes, func(volume release.Volume) bool { return volume.Name == name })

	if !declared {
		return fail(codeInvalid, fmt.Errorf("the active release has no volume named %q", name))
	}

	return nil
}

// compatible checks both volumes before anything moves.
func (agent *Agent) compatible(id string, request protocol.Takeover) error {
	info, err := os.Lstat(filepath.Join(agent.storage(request.InstanceID), request.Volume))

	if errors.Is(err, fs.ErrNotExist) || (err == nil && !info.IsDir()) {
		return fail(codeAbsent, errAbsent)
	}

	if err != nil {
		return fail(codeInternal, err)
	}

	entries, err := os.ReadDir(filepath.Join(agent.storage(id), request.Name))

	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fail(codeInternal, err)
	}

	if len(entries) > 0 && !request.Replace {
		return fail(codeOccupied, errOccupied)
	}

	return nil
}

// claimed reports whether an instance has an unfinished takeover of a volume from the given one.
func (agent *Agent) claimed(source string) bool {
	return slices.ContainsFunc(agent.snapshot(), func(item *instance) bool {
		return item.settlement().Exchange.Source == source
	})
}

// transplant carries out the recorded exchange. Every step can be interrupted and is recognised by what is on disk, so
// repeating it finishes the exchange. The caller must hold busy, and the application must be stopped.
func (agent *Agent) transplant(item *instance) error {
	settled := item.settlement()
	pending := settled.Exchange
	former := filepath.Join(agent.storage(pending.Source), pending.Volume)
	own := filepath.Join(agent.storage(item.id), pending.Name)
	between := filepath.Join(agent.storage(item.id), arriving+pending.Name)

	if !pending.Claimed {
		if err := agent.relocate("volume:claim", former, between); err != nil {
			return err
		}

		settled.Exchange.Claimed = true

		if err := item.persist(settled); err != nil {
			return err
		}
	}

	if _, err := os.Lstat(between); err == nil {
		// Removing succeeds only for an empty directory, which is not worth keeping.
		if _, err := os.Lstat(own); err == nil && os.Remove(own) != nil {
			if err := agent.relocate("volume:retain", own, former); err != nil {
				return err
			}
		}

		if err := agent.relocate("volume:place", between, own); err != nil {
			return err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	// An empty directory would be listed as data that the removed instance still has.
	_ = os.Remove(agent.storage(pending.Source))

	settled.Exchange = exchange{}
	settled.Exchanged = pending.Operation

	return item.persist(settled)
}

// relocate renames a directory unless an earlier attempt has done so already.
func (agent *Agent) relocate(step, from, to string) error {
	if err := agent.trip(step); err != nil {
		return err
	}

	if _, err := os.Lstat(from); errors.Is(err, fs.ErrNotExist) {
		if _, err := os.Lstat(to); err == nil {
			return nil
		}

		return errAbsent
	}

	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}

	return os.Rename(from, to)
}
