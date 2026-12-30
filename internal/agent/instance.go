package agent

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sync"
	"time"

	"github.com/vontask/runtime/internal/deploy"
	"github.com/vontask/runtime/internal/protocol"
)

// auditing is how often managed files are hashed to find drift. Hashing on every report would read whole releases.
const auditing = 5 * time.Minute

// identifier limits what may become part of a local path or a provider label.
var identifier = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,63}$`)

// settlement is stored beside an instance's files. It lets a restarted agent resume an application that an interrupted
// operation had stopped, without waiting for the control plane.
type settlement struct {
	Provider string `json:"provider"`

	Name string `json:"name"`

	// Interrupted is true from the moment an operation may stop the application until it ends.
	Interrupted bool `json:"interrupted,omitempty"`

	// Running is whether the application should be running, which decides what a restarted machine starts again.
	Running bool `json:"running,omitempty"`

	// Condemned is the tree of a release that failed and has yet to be rolled back.
	Condemned string `json:"condemned,omitempty"`
}

type instance struct {
	id        string
	directory string

	// busy is held by whichever operation or maintenance task owns the directory and the provider object.
	busy chan struct{}

	// trip runs before the record is written.
	trip func(step string) error

	// mutex guards the fields below, which reports read while the instance is busy.
	mutex     sync.Mutex
	settled   settlement
	recovered bool
	starting  bool
	damage    string
	release   string
	ready     string
	drifted   []string
	observed  Observation

	// audited and retry are readings of Clock.Elapsed.
	audited  time.Duration
	retry    time.Duration
	failures int
}

func (item *instance) acquire(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return context.Cause(ctx)
	case item.busy <- struct{}{}:
		return nil
	}
}

func (item *instance) attempt() bool {
	select {
	case item.busy <- struct{}{}:
		return true
	default:
		return false
	}
}

func (item *instance) free() {
	<-item.busy
}

func (item *instance) update(change func()) {
	item.mutex.Lock()

	defer item.mutex.Unlock()

	change()
}

func (item *instance) active() string {
	item.mutex.Lock()

	defer item.mutex.Unlock()

	return item.release
}

func (item *instance) settlement() settlement {
	item.mutex.Lock()

	defer item.mutex.Unlock()

	return item.settled
}

// persist writes the settlement before anything it protects may happen. The caller must hold busy.
func (item *instance) persist(settled settlement) error {
	if err := item.trip("instance:record"); err != nil {
		return err
	}

	if err := os.MkdirAll(item.directory, 0o700); err != nil {
		return err
	}

	if err := writeRecord(filepath.Join(item.directory, "instance.json"), settled); err != nil {
		return fmt.Errorf("record instance: %w", err)
	}

	item.update(func() { item.settled = settled })

	return nil
}

// rest records that the application should stay stopped, before anything stops it. The caller must hold busy.
func (item *instance) rest() error {
	if _, err := os.Stat(item.directory); errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	settled := item.settlement()
	settled.Running = false

	return item.persist(settled)
}

// describe converts what is known into a report entry.
func (item *instance) describe() protocol.Instance {
	item.mutex.Lock()

	defer item.mutex.Unlock()

	observed := item.observed
	described := protocol.Instance{
		ID:        item.id,
		State:     observed.State,
		Ready:     observed.running() && observed.Process == item.ready,
		ReleaseID: item.release,
		Message:   observed.Message,
		StartedAt: observed.Started,
		Ports:     observed.Ports,
		Drifted:   item.drifted,
	}

	if described.State == "" {
		described.State = protocol.StateStopped
	}

	if item.starting && observed.running() {
		described.State = protocol.StateStarting
	}

	if item.damage != "" {
		described.State = protocol.StateDamaged
		described.Message = item.damage
	}

	return described
}

// obtain returns the instance, adding it when this is the first the agent has heard of it.
func (agent *Agent) obtain(id string) *instance {
	agent.mutex.Lock()

	defer agent.mutex.Unlock()

	item, exists := agent.instances[id]

	if !exists {
		item = &instance{
			id:        id,
			directory: filepath.Join(agent.settings.Directory, "instances", id),
			busy:      make(chan struct{}, 1),
			trip:      agent.trip,
		}

		agent.instances[id] = item
	}

	return item
}

// hold returns the instance once nothing else is using it. An instance forgotten while the caller waited is looked up
// again, because two records for one directory would not exclude each other.
func (agent *Agent) hold(ctx context.Context, id string) (*instance, error) {
	for {
		item := agent.obtain(id)

		if err := item.acquire(ctx); err != nil {
			return nil, err
		}

		if agent.obtain(id) == item {
			return item, nil
		}

		item.free()
	}
}

func (agent *Agent) snapshot() []*instance {
	agent.mutex.Lock()

	defer agent.mutex.Unlock()

	items := make([]*instance, 0, len(agent.instances))

	for _, item := range agent.instances {
		items = append(items, item)
	}

	slices.SortFunc(items, func(first, second *instance) int {
		if first.id < second.id {
			return -1
		}

		return 1
	})

	return items
}

// forget drops an instance that has no local record and that its provider no longer lists.
func (agent *Agent) forget(item *instance) {
	agent.mutex.Lock()

	defer agent.mutex.Unlock()

	if agent.instances[item.id] == item {
		delete(agent.instances, item.id)
	}
}

func (agent *Agent) open(item *instance) (*deploy.Engine, error) {
	return deploy.Open(deploy.Settings{
		Directory:  item.directory,
		Objects:    agent.objects,
		Substitute: agent.settings.Substitute,
		Now:        agent.clock.Now,
		Hook:       agent.trip,
	})
}

// discover loads local records and recovers every interrupted instance before any work is claimed.
func (agent *Agent) discover(ctx context.Context) error {
	root := filepath.Join(agent.settings.Directory, "instances")
	entries, err := os.ReadDir(root)

	if err != nil {
		return fmt.Errorf("read instances: %w", err)
	}

	for _, entry := range entries {
		if !entry.IsDir() || !identifier.MatchString(entry.Name()) {
			continue
		}

		var settled settlement

		item := agent.obtain(entry.Name())

		if err := readRecord(filepath.Join(item.directory, "instance.json"), &settled); err != nil {
			agent.logger.Error("Reading an instance record failed.", "instance", item.id, "error", err)
		}

		item.update(func() { item.settled = settled })

		if err := agent.recover(ctx, item); err != nil {
			agent.logger.Error("Recovering an instance failed and will be retried.", "instance", item.id, "error", err)
		}
	}

	return nil
}

// recover finishes an interrupted promotion and restarts the application it had stopped. It returns an error only when
// trying again could help. A damaged instance counts as recovered, because only a new release can repair it.
func (agent *Agent) recover(ctx context.Context, item *instance) error {
	if err := item.acquire(ctx); err != nil {
		return err
	}

	defer item.free()

	return agent.repair(ctx, item)
}

// repair requires the caller to hold busy.
func (agent *Agent) repair(ctx context.Context, item *instance) error {
	engine, err := agent.open(item)

	if err != nil {
		return err
	}

	defer engine.Close()

	settled := item.settlement()
	provider := agent.providers[settled.Provider]
	controlled := provider != nil && hasCapability(provider, protocol.CapabilityLifecycle)
	pending, err := engine.Pending()

	if err != nil {
		agent.damage(item, err)

		return nil
	}

	var recovery deploy.Recovery

	restore := func() error {
		var err error

		recovery, err = engine.Recover()

		return err
	}

	if pending && controlled {
		// The provider may have started the application on a half-written release before this process ran.
		if err := provider.Stop(ctx, item.id); err != nil {
			return err
		}
	}

	if pending {
		record := protocol.Record{Action: protocol.ActionRecover, InstanceID: item.id}
		err = agent.witness(record, codePromote, restore)
	} else {
		err = restore()
	}

	if errors.Is(err, deploy.ErrDamaged) {
		agent.damage(item, err)

		return nil
	}

	if err != nil {
		return err
	}

	if recovery.Interrupted {
		agent.logger.Info("Recovered an interrupted promotion.", "instance", item.id, "reverted", recovery.Reverted)
	}

	if err := agent.refresh(item, engine); err != nil {
		return err
	}

	if controlled && settled.Condemned != "" {
		settled, err = agent.retreat(ctx, item, engine, provider)

		if errors.Is(err, deploy.ErrDamaged) {
			agent.damage(item, err)

			return nil
		}

		if err != nil {
			return err
		}
	}

	if controlled && settled.Running {
		observation, err := provider.Observe(ctx, item.id)

		if err != nil {
			return err
		}

		// The machine may have restarted. Nothing here needs the control plane, because the release and the wish to run
		// it were authorised earlier.
		if settled.Interrupted || observation.State == protocol.StateStopped {
			err = agent.resume(ctx, item, engine, provider)
		}

		if err != nil && !errors.Is(err, deploy.ErrUnavailable) {
			return err
		}
	}

	if settled.Interrupted {
		settled.Interrupted = false
		settled.Condemned = ""

		if err := item.persist(settled); err != nil {
			return err
		}
	}

	item.update(func() {
		item.recovered = true
		item.damage = ""
	})

	return nil
}

// retreat finishes an interrupted rollback, so that a release known to have failed is not started again.
func (agent *Agent) retreat(
	ctx context.Context,
	item *instance,
	engine *deploy.Engine,
	provider Provider,
) (settlement, error) {
	settled := item.settlement()
	state, err := engine.State()

	if err != nil || state.Active.Tree != settled.Condemned {
		return settled, err
	}

	if err := provider.Stop(ctx, item.id); err != nil {
		return settled, err
	}

	if state.Good.Tree == "" {
		settled.Running = false

		return settled, nil
	}

	record := protocol.Record{
		Action: protocol.ActionRollback, InstanceID: item.id, ReleaseID: state.Good.Release,
	}

	err = agent.witness(record, codePromote, func() error {
		_, err := engine.Rollback()

		return err
	})

	if err != nil {
		return settled, err
	}

	return settled, agent.refresh(item, engine)
}

func (agent *Agent) damage(item *instance, err error) {
	agent.logger.Error("An instance is damaged and will not be started.", "instance", item.id, "error", err)

	item.update(func() {
		item.recovered = true
		item.damage = "The local release files do not verify. Deploy a release to repair this instance."
	})
}

// resume starts the active release without waiting for it to become ready.
func (agent *Agent) resume(ctx context.Context, item *instance, engine *deploy.Engine, provider Provider) error {
	spec, err := agent.specify(item, engine)

	if err != nil {
		return err
	}

	if err := provider.Prepare(ctx, spec); err != nil {
		return err
	}

	record := protocol.Record{Action: protocol.ActionResume, InstanceID: item.id, ReleaseID: item.active()}

	return agent.witness(record, codeStart, func() error {
		if err := provider.Ensure(ctx, spec); err != nil {
			return err
		}

		return provider.Start(ctx, item.id)
	})
}

// specify describes the active release to a provider.
func (agent *Agent) specify(item *instance, engine *deploy.Engine) (Spec, error) {
	tree, err := engine.Active()

	if err != nil {
		return Spec{}, err
	}

	workload, err := engine.Workload(tree)

	return Spec{
		Instance:  item.id,
		Name:      item.settlement().Name,
		Directory: liveDirectory(item),
		Workload:  workload,
	}, err
}

// refresh updates the reported release and drift from disk.
func (agent *Agent) refresh(item *instance, engine *deploy.Engine) error {
	state, err := engine.State()

	if err != nil {
		return err
	}

	drifted, err := engine.Inspect()

	if err != nil {
		return err
	}

	agent.drift(item, state.Active.Release, drifted)

	item.update(func() {
		item.release = state.Active.Release
		item.drifted = drifted
		item.audited = agent.clock.Elapsed()
	})

	return nil
}

// drift records changed paths unless every one of them was already known to have changed.
func (agent *Agent) drift(item *instance, release string, paths []string) {
	item.mutex.Lock()

	known := item.drifted

	item.mutex.Unlock()

	if slices.ContainsFunc(paths, func(path string) bool { return !slices.Contains(known, path) }) {
		agent.journal.Drift(item.id, release, paths)
	}
}

// retire moves an instance's files out of the way after erasing every file that may hold a secret. Nothing in this
// package deletes the rest.
func (agent *Agent) retire(item *instance, name string) error {
	if _, err := os.Stat(item.directory); err == nil {
		if err := agent.purge(item); err != nil {
			return fmt.Errorf("erase secrets: %w", err)
		}
	}

	if err := agent.trip("instance:retire"); err != nil {
		return err
	}

	if err := os.Rename(item.directory, agent.retention(name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("retain instance files: %w", err)
	}

	agent.forget(item)

	return nil
}

// purge closes the engine before it returns, because Windows cannot move a directory that is open.
func (agent *Agent) purge(item *instance) error {
	engine, err := agent.open(item)

	if err != nil {
		return err
	}

	defer engine.Close()

	return engine.Purge()
}

func (agent *Agent) retention(name string) string {
	return filepath.Join(agent.settings.Directory, "retired", name)
}

func liveDirectory(item *instance) string {
	return filepath.Join(item.directory, deploy.FilesDirectory)
}
