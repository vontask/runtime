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
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/vontask/runtime/internal/deploy"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

// auditing is how often managed files are hashed to find drift. Hashing on every report would read whole releases.
const auditing = 5 * time.Minute

// identifier limits what may become part of a local path or a provider label.
var identifier = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,63}$`)

var errForgotten = errors.New("the instance was removed from this machine")

// settlement is stored beside an instance's files. It lets a restarted agent resume an application that an interrupted
// operation had stopped, without waiting for the control plane.
type settlement struct {
	Provider string `json:"provider"`

	Name string `json:"name"`

	// Placement is the newest generation of the assignment that this agent has accepted.
	Placement int64 `json:"placement,omitempty"`

	// Fenced is a newer generation that this agent was not given. Until an operation carries at least that one, the
	// instance may neither run nor change here.
	Fenced int64 `json:"fenced,omitempty"`

	// Retain asks that the data of the generation named by Fenced is kept as moved data after the application stops.
	Retain bool `json:"retain,omitempty"`

	// Held keeps the application stopped and its files unwritable until a later operation or placement starts it.
	Held bool `json:"held,omitempty"`

	// Ports holds the host port allocated for each named port, including those of earlier releases.
	Ports map[string]int `json:"ports,omitempty"`

	// Reserved holds the host ports that releases of the instance name themselves.
	Reserved []release.Port `json:"reserved,omitempty"`

	// Interrupted is true from the moment an operation may stop the application until it ends.
	Interrupted bool `json:"interrupted,omitempty"`

	// Running is whether the application should be running, which decides what a restarted machine starts again.
	Running bool `json:"running,omitempty"`

	// Live is true while an operation may change files only under the running application. Recovery then leaves the
	// application running as well.
	Live bool `json:"live,omitempty"`

	// Incoming is the release an operation is replacing the active one with, recorded before the application stops.
	Incoming deploy.Pointer `json:"incoming,omitzero"`

	// Condemned is the tree of a release that failed and has yet to be rolled back.
	Condemned string `json:"condemned,omitempty"`

	// Doomed is the installation that was promoted with it.
	Doomed string `json:"doomed,omitempty"`

	// Absence is set while hooks may have left the application without traffic. It outlives the operation.
	Absence absence `json:"absence,omitzero"`

	// Upgrading is the key of an upgrade procedure that has begun, until its outcome is known.
	Upgrading string `json:"upgrading,omitempty"`

	// Upgraded lists the keys of those that finished.
	Upgraded []string `json:"upgraded,omitempty"`

	// Exchange is an unfinished takeover of a volume. The application must not run meanwhile.
	Exchange exchange `json:"exchange,omitzero"`

	// Exchanged is the operation whose takeover finished last.
	Exchanged string `json:"exchanged,omitempty"`

	// Importing is the import whose copy is not verified and in place yet. Until it is, or is discarded, the application
	// stays stopped and its files unwritable.
	Importing string `json:"importing,omitempty"`

	// Received is the import that finished last.
	Received received `json:"received,omitzero"`

	// Crashes holds the times of exits that still count against the crash policy.
	Crashes []time.Time `json:"crashes,omitempty"`

	// Handled is the process whose exit was judged last.
	Handled string `json:"handled,omitempty"`

	// Halted says why the agent itself has stopped the application.
	Halted string `json:"halted,omitempty"`

	// Backlog holds what is known about change hooks.
	Backlog backlog `json:"backlog,omitzero"`

	// Lapse is what policy did because current policy or space for evidence was lacking. It outlives operations.
	Lapse lapse `json:"lapse,omitzero"`
}

func (settled settlement) conclude() settlement {
	settled.Interrupted = false
	settled.Live = false
	settled.Incoming = deploy.Pointer{}
	settled.Condemned = ""
	settled.Doomed = ""
	settled.Crashes = nil
	settled.Halted = ""

	return settled
}

type instance struct {
	id        string
	directory string

	// busy is held by whichever operation or maintenance task owns the directory and the provider object.
	busy chan struct{}

	// forgotten is set once the agent has let go of the instance. Whoever still refers to it can no longer occupy it, or
	// opening its directory would create the directory again.
	forgotten atomic.Bool

	// vacant marks a placeholder that only excludes operations. It is never reported.
	vacant bool

	// supplier decides where the files are, although the record does not name the provider yet. vacated is true once
	// they were moved back here for a removal. Both are guarded by mutex.
	supplier Supplier
	vacated  bool

	// watch is what is known about live changes, or nil before the first look. Only the holder of busy may use it.
	watch *watch

	// unwatched is true once nothing about live changes is left, unsent while the control plane lacks something, and
	// differing counts the changes in place. glance is the reading of Clock.Elapsed before which no look is due.
	unwatched atomic.Bool
	unsent    atomic.Bool
	differing atomic.Int64
	glance    atomic.Int64

	// trip runs before the record is written.
	trip func(step string) error

	// mutex guards the fields below, which reports read while the instance is busy.
	mutex     sync.Mutex
	settled   settlement
	lost      bool
	recovered bool
	starting  bool
	owing     bool
	damage    string
	release   string
	ready     string
	drifted   []string
	observed  Observation
	engaged   engagement
	exposed   exposure

	// audited and retry are readings of Clock.Elapsed.
	audited  time.Duration
	retry    time.Duration
	failures int

	// returning is the reading of Clock.Elapsed after which traffic may be returned again, and setbacks counts the
	// attempts that failed.
	returning time.Duration
	setbacks  int

	// hooking is the change hook that runs now, which is not waiting although it is recorded as pending.
	hooking string

	// fence is a newer placement that the control plane reported and that is not yet in the settlement.
	fence int64

	// retain asks that the fenced placement's data be kept as moved data.
	retain bool
}

func (item *instance) acquire(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return context.Cause(ctx)
	case item.busy <- struct{}{}:
	}

	if item.forgotten.Load() {
		item.free()

		return errForgotten
	}

	return nil
}

func (item *instance) attempt() bool {
	select {
	case item.busy <- struct{}{}:
	default:
		return false
	}

	if item.forgotten.Load() {
		item.free()

		return false
	}

	return true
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
	settled.Crashes = nil
	settled.Halted = ""

	return item.persist(settled)
}

// hold records that the application must stay stopped and its files unwritable until a later operation starts it.
// The caller must hold busy.
func (item *instance) hold() error {
	if _, err := os.Stat(item.directory); errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	settled := item.settlement()
	settled.Running = false
	settled.Held = true

	return item.persist(settled)
}

// clearHold removes a durable hold without starting the application. The caller must hold busy.
func (item *instance) clearHold() error {
	if _, err := os.Stat(item.directory); errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	settled := item.settlement()

	if !settled.Held {
		return nil
	}

	settled.Held = false

	return item.persist(settled)
}

// describe converts what is known into a report entry.
func (item *instance) describe() protocol.Instance {
	item.mutex.Lock()

	defer item.mutex.Unlock()

	observed := item.observed
	absent := item.settled.Absence != (absence{}) && observed.running()

	quarantined := item.settled.Lapse.Quarantined

	described := protocol.Instance{
		ID:        item.id,
		Placement: item.settled.Placement,
		State:     observed.State,
		Ready:     observed.running() && observed.Process == item.ready && !absent && !quarantined,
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

	if absent && !item.starting {
		described.Message = "Traffic has not been returned to this instance."
	}

	if quarantined {
		described.Message = "The agent has lacked current policy or space for evidence, so policy withdrew the ports."
	}

	if item.settled.Halted != "" && !observed.running() {
		described.State = protocol.StateFailed
		described.Message = "The application crashed more often than its crash policy allows and stays stopped."

		if item.settled.Halted == haltStorage {
			described.Message = "The application was stopped because the instance stores more than its workload allows."
		}

		if item.settled.Halted == haltPolicy {
			described.Message = "Policy stopped the application because the agent lacked current policy or space for evidence."
		}
	}

	if observed.running() {
		for _, pending := range item.settled.Backlog.current(observed.Process) {
			if pending.Name != item.hooking {
				described.PendingHooks = append(described.PendingHooks, pending)
			}
		}
	}

	if item.owing && !observed.running() {
		described.Message = "The upgrade procedure of the release has not finished, so the application stays stopped."
	}

	if item.settled.Fenced > 0 {
		described.Message = "The instance was placed again without this agent."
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
		item = agent.create(id)
	}

	return item
}

// create requires the caller to hold mutex.
func (agent *Agent) create(id string) *instance {
	item := &instance{
		id:        id,
		directory: filepath.Join(agent.settings.Directory, "instances", id),
		busy:      make(chan struct{}, 1),
		trip:      agent.trip,
	}

	agent.instances[id] = item

	return item
}

// reserve keeps operations away from an instance that this agent has no record of. It returns nil when there is one.
// The caller must forget and free the result.
func (agent *Agent) reserve(id string) *instance {
	agent.mutex.Lock()

	defer agent.mutex.Unlock()

	if _, exists := agent.instances[id]; exists {
		return nil
	}

	item := agent.create(id)
	item.vacant = true
	item.busy <- struct{}{}

	return item
}

// hold returns the instance once nothing else is using it. An instance forgotten while the caller waited is looked up
// again, because two records for one directory would not exclude each other.
func (agent *Agent) hold(ctx context.Context, id string) (*instance, error) {
	for {
		item := agent.obtain(id)

		err := item.acquire(ctx)

		if errors.Is(err, errForgotten) {
			continue
		}

		if err != nil {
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
		if !item.vacant {
			items = append(items, item)
		}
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
// forget requires the caller to hold busy.
func (agent *Agent) forget(item *instance) {
	agent.mutex.Lock()

	defer agent.mutex.Unlock()

	item.forgotten.Store(true)

	if agent.instances[item.id] == item {
		delete(agent.instances, item.id)
	}
}

func (agent *Agent) open(item *instance) (*deploy.Engine, error) {
	files, err := agent.house(item)

	if err != nil {
		return nil, err
	}

	return deploy.Open(deploy.Settings{
		Directory:  item.directory,
		Files:      files,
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
		err := readRecord(filepath.Join(item.directory, "instance.json"), &settled)

		if err != nil {
			agent.logger.Error("Reading an instance record failed.", "instance", item.id, "error", err)
		}

		item.update(func() {
			item.settled = settled
			item.lost = err != nil && !errors.Is(err, fs.ErrNotExist)
		})

		agent.ports.restore(item.id, settled)

		if err := agent.recover(ctx, item); err != nil {
			agent.logger.Error("Recovering an instance failed and will be retried.", "instance", item.id, "error", err)
		}
	}

	return nil
}

// recover finishes an interrupted promotion and restarts the application it had stopped. It returns an error only when
// trying again could help. A damaged instance counts as recovered, because only a new release can repair it.
func (agent *Agent) recover(ctx context.Context, item *instance) error {
	err := item.acquire(ctx)

	if errors.Is(err, errForgotten) {
		return nil
	}

	if err != nil {
		return err
	}

	defer item.free()

	return agent.repair(ctx, item)
}

// evict stops an instance that was placed again without this agent. The record comes first, so a restart cannot start
// the application in between. The caller must hold busy.
func (agent *Agent) evict(ctx context.Context, item *instance) error {
	item.mutex.Lock()

	settled := item.settled
	fence := item.fence
	retain := item.retain

	item.mutex.Unlock()

	if fence <= max(settled.Placement, settled.Fenced) {
		if settled.Retain && settled.Fenced > 0 {
			return agent.retainMoved(ctx, item, settled)
		}

		return nil
	}

	settled = settled.conclude()
	settled.Fenced = fence
	settled.Retain = retain
	settled.Running = false

	if err := item.persist(settled); err != nil {
		return err
	}

	provider := agent.providers[settled.Provider]
	record := protocol.Record{Action: protocol.ActionFence, InstanceID: item.id}

	err := agent.witness(record, codeProvider, func() error {
		if provider == nil || !hasCapability(provider, protocol.CapabilityLifecycle) {
			return nil
		}

		return provider.Stop(ctx, item.id)
	})

	if err == nil && settled.Retain {
		err = agent.retainMoved(ctx, item, settled)
	}

	// Recovery stops the application again until that succeeds.
	item.update(func() { item.recovered = err == nil })

	notify(agent.changed)

	return err
}

// rebuild replaces a damaged instance record with what the providers show. The caller must hold busy.
func (agent *Agent) rebuild(ctx context.Context, item *instance) error {
	item.mutex.Lock()

	lost := item.lost

	item.mutex.Unlock()

	if !lost {
		return nil
	}

	var settled settlement

	location := filepath.Join(item.directory, "instance.json")
	err := readRecord(location, &settled)

	if err != nil && !errors.Is(err, errCorrupt) {
		return fmt.Errorf("read instance record: %w", err)
	}

	if err == nil {
		item.update(func() {
			item.settled = settled
			item.lost = false
		})

		return nil
	}

	placement := agent.ledger.placement(item.id)
	settled = settlement{Placement: placement}

	for name, provider := range agent.providers {
		if !hasCapability(provider, protocol.CapabilityLifecycle) {
			continue
		}

		observation, err := provider.Observe(ctx, item.id)

		if err != nil {
			return err
		}

		// An application that is not running may have been stopped on purpose, so only a new operation starts it.
		if observation.Exists {
			settled = settlement{Provider: name, Placement: placement, Running: observation.running()}
			settled.Ports = make(map[string]int)

			for _, port := range observation.Ports {
				if port.Host >= agent.settings.Ports.First && port.Host <= agent.settings.Ports.Last {
					settled.Ports[port.Name] = port.Host
				} else if port.Host != 0 {
					settled.Reserved = append(settled.Reserved, port)
				}
			}
		}
	}

	if err := quarantine(location, location); err != nil {
		return err
	}

	agent.note(protocol.Record{
		Action: protocol.ActionRebuild, Phase: protocol.PhaseObserved, InstanceID: item.id,
	}, essential)

	if err := item.persist(settled); err != nil {
		return err
	}

	item.update(func() { item.lost = false })

	agent.ports.restore(item.id, settled)

	return nil
}

// repair requires the caller to hold busy.
func (agent *Agent) repair(ctx context.Context, item *instance) error {
	if err := agent.rebuild(ctx, item); err != nil {
		return err
	}

	settled := item.settlement()
	provider := agent.providers[settled.Provider]
	controlled := provider != nil && hasCapability(provider, protocol.CapabilityLifecycle)

	defer agent.unhand(ctx, item, provider)

	if settled.Fenced > 0 {
		if controlled {
			if err := provider.Stop(ctx, item.id); err != nil {
				return err
			}
		}

		if settled.Retain {
			return agent.retainMoved(ctx, item, settled)
		}

		item.update(func() { item.recovered = true })

		return nil
	}

	if err := agent.conclude(ctx, item, provider, controlled); err != nil {
		return fmt.Errorf("finish a restore: %w", err)
	}

	if settled.Held {
		if controlled {
			if err := quiesce(ctx, provider, item.id); err != nil {
				return err
			}
		}

		item.update(func() { item.recovered = true })

		return nil
	}

	engine, err := agent.open(item)

	// There is nothing left to recover. A deployment creates the instance again.
	if errors.Is(err, ErrAbsent) {
		item.update(func() { item.recovered = true })

		return nil
	}

	if err != nil {
		return err
	}

	defer engine.Close()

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

	// Recovery deletes unfinished installations, which nothing may still write to.
	if err := agent.clear(ctx, item, provider); err != nil {
		return err
	}

	if settled.Exchange != (exchange{}) {
		if controlled {
			if err := quiesce(ctx, provider, item.id); err != nil {
				return err
			}
		}

		if err := agent.transplant(item); err != nil {
			return fmt.Errorf("finish the takeover of a volume: %w", err)
		}

		settled = item.settlement()
	}

	if pending && controlled {
		// The provider may have started the application on a half-written release before this process ran.
		if err := pacify(ctx, provider, item.id, settled.Live); err != nil {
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

	if controlled && settled.Interrupted && settled.Running && settled.Condemned == "" {
		if err := agent.advance(ctx, item, engine, provider); err != nil {
			return err
		}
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

	supervised := false

	if controlled && !settled.Interrupted {
		supervised, err = agent.supervise(ctx, item, engine, provider)

		if err != nil && !errors.Is(err, deploy.ErrUnavailable) {
			return err
		}

		settled = item.settlement()
	}

	if controlled && settled.Running {
		observation, err := provider.Observe(ctx, item.id)

		if err != nil {
			return err
		}

		// The machine may have restarted. Nothing here needs the control plane, because the release and the wish to run
		// it were authorised earlier.
		// An application with a crash policy that has exited since is left to the next judgement.
		// A live operation never stopped the application, so one that still runs needs nothing.
		halted := settled.Interrupted && (!settled.Live || !observation.running())

		if halted || (observation.State == protocol.StateStopped && (!supervised || !observation.Exists)) {
			err = agent.resume(ctx, item, engine, provider)
		}

		if err != nil && !errors.Is(err, deploy.ErrUnavailable) {
			return err
		}
	}

	if settled.Interrupted {
		settled.Absence = item.settlement().Absence

		if err := item.persist(settled.conclude()); err != nil {
			return err
		}
	}

	item.update(func() {
		item.recovered = true
		item.damage = ""
	})

	return nil
}

// advance promotes the release that an interrupted operation had already stopped the application for. The operation was
// authorised when it began, and starting the old release first would only add another interruption.
func (agent *Agent) advance(ctx context.Context, item *instance, engine *deploy.Engine, provider Provider) error {
	incoming := item.settlement().Incoming
	state, err := engine.State()

	if err != nil || incoming.Tree == "" || state.Active == incoming {
		return err
	}

	observation, err := provider.Observe(ctx, item.id)

	// An application that never stopped keeps running until the next attempt.
	if err != nil || observation.running() {
		return err
	}

	// The engine may still be restarting a crashed one.
	if err := quiesce(ctx, provider, item.id); err != nil {
		return err
	}

	agent.preserve(item, engine)

	record := protocol.Record{Action: protocol.ActionPromote, InstanceID: item.id, ReleaseID: incoming.Release}

	err = agent.witness(record, codePromote, func() error {
		_, err := engine.Replace(incoming, false)

		return err
	})

	if err == nil {
		return agent.refresh(item, engine)
	}

	pending, failure := engine.Pending()

	if failure != nil || pending {
		return errors.Join(err, failure)
	}

	agent.logger.Warn("An interrupted promotion was given up. The previous release stays active.",
		"instance", item.id, "error", err)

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

	if err != nil || !state.Active.Equals(deploy.Pointer{Tree: settled.Condemned, Install: settled.Doomed}) {
		return settled, err
	}

	if err := pacify(ctx, provider, item.id, settled.Live); err != nil {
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

// resume starts the active release without waiting for it to become ready. One whose upgrade procedure has not finished
// stays stopped, because only an operation may run that.
func (agent *Agent) resume(ctx context.Context, item *instance, engine *deploy.Engine, provider Provider) error {
	owed, err := item.overdue(engine)

	if err != nil {
		return err
	}

	item.update(func() { item.owing = owed != "" })

	if owed != "" {
		agent.logger.Warn("An instance stays stopped until its upgrade procedure has finished.", "instance", item.id)

		return nil
	}

	spec, err := agent.specify(item, engine)

	if err != nil {
		return err
	}

	if err := provider.Prepare(ctx, spec); err != nil {
		return err
	}

	if err := agent.distrust(item, engine, provider); err != nil {
		return err
	}

	record := protocol.Record{Action: protocol.ActionResume, InstanceID: item.id, ReleaseID: item.active()}

	return agent.witness(record, codeStart, func() error {
		if err := agent.furnish(spec); err != nil {
			return err
		}

		if _, err := engine.Adjust(spec.Workload.Settings); err != nil {
			return err
		}

		if err := provider.Ensure(ctx, spec); err != nil {
			return err
		}

		if err := provider.Start(ctx, item.id); err != nil {
			return err
		}

		return agent.enclose(ctx, item, provider)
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
		Owner:     agent.id,
		Name:      item.settlement().Name,
		Directory: engine.Location(),
		Storage:   agent.storage(item.id),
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

	agent.learn(item, engine, state.Active.Release)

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

// retire moves an instance's files out of the way after erasing every file that may hold a secret. The rest is kept
// until its retention ends.
func (agent *Agent) retire(item *instance, name string) error {
	if _, err := os.Stat(item.directory); err == nil {
		if err := agent.purge(item); err != nil {
			return fmt.Errorf("erase secrets: %w", err)
		}
	}

	// Captured changes hold configuration, which has no use once the instance is gone.
	if err := agent.ignore(item); err != nil {
		return fmt.Errorf("erase captured changes: %w", err)
	}

	if err := agent.trip("instance:retire"); err != nil {
		return err
	}

	if err := os.Rename(item.directory, agent.retention(name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("retain instance files: %w", err)
	}

	agent.ports.release(item.id)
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

// retired lists the retention directories of one instance.
func (agent *Agent) retired(id string) ([]string, error) {
	entries, err := os.ReadDir(agent.retention(""))

	if err != nil {
		return nil, err
	}

	var names []string

	for _, entry := range entries {
		if _, owner, found := strings.Cut(entry.Name(), "-"); found && owner == id {
			names = append(names, entry.Name())
		}
	}

	return names, nil
}

func (agent *Agent) retention(name string) string {
	return filepath.Join(agent.settings.Directory, "retired", name)
}
