package deploy

import (
	"errors"
	"fmt"
	"path"
)

// attempts bounds how often a reading or a restoration starts again because the file changed under it.
const attempts = 4

// Restoration is one live file that was put back.
type Restoration struct {
	Path string

	// Backup is where the replaced content is kept, relative to the state directory. It is empty when there was none,
	// or when only the mode differed.
	Backup string

	// Previous is the digest of what was replaced, and empty when the file was missing.
	Previous string
}

// Restore puts files back as the active release has them. Only files that differ are backed up and replaced. The backup
// is compared with the live file again immediately before the replacement, so that newer content is backed up as well.
// Every file is replaced as a whole. After an interruption, Recover removes what is left and Restore can be repeated.
//
// A file that cannot be restored does not stop the others, so there may be both restorations and an error.
func (engine *Engine) Restore(paths []string) ([]Restoration, error) {
	pending, err := engine.Pending()

	if err != nil {
		return nil, err
	}

	if pending {
		return nil, fmt.Errorf("%w: a promotion is unfinished", ErrUnavailable)
	}

	tree, err := engine.Active()

	if err != nil {
		return nil, err
	}

	owned := make(map[string]Entry, len(tree.Files))

	for _, entry := range tree.Files {
		owned[entry.Path] = entry
	}

	for _, name := range paths {
		if _, exists := owned[name]; !exists {
			return nil, fmt.Errorf("%w: %q is not part of the active release", ErrInvalid, name)
		}
	}

	id, err := engine.name()

	if err != nil {
		return nil, err
	}

	change := newTransition(id, tree, nil, nil)

	var restorations []Restoration
	var failures []error

	secured := false

	for _, name := range paths {
		restoration, changed, err := engine.reset(change, owned[name])

		if err != nil {
			failures = append(failures, fmt.Errorf("restore %q: %w", name, err))
		}

		if changed {
			restorations = append(restorations, restoration)
			secured = secured || restoration.Backup != ""
		}
	}

	if secured {
		failures = append(failures, engine.retain())
	}

	return restorations, errors.Join(failures...)
}

// retain applies the limits for backups.
func (engine *Engine) retain() error {
	state, err := engine.State()

	if err != nil {
		return err
	}

	return engine.trim(state)
}

// reset reports whether it replaced the file.
func (engine *Engine) reset(change *transition, entry Entry) (Restoration, bool, error) {
	target := entry.Path

	for range attempts {
		current, err := engine.approachable(target)

		if errors.Is(err, ErrChanged) {
			continue
		}

		if err != nil || current.matches(entry) {
			return Restoration{}, false, err
		}

		backup, err := engine.secure(change, target, current)

		if errors.Is(err, ErrChanged) {
			continue
		}

		if err != nil {
			return Restoration{}, false, err
		}

		err = engine.substitute(path.Join(treesPath, change.tree, contentName), entry, current, backup.digest)

		if errors.Is(err, ErrChanged) {
			continue
		}

		if err != nil {
			return Restoration{}, false, err
		}

		return Restoration{Path: target, Backup: backup.path, Previous: current.digest}, true, nil
	}

	return Restoration{}, false, ErrChanged
}

// substitute replaces the file only if it is still what was found and backed up.
func (engine *Engine) substitute(origin string, entry Entry, former finding, saved string) error {
	target := entry.Path

	if former.digest != saved {
		return ErrChanged
	}

	if err := engine.files.mkdir(path.Dir(target)); err != nil {
		return err
	}

	source, _, err := engine.state.open(path.Join(origin, target))

	if err != nil {
		return fmt.Errorf("%w: %w", ErrDamaged, err)
	}

	defer source.Close()

	_, err = engine.files.exchange(
		target,
		source,
		engine.files.permit(entry.Executable),
		entry.Digest,
		func() error { return engine.confirm(target, former) },
	)

	return err
}

func (engine *Engine) confirm(target string, former finding) error {
	current, err := engine.approachable(target)

	if err != nil {
		return err
	}

	if current != former {
		return ErrChanged
	}

	return nil
}

// approachable examines a path that may be replaced: a file, a link itself, or nothing, in real folders only.
func (engine *Engine) approachable(target string) (finding, error) {
	clear, err := engine.files.reachable(target)

	if err != nil {
		return finding{}, err
	}

	if !clear {
		return finding{}, fmt.Errorf("%w: a parent is not a directory", ErrObstructed)
	}

	current, err := engine.files.examine(target)

	if err == nil && current.kind == other {
		err = fmt.Errorf("%w: something other than a file is in the way", ErrObstructed)
	}

	return current, err
}

// clean removes files that an interrupted restoration left beside their destinations. They may contain secrets.
func (engine *Engine) clean() error {
	state, err := engine.State()

	if err != nil {
		return nil //nolint:nilerr // Whoever needs the state reports its damage. Nothing can be restored without it.
	}

	for _, entry := range state.Files {
		clear, err := engine.files.reachable(entry.Path)

		if err != nil {
			return err
		}

		if !clear {
			continue
		}

		if err := engine.files.remove(stagedName(entry.Path)); err != nil {
			return err
		}
	}

	return nil
}
