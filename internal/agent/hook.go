package agent

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/vontask/runtime/internal/deploy"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

const (
	// hooking limits one run of a hook that sets no timeout.
	hooking = 30 * time.Second

	// excerpt bounds the output that leaves the machine.
	excerpt = 2048
)

const (
	codeDrain = "drain_failed"

	codeValidate = "validation_failed"

	codeRestore = "restore_failed"

	codeHook = "hook_failed"

	codeTimeout = "hook_timed_out"

	codeRefused = "hook_refused"

	codeInterrupted = "hook_interrupted"
)

var (
	errTimeout = errors.New("the hook did not finish within its timeout")

	errRefused = errors.New("the agent does not allow this hook")

	errInterrupted = errors.New("the hook may already have run and is not marked repeatable, so it was not run again")

	errSpent = errors.New("the hook already failed in this operation and is not marked repeatable")
)

// rite is what one operation did with one hook. It is on disk before the hook runs, so that a hook which must not be
// repeated never runs twice. It holds no text of the hook.
type rite struct {
	Phase string `json:"phase"`

	// Rule names a change hook. Back marks the run that follows the return of the previous files.
	Rule string `json:"rule,omitempty"`

	Back bool `json:"back,omitempty"`

	// Digest identifies the hook with its values, because an operation can meet the hooks of two releases.
	Digest string `json:"digest"`

	State protocol.PassageState `json:"state"`

	// Tries counts every run, including those of earlier attempts.
	Tries int `json:"tries"`
}

// absence says that an instance may be without traffic, and which release and operation have to return it.
type absence struct {
	// Tree is the release whose hooks took the traffic away, or that was started without any.
	Tree string `json:"tree,omitempty"`

	Operation string `json:"operation,omitempty"`

	// Unproven is true once the application may have been started anew. It has had no traffic since.
	Unproven bool `json:"unproven,omitempty"`
}

// script is what one tree says about hooks. Its masks are secret values and must not be logged.
type script struct {
	tree  string
	hooks release.Hooks
	masks []string
}

// usher runs hooks of one instance on behalf of one operation. Its caller holds the instance.
type usher struct {
	agent    *Agent
	item     *instance
	provider Provider
	deed     *deed
	record   protocol.Record
	journey  *recorder

	// fleeting is true when the operation's record was lost, so there is nothing to add to.
	fleeting bool
}

// read returns an empty script for a provider that controls no process, because nothing is stopped or started there.
func (agent *Agent) read(provider Provider, engine *deploy.Engine, tree deploy.Tree) (script, error) {
	if !hasCapability(provider, protocol.CapabilityLifecycle) {
		return script{tree: tree.ID}, nil
	}

	workload, err := engine.Workload(tree)

	if err != nil {
		return script{}, err
	}

	masks, err := engine.Masks(tree)

	return script{tree: tree.ID, hooks: workload.Hooks, masks: masks}, err
}

// recall returns the script whose restore hook applies. While the application has not been stopped, that is the one
// that took the traffic away. Afterwards it is the started release's own, if it has one.
func (agent *Agent) recall(
	provider Provider,
	engine *deploy.Engine,
	plan script,
	missing absence,
) (script, error) {
	if missing.Tree == "" || missing.Tree == plan.tree || (missing.Unproven && plan.hooks.Restore != nil) {
		return plan, nil
	}

	var source script

	tree, err := engine.Find(missing.Tree)

	if err == nil {
		source, err = agent.read(provider, engine, tree)
	}

	// An old tree may have been pruned or erased. Nothing else knows how to return the traffic then.
	if errors.Is(err, deploy.ErrUnavailable) || errors.Is(err, deploy.ErrDamaged) {
		return plan, nil
	}

	return source, err
}

