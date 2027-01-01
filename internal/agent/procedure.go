package agent

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/vontask/runtime/internal/deploy"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

const (
	// gauging separates measurements of what an installation has written so far.
	gauging = 10 * time.Second

	// extracts is how many parts of a procedure's output are recorded as they appear. Of the rest, only the end is.
	extracts = 60

	// portion bounds one part of the output in bytes.
	portion = 2000

	// sentence is the longest line that is recorded. The engine splits longer ones, and half a line could hold half a
	// secret, which nothing would recognise.
	sentence = 8000

	// elevations is how many finished upgrade procedures are remembered for each instance.
	elevations = 64
)

const (
	codeInstall = "install_failed"

	codeUpgrade = "upgrade_failed"

	codeOverdue = "procedure_timed_out"
)

var (
	errVanished = errors.New("an earlier attempt may have run it already, and nothing is left that shows its outcome")

	errOverdue = errors.New("the procedure did not finish within its timeout")
)

// transcript records the output of a procedure in parts, so that a program that writes without end cannot fill the
// operation's record.
type transcript struct {
	journey *recorder
	stage   string
	masks   []string

	mutex    sync.Mutex
	pending  []string
	size     int
	recorded int

	// broken is true after a line that was too long, whose continuation may follow.
	broken bool

	omitted int
}

func (text *transcript) add(line protocol.Line) error {
	if line.Dropped > 0 {
		return nil
	}

	text.mutex.Lock()

	defer text.mutex.Unlock()

	content := clean(escapes.ReplaceAllString(line.Text, ""), text.masks)
	long := len(line.Text) > sentence

	if long || text.broken {
		content = "(a line that is too long was left out)"
	}

	text.broken = long

	if content == "" {
		return nil
	}

	content = shorten(content, portion)

	if text.size+len(content) > portion {
		text.flush(false)
	}

	text.pending = append(text.pending, content)
	text.size += len(content) + 1

	// Once enough was recorded, only the last part is held back for the end.
	for text.size > portion && len(text.pending) > 1 {
		text.size -= len(text.pending[0]) + 1
		text.pending = text.pending[1:]
		text.omitted++
	}

	return nil
}

// tell records what has gathered since the last time.
func (text *transcript) tell(final bool) {
	text.mutex.Lock()

	defer text.mutex.Unlock()

	text.flush(final)
}

// flush requires the caller to hold mutex.
func (text *transcript) flush(final bool) {
	if len(text.pending) == 0 || (text.recorded >= extracts && !final) {
		return
	}

	content := strings.Join(text.pending, "\n")

	if text.omitted > 0 {
		content = fmt.Sprintf("(%d lines were left out)\n%s", text.omitted, content)
	}

	text.journey.procedure(protocol.ProcedurePassage{Name: text.stage, Phase: protocol.ProcedureOutput}, content)

	text.pending = nil
	text.size = 0
	text.recorded++
}

// conduct runs one procedure to its end. Its output is recorded while it runs. Inspect may end it early.
func (task *errand) conduct(
	ctx context.Context,
	spec Spec,
	run Run,
	masks []string,
	inspect func(ctx context.Context) error,
) (Ending, error) {
	clock := task.agent.clock
	limit := time.Duration(run.Procedure.TimeoutSeconds) * time.Second
	text := &transcript{journey: task.journey, stage: run.Name, masks: masks}
	scope, cancel := context.WithCancelCause(ctx)

	defer cancel(nil)

	var background sync.WaitGroup

	background.Go(func() {
		began := clock.Elapsed()
		measured := began

		for pause(scope, clock, interval) {
			text.tell(false)

			if clock.Elapsed()-began >= limit {
				cancel(fmt.Errorf("%w of %s", errOverdue, limit))

				return
			}

			if clock.Elapsed()-measured < gauging {
				continue
			}

			if err := inspect(scope); err != nil && scope.Err() == nil {
				cancel(err)

				return
			}

			measured = clock.Elapsed()
		}
	})

	ending, err := task.provider.(Performer).Perform(scope, spec, run, text.add)
	reason := context.Cause(scope)

	cancel(nil)
	background.Wait()
	text.tell(true)

	switch {
	case ctx.Err() != nil:
		return ending, context.Cause(ctx)
	case reason != nil:
		return ending, reason
	case errors.Is(err, errVanished):
		return ending, errVanished
	case err != nil:
		return ending, errors.New(clean(err.Error(), masks))
	case ending.Exhausted:
		return ending, errors.New("the procedure reached its memory limit")
	case ending.Code == killed:
		return ending, errors.New("the procedure was killed, possibly for using too much memory")
	case ending.Code != 0:
		return ending, fmt.Errorf("the procedure exited with code %d", ending.Code)
	default:
		return ending, nil
	}
}

