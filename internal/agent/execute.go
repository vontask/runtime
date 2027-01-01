package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/vontask/runtime/internal/deploy"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/resolve"
)

const (
	// waiting is the readiness timeout when the workload sets none.
	waiting = time.Minute

	// interval separates readiness attempts.
	interval = time.Second

	// crashes is how many restarts end the wait for readiness early.
	crashes = 3

	// steady is how many attempts in a row the running check needs, because a process that is about to crash also runs.
	steady = 3
)

const (
	codeInvalid = "invalid_release"

	codeUndefined = "variable_undefined"

	codePrepare = "preparation_failed"

	codeSpace = "insufficient_space"

	codeDamaged = "instance_damaged"

	codeObstructed = "path_obstructed"

	codePromote = "promotion_failed"

	codeStart = "start_failed"

	codeSettings = "settings_failed"

	codeProvider = "provider_failed"

	codePorts = "ports_exhausted"

	codeNetworks = "networks_exhausted"

	codeUnsupported = "unsupported"

	codeMissing = "not_deployed"

	codeEvidence = "evidence_unavailable"

	codeExpired = "lease_expired"

	codeCancelled = "cancelled"

	codeAbandoned = "abandoned"

	codeSuperseded = "superseded"

	codeUncertain = "outcome_unknown"

	codeFenced = "placement_superseded"

	codeUnsettled = "moved_data_unsettled"

	codeForeign = "adoption_required"

	codeConflict = "port_conflict"

	codeExceeded = "limit_exceeded"

	codePresent = "instance_present"

	codeOccupied = "volume_occupied"

	codeAbsent = "volume_missing"

	codeRunning = "instance_running"

	codeChange = "change_hook_failed"

	codeIdle = "not_running"

	codeInternal = "internal"
)

var errAbandoned = errors.New("the operation was abandoned for another attempt")

// trouble is a failure with a stable code for the control plane.
type trouble struct {
	code     string
	restored bool
	err      error
}

func (problem *trouble) Error() string {
	return problem.err.Error()
}

func (problem *trouble) Unwrap() error {
	return problem.err
}

// judge converts an error into the outcome and code that evidence may contain. The error text may name anything, so it
// is never part of evidence.
func judge(err error, code string) (protocol.Status, string) {
	var problem *trouble

	switch {
	case err == nil:
		return protocol.StatusSucceeded, ""
	case errors.Is(err, errCancelled):
		return protocol.StatusCancelled, codeCancelled
	case errors.Is(err, errExpired):
		return protocol.StatusCancelled, codeExpired
	case errors.Is(err, errLost):
		return protocol.StatusCancelled, codeLost
	case errors.Is(err, context.Canceled):
		return protocol.StatusCancelled, codeAbandoned
	case errors.Is(err, deploy.ErrDamaged):
		return protocol.StatusFailed, codeDamaged
	case errors.As(err, &problem):
		return protocol.StatusFailed, problem.code
	default:
		return protocol.StatusFailed, code
	}
}

func fail(code string, err error) error {
	// The user is negative on Windows, where the owner of a file does not depend on the container.
	if os.Geteuid() > 0 && errors.Is(err, fs.ErrPermission) {
		err = fmt.Errorf("%w (the agent does not run as root, so it cannot change every file that a container creates)", err)
	}

	return &trouble{code: code, err: err}
}

// errand is one operation in progress. Its soft context ends on cancellation, and its hard context only when shutdown
// runs out of patience.
type errand struct {
	agent     *Agent
	operation protocol.Operation

	// item is nil until the errand holds the instance.
	item     *instance
	provider Provider
	hold     *lease
	journey  *recorder
	soft     context.Context
	hard     context.Context

	// deed is what earlier attempts at this operation already did.
	deed deed

	// imported is what a pass of an import found.
	imported *protocol.Imported

	// begun is true once the operation was announced in the journal.
	begun bool

	// foreseen is true when this attempt is the one that recorded what the files were going to match.
	foreseen bool

	// desired is whether the application should have been running before this operation.
	desired bool

	// ports holds the host port of each named port when the provider assigns them.
	ports map[string]int
}

func (agent *Agent) execute(ctx, work context.Context, operation protocol.Operation, sent moment) {
	logger := agent.logger.With("operation", operation.ID, "kind", operation.Kind, "instance", operation.InstanceID)

	// Both values become part of local paths.
	if !identifier.MatchString(operation.ID) || !identifier.MatchString(operation.InstanceID) {
		logger.Error("An operation with an invalid identifier was ignored.")

		return
	}

	if operation.AgentID != agent.id {
		logger.Error("An operation for another agent was refused.")

		return
	}

	var masks []string

	if operation.Release != nil {
		masks = slices.Collect(maps.Values(operation.Release.Secrets))
	}

	if operation.Registry != nil {
		masks = append(masks, operation.Registry.Password)
	}

	for _, registry := range operation.Registries {
		masks = append(masks, registry.Password)
	}

	hold := newLease(ctx, work, agent.clock, sent)
	journey := newRecorder(agent.clock, masks)
	renewing, stop := context.WithCancel(work)

	var background sync.WaitGroup

	background.Go(func() { agent.renew(renewing, operation, hold, journey) })
	background.Go(func() { hold.guard(renewing) })

	defer func() {
		stop()
		background.Wait()
		hold.cancel(nil)
		hold.halt(nil)
	}()

	logger.Info("Operation started.", "attempt", operation.Attempt)

	task := &errand{
		agent:     agent,
		operation: operation,
		provider:  agent.providers[operation.Provider],
		hold:      hold,
		journey:   journey,
		soft:      hold.ctx,
		hard:      work,
	}

	result, err := task.run()

	if err != nil {
		logger.Warn("The operation ended without a result.", "reason", err)
		notify(agent.changed)

		return
	}

	if result.Status == protocol.StatusSucceeded {
		logger.Info("Operation succeeded.")
	} else {
		logger.Warn("Operation failed.", "code", result.Code, "error", result.Message)
	}

	agent.tally.finish(operation.Kind, result.Status)

	if err := agent.outbox.Save(operation.ID, *result); err != nil {
		logger.Error("Storing the result failed. It is sent once without protection.", "error", err)

		_ = agent.client.Finish(work, operation.ID, *result)
	}

	notify(agent.finished)
	notify(agent.changed)
}