// sanction refuses hooks that could never run here, before anything has changed.
func (agent *Agent) sanction(provider Provider, plan script, phases ...string) error {
	for _, phase := range phases {
		hook := plan.hooks.SelectPhase(phase)

		if hook == nil {
			continue
		}

		if err := agent.permit(provider, *hook); err != nil {
			return fail(codeRefused, fmt.Errorf("the %s hook cannot run: %w", phase, plan.censor(err)))
		}
	}

	return nil
}

// censor removes secret values from an error, which then no longer wraps the original.
func (plan script) censor(err error) error {
	var problem *trouble

	text := errors.New(clean(err.Error(), plan.masks))

	if errors.As(err, &problem) {
		return fail(problem.code, text)
	}

	return text
}

// find returns what the operation already did with a hook, or nil.
func (usher *usher) find(phase string, hook release.Hook) *rite {
	return usher.seek(rite{Phase: phase, Digest: fingerprint(hook)})
}

// seek returns the recorded run that the entry stands for, or nil.
func (usher *usher) seek(entry rite) *rite {
	index := usher.locate(entry)

	if index < 0 {
		return nil
	}

	return &usher.deed.Hooks[index]
}

func (usher *usher) locate(entry rite) int {
	return slices.IndexFunc(usher.deed.Hooks, func(earlier rite) bool {
		return earlier.Phase == entry.Phase && earlier.Rule == entry.Rule && earlier.Back == entry.Back &&
			earlier.Digest == entry.Digest
	})
}

// spent reports whether a hook can no longer run in this operation. A lost record counts as a run.
func (usher *usher) spent(phase string, hook *release.Hook) bool {
	return hook != nil && usher.used(rite{Phase: phase, Digest: fingerprint(*hook)}, *hook)
}

func (usher *usher) used(entry rite, hook release.Hook) bool {
	return !hook.Repeatable && (usher.deed.Doubtful || usher.seek(entry) != nil)
}

// run carries out one hook of a phase that has a single one.
func (usher *usher) run(ctx context.Context, phase string, plan script) error {
	return usher.conduct(ctx, rite{Phase: phase}, *plan.hooks.SelectPhase(phase), plan)
}

// conduct carries out one hook with its retries. A hook that is not repeatable runs at most once in an operation,
// whatever interrupts it. The returned error contains no secret.
func (usher *usher) conduct(ctx context.Context, entry rite, hook release.Hook, plan script) error {
	entry.Digest = fingerprint(hook)
	earlier := usher.seek(entry)

	if earlier != nil {
		entry.Tries = earlier.Tries
	}

	if usher.used(entry, hook) {
		return usher.skip(hook, entry, earlier)
	}

	for try := 0; ; try++ {
		entry.Tries++

		err := usher.attempt(ctx, hook, plan, entry)

		if err == nil {
			return usher.linger(ctx, hook)
		}

		if ctx.Err() != nil {
			return context.Cause(ctx)
		}

		if !hook.Repeatable || try >= hook.Retries {
			return err
		}

		if !pause(ctx, usher.agent.clock, interval) {
			return context.Cause(ctx)
		}
	}
}

// skip answers for a hook that must not run again.
func (usher *usher) skip(hook release.Hook, entry rite, earlier *rite) error {
	if earlier != nil && earlier.State == protocol.PassageSucceeded {
		return nil
	}

	if earlier != nil && earlier.State == protocol.PassageFailed {
		return fail(codeHook, errSpent)
	}

	return usher.refuse(entry, hook)
}

// decline records that a hook is not run, because an earlier attempt may have run it.
func (usher *usher) decline(phase string, hook release.Hook) error {
	return usher.refuse(rite{Phase: phase, Digest: fingerprint(hook)}, hook)
}

func (usher *usher) refuse(entry rite, hook release.Hook) error {
	tries := 1

	if earlier := usher.seek(entry); earlier != nil {
		tries = earlier.Tries
	}

	passage := protocol.Passage{
		Phase: entry.Phase,
		Rule:  entry.Rule,
		Kind:  hook.Kind,
		State: protocol.PassageFailed,
		Code:  codeInterrupted,
		Try:   tries,
	}

	usher.journey.report(passage, "The "+entry.title()+" was not run, because it may already have run.")

	return fail(codeInterrupted, errInterrupted)
}