// failureCode returns the stable code of an ended procedure, or nothing when it has none.
func failureCode(err error) string {
	_, code := judge(err, "")

	return code
}

// blame gives a failed procedure its code. Cancellation stays recognisable.
func blame(ctx context.Context, code string, err error) error {
	switch {
	case ctx.Err() != nil:
		return context.Cause(ctx)
	case errors.Is(err, errOverdue):
		code = codeOverdue
	case errors.Is(err, errExceeded):
		code = codeExceeded
	case errors.Is(err, deploy.ErrSpace):
		code = codeSpace
	}

	return fail(code, err)
}

// install returns the installation that belongs to the workload, and runs its procedure when there is none yet. The
// application keeps running meanwhile. With renew, an installation that exists already does not count, unless an
// earlier attempt at this operation produced it.
func (task *errand) install(engine *deploy.Engine, spec Spec, masks []string, renew bool) (string, error) {
	procedure := spec.Workload.SelectProcedure(release.ProcedureInstall)

	if procedure == nil {
		return "", nil
	}

	key, err := deploy.Fingerprint(*procedure)

	if err != nil {
		return "", fail(codeInternal, err)
	}

	if renew && task.deed.Installation != "" && engine.Sealed(task.deed.Installation) {
		return task.deed.Installation, nil
	}

	if !renew {
		found, err := engine.Installed(key)

		if err == nil {
			return found.ID, nil
		}

		if !errors.Is(err, deploy.ErrUnavailable) {
			return "", task.interpret(codePrepare, err)
		}
	}

	if err := task.provider.(Performer).Equip(task.soft, spec, *procedure); err != nil {
		return "", task.interpret(codeProvider, err)
	}

	id, directory, err := engine.Stage()

	if err != nil {
		return "", task.interpret(codePrepare, err)
	}

	task.journey.procedure(protocol.ProcedurePassage{
		Name: release.ProcedureInstall, Phase: protocol.ProcedureStarted,
	}, "Running the installation in a container of its own.")

	run := Run{Name: release.ProcedureInstall, Key: id, Procedure: *procedure, Directory: directory}

	err = task.witness(protocol.ActionProcedure+run.Name, task.label(), codeInstall, func() error {
		err := task.fill(spec, run, masks)

		if err == nil {
			_, err = engine.Seal(task.soft, id, key)
		}

		return err
	})

	if err != nil {
		failure := blame(task.soft, codeInstall, err)

		task.journey.procedure(protocol.ProcedurePassage{
			Name: release.ProcedureInstall, Phase: protocol.ProcedureFailed, Code: failureCode(failure),
		}, "The installation procedure failed.")

		if failure := engine.Abandon(id); failure != nil {
			task.agent.logger.Warn("Removing a failed installation failed.", "instance", spec.Instance, "error", failure)
		}

		return "", failure
	}

	task.journey.procedure(protocol.ProcedurePassage{
		Name: release.ProcedureInstall, Phase: protocol.ProcedureSucceeded,
	}, "The installation is complete.")

	if !renew {
		return id, nil
	}

	task.deed.Installation = id

	if err := task.agent.ledger.amend(task.item.id, task.deed); err != nil {
		return "", fail(codeInternal, err)
	}

	return id, nil
}

