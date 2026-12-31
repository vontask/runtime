package agent

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/vontask/runtime/internal/protocol"
)

const (
	// sweeping separates searches for expired data.
	sweeping = time.Hour

	// resweeping separates them while an instance is busy, since something else could hold it at every full hour.
	resweeping = time.Minute

	// stamp is the removal time that begins the name of a retention directory.
	stamp = "20060102T150405Z"
)

// sweep erases what has been kept for as long as the settings allow. Every erasure can be repeated, so an interruption
// only leaves work for the next search. It returns false when it had to leave out an instance that was busy.
func (agent *Agent) sweep(ctx context.Context) bool {
	agent.reclaim(ctx)

	if err := agent.curate(ctx); err != nil {
		agent.logger.Error("Removing unused images failed and will be retried.", "error", err)
	}

	if agent.settings.Retention > 0 {
		if err := agent.discard(ctx); err != nil {
			agent.logger.Error("Erasing retired instances failed and will be retried.", "error", err)
		}
	}

	if agent.settings.Exposure <= 0 {
		return true
	}

	complete := true

	for _, item := range agent.snapshot() {
		if ctx.Err() != nil {
			return false
		}

		if !item.attempt() {
			complete = false

			continue
		}

		if err := agent.expire(item); err != nil {
			agent.logger.Error("Erasing old rendered files failed and will be retried.",
				"instance", item.id, "error", err)
		}

		item.free()
	}

	return complete
}

// reclaim removes networks that this agent created for instances it has no record of, such as those of a machine whose
// instance files were deleted. Networks of other agents on the same engine carry another owner.
func (agent *Agent) reclaim(ctx context.Context) {
	for _, provider := range agent.providers {
		limited, exists := provider.(confined)

		if !exists || agent.id == "" {
			continue
		}

		orphans, err := limited.Orphans(ctx, agent.id)

		if err != nil {
			agent.logger.Error("Looking for unused networks failed and will be retried.", "error", err)

			continue
		}

		for _, id := range orphans {
			if err := agent.dismantle(ctx, limited, id); err != nil {
				agent.logger.Error("Removing an unused network failed and will be retried.",
					"instance", id, "error", err)
			}
		}
	}
}

func (agent *Agent) dismantle(ctx context.Context, provider confined, id string) error {
	if !identifier.MatchString(id) {
		return nil
	}

	item := agent.reserve(id)

	if item == nil {
		return nil
	}

	defer item.free()
	defer agent.forget(item)

	if _, err := os.Lstat(item.directory); !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	if err := provider.Reclaim(ctx, agent.id, id); err != nil {
		return err
	}

	agent.logger.Info("Removed the network of an instance that no longer exists.", "instance", id)

	return nil
}

// discard erases the retained files of instances that were removed long enough ago.
func (agent *Agent) discard(ctx context.Context) error {
	root, err := os.OpenRoot(agent.retention(""))

	if err != nil {
		return err
	}

	defer root.Close()

	entries, err := fs.ReadDir(root.FS(), ".")

	if err != nil {
		return err
	}

	limit := agent.clock.Now().Add(-agent.settings.Retention)

	var failures []error

	for _, entry := range entries {
		if ctx.Err() != nil {
			break
		}

		prefix, id, _ := strings.Cut(entry.Name(), "-")
		retired, err := time.Parse(stamp, prefix)

		// Anything else in the directory was put there by somebody else.
		if err != nil || !identifier.MatchString(id) || retired.After(limit) || agent.present(id) {
			continue
		}

		record := protocol.Record{Action: protocol.ActionErase, InstanceID: id}

		failures = append(failures, agent.witness(record, codeInternal, func() error {
			if err := agent.trip("retention:erase"); err != nil {
				return err
			}

			// The confined removal deletes a symbolic link itself and never what it points to.
			return root.RemoveAll(entry.Name())
		}))
	}

	return errors.Join(failures...)
}

// present reports whether this machine holds the instance again. Its retained files are then kept until it is removed
// once more, because they may be needed.
func (agent *Agent) present(id string) bool {
	if _, err := os.Lstat(filepath.Join(agent.settings.Directory, "instances", id)); !errors.Is(err, fs.ErrNotExist) {
		return true
	}

	agent.mutex.Lock()

	item := agent.instances[id]

	agent.mutex.Unlock()

	if item == nil {
		return false
	}

	item.mutex.Lock()

	defer item.mutex.Unlock()

	return item.observed.Exists
}

// expire erases rendered content of superseded releases. The caller must hold busy.
func (agent *Agent) expire(item *instance) error {
	item.mutex.Lock()

	steady := item.recovered && item.damage == "" && !item.settled.Interrupted

	item.mutex.Unlock()

	if _, err := os.Lstat(item.directory); err != nil || !steady {
		return nil
	}

	engine, err := agent.open(item)

	if err != nil {
		return err
	}

	defer engine.Close()

	stale, err := engine.Stale(agent.clock.Now().Add(-agent.settings.Exposure))

	if err != nil || len(stale) == 0 {
		return err
	}

	record := protocol.Record{Action: protocol.ActionExpire, InstanceID: item.id, Count: len(stale)}

	return agent.witness(record, codeInternal, func() error { return engine.Discard(stale) })
}