// title names the hook in messages.
func (entry rite) title() string {
	if entry.Rule != "" {
		return "change hook " + entry.Rule
	}

	return entry.Phase + " hook"
}

// linger waits for connections that are still finishing.
func (usher *usher) linger(ctx context.Context, hook release.Hook) error {
	if hook.WaitSeconds == 0 {
		return nil
	}

	if !pause(ctx, usher.agent.clock, time.Duration(hook.WaitSeconds)*time.Second) {
		return context.Cause(ctx)
	}

	return nil
}

// attempt runs the hook once and records it before and after.
func (usher *usher) attempt(ctx context.Context, hook release.Hook, plan script, entry rite) error {
	entry.State = protocol.PassageStarted

	if err := usher.keep(entry); err != nil {
		return fail(codeInternal, err)
	}

	passage := protocol.Passage{
		Phase: entry.Phase, Rule: entry.Rule, Kind: hook.Kind, State: entry.State, Try: entry.Tries,
	}

	usher.journey.report(passage, "Running the "+entry.title()+".")

	record := usher.record
	record.Action = protocol.ActionHook + entry.Phase
	began := usher.agent.clock.Elapsed()
	output := &tail{}

	err := usher.agent.witness(record, codeHook, func() error {
		return usher.perform(ctx, entry.Phase, hook, output)
	})

	// Shutdown leaves the hook recorded as started, because nobody knows what it achieved.
	if errors.Is(err, context.Canceled) {
		return err
	}

	entry.State = protocol.PassageSucceeded
	message := "The " + entry.title() + " succeeded."

	if err != nil {
		_, passage.Code = judge(err, codeHook)

		err = plan.censor(err)
		entry.State = protocol.PassageFailed
		message = "The " + entry.title() + " failed: " + err.Error() + "."
	}

	// The hook has run, so a record that cannot be updated only makes a later attempt more careful.
	if failure := usher.keep(entry); failure != nil {
		usher.agent.logger.Error("Recording a hook's outcome failed.", "instance", usher.item.id, "error", failure)
	}

	if text := shorten(output.text(plan.masks), excerpt); text != "" {
		message += "\n" + text
	}

	passage.State = entry.State
	passage.Milliseconds = (usher.agent.clock.Elapsed() - began).Milliseconds()

	usher.journey.report(passage, message)

	return err
}

// keep stores the entry before anything depends on it.
func (usher *usher) keep(entry rite) error {
	index := usher.locate(entry)

	// Copies of the deed share the list.
	usher.deed.Hooks = slices.Clone(usher.deed.Hooks)

	if index < 0 {
		usher.deed.Hooks = append(usher.deed.Hooks, entry)
	} else {
		usher.deed.Hooks[index] = entry
	}

	if usher.fleeting {
		return nil
	}

	return usher.agent.ledger.amend(usher.item.id, *usher.deed)
}

// perform calls the adapter. Its output and error may contain secrets.
func (usher *usher) perform(ctx context.Context, phase string, hook release.Hook, output *tail) error {
	if err := usher.agent.permit(usher.provider, hook); err != nil {
		return err
	}

	if err := usher.agent.trip("hook:" + phase); err != nil {
		return err
	}

	scope, cancel := context.WithCancelCause(ctx)

	defer cancel(nil)

	limit := cmp.Or(time.Duration(hook.TimeoutSeconds)*time.Second, hooking)

	go func() {
		if pause(scope, usher.agent.clock, limit) {
			cancel(errTimeout)
		}
	}()

	var err error

	switch hook.Kind {
	case release.HookCommand:
		err = usher.command(scope, phase, hook, output)
	case release.HookHTTP:
		err = usher.agent.request(scope, usher.identify(phase, hook), output)
	default:
		err = usher.provider.(Console).Send(scope, usher.item.id, hook.Input)
	}

	if err == nil {
		return nil
	}

	if errors.Is(context.Cause(scope), errTimeout) {
		return fail(codeTimeout, fmt.Errorf("%w of %s", errTimeout, limit))
	}

	if scope.Err() != nil {
		return context.Cause(scope)
	}

	return err
}

