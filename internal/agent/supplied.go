package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/vontask/runtime/internal/deploy"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

// screen refuses a release that the provider could never run, before anything is downloaded, created, or stopped.
func (task *errand) screen() error {
	if task.operation.Kind != protocol.KindDeploy || task.operation.Release == nil {
		return nil
	}

	if err := task.provider.Check(task.operation.Release.Manifest); err != nil {
		return task.interpret(codeInvalid, err)
	}

	return task.qualify(task.operation.Release.Manifest.Workload)
}

// qualify refuses limits, volumes, and crash policies that would have no effect here. A provider that only maintains
// files leaves all of them to whatever runs the application.
func (task *errand) qualify(workload release.Workload) error {
	offered := task.provider.Capabilities()

	// Whatever runs the application would otherwise start it without its files.
	if (workload.Install != nil || workload.Upgrade != nil) &&
		!hasCapability(task.provider, protocol.CapabilityProcedures) {
		return fail(codeUnsupported, fmt.Errorf("%w: what the instance runs with runs no procedures", ErrUnsupported))
	}

	if len(workload.Settings) > 0 && !hasCapability(task.provider, protocol.CapabilitySettings) {
		return fail(codeUnsupported, fmt.Errorf("%w: what the instance runs with changes no settings", ErrUnsupported))
	}

	if !task.controlled() {
		return nil
	}

	if enforcer, able := task.provider.(Enforcer); able {
		limits, err := enforcer.Enforce(task.soft)

		if err != nil {
			return task.interpret(codeProvider, err)
		}

		offered = append(offered, limits...)
	}

	for _, need := range protocol.ListNeeds(workload) {
		if !slices.Contains(offered, need) {
			return fail(codeUnsupported, fmt.Errorf("%w: this machine does not offer %s", ErrUnsupported, need))
		}
	}

	return nil
}

// provision makes a supplying provider create the instance, because the release cannot be prepared without its files'
// location and its ports. Like the networks of Docker instances, this happens before the operation is announced: it
// affects no running application, and a later attempt finds the same object.
func (task *errand) provision() error {
	supplier, able := task.provider.(Supplier)
	source := task.operation.Release

	if !able || task.operation.Kind != protocol.KindDeploy || source == nil || source.Digest == "" ||
		task.deed.Failure != nil {
		return nil
	}

	task.journey.record("provision", "Waiting until the instance has been created.")

	ports, err := supplier.Provision(task.soft, task.item.id, task.operation.Name, source.Manifest)

	if err != nil {
		return task.interpret(codeProvider, err)
	}

	task.ports = ports
	task.item.update(func() {
		task.item.supplier = supplier
		task.item.vacated = false
	})

	return nil
}

// house returns the directory of the live files when the provider supplies it, and nothing when the agent does.
func (agent *Agent) house(item *instance) (string, error) {
	item.mutex.Lock()

	supplier := item.supplier
	vacated := item.vacated

	if supplier == nil {
		supplier, _ = agent.providers[item.settled.Provider].(Supplier)
	}

	item.mutex.Unlock()

	if supplier == nil || vacated {
		return "", nil
	}

	// The answer usually comes from a local record. The limit is for a provider that has to be asked.
	scope, cancel := context.WithTimeout(context.Background(), observing)

	defer cancel()

	return supplier.Locate(scope, item.id)
}

// unhand ends the hold of an instance whose files are consistent. One that is damaged, half replaced, or already empty
// for its removal stays held, so that nobody starts it. When the hold cannot be ended, recovery tries again.
func (agent *Agent) unhand(ctx context.Context, item *instance, provider Provider) {
	holder, able := provider.(Holder)

	item.mutex.Lock()

	sound := item.recovered && item.damage == "" && !item.vacated

	item.mutex.Unlock()

	if !able || !sound || ctx.Err() != nil {
		return
	}

	if err := holder.Release(ctx, item.id); err != nil {
		agent.logger.Error("Releasing an instance failed and will be retried.", "instance", item.id, "error", err)

		item.update(func() { item.recovered = false })
	}
}

// salvage moves the files out of a directory that the provider is about to delete, without anything that may hold a
// secret. An instance whose provider has already deleted it has nothing left to move.
func (task *errand) salvage() error {
	supplier, able := task.provider.(Supplier)

	if !able {
		return nil
	}

	source, err := supplier.Locate(task.hard, task.item.id)

	if errors.Is(err, ErrAbsent) {
		task.item.update(func() { task.item.vacated = true })

		return nil
	}

	if err != nil {
		return task.interpret(codeProvider, err)
	}

	if err := quiesce(task.hard, task.provider, task.item.id); err != nil {
		return task.interpret(codeProvider, err)
	}

	task.item.update(func() { task.item.supplier = supplier })

	if err := task.agent.purge(task.item); err != nil {
		return task.interpret(codeInternal, err)
	}

	target := filepath.Join(task.item.directory, deploy.FilesDirectory)

	if err := os.MkdirAll(target, 0o700); err != nil {
		return task.interpret(codeInternal, err)
	}

	if err := deploy.Evacuate(source, target); err != nil {
		return task.interpret(codeInternal, err)
	}

	task.item.update(func() { task.item.vacated = true })

	return nil
}