func (task *errand) record(phase string) protocol.Record {
	record := protocol.Record{
		Action:      protocol.ActionOperation + string(task.operation.Kind),
		Phase:       phase,
		InstanceID:  task.operation.InstanceID,
		OperationID: task.operation.ID,
		Attempt:     task.operation.Attempt,
	}

	if task.operation.Release != nil {
		record.ReleaseID = task.operation.Release.ID
	}

	return record
}

// begin announces the operation and then takes the last chance to stop it. Nothing may change the instance before it
// returns. Afterwards the operation can only be cancelled while a drain hook runs.
func (task *errand) begin() error {
	if task.soft.Err() != nil {
		return context.Cause(task.soft)
	}

	task.item.mutex.Lock()

	fenced := !task.detached() && task.item.fence > task.operation.Placement

	task.item.mutex.Unlock()

	if fenced {
		return fail(codeFenced, errFenced)
	}

	if err := task.agent.journal.Append(task.record(protocol.PhaseAnnounced), ordinary); err != nil {
		task.agent.logger.Error("An operation could not be announced.", "operation", task.operation.ID, "error", err)

		return fail(codeEvidence, errJournal)
	}

	task.begun = true

	return task.hold.commit()
}

// witness records one step of the operation.
func (task *errand) witness(action, label, code string, act func() error) error {
	record := task.record("")
	record.Action = action
	record.ReleaseID = label

	return task.agent.witness(record, code, act)
}

func (task *errand) conclude(err error) protocol.Result {
	result := protocol.Result{
		Attempt:   task.operation.Attempt,
		Placement: task.operation.Placement,
		Status:    protocol.StatusSucceeded,
	}

	if err != nil {
		var problem *trouble

		result.Status = protocol.StatusFailed
		result.Code = codeInternal
		result.Message = task.journey.secrets.Replace(err.Error())

		if errors.As(err, &problem) {
			result.Code = problem.code
			result.RolledBack = problem.restored
		}

		if errors.Is(err, errCancelled) {
			result.Status = protocol.StatusCancelled
			result.Code = codeCancelled
		}

		task.journey.record("failed", result.Message)
	}

	result.Events = task.journey.all()
	result.Imported = task.imported
	result.Hooks = task.deed.Applied.outcomes()

	if task.item != nil && (!task.departing() || err != nil) {
		described := task.item.describe()
		result.Instance = &described
	}

	return result
}

// run returns the result for the control plane, or an error when it must not get one. Everything an attempt has to
// remember is stored before the instance is released, because the next attempt may already be waiting for it.
func (task *errand) run() (*protocol.Result, error) {
	item, err := task.agent.hold(task.soft, task.operation.InstanceID)

	if err != nil {
		return task.finish(err)
	}

	task.item = item

	defer item.free()

	item.update(func() { item.engaged = engagement{start: time.Now()} })

	defer item.update(func() { item.engaged.end = time.Now() })

	task.deed, err = task.agent.ledger.enter(task.operation)

	if errors.Is(err, errLedger) {
		if err = task.agent.mend(item.id); err == nil {
			task.deed, err = task.agent.ledger.enter(task.operation)
		}
	}

	switch {
	case errors.Is(err, errRepeated):
		return nil, err
	case errors.Is(err, errSuperseded):
		return task.finish(fail(codeSuperseded, err))
	case errors.Is(err, errFenced):
		return task.finish(fail(codeFenced, err))
	case err != nil:
		return task.finish(fail(codeInternal, err))
	}

	if task.deed.Result != nil {
		result := *task.deed.Result
		result.Attempt = task.operation.Attempt

		if !task.departing() {
			described := item.describe()
			result.Instance = &described
		}

		return &result, nil
	}

	if err := task.agent.rebuild(task.soft, item); err != nil {
		return task.finish(fail(codeProvider, fmt.Errorf("recover instance: %w", err)))
	}

	if err := task.accept(); err != nil {
		return task.finish(err)
	}

	return task.finish(task.perform())
}

// detached reports whether the operation deletes moved data of a former placement rather than acting on the live
// instance. Such an operation carries the old placement and is not fenced by the newer generation of the instance.
func (task *errand) detached() bool {
	return task.operation.Kind == protocol.KindErase && task.operation.Erase != nil
}

// accept records the operation's placement before anything acts on it, and refuses one older than the agent knows.
func (task *errand) accept() error {
	if task.detached() {
		return nil
	}

	task.item.mutex.Lock()

	settled := task.item.settled
	known := max(settled.Placement, settled.Fenced, task.item.fence)

	task.item.mutex.Unlock()

	placement := task.operation.Placement

	if placement < known {
		return fail(codeFenced, errFenced)
	}

	// From here on the directories belong to the instance and no longer to the transfer that brought them.
	if err := os.Remove(arrivalPath(task.item.directory)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fail(codeInternal, err)
	}

	if placement == settled.Placement && settled.Fenced == 0 {
		return nil
	}

	// Recovery leaves a fenced instance alone, so whatever was interrupted before the fence still has to be repaired.
	if settled.Fenced > 0 {
		task.item.update(func() { task.item.recovered = false })
	}

	settled.Placement = placement
	settled.Fenced = 0
	settled.Held = false
	settled.Importing = ""

	// A copy for a placement that has ended belongs to nobody.
	if err := os.RemoveAll(filepath.Join(task.item.directory, importsDirectory)); err != nil {
		return fail(codeInternal, err)
	}

	// An instance without files has nothing to protect yet. Deploying to it stores the placement.
	if _, err := os.Stat(task.item.directory); errors.Is(err, fs.ErrNotExist) {
		task.item.update(func() { task.item.settled = settled })

		return nil
	}

	if err := task.item.persist(settled); err != nil {
		return fail(codeInternal, err)
	}

	return nil
}

