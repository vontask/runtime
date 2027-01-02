package agent

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

// movedMeta is stored beside the data a relocation left on its former machine.
type movedMeta struct {
	InstanceID string `json:"instanceId"`

	Placement int64 `json:"placement"`

	Files bool `json:"files"`

	Volumes []protocol.Storage `json:"volumes"`

	FilesBytes *int64 `json:"filesBytes,omitempty"`

	MeasuredAt time.Time `json:"measuredAt"`
}

func (agent *Agent) movedRoot(id string, placement int64) string {
	return filepath.Join(agent.settings.Directory, "moved", id, strconv.FormatInt(placement, 10))
}

// retainMoved sets aside the files and volumes of a fenced placement so that a move back cannot collide with them.
// The caller holds the instance.
func (agent *Agent) retainMoved(ctx context.Context, item *instance, settled settlement) error {
	if settled.Fenced <= 0 || settled.Placement <= 0 {
		return nil
	}

	// The data belongs to the placement that ended, which is the last generation this agent accepted. Fenced is the
	// newer generation that belongs to another agent.
	ended := settled.Placement
	root := agent.movedRoot(item.id, ended)

	_, described := os.Stat(filepath.Join(root, "meta.json"))
	_, live := os.Stat(item.directory)

	if described == nil && errors.Is(live, fs.ErrNotExist) {
		agent.ports.release(item.id)
		agent.forget(item)

		return nil
	}

	record := protocol.Record{Action: protocol.ActionRetain, InstanceID: item.id}

	return agent.witness(record, codeInternal, func() error {
		if err := agent.trip("moved:retain"); err != nil {
			return err
		}

		if err := os.MkdirAll(root, 0o700); err != nil {
			return err
		}

		instanceDir := filepath.Join(root, "instance")
		volumesDir := filepath.Join(root, "volumes")
		source := agent.storage(item.id)

		if _, err := os.Stat(source); err == nil {
			if err := os.RemoveAll(volumesDir); err != nil {
				return err
			}

			if err := os.Rename(source, volumesDir); err != nil {
				return fmt.Errorf("retain volumes: %w", err)
			}
		}

		meta := movedMeta{InstanceID: item.id, Placement: ended, MeasuredAt: agent.clock.Now().UTC()}
		instanceFiles := filepath.Join(item.directory, "files")

		if info, err := os.Stat(instanceFiles); err == nil && info.IsDir() {
			meta.Files = true
			bytes, err := measureTree(instanceFiles)

			if err == nil {
				meta.FilesBytes = &bytes
			}
		}

		if entries, err := os.ReadDir(volumesDir); err == nil {
			meta.Volumes = make([]protocol.Storage, 0, len(entries))

			for _, entry := range entries {
				if !entry.IsDir() || !release.ValidVolume(entry.Name()) {
					continue
				}

				volume := protocol.Storage{Name: entry.Name()}

				if bytes, err := measureTree(filepath.Join(volumesDir, entry.Name())); err == nil {
					volume.Bytes = &bytes
				}

				meta.Volumes = append(meta.Volumes, volume)
			}
		}

		if err := writeRecord(filepath.Join(root, "meta.json"), meta); err != nil {
			return fmt.Errorf("store moved data: %w", err)
		}

		// The instance directory goes last. As long as it is here, a restarted agent finds the instance and continues.
		if _, err := os.Stat(item.directory); err == nil {
			if err := os.RemoveAll(instanceDir); err != nil {
				return err
			}

			if err := os.Rename(item.directory, instanceDir); err != nil {
				return fmt.Errorf("retain instance data: %w", err)
			}
		}

		agent.ports.release(item.id)
		agent.forget(item)

		return nil
	})
}

func measureTree(root string) (int64, error) {
	var total int64

	err := filepath.WalkDir(root, func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}

		if entry.Type().IsRegular() {
			info, err := entry.Info()

			if err != nil {
				return err
			}

			total += info.Size()
		}

		return nil
	})

	return total, err
}

// movedLeftovers lists the data that relocations left on this machine.
func (agent *Agent) movedLeftovers() ([]protocol.Moved, error) {
	root := filepath.Join(agent.settings.Directory, "moved")
	instances, err := os.ReadDir(root)

	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, err
	}

	var listed []protocol.Moved

	for _, instance := range instances {
		if !instance.IsDir() || !identifier.MatchString(instance.Name()) {
			continue
		}

		placements, err := os.ReadDir(filepath.Join(root, instance.Name()))

		if err != nil {
			continue
		}

		for _, entry := range placements {
			if !entry.IsDir() {
				continue
			}

			placement, err := strconv.ParseInt(entry.Name(), 10, 64)

			if err != nil || placement <= 0 {
				continue
			}

			var meta movedMeta

			if err := readRecord(filepath.Join(root, instance.Name(), entry.Name(), "meta.json"), &meta); err != nil {
				continue
			}

			meta.InstanceID, meta.Placement = instance.Name(), placement
			listed = append(listed, protocol.Moved{
				InstanceID: meta.InstanceID, Placement: meta.Placement, Files: meta.Files, Volumes: meta.Volumes,
				FilesBytes: meta.FilesBytes,
			})
		}
	}

	return listed, nil
}

// eraseMoved deletes the moved data of one former placement on this agent.
func (task *errand) eraseMoved() error {
	request := task.operation.Erase

	if request == nil || request.Placement <= 0 {
		return fail(codeInvalid, errors.New("the operation does not name moved data"))
	}

	_, err := os.Stat(task.item.directory)
	present := err == nil
	settled := task.item.settlement()

	// An agent that was away during the switch has not set the data aside yet. Reporting success now would leave it
	// behind for good, so the deletion waits until the next report has fenced the old placement.
	if present && settled.Placement > 0 && settled.Placement <= request.Placement {
		return fail(codeUnsettled, errors.New("the instance has not finished moving from its former machine yet"))
	}

	if err := task.begin(); err != nil {
		return err
	}

	root := task.agent.movedRoot(task.item.id, request.Placement)
	record := protocol.Record{Action: protocol.ActionMovedErase, InstanceID: task.item.id}

	err = task.agent.witness(record, codeInternal, func() error {
		if err := task.agent.trip("moved:erase"); err != nil {
			return err
		}

		if err := os.RemoveAll(root); err != nil {
			return err
		}

		// Remove the instance directory once its last placement is gone.
		parent := filepath.Dir(root)

		if entries, err := os.ReadDir(parent); err == nil && len(entries) == 0 {
			_ = os.Remove(parent)
		}

		return nil
	})

	if err != nil {
		return fail(codeInternal, err)
	}

	// The instance may have moved back here, and then this agent still runs it.
	if !present {
		task.agent.forget(task.item)
	}

	return nil
}