// fill runs an installation. Nothing writes to its directory any more when it returns.
func (task *errand) fill(spec Spec, run Run, masks []string) error {
	inspect := func(ctx context.Context) error {
		return gauge(ctx, run.Directory, run.Procedure.Limits.DiskBytes)
	}

	_, err := task.conduct(task.soft, spec, run, masks, inspect)

	// This also has to happen after a cancellation.
	scope, cancel := context.WithTimeout(context.WithoutCancel(task.soft), observing)

	defer cancel()

	if failure := task.provider.(Performer).Discard(scope, spec.Instance, run.Name); failure != nil {
		return errors.Join(err, failure)
	}

	if err != nil {
		return err
	}

	return inspect(task.soft)
}

// gauge returns errExceeded once a directory holds more than limit, which zero does not set.
func gauge(ctx context.Context, directory string, limit int64) error {
	if limit == 0 {
		return nil
	}

	bytes, err := sumFiles(ctx, directory, 1<<62)

	if err != nil {
		return fmt.Errorf("measure an installation: %w", err)
	}

	if bytes > limit {
		return fmt.Errorf("%w: the installation holds %d bytes and may hold %d", errExceeded, bytes, limit)
	}

	return nil
}

// owed returns the key of an upgrade procedure that has to finish before the release may start, or nothing. The key
// covers everything that the release consists of.
func (item *instance) owed(workload release.Workload, tree deploy.Tree, install string) (string, error) {
	procedure := workload.SelectProcedure(release.ProcedureUpgrade)

	if procedure == nil {
		return "", nil
	}

	content, err := deploy.Fingerprint(*procedure)

	if err != nil {
		return "", err
	}

	key := release.HashContent([]byte(tree.Inputs + "/" + install + "/" + content))

	if slices.Contains(item.settlement().Upgraded, key) {
		return "", nil
	}

	return key, nil
}

// overdue does the same for the active release.
func (item *instance) overdue(engine *deploy.Engine) (string, error) {
	state, err := engine.State()

	if err != nil {
		return "", err
	}

	tree, err := engine.Active()

	if err != nil {
		return "", err
	}

	workload, err := engine.Workload(tree)

	if err != nil {
		return "", err
	}

	return item.owed(workload, tree, state.Active.Install)
}

// progress records which upgrade procedure has begun and, once it is finished, that it must not run again.
func (item *instance) progress(key string, finished bool) error {
	settled := item.settlement()
	settled.Upgrading = key

	if finished {
		settled.Upgrading = ""
		settled.Upgraded = append(slices.Clone(settled.Upgraded), key)
		settled.Upgraded = settled.Upgraded[max(len(settled.Upgraded)-elevations, 0):]
	}

	return item.persist(settled)
}