// finish records how the attempt ended and decides whether the control plane gets a result.
func (task *errand) finish(err error) (*protocol.Result, error) {
	// Evidence is kept even when the attempt no longer counts. Without it, an interrupted operation is recognisable.
	if task.begun && (err == nil || task.hard.Err() == nil) {
		record := task.record(protocol.PhaseEnded)
		record.Outcome, record.Code = judge(err, codeInternal)

		task.agent.note(record, essential)
	} else if !task.begun && (task.hold.expired() || errors.Is(err, errLost)) {
		// Nobody else can say that the attempt never touched the instance. An outcome without an announcement means so.
		record := task.record(protocol.PhaseEnded)
		record.Outcome, record.Code = protocol.StatusCancelled, codeLost

		if task.hold.expired() {
			record.Code = codeExpired
		}

		task.agent.note(record, ordinary)
	}

	if task.hold.expired() {
		return nil, errExpired
	}

	if errors.Is(err, errLost) {
		return nil, errLost
	}

	stopping := task.hard.Err() != nil || errors.Is(err, context.Canceled)

	if err != nil && stopping && !errors.Is(err, errCancelled) {
		return nil, errAbandoned
	}

	result := task.conclude(err)

	if task.deed.Operation != "" {
		task.deed.Result = summarise(result)

		if err := task.agent.ledger.amend(task.operation.InstanceID, task.deed); err != nil {
			task.agent.logger.Error("Recording an outcome failed.", "operation", task.operation.ID, "error", err)
		}
	}

	if task.hold.revoked() {
		return nil, errLost
	}

	return &result, nil
}

func (task *errand) perform() error {
	if task.operation.Kind == protocol.KindErase && task.operation.Erase != nil {
		return task.eraseMoved()
	}

	if task.provider == nil {
		return fail(codeUnsupported, fmt.Errorf("this agent has no provider named %q", task.operation.Provider))
	}

	if err := task.screen(); err != nil {
		return err
	}

	defer task.observe()

	if task.item.settlement().Lapse.Quarantined {
		if !repairs(task.operation.Kind) {
			return fail(codeQuarantined, errors.New("policy has quarantined the instance, so it accepts only repairs"))
		}

		defer func() {
			if err := task.agent.enclose(task.hard, task.item, task.provider); err != nil {
				task.agent.logger.Error("Withdrawing ports failed and will be retried.",
					"instance", task.item.id, "error", err)
			}
		}()
	}

	if task.operation.Kind == protocol.KindRemove {
		return task.remove()
	}

	if task.operation.Kind == protocol.KindErase {
		return task.erase()
	}

	task.item.mutex.Lock()

	recovered := task.item.recovered

	task.item.mutex.Unlock()

	if !recovered {
		if err := task.agent.repair(task.soft, task.item); err != nil {
			return fail(codeProvider, fmt.Errorf("recover instance: %w", err))
		}
	}

	settled := task.item.settlement()

	if settled.Provider != "" && settled.Provider != task.operation.Provider {
		return fail(codeUnsupported, fmt.Errorf("the instance belongs to provider %q", settled.Provider))
	}

	if settled.Importing != "" && !endures(task.operation.Kind) {
		return fail(codeImporting, errors.New("data is being imported into the instance, so it cannot start or change"))
	}

	if err := task.provision(); err != nil {
		return err
	}

	if task.operation.Kind == protocol.KindRestore {
		return task.restoreBackup()
	}

	if task.operation.Kind == protocol.KindImport {
		return task.importData()
	}

	engine, err := task.agent.open(task.item)

	if err != nil {
		return task.interpret(codeInternal, err)
	}

	defer engine.Close()

	if task.operation.Kind == protocol.KindDeploy {
		return task.deploy(engine)
	}

	if !task.controlled() {
		return fail(codeUnsupported, ErrUnsupported)
	}

	switch task.operation.Kind {
	case protocol.KindStart:
		return task.start(engine, false)
	case protocol.KindRestart:
		return task.start(engine, true)
	case protocol.KindStop:
		return task.stop(engine)
	case protocol.KindReinstall:
		return task.reinstall(engine)
	case protocol.KindTakeover:
		return task.takeover(engine)
	case protocol.KindRunHooks:
		return task.summon(engine)
	default:
		return fail(codeUnsupported, fmt.Errorf("unknown operation kind %q", task.operation.Kind))
	}
}

// departing reports whether the operation leaves nothing to describe.
func (task *errand) departing() bool {
	return task.operation.Kind == protocol.KindRemove || task.operation.Kind == protocol.KindErase
}

func (task *errand) controlled() bool {
	return hasCapability(task.provider, protocol.CapabilityLifecycle)
}

// observe records the outcome before the instance is released, so the result and next report agree.
func (task *errand) observe() {
	task.item.update(func() { task.item.starting = false })

	task.agent.unhand(task.hard, task.item, task.provider)

	observation, err := task.provider.Observe(task.hard, task.item.id)

	if err == nil {
		task.item.update(func() { task.item.observed = observation })
	}
}