func fingerprint(hook release.Hook) string {
	// A hook holds only text and numbers, which always encode.
	content, _ := json.Marshal(hook)

	return release.HashContent(content)
}

func (task *errand) usher() *usher {
	return &usher{
		agent:    task.agent,
		item:     task.item,
		provider: task.provider,
		deed:     &task.deed,
		record:   task.record(""),
		journey:  task.journey,
	}
}

// keep stores the settlement. What is known about traffic and upgrades changes only through withhold and progress, so an
// older copy of the rest cannot undo it.
func (task *errand) keep(settled settlement) error {
	current := task.item.settlement()

	settled.Absence = current.Absence
	settled.Upgrading = current.Upgrading
	settled.Upgraded = current.Upgraded
	settled.Exchange = current.Exchange
	settled.Exchanged = current.Exchanged
	settled.Backlog = current.Backlog

	return task.item.persist(settled)
}

// withhold requires the caller to hold busy.
func (item *instance) withhold(missing absence) error {
	settled := item.settlement()

	if settled.Absence == missing {
		return nil
	}

	settled.Absence = missing

	return item.persist(settled)
}

// vet refuses hooks before the operation begins, when nothing has changed yet.
func (task *errand) vet(plan script, phases ...string) error {
	if err := task.agent.sanction(task.provider, plan, phases...); err != nil {
		return err
	}

	for _, phase := range phases {
		if hook := plan.hooks.SelectPhase(phase); task.deed.Doubtful && hook != nil && !hook.Repeatable {
			return fail(codeInterrupted, errInterrupted)
		}
	}

	return nil
}

// current reads the active release's hooks for an operation that ends with the application stopped. That has to work
// for a damaged instance too, whose hooks are then unknown.
func (task *errand) current(engine *deploy.Engine) script {
	var plan script

	tree, err := engine.Active()

	if err == nil {
		plan, err = task.agent.read(task.provider, engine, tree)
	}

	if err != nil && !errors.Is(err, deploy.ErrUnavailable) {
		task.journey.record("drain", "The active release cannot be read, so its hooks do not run.")

		return script{}
	}

	return plan
}

// drain takes traffic away before the application is stopped. The operation can still be cancelled until it returns.
// When it fails, traffic has been returned as far as possible and nothing else may change.
func (task *errand) drain(engine *deploy.Engine, plan script, running bool) error {
	hook := plan.hooks.Drain
	missing := task.item.settlement().Absence

	// An unproven application has had no traffic since it started.
	if hook == nil || !running || missing.Unproven {
		return nil
	}

	usher := task.usher()
	earlier := usher.find(release.PhaseDrain, *hook)

	drained := earlier != nil && earlier.State == protocol.PassageSucceeded &&
		missing.Operation == task.operation.ID

	if !drained {
		if err := task.withdraw(task.hold.brake, usher, plan); err != nil {
			return task.resign(engine, plan, err)
		}
	}

	if task.hold.brake.Err() != nil {
		return task.resign(engine, plan, context.Cause(task.hold.brake))
	}

	return nil
}

// withdraw runs the drain hook unless that, or the way back from it, would repeat a hook that must not be.
func (task *errand) withdraw(ctx context.Context, usher *usher, plan script) error {
	hook := plan.hooks.Drain
	removal := task.operation.Kind == protocol.KindRemove

	if !removal && usher.spent(release.PhaseRestore, plan.hooks.Restore) {
		return usher.decline(release.PhaseRestore, *plan.hooks.Restore)
	}

	var err error

	if usher.spent(release.PhaseDrain, hook) {
		err = usher.decline(release.PhaseDrain, *hook)
	} else {
		missing := absence{Tree: plan.tree, Operation: task.operation.ID}

		if err := task.item.withhold(missing); err != nil {
			return fail(codeInternal, err)
		}

		notify(task.agent.changed)

		err = usher.run(ctx, release.PhaseDrain, plan)
	}

	// Nothing could repair the hooks of a release that is being removed.
	if err != nil && ctx.Err() == nil && (removal || hook.OnFailure == release.FailureContinue) {
		task.journey.record("drain", "The drain hook failed, and the operation continues without it.")

		return nil
	}

	return err
}

