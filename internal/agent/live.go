package agent

import (
	"bytes"
	"encoding/json"
	"errors"

	"github.com/vontask/runtime/internal/deploy"
	"github.com/vontask/runtime/internal/release"
)

// codeRestart refuses a live operation that could only be carried out with a restart.
const codeRestart = "restart_required"

var (
	errAltered = errors.New("the release changes more than files, so it needs an ordinary deployment")

	errUnproven = errors.New("the active release has not been confirmed, so the application could not return to it")

	errIdle = errors.New("the application is not running, so the release needs an ordinary deployment")

	errOutdated = errors.New("the application runs with an older definition, so the release needs an ordinary deployment")
)

// sustains reports whether the operation has to keep the application running. It refuses a release that differs from
// the last good one in anything but files. An instance without a release has nothing that could keep running.
func (task *errand) sustains(engine *deploy.Engine, next candidate) (bool, error) {
	if !task.operation.Live || !task.operation.Running || !task.controlled() {
		return false, nil
	}

	state, err := engine.State()

	if err != nil {
		return false, task.interpret(codePrepare, err)
	}

	if state.Active.Tree == "" {
		return false, nil
	}

	// An earlier attempt may have promoted the release already, without confirming it.
	if !state.Active.Equals(state.Good) && state.Active.Tree != next.tree.ID {
		return false, fail(codeRestart, errUnproven)
	}

	// The instance's first release never became good, so no application depends on staying up.
	if state.Good.Tree == "" {
		return false, nil
	}

	tree, err := engine.Find(state.Good.Tree)

	if err != nil {
		return false, task.interpret(codePrepare, err)
	}

	workload, err := engine.Workload(tree)

	if err != nil {
		return false, task.interpret(codePrepare, err)
	}

	equal, err := sameWorkload(workload, next.workload)

	if err != nil {
		return false, fail(codeInternal, err)
	}

	if !equal {
		return false, fail(codeRestart, errAltered)
	}

	return true, nil
}

// sameWorkload compares rendered workloads, so a variable that changes a hook or the environment counts as well.
func sameWorkload(first release.Workload, second release.Workload) (bool, error) {
	// A release brings its own change hooks, which describe what to do with files and change nothing by themselves.
	first.Hooks.Changes, second.Hooks.Changes = nil, nil

	former, err := json.Marshal(first)

	if err != nil {
		return false, err
	}

	latter, err := json.Marshal(second)

	return bytes.Equal(former, latter), err
}

// retain decides with what the provider shows whether the running application can stay. It reports false when an earlier
// attempt already promoted the release and the application has ended since, because then it only has to be started.
func (task *errand) retain(
	engine *deploy.Engine,
	incoming deploy.Pointer,
	before Observation,
	digest string,
	owed string,
) (bool, error) {
	if !before.running() {
		if task.placed(engine, incoming) {
			return false, nil
		}

		return false, fail(codeRestart, errIdle)
	}

	state, err := engine.State()

	if err != nil {
		return false, task.interpret(codePromote, err)
	}

	if owed != "" || state.Good.Install != incoming.Install {
		return false, fail(codeRestart, errAltered)
	}

	if before.Digest != digest {
		return false, fail(codeRestart, errOutdated)
	}

	return true, nil
}

// sustain checks the application that kept running while its files changed. Its traffic was never taken away, so of the
// hooks only change hooks and validation run.
func (task *errand) sustain(engine *deploy.Engine, spec Spec, plan script) error {
	if err := task.await(spec); err != nil {
		return fail(codeStart, err)
	}

	if err := task.react(spec, plan); err != nil {
		return err
	}

	// An earlier operation may have left the application without its traffic.
	if task.item.settlement().Absence != (absence{}) {
		return task.welcome(engine, plan)
	}

	if plan.hooks.Validate != nil {
		if err := task.usher().run(task.hard, release.PhaseValidate, plan); err != nil {
			return task.reject(codeValidate, "the validation hook failed", err)
		}

		// Reading the files again may have ended the application.
		if err := task.await(spec); err != nil {
			return fail(codeStart, err)
		}
	}

	task.journey.record("ready", "The application kept running and is ready.")

	return nil
}

// alive reports whether the application still runs. When the provider does not answer, it counts as running, because a
// live operation must not stop it on a guess.
func (task *errand) alive() bool {
	observation, err := task.provider.Observe(task.hard, task.item.id)

	return err != nil || observation.running()
}