func (task *errand) deploy(engine *deploy.Engine) error {
	source := task.operation.Release

	if source == nil {
		return fail(codeInvalid, errors.New("the operation has no release"))
	}

	if source.Digest == "" {
		return fail(codeInvalid, errors.New("the operation does not name the manifest it was authorised for"))
	}

	if task.deed.Failure != nil {
		return task.renounce(engine)
	}

	if task.deed.Doubtful {
		state, err := engine.State()

		if err != nil {
			return task.interpret(codePromote, err)
		}

		// Trying again would take the application down a second time for a release that already failed.
		if state.Previous.Release == source.ID && state.Active.Release != source.ID {
			return fail(codeUncertain, errors.New("an earlier attempt replaced this release, and its record was lost"))
		}
	}

	task.journey.record("prepare", "Preparing the release.")

	builtins, ports, err := task.supply(source.Manifest.Workload)

	if err != nil {
		return err
	}

	tree, err := engine.Prepare(task.soft, deploy.Package{
		Digest:   source.Digest,
		Manifest: source.Manifest,
		Secrets:  source.Secrets,
		Builtins: builtins,
		Ports:    ports,
	})

	if err != nil {
		return task.interpret(codePrepare, err)
	}

	workload, err := engine.Workload(tree)

	if err != nil {
		return task.interpret(codePrepare, err)
	}

	settled := settlement{
		Provider:  task.operation.Provider,
		Name:      task.operation.Name,
		Placement: task.operation.Placement,
		Ports:     ports,
		Reserved:  task.agent.ports.reserved(task.item.id),
		Handled:   task.item.settlement().Handled,
		Lapse:     task.item.settlement().Lapse,
	}

	return task.replace(engine, candidate{tree: tree, workload: workload, release: source.ID, settled: settled})
}

// candidate is a prepared release that is about to become the active one.
type candidate struct {
	tree     deploy.Tree
	workload release.Workload
	release  string
	settled  settlement

	// renew demands a new run of the installation procedure, whose files replace those that the application changed.
	renew bool
}

// replace makes the candidate the active release. Until the operation begins, nothing affects the running application.
func (task *errand) replace(engine *deploy.Engine, next candidate) error {
	tree := next.tree
	workload := next.workload
	settled := next.settled

	plan, err := task.agent.read(task.provider, engine, tree)

	if err != nil {
		return task.interpret(codePrepare, err)
	}

	live, err := task.sustains(engine, next)

	if err != nil {
		return err
	}

	phases := release.ListPhases()

	if live {
		phases = []string{release.PhaseValidate, release.PhaseRestore}
	}

	if err := task.vet(plan, phases...); err != nil {
		return err
	}

	spec := Spec{
		Instance:  task.item.id,
		Owner:     task.agent.id,
		Name:      settled.Name,
		Directory: engine.Location(),
		Storage:   task.agent.storage(task.item.id),
		Workload:  workload,

		Registry:   task.operation.Registry,
		Registries: task.operation.Registries,
	}

	if err := task.provider.Prepare(task.soft, spec); err != nil {
		return task.interpret(codeProvider, err)
	}

	if err := task.weigh(spec); err != nil {
		return err
	}

	install, err := task.install(engine, spec, plan.masks, next.renew)

	if err != nil {
		return err
	}

	incoming := deploy.Pointer{Tree: tree.ID, Release: next.release, Install: install}

	if err := engine.Check(incoming); err != nil {
		return task.interpret(codePromote, err)
	}

	owed, err := task.item.owed(workload, tree, install)

	if err != nil {
		return fail(codeInternal, err)
	}

	if owed != "" {
		procedure := workload.SelectProcedure(release.ProcedureUpgrade)

		if err := task.provider.(Performer).Equip(task.soft, spec, *procedure); err != nil {
			return task.interpret(codeProvider, err)
		}
	}

	before, err := task.provider.Observe(task.soft, task.item.id)

	if err != nil {
		return task.interpret(codeProvider, err)
	}

	digest, err := spec.Digest()

	if err != nil {
		return err
	}

	unchanged, err := task.matches(engine, incoming)

	if err != nil {
		return task.interpret(codePromote, err)
	}

	if live {
		live, err = task.retain(engine, incoming, before, digest, owed)

		if err != nil {
			return err
		}
	}

	// The same process may keep running only when its definition stays the same, and its files do too unless the
	// operation or the workload says that they may change.
	steadfast := before.running() && before.Digest == digest && (unchanged || workload.Live || live) && owed == "" &&
		!next.renew

	// Change hooks tell a process that continues. One that starts anew reads its files anyway.
	continues := task.controlled() && steadfast && task.operation.Running && plan.hooks.Changes != nil

	if continues {
		if err := task.permit(plan); err != nil {
			return err
		}
	}

	if err := task.begin(); err != nil {
		return err
	}

	// An earlier attempt has begun to upgrade the data for this very release, and its procedure may still be running.
	resumed := task.operation.Running && !before.running() && owed != "" &&
		task.item.settlement().Upgrading == owed && task.placed(engine, incoming)

	replaced := task.controlled() && before.Exists && !resumed && (!steadfast || !task.operation.Running)

	// The new release's hooks do this, so that a release can repair a broken drain hook.
	if replaced {
		if err := task.drain(engine, plan, before.running()); err != nil {
			return err
		}
	}

	task.desired = task.item.settlement().Running
	settled.Interrupted = true
	settled.Running = task.operation.Running
	settled.Live = live
	settled.Incoming = incoming

	if err := task.keep(settled); err != nil {
		return fail(codeInternal, err)
	}

	if replaced || !before.running() {
		if err := task.expect(plan); err != nil {
			return fail(codeInternal, err)
		}
	}

	if replaced {
		task.journey.record("stop", "Stopping the application.")

		if err := quiesce(task.hard, task.provider, task.item.id); err != nil {
			return task.restore(engine, settled, before, fail(codeProvider, err))
		}
	}

	if continues {
		if err := task.foresee(engine, plan, incoming, before.Process); err != nil {
			return task.restore(engine, settled, before, err)
		}
	}

	if !resumed {
		promotion, err := task.promote(engine, incoming, next.renew)

		if err != nil {
			return task.restore(engine, settled, before, err)
		}

		if err := task.match(plan, promotion.Changed, continues); err != nil {
			return task.rollback(engine, settled, plan, err)
		}
	}

	if task.controlled() {
		if live {
			err = task.sustain(engine, spec, plan)
		} else {
			err = task.launch(engine, spec, task.operation.Running)
		}

		switch {
		case err != nil || live || !task.operation.Running:
		case continues:
			err = task.sustain(engine, spec, plan)
		default:
			err = task.welcome(engine, plan)
		}

		if err != nil {
			return task.rollback(engine, settled, plan, err)
		}
	}

	// A release that was never started has not shown that it works.
	if task.operation.Running || !task.controlled() {
		if err := engine.Confirm(); err != nil {
			return fail(codeInternal, err)
		}
	}

	if err := engine.Prune(); err != nil {
		task.agent.logger.Warn("Removing old releases failed.", "instance", task.item.id, "error", err)
	}

	settled.Reserved = task.agent.ports.settle(task.item.id, workload.Ports)

	return task.settle(settled)
}