// evacuate drains an instance that is about to be removed. It closes the engine before the files are moved.
func (task *errand) evacuate() error {
	if _, err := os.Stat(task.item.directory); err != nil || !task.controlled() {
		return nil
	}

	engine, err := task.agent.open(task.item)

	if err != nil {
		task.agent.logger.Warn("Opening an instance to drain it failed.", "instance", task.item.id, "error", err)

		return nil
	}

	defer engine.Close()

	plan := task.current(engine)
	observation, err := task.provider.Observe(task.hard, task.item.id)

	return task.drain(engine, plan, err == nil && observation.running())
}

// relieve takes traffic away from a failed release that still has it. A failure does not stop the rollback.
func (task *errand) relieve(plan script) {
	if plan.hooks.Drain == nil || task.item.settlement().Absence != (absence{}) {
		return
	}

	observation, err := task.provider.Observe(task.hard, task.item.id)

	if err != nil || !observation.running() {
		return
	}

	if err := task.withdraw(task.hard, task.usher(), plan); err != nil && task.hard.Err() == nil {
		task.journey.record("drain", "The failed release could not be drained: "+err.Error())
	}
}

// resign returns traffic to an application that was not stopped after all.
func (task *errand) resign(engine *deploy.Engine, plan script, cause error) error {
	if task.hard.Err() != nil {
		return task.hard.Err()
	}

	outcome := "the application was left running and has its traffic"

	if err := task.admit(engine, plan); err != nil {
		if task.hard.Err() != nil {
			return task.hard.Err()
		}

		outcome = "the application was left running without its traffic: " + err.Error()
	}

	if errors.Is(cause, errCancelled) {
		return fmt.Errorf("%w. Afterwards, %s", cause, outcome)
	}

	return fail(codeDrain, fmt.Errorf("the drain hook failed: %w. Afterwards, %s", cause, outcome))
}

// expect records that the process about to start has not been validated and has no traffic yet.
func (task *errand) expect(plan script) error {
	return task.item.suspend(plan, task.operation.ID)
}

func (item *instance) suspend(plan script, operation string) error {
	missing := item.settlement().Absence

	if plan.hooks.Validate == nil && plan.hooks.Restore == nil && missing == (absence{}) {
		return nil
	}

	missing.Tree = cmp.Or(missing.Tree, plan.tree)
	missing.Operation = cmp.Or(operation, missing.Operation)
	missing.Unproven = true

	return item.withhold(missing)
}

// distrust does the same for a process that recovery starts. One that only the machine's restart had stopped never lost
// its traffic to a hook.
func (agent *Agent) distrust(item *instance, engine *deploy.Engine, provider Provider) error {
	settled := item.settlement()

	if !settled.Interrupted && settled.Absence == (absence{}) {
		return nil
	}

	tree, err := engine.Active()

	if err != nil {
		return err
	}

	plan, err := agent.read(provider, engine, tree)

	if err != nil {
		return err
	}

	return item.suspend(plan, "")
}

// welcome validates an application that may be without traffic and then returns it.
func (task *errand) welcome(engine *deploy.Engine, plan script) error {
	if task.item.settlement().Absence == (absence{}) {
		return nil
	}

	if plan.hooks.Validate != nil {
		if err := task.usher().run(task.hard, release.PhaseValidate, plan); err != nil {
			return task.reject(codeValidate, "the validation hook failed", err)
		}
	}

	return task.admit(engine, plan)
}