// upgrade runs what the active release has to do to live data before it starts for the first time. The application is
// stopped. A run that an earlier attempt began is continued.
func (task *errand) upgrade(engine *deploy.Engine, spec Spec) error {
	key, err := task.item.overdue(engine)

	if err != nil {
		return fail(codeInternal, err)
	}

	task.item.update(func() { task.item.owing = false })

	if key == "" {
		return nil
	}

	tree, err := engine.Active()

	if err != nil {
		return fail(codeInternal, err)
	}

	masks, err := engine.Masks(tree)

	if err != nil {
		return fail(codeInternal, err)
	}

	run := Run{
		Name:      release.ProcedureUpgrade,
		Key:       key,
		Resume:    task.item.settlement().Upgrading == key,
		Procedure: *spec.Workload.SelectProcedure(release.ProcedureUpgrade),
		Directory: spec.Directory,
		Volumes:   spec.Workload.Volumes,
	}

	performer := task.provider.(Performer)

	if err := performer.Equip(task.hard, spec, run.Procedure); err != nil {
		return task.interpret(codeProvider, err)
	}

	if err := task.item.progress(key, false); err != nil {
		return fail(codeInternal, err)
	}

	task.journey.procedure(protocol.ProcedurePassage{
		Name: run.Name, Phase: protocol.ProcedureStarted,
	}, "Running the upgrade procedure in a container of its own.")

	err = task.witness(protocol.ActionProcedure+run.Name, task.label(), codeUpgrade, func() error {
		return task.persevere(spec, run, masks)
	})

	// The run goes on without this agent, and the next attempt finds it.
	if task.hard.Err() != nil {
		return task.hard.Err()
	}

	// Whatever still runs must end before anything else happens to the data.
	if failure := performer.Discard(task.hard, spec.Instance, run.Name); failure != nil {
		return fail(codeProvider, errors.Join(err, failure))
	}

	if err != nil {
		failure := blame(task.hard, codeUpgrade, err)

		task.journey.procedure(protocol.ProcedurePassage{
			Name: run.Name, Phase: protocol.ProcedureFailed, Code: failureCode(failure),
		}, "The upgrade procedure failed.")

		if failure := task.item.progress("", false); failure != nil {
			task.agent.logger.Error("Recording an upgrade failed.", "instance", spec.Instance, "error", failure)
		}

		return failure
	}

	if err := task.item.progress(key, true); err != nil {
		return fail(codeInternal, err)
	}

	task.journey.procedure(protocol.ProcedurePassage{
		Name: run.Name, Phase: protocol.ProcedureSucceeded,
	}, "The upgrade procedure is complete.")

	return nil
}

// persevere runs an upgrade procedure once. When that continued an earlier attempt's run without success, it runs the
// procedure again only if the release allows that.
func (task *errand) persevere(spec Spec, run Run, masks []string) error {
	inspect := func(context.Context) error { return nil }

	ending, err := task.conduct(task.hard, spec, run, masks, inspect)
	continued := ending.Resumed || errors.Is(err, errVanished)

	if err == nil || task.hard.Err() != nil || !continued || !run.Procedure.Repeatable {
		return err
	}

	task.journey.procedure(protocol.ProcedurePassage{
		Name: run.Name, Phase: protocol.ProcedureStarted,
	}, "Running the upgrade procedure again after an interruption.")

	if err := task.provider.(Performer).Discard(task.hard, spec.Instance, run.Name); err != nil {
		return err
	}

	run.Resume = false

	_, err = task.conduct(task.hard, spec, run, masks, inspect)

	return err
}

// label returns the release that the operation is about.
func (task *errand) label() string {
	if task.operation.Release != nil {
		return task.operation.Release.ID
	}

	return task.item.active()
}

// reinstall replaces the installed files of the active release with those of a new run.
func (task *errand) reinstall(engine *deploy.Engine) error {
	if err := task.healthy(); err != nil {
		return err
	}

	if task.deed.Failure != nil {
		return task.renounce(engine)
	}

	state, err := engine.State()

	if err != nil {
		return task.interpret(codeInternal, err)
	}

	tree, err := engine.Active()

	if err != nil {
		return task.interpret(codeInternal, err)
	}

	workload, err := engine.Workload(tree)

	if err != nil {
		return task.interpret(codeInternal, err)
	}

	if workload.Install == nil {
		return fail(codeUnsupported, errors.New("the release has no installation procedure"))
	}

	return task.replace(engine, candidate{
		tree:     tree,
		workload: workload,
		release:  state.Active.Release,
		settled:  task.item.settlement().conclude(),
		renew:    true,
	})
}

// clear ends the runs that an earlier process left. Only an upgrade that can still be continued stays. The caller must
// hold busy.
func (agent *Agent) clear(ctx context.Context, item *instance, provider Provider) error {
	performer, able := provider.(Performer)

	if !able {
		return nil
	}

	if item.settlement().Upgrading == "" {
		return performer.Discard(ctx, item.id, "")
	}

	return performer.Discard(ctx, item.id, release.ProcedureInstall)
}