// placed reports whether the release is active and no promotion is pending.
func (task *errand) placed(engine *deploy.Engine, incoming deploy.Pointer) bool {
	state, err := engine.State()

	if err != nil || state.Active != incoming {
		return false
	}

	pending, err := engine.Pending()

	return err == nil && !pending
}

// promote replaces the live files and records what that changed.
func (task *errand) promote(
	engine *deploy.Engine,
	incoming deploy.Pointer,
	force bool,
) (deploy.Promotion, error) {
	task.journey.record("promote", "Replacing managed files.")

	task.agent.preserve(task.item, engine)

	var promotion deploy.Promotion

	err := task.witness(protocol.ActionPromote, incoming.Release, codePromote, func() error {
		var err error

		promotion, err = engine.Replace(incoming, force)

		return err
	})

	if err != nil {
		return deploy.Promotion{}, task.interpret(codePromote, err)
	}

	task.agent.drift(task.item, task.item.active(), promotion.Drifted)

	task.item.update(func() {
		task.item.release = incoming.Release
		task.item.drifted = nil
		task.item.damage = ""
		task.item.owing = false
		task.item.audited = task.agent.clock.Elapsed()
	})

	task.agent.learn(task.item, engine, incoming.Release)

	task.journey.record("promote", fmt.Sprintf("Wrote %d files and removed %d.", promotion.Written, promotion.Removed))
	task.warn(promotion)

	return promotion, nil
}

// weigh refuses to start an application that would be stopped again because of what it stores.
func (task *errand) weigh(spec Spec) error {
	idle := task.operation.Kind == protocol.KindDeploy || task.operation.Kind == protocol.KindReinstall

	if !task.controlled() || (idle && !task.operation.Running) {
		return nil
	}

	err := task.agent.assay(task.soft, task.provider, spec)

	if errors.Is(err, errExceeded) {
		return fail(codeExceeded, err)
	}

	if err != nil {
		return task.interpret(codeProvider, err)
	}

	return nil
}

func (task *errand) matches(engine *deploy.Engine, incoming deploy.Pointer) (bool, error) {
	state, err := engine.State()

	if err != nil || !state.Active.Equals(incoming) {
		return false, err
	}

	pending, err := engine.Pending()

	if err != nil || pending {
		return false, err
	}

	drifted, err := engine.Inspect()

	return len(drifted) == 0, err
}

func (task *errand) warn(promotion deploy.Promotion) {
	if len(promotion.Drifted) == 0 {
		return
	}

	const limit = 20

	listed := strings.Join(promotion.Drifted[:min(len(promotion.Drifted), limit)], ", ")

	if extra := len(promotion.Drifted) - limit; extra > 0 {
		listed += fmt.Sprintf(", and %d more", extra)
	}

	task.journey.record("drift", "Live changes were backed up or left in place: "+listed)
}

// launch makes the provider run the definition and waits until it is ready.
func (task *errand) launch(engine *deploy.Engine, spec Spec, running bool) error {
	if err := task.agent.furnish(spec); err != nil {
		return fail(codeStart, err)
	}

	if running {
		if err := task.upgrade(engine, spec); err != nil {
			return err
		}
	}

	if running {
		if err := task.adjust(engine, spec); err != nil {
			return err
		}
	}

	if err := task.provider.Ensure(task.hard, spec); err != nil {
		return fail(codeStart, err)
	}

	if !running {
		return nil
	}

	task.item.update(func() { task.item.starting = true })
	notify(task.agent.changed)
	task.journey.record("start", "Starting the application.")

	if err := task.provider.Start(task.hard, spec.Instance); err != nil {
		return fail(codeStart, err)
	}

	if err := task.await(spec); err != nil {
		return fail(codeStart, err)
	}

	task.journey.record("ready", "The application is ready.")

	return nil
}