// admit returns traffic that may be missing.
func (task *errand) admit(engine *deploy.Engine, plan script) error {
	missing := task.item.settlement().Absence

	if missing == (absence{}) {
		return nil
	}

	source, err := task.agent.recall(task.provider, engine, plan, missing)

	if err != nil {
		return fail(codeRestore, err)
	}

	if source.hooks.Restore != nil {
		if err := task.usher().run(task.hard, release.PhaseRestore, source); err != nil {
			return task.reject(codeRestore, "the restore hook failed", err)
		}
	}

	if err := task.item.withhold(absence{}); err != nil {
		return fail(codeInternal, err)
	}

	return nil
}

func (task *errand) reject(code, message string, err error) error {
	if task.hard.Err() != nil {
		return task.hard.Err()
	}

	return fail(code, fmt.Errorf("%s: %w", message, err))
}

// absent reports whether maintenance should try to return traffic to an instance.
func (agent *Agent) absent(item *instance) bool {
	now := agent.clock.Elapsed()

	item.mutex.Lock()

	defer item.mutex.Unlock()

	settled := item.settled

	return settled.Absence != (absence{}) && settled.Running && settled.Fenced == 0 && item.recovered &&
		item.damage == "" && item.observed.running() && item.ready == item.observed.Process && now >= item.returning
}

// readmit returns traffic that an interrupted operation left away, without waiting for the control plane. The caller
// must hold busy.
func (agent *Agent) readmit(ctx context.Context, item *instance) {
	err := agent.reopen(ctx, item)

	if ctx.Err() != nil {
		return
	}

	item.update(func() {
		item.setbacks++
		item.returning = agent.clock.Elapsed() + min(protocol.ReportInterval<<min(item.setbacks, 8), auditing)

		if err == nil {
			item.setbacks = 0
			item.returning = 0
		}
	})

	if err != nil {
		agent.logger.Warn("Traffic was not returned to an instance.", "instance", item.id, "error", err)
	}

	notify(agent.changed)
}

func (agent *Agent) reopen(ctx context.Context, item *instance) error {
	settled := item.settlement()
	missing := settled.Absence
	provider := agent.providers[settled.Provider]

	if provider == nil {
		return fmt.Errorf("this agent cannot run instances with %q", settled.Provider)
	}

	engine, err := agent.open(item)

	if err != nil {
		return err
	}

	defer engine.Close()

	tree, err := engine.Active()

	if err != nil {
		return err
	}

	plan, err := agent.read(provider, engine, tree)

	if err != nil {
		return err
	}

	source, err := agent.recall(provider, engine, plan, missing)

	if err != nil {
		return err
	}

	entry, found := agent.ledger.recall(item.id, missing.Operation)

	// A lost record may hide a run, so only repeatable hooks can still be used.
	if !found {
		entry = deed{Operation: missing.Operation, Doubtful: true}
	}

	usher := &usher{
		agent:    agent,
		item:     item,
		provider: provider,
		deed:     &entry,
		record: protocol.Record{
			InstanceID: item.id, OperationID: missing.Operation, Attempt: entry.Attempt, ReleaseID: item.active(),
		},
		journey:  newRecorder(agent.clock, plan.masks),
		fleeting: !found,
	}

	restore := source.hooks.Restore

	// Once an operation has reported its outcome, only its own failed restore hook may be tried again.
	if entry.Result != nil {
		if restore == nil || !restore.Repeatable || usher.find(release.PhaseRestore, *restore) == nil {
			return errors.New("the last operation ended without returning it, so another operation has to")
		}
	} else if missing.Unproven && plan.hooks.Validate != nil && entry.Failure == nil {
		if err := usher.run(ctx, release.PhaseValidate, plan); err != nil {
			return err
		}
	}

	if restore != nil {
		if err := usher.run(ctx, release.PhaseRestore, source); err != nil {
			return err
		}
	}

	return item.withhold(absence{})
}
