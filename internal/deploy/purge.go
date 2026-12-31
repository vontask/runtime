package deploy

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"
)

// variant matches what preserve may add to the name of a backup.
var variant = regexp.MustCompile(`^(\.[0-9a-f]{12})?(\.link)?$`)

// Purge erases everything that substituted values were written to, so that an instance's other files can be retained
// without its secrets. The application must be gone. Purge may be repeated, but nothing else works afterwards.
func (engine *Engine) Purge() error {
	rendered, kept, err := engine.exposed()

	if err != nil {
		return err
	}

	for target := range rendered {
		if err := engine.expunge(target); err != nil {
			return fmt.Errorf("erase %q: %w", target, err)
		}
	}

	// Such a backup is usually an edited copy that still holds the secret.
	if err := engine.scan(rendered, kept, engine.state.remove); err != nil {
		return fmt.Errorf("erase backups: %w", err)
	}

	if err := engine.state.erase(treesPath); err != nil {
		return fmt.Errorf("erase trees: %w", err)
	}

	if err := engine.state.erase(installsPath); err != nil {
		return fmt.Errorf("erase installations: %w", err)
	}

	if err := engine.unmark(); err != nil {
		return fmt.Errorf("erase marker: %w", err)
	}

	// The records go last, because they are what lets an interrupted purge find the files again.
	for _, target := range []string{journalPath, statePath} {
		if err := engine.state.remove(target); err != nil {
			return fmt.Errorf("erase records: %w", err)
		}
	}

	return engine.state.flush(".")
}

// exposed returns every path a template was ever written to, and the backups known to hold somebody else's file.
func (engine *Engine) exposed() (map[string]bool, map[string]bool, error) {
	state, failure := engine.State()
	journal, _, err := engine.journal()
	failure = errors.Join(failure, err)
	names, err := engine.list(treesPath)

	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}

	if err != nil {
		return nil, nil, err
	}

	files := slices.Concat(journal.Files, state.Files)
	readable := false

	for _, name := range names {
		// An unfinished tree has no manifest and was never promoted.
		if tree, err := engine.read(name); err == nil {
			files = append(files, tree.Files...)
			readable = true
		}
	}

	if failure != nil && !readable {
		return nil, nil, failure
	}

	rendered := make(map[string]bool)

	for _, target := range slices.Concat(state.Rendered, journal.Before.Rendered, renderedPaths(files)) {
		rendered[target] = true
	}

	if failure != nil {
		// Without intact records, any backup may be a copy of a rendered file.
		return rendered, nil, engine.state.erase(backupsPath)
	}

	kept := make(map[string]bool)

	for _, adoption := range slices.Concat(state.Adopted, journal.Adopted, journal.Before.Adopted) {
		kept[path.Join(backupsPath, adoption.Promotion, adoption.Path)] = true
	}

	return rendered, kept, nil
}

func (engine *Engine) expunge(target string) error {
	clear, err := engine.files.reachable(target)

	if err != nil || !clear {
		return err
	}

	if err := engine.files.remove(stagedName(target)); err != nil {
		return err
	}

	info, err := engine.files.root.Lstat(target)

	// A directory here was made by the application.
	if errors.Is(err, fs.ErrNotExist) || (err == nil && info.IsDir()) {
		return nil
	}

	if err != nil {
		return err
	}

	return engine.files.remove(target)
}

// scan visits every backup of a rendered file.
func (engine *Engine) scan(rendered, kept map[string]bool, visit func(name string) error) error {
	return fs.WalkDir(engine.state.root.FS(), backupsPath, func(name string, entry fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}

		if err != nil {
			return err
		}

		if entry.IsDir() || kept[name] {
			return nil
		}

		base := path.Base(name)
		staged := strings.HasPrefix(base, ".runtime-") && strings.HasSuffix(base, ".tmp")

		// The first two components are the backup directory and the promotion.
		if staged || holdsRendered(strings.SplitN(name, "/", 3)[2], rendered) {
			return visit(name)
		}

		return nil
	})
}

func holdsRendered(name string, rendered map[string]bool) bool {
	if rendered[name] {
		return true
	}

	for index := len(name) - 1; index > 0 && name[index] != '/'; index-- {
		if name[index] == '.' && rendered[name[:index]] && variant.MatchString(name[index:]) {
			return true
		}
	}

	return false
}

func renderedPaths(files []Entry) []string {
	var paths []string

	for _, entry := range files {
		if entry.Rendered {
			paths = append(paths, entry.Path)
		}
	}

	return paths
}

// mergePaths returns both lists as one sorted set.
func mergePaths(first, second []string) []string {
	merged := slices.Concat(first, second)

	slices.Sort(merged)

	return slices.Compact(merged)
}