// adjust applies the settings to the application's own files. One that is already running keeps them as they are, because
// it may be writing to them.
func (task *errand) adjust(engine *deploy.Engine, spec Spec) error {
	if len(spec.Workload.Settings) == 0 {
		return nil
	}

	observation, err := task.provider.Observe(task.hard, spec.Instance)

	if err != nil {
		return task.interpret(codeProvider, err)
	}

	if observation.running() {
		return nil
	}

	changed, err := engine.Adjust(spec.Workload.Settings)

	if err != nil {
		return fail(codeSettings, err)
	}

	if len(changed) > 0 {
		task.journey.record("settings", "Changed settings in "+strings.Join(changed, ", ")+".")
	}

	return nil
}

func (task *errand) await(spec Spec) error {
	clock := task.agent.clock
	timeout := cmp.Or(time.Duration(spec.Workload.Readiness.TimeoutSeconds)*time.Second, waiting)
	deadline := clock.Elapsed() + timeout
	needed := 1

	if kind := spec.Workload.Readiness.Kind; kind == "" || kind == "running" {
		needed = steady
	}

	var reason error

	baseline := -1
	passed := 0
	process := ""

	for {
		observation, err := task.provider.Observe(task.hard, spec.Instance)

		if err == nil {
			if baseline < 0 {
				baseline = observation.Restarts
			}

			if observation.State == protocol.StateStopped || observation.Restarts-baseline >= crashes {
				detail := cmp.Or(observation.Message, "exited")

				return fmt.Errorf("the application stopped before it was ready: %s", detail)
			}

			if observation.Process != process {
				process = observation.Process
				passed = 0
			}

			err = task.provider.Ready(task.hard, spec, observation)
		}

		if err == nil {
			passed++

			if passed >= needed {
				task.item.update(func() {
					task.item.observed = observation
					task.item.ready = observation.Process
				})

				return nil
			}
		} else {
			passed = 0
			reason = err
		}

		if clock.Elapsed() >= deadline {
			return fmt.Errorf("the application was not ready after %s: %w", timeout, reason)
		}

		if !pause(task.hard, clock, interval) {
			return task.hard.Err()
		}
	}
}

// rollback replaces a release that did not become ready or did not get its traffic. The cause stays the reported
// failure.
func (task *errand) rollback(engine *deploy.Engine, settled settlement, plan script, cause error) error {
	// Shutdown leaves the work for the next attempt instead of judging the release.
	if task.hard.Err() != nil {
		return task.hard.Err()
	}

	state, err := engine.State()

	if err != nil {
		return cause
	}

	if state.Good.Equals(state.Active) {
		return task.abort(settled, cause, "it was left in place because it is also the last known good release")
	}

	task.journey.record("rollback", "The release failed: "+cause.Error())

	problem := &trouble{code: codeInternal}

	errors.As(cause, &problem)

	// A later attempt finishes this rollback instead of trying the release again.
	task.deed.Failure = &failure{Code: problem.code, Message: task.journey.secrets.Replace(cause.Error())}

	if err := task.agent.ledger.amend(task.item.id, task.deed); err != nil {
		task.agent.logger.Error("Recording a failed release failed.", "instance", task.item.id, "error", err)
	}

	settled.Condemned = state.Active.Tree
	settled.Doomed = state.Active.Install

	if err := task.keep(settled); err != nil {
		task.agent.logger.Error("Recording a failed release failed.", "instance", task.item.id, "error", err)
	}

	// The files that a live operation replaced return under the running application as well.
	settled.Live = settled.Live && task.alive()

	if !settled.Live {
		task.relieve(plan)

		// Every failure below leaves the application stopped.
		settled.Running = false

		if err := quiesce(task.hard, task.provider, task.item.id); err != nil {
			return task.abort(settled, cause, "stopping it also failed: "+err.Error())
		}
	}

	if state.Good.Tree == "" {
		return task.abort(settled, cause, "there is no last known good release, so the instance was left stopped")
	}

	var promotion deploy.Promotion

	err = task.witness(protocol.ActionRollback, state.Good.Release, codePromote, func() error {
		var err error

		promotion, err = engine.Rollback()

		return err
	})

	if err != nil {
		task.assess(engine)

		return task.abort(settled, cause, "restoring the last known good release failed: "+err.Error())
	}

	task.warn(promotion)

	return task.revive(engine, settled, cause, task.operation.Running)
}

// renounce finishes what an earlier attempt began after its release had failed.
func (task *errand) renounce(engine *deploy.Engine) error {
	cause := fail(task.deed.Failure.Code, errors.New(task.deed.Failure.Message))
	state, err := engine.State()

	if err != nil {
		return cause
	}

	if err := task.begin(); err != nil {
		return err
	}

	settled := task.item.settlement().conclude()
	settled.Interrupted = true
	settled.Running = task.operation.Running
	settled.Live = task.operation.Live && task.operation.Running && task.controlled() && task.alive()

	if err := task.keep(settled); err != nil {
		return fail(codeInternal, err)
	}

	if state.Good.Tree != "" && state.Active.Equals(state.Good) {
		return task.revive(engine, settled, cause, task.operation.Running)
	}

	return task.rollback(engine, settled, script{tree: state.Active.Tree}, cause)
}

// restore returns to the previous release after promotion itself failed. The engine has already put its files back
// unless the instance is damaged.
func (task *errand) restore(engine *deploy.Engine, settled settlement, before Observation, cause error) error {
	settled.Live = settled.Live && task.alive()
	settled.Running = settled.Live
	settled.Incoming = deploy.Pointer{}

	// The incoming files never arrived, so no hook has anything to say about them.
	task.deed.Applied = nil

	if !task.assess(engine) {
		outcome := "so it was left stopped"

		if settled.Live {
			outcome = "and the application was left running"
		}

		return task.abort(settled, cause, "the previous files could not be restored, "+outcome)
	}

	if !task.controlled() || !before.running() {
		settled.Running = task.desired

		return task.abort(settled, cause, "the previous release is still in place")
	}

	// An interruption from here on must start the previous release instead of trying the promotion again.
	settled.Running = true

	if err := task.keep(settled); err != nil {
		task.agent.logger.Error("Recording a failed promotion failed.", "instance", task.item.id, "error", err)
	}

	return task.revive(engine, settled, cause, true)
}

// assess recovers a promotion that could not be reverted and reports whether the files are now consistent.
func (task *errand) assess(engine *deploy.Engine) bool {
	pending, err := engine.Pending()

	if err == nil && pending {
		err = task.witness(protocol.ActionRecover, "", codePromote, func() error {
			_, err := engine.Recover()

			return err
		})
	}

	if err != nil {
		task.agent.damage(task.item, err)

		return false
	}

	if err := task.agent.refresh(task.item, engine); err != nil {
		task.agent.logger.Warn("Reading the restored release failed.", "instance", task.item.id, "error", err)
	}

	return true
}

// revive applies whatever release is now active, including its own workload definition.
func (task *errand) revive(engine *deploy.Engine, settled settlement, cause error, running bool) error {
	settled.Running = running

	if err := task.agent.refresh(task.item, engine); err != nil {
		return task.abort(settled, cause, "reading the restored release failed: "+err.Error())
	}

	plan, spec, err := task.restage(engine)

	switch {
	case err != nil:
	case settled.Live:
		err = task.sustain(engine, spec, plan)
	default:
		err = task.launch(engine, spec, running)
	}

	if err != nil {
		if task.hard.Err() != nil {
			return task.hard.Err()
		}

		return task.abort(settled, cause, "the restored release is not ready: "+err.Error())
	}

	if running {
		if err := engine.Confirm(); err != nil {
			return task.abort(settled, cause, "the restored release was not recorded: "+err.Error())
		}
	}

	task.journey.record("rollback", "The previous release was restored.")

	outcome := "the previous release was restored"

	// The restored release was accepted before, so only its traffic is still missing.
	if running {
		if err := task.admit(engine, plan); err != nil {
			if task.hard.Err() != nil {
				return task.hard.Err()
			}

			outcome += " without its traffic: " + err.Error()
		}
	}

	failure := task.abort(settled, cause, outcome)

	var problem *trouble

	if errors.As(failure, &problem) {
		problem.restored = true
	}

	return failure
}

// restage prepares the active release to be started in place of a failed one.
func (task *errand) restage(engine *deploy.Engine) (script, Spec, error) {
	spec, err := task.agent.specify(task.item, engine)

	if err != nil {
		return script{}, spec, err
	}

	spec.Registry = task.operation.Registry
	spec.Registries = task.operation.Registries

	tree, err := engine.Active()

	if err != nil {
		return script{}, spec, err
	}

	plan, err := task.agent.read(task.provider, engine, tree)

	if err != nil {
		return plan, spec, err
	}

	observation, err := task.provider.Observe(task.hard, task.item.id)

	// Recovery may already have started it and returned its traffic.
	if err != nil || !observation.running() {
		if err := task.expect(plan); err != nil {
			return plan, spec, err
		}
	}

	return plan, spec, task.provider.Prepare(task.hard, spec)
}

// abort ends the operation with the original cause and what happened to the instance since.
func (task *errand) abort(settled settlement, cause error, outcome string) error {
	code := codeInternal

	var problem *trouble

	if errors.As(cause, &problem) {
		code = problem.code
	}

	if err := task.settle(settled); err != nil {
		task.agent.logger.Error("Recording the end of an operation failed.", "instance", task.item.id, "error", err)
	}

	return fail(code, fmt.Errorf("%w. Afterwards, %s", cause, outcome))
}

func (task *errand) settle(settled settlement) error {
	return task.keep(settled.conclude())
}

func (task *errand) start(engine *deploy.Engine, restart bool) error {
	if err := task.healthy(); err != nil {
		return err
	}

	spec, err := task.agent.specify(task.item, engine)

	if err != nil {
		return task.interpret(codeInternal, err)
	}

	tree, err := engine.Active()

	if err != nil {
		return task.interpret(codeInternal, err)
	}

	plan, err := task.agent.read(task.provider, engine, tree)

	if err != nil {
		return task.interpret(codeInternal, err)
	}

	phases := []string{release.PhaseValidate, release.PhaseRestore}

	if restart {
		phases = release.ListPhases()
	}

	if err := task.vet(plan, phases...); err != nil {
		return err
	}

	spec.Registry = task.operation.Registry
	spec.Registries = task.operation.Registries

	if err := task.provider.Prepare(task.soft, spec); err != nil {
		return task.interpret(codeProvider, err)
	}

	if err := task.weigh(spec); err != nil {
		return err
	}

	before, err := task.provider.Observe(task.soft, task.item.id)

	if err != nil {
		return task.interpret(codeProvider, err)
	}

	if restart && task.deed.Doubtful && !task.deed.Restarting && before.running() {
		return fail(codeUncertain, errors.New("an earlier attempt may have restarted the application, so it was left running"))
	}

	if err := task.begin(); err != nil {
		return err
	}

	// A process other than the recorded one means an earlier attempt already restarted the application.
	replaced := task.deed.Restarting && before.State != protocol.StateStopped && before.Process != task.deed.Process

	if restart && !replaced {
		if err := task.drain(engine, plan, before.running()); err != nil {
			return err
		}
	}

	settled := task.item.settlement().conclude()
	settled.Interrupted = true
	settled.Running = true
	settled.Held = false

	if err := task.keep(settled); err != nil {
		return fail(codeInternal, err)
	}

	if restart && !task.deed.Restarting {
		task.deed.Restarting = true
		task.deed.Process = before.Process

		if err := task.agent.ledger.amend(task.item.id, task.deed); err != nil {
			return task.abort(settled, fail(codeInternal, err), "the instance was left as it is")
		}
	}

	if (restart && !replaced) || !before.running() {
		if err := task.expect(plan); err != nil {
			return task.abort(settled, fail(codeInternal, err), "the instance was left as it is")
		}
	}

	if restart && !replaced {
		task.journey.record("stop", "Stopping the application.")

		if err := task.provider.Stop(task.hard, task.item.id); err != nil {
			return task.abort(settled, fail(codeProvider, err), "the application may still be running")
		}
	}

	err = task.launch(engine, spec, true)

	if err == nil {
		err = task.welcome(engine, plan)
	}

	if err != nil {
		if task.hard.Err() != nil {
			return task.hard.Err()
		}

		return task.abort(settled, err, "the instance was left as it is")
	}

	if err := engine.Confirm(); err != nil {
		return fail(codeInternal, err)
	}

	return task.settle(settled)
}

func (task *errand) stop(engine *deploy.Engine) error {
	plan := task.current(engine)

	if err := task.vet(plan, release.PhaseDrain, release.PhaseRestore); err != nil {
		return err
	}

	before, err := task.provider.Observe(task.soft, task.item.id)

	if err != nil {
		return task.interpret(codeProvider, err)
	}

	if err := task.begin(); err != nil {
		return err
	}

	if err := task.drain(engine, plan, before.running()); err != nil {
		return err
	}

	if err := task.item.rest(); err != nil {
		return fail(codeInternal, err)
	}

	if task.operation.Quiesce {
		if err := task.item.hold(); err != nil {
			return fail(codeInternal, err)
		}
	} else if err := task.item.clearHold(); err != nil {
		return fail(codeInternal, err)
	}

	task.journey.record("stop", "Stopping the application.")

	if err := task.provider.Stop(task.hard, task.item.id); err != nil {
		return fail(codeProvider, err)
	}

	return nil
}

func (task *errand) remove() error {
	// Once the files have moved, whatever is at the instance's location belongs to something newer.
	if task.deed.Retired != "" {
		if _, err := os.Lstat(task.agent.retention(task.deed.Retired)); err == nil {
			return nil
		}
	}

	if task.deed.Doubtful && task.deed.Retired == "" {
		// Files at both locations mean that the removal happened and something newer exists.
		retired, err := task.agent.retired(task.item.id)

		if err != nil {
			return fail(codeInternal, err)
		}

		if _, err := os.Lstat(task.item.directory); err == nil && len(retired) > 0 {
			return fail(codeUncertain, errors.New("an earlier attempt removed the instance, and its files exist again"))
		}
	}

	if err := task.begin(); err != nil {
		return err
	}

	if err := task.evacuate(); err != nil {
		return err
	}

	// A volume between two owners would be lost.
	if task.item.settlement().Exchange != (exchange{}) {
		if err := task.agent.transplant(task.item); err != nil {
			return fail(codeInternal, err)
		}
	}

	if err := task.item.rest(); err != nil {
		return fail(codeInternal, err)
	}

	if task.deed.Retired == "" {
		task.deed.Retired = task.agent.clock.Now().UTC().Format(stamp) + "-" + task.item.id

		if err := task.agent.ledger.amend(task.item.id, task.deed); err != nil {
			return fail(codeInternal, err)
		}
	}

	task.journey.record("remove", "Removing the instance. Its files are retained without rendered templates.")

	if err := task.salvage(); err != nil {
		return err
	}

	// What restores put aside may hold rendered secrets, and nothing could undo a restore of a removed instance.
	if err := task.agent.dispel(task.hard, task.item, task.provider, task.controlled()); err != nil {
		return fail(codeInternal, err)
	}

	if err := task.provider.Remove(task.hard, task.item.id); err != nil {
		return fail(codeProvider, err)
	}

	if err := task.agent.retire(task.item, task.deed.Retired); err != nil {
		return fail(codeInternal, err)
	}

	return nil
}

func (task *errand) healthy() error {
	task.item.mutex.Lock()

	defer task.item.mutex.Unlock()

	if task.item.damage != "" {
		return fail(codeDamaged, errors.New(task.item.damage))
	}

	return nil
}

// interpret keeps cancellation recognisable and gives known failures their own code.
func (task *errand) interpret(code string, err error) error {
	if task.soft.Err() != nil && errors.Is(err, context.Canceled) {
		return context.Cause(task.soft)
	}

	switch {
	case code == codePromote && errors.Is(err, deploy.ErrDamaged):
		return fail(codeDamaged, err)
	case errors.Is(err, resolve.ErrUndefined):
		return fail(codeUndefined, err)
	case errors.Is(err, deploy.ErrInvalid), errors.Is(err, ErrWorkload):
		return fail(codeInvalid, err)
	case errors.Is(err, ErrForeign):
		return fail(codeForeign, err)
	case errors.Is(err, ErrAbsent):
		return fail(codeMissing, err)
	case errors.Is(err, ErrUnsupported):
		return fail(codeUnsupported, err)
	case errors.Is(err, errAllocation):
		return fail(codePorts, err)
	case errors.Is(err, ErrNetworks):
		return fail(codeNetworks, err)
	case errors.Is(err, deploy.ErrObstructed):
		return fail(codeObstructed, err)
	case errors.Is(err, deploy.ErrSpace), errors.Is(err, syscall.ENOSPC):
		return fail(codeSpace, err)
	case errors.Is(err, deploy.ErrUnavailable):
		return fail(codeMissing, err)
	default:
		return fail(code, err)
	}
}
