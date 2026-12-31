// Package deploy replaces the managed files of one instance so that an interruption leaves either the previous release
// or a promotion that can be finished.
package deploy

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	// FilesDirectory is the only part of an instance an application may see.
	FilesDirectory = "files"

	// StateDirectory holds trees, backups, and the journal.
	StateDirectory = "state"
)

const (
	treesPath = "trees"

	backupsPath = "backups"

	statePath = "state.json"

	journalPath = "journal.json"
)

var (
	// ErrInvalid reports a release that can never be deployed as given.
	ErrInvalid = errors.New("invalid release")

	// ErrMismatch reports downloaded content that differs from its digest.
	ErrMismatch = errors.New("content does not match its digest")

	// ErrDamaged reports recorded evidence that no longer verifies.
	ErrDamaged = errors.New("instance damaged")

	// ErrObstructed reports unmanaged content that would have to be destroyed or followed to continue.
	ErrObstructed = errors.New("path obstructed")

	// ErrUnavailable reports that the requested release was never promoted or confirmed.
	ErrUnavailable = errors.New("no such local release")

	// ErrNoSource reports a file whose template or secrets were not recorded, so a change to it cannot be described.
	ErrNoSource = errors.New("no source recorded")

	// ErrChanged reports a live file that kept changing while it was being read or replaced.
	ErrChanged = errors.New("file changed meanwhile")

	// ErrSpace reports a release that would not fit on the disk.
	ErrSpace = errors.New("not enough disk space")
)

// Substitute replaces variable references. It must fail when content names an undefined variable.
type Substitute func(content []byte, values map[string]string) ([]byte, error)

// Settings configures an Engine. Zero limits use the defaults.
type Settings struct {
	// Directory is the instance directory that contains files and state.
	Directory string

	// Files is the absolute path of the live files when a provider supplies that directory. It must exist, and
	// everything written there gets its owner. Empty means a directory below Directory that the engine creates.
	Files string

	Objects *Cache

	Substitute Substitute

	Now func() time.Time

	// Trees is how many release trees to keep, including the protected ones.
	Trees int

	// Backups is how many promotions keep their displaced files.
	Backups int

	// Age protects recent backups from the count limit.
	Age time.Duration

	// Space limits the total size of backups in bytes and overrides the other two limits. Backups that a rollback
	// needs, and the newest one, are always kept.
	Space int64

	Hook Hook

	// Free returns the bytes available below a directory. It asks the operating system by default.
	Free func(directory string) (int64, error)

	// volatile skips flushes so that tests can interrupt thousands of promotions in reasonable time.
	volatile bool
}

// Engine manages one instance directory. Only one Engine may be open for a directory, and it is not safe for
// concurrent use.
type Engine struct {
	files    *volume
	state    *volume
	settings Settings
}

// Pointer names a tree and the release it was promoted for. One tree may serve several identical releases.
type Pointer struct {
	Tree string `json:"tree"`

	Release string `json:"release"`

	// Install is the installation whose files belong to the release, or empty when it has none.
	Install string `json:"install,omitempty"`
}

// Equals reports whether both name the same files. The releases may differ.
func (pointer Pointer) Equals(other Pointer) bool {
	return pointer.Tree == other.Tree && pointer.Install == other.Install
}

// Entry is one rendered file.
type Entry struct {
	Path string `json:"path"`

	Digest string `json:"digest"`

	Size int64 `json:"size"`

	Executable bool `json:"executable,omitempty"`

	// Rendered is true when variables were substituted into the file, so it may contain secrets.
	Rendered bool `json:"rendered,omitempty"`

	// Link is the destination of a symbolic link, which only an installation may contain. Digest then covers it.
	Link string `json:"link,omitempty"`
}

// Adoption records an unmanaged file that an unconfirmed release took over, so a rollback can return it.
type Adoption struct {
	Path string `json:"path"`

	Promotion string `json:"promotion"`

	Digest string `json:"digest"`

	Executable bool `json:"executable,omitempty"`
}

// State is the record of completed promotions. Files is the complete set of paths Runtime owns.
type State struct {
	Active Pointer `json:"active"`

	Previous Pointer `json:"previous"`

	Good Pointer `json:"good"`

	Files []Entry `json:"files"`

	Adopted []Adoption `json:"adopted,omitempty"`

	// Rendered lists every path a template was ever written to. Backups of those paths may outlast the release.
	Rendered []string `json:"rendered,omitempty"`

	// Residue names installations that an unfinished promotion may have placed in part.
	Residue []string `json:"residue,omitempty"`

	// Marked is true once a promotion has left Runtime's own directory among the live files.
	Marked bool `json:"marked,omitempty"`
}

// Open prepares the directory layout. The caller must close the engine.
func Open(settings Settings) (*Engine, error) {
	if settings.Now == nil {
		settings.Now = time.Now
	}

	settings.Trees = cmp.Or(settings.Trees, 3)
	settings.Backups = cmp.Or(settings.Backups, 10)
	settings.Age = cmp.Or(settings.Age, 24*time.Hour)
	settings.Space = cmp.Or(settings.Space, 256<<20)

	// The private parent is what keeps other host users away from the live files.
	if err := os.MkdirAll(settings.Directory, 0o700); err != nil {
		return nil, fmt.Errorf("create instance directory: %w", err)
	}

	// An application may run as any user inside its container, so everything beneath the private parent is writable.
	var files *volume
	var err error

	if settings.Files != "" {
		files, err = openTenancy(settings)
	} else {
		files, err = openVolume(settings, FilesDirectory, 0o777)
	}

	if err != nil {
		return nil, err
	}

	state, err := openVolume(settings, StateDirectory, 0o700)

	if err != nil {
		_ = files.root.Close()

		return nil, err
	}

	engine := &Engine{files: files, state: state, settings: settings}

	for _, directory := range []string{treesPath, backupsPath, installsPath} {
		if err := state.mkdir(directory); err != nil {
			_ = engine.Close()

			return nil, fmt.Errorf("create state directory: %w", err)
		}
	}

	return engine, nil
}

func openVolume(settings Settings, name string, mode fs.FileMode) (*volume, error) {
	directory := filepath.Join(settings.Directory, name)

	if err := os.Mkdir(directory, mode); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, fmt.Errorf("create %s directory: %w", name, err)
	}

	info, err := os.Lstat(directory)

	if err != nil {
		return nil, fmt.Errorf("inspect %s directory: %w", name, err)
	}

	if !info.IsDir() {
		return nil, fmt.Errorf("%w: %s is not a directory", ErrObstructed, name)
	}

	if err := os.Chmod(directory, mode); err != nil {
		return nil, fmt.Errorf("protect %s directory: %w", name, err)
	}

	root, err := os.OpenRoot(directory)

	if err != nil {
		return nil, fmt.Errorf("open %s directory: %w", name, err)
	}

	return &volume{root: root, name: name, hook: settings.Hook, mode: mode, volatile: settings.volatile}, nil
}

// Close releases the directory handles.
func (engine *Engine) Close() error {
	return errors.Join(engine.files.root.Close(), engine.state.root.Close())
}

// State returns the last completed promotion, which is empty for a new instance.
func (engine *Engine) State() (State, error) {
	var state State

	if err := engine.state.decode(statePath, &state); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return State{}, err
	}

	return state, nil
}

// Active returns the tree whose promotion completed last.
func (engine *Engine) Active() (Tree, error) {
	state, err := engine.State()

	if err != nil {
		return Tree{}, err
	}

	if state.Active.Tree == "" {
		return Tree{}, fmt.Errorf("%w: nothing has been promoted", ErrUnavailable)
	}

	return engine.read(state.Active.Tree)
}

// Find returns a tree by its ID, which may have been pruned since.
func (engine *Engine) Find(id string) (Tree, error) {
	if _, err := engine.state.root.Lstat(path.Join(treesPath, id)); errors.Is(err, fs.ErrNotExist) {
		return Tree{}, fmt.Errorf("%w: tree %s", ErrUnavailable, id)
	}

	return engine.read(id)
}

// Confirm marks the active release as last known good. Files it took over can no longer be returned by a rollback.
func (engine *Engine) Confirm() error {
	state, err := engine.State()

	if err != nil {
		return err
	}

	if state.Active.Tree == "" {
		return fmt.Errorf("%w: nothing has been promoted", ErrUnavailable)
	}

	if state.Good == state.Active && len(state.Adopted) == 0 {
		return nil
	}

	state.Good = state.Active
	state.Adopted = nil

	if _, err := engine.state.encode(statePath, state); err != nil {
		return fmt.Errorf("confirm release: %w", err)
	}

	return nil
}

// Inspect lists managed paths whose live content or mode differs from the active release.
func (engine *Engine) Inspect() ([]string, error) {
	state, err := engine.State()

	if err != nil {
		return nil, err
	}

	var drifted []string

	for _, entry := range state.Files {
		clear, err := engine.files.reachable(entry.Path)

		if err != nil {
			return nil, err
		}

		if clear {
			current, err := engine.files.examine(entry.Path)

			if err != nil {
				return nil, err
			}

			clear = current.matches(entry)
		}

		if !clear {
			drifted = append(drifted, entry.Path)
		}
	}

	return drifted, nil
}

// Prune removes the oldest trees and backups beyond the configured limits. It never removes the active, previous, or
// last known good tree, or a backup a rollback would need.
func (engine *Engine) Prune() error {
	state, err := engine.State()

	if err != nil {
		return err
	}

	trees, err := engine.list(treesPath)

	if err != nil {
		return err
	}

	kept := map[string]bool{state.Active.Tree: true, state.Previous.Tree: true, state.Good.Tree: true}

	delete(kept, "")

	for _, name := range slices.Backward(trees) {
		if kept[name] {
			continue
		}

		if len(kept) < engine.settings.Trees {
			kept[name] = true

			continue
		}

		if err := engine.state.erase(path.Join(treesPath, name)); err != nil {
			return fmt.Errorf("prune tree: %w", err)
		}
	}

	if err := engine.dispose(state); err != nil {
		return err
	}

	return engine.trim(state)
}

func (engine *Engine) trim(state State) error {
	names, err := engine.list(backupsPath)

	if err != nil {
		return err
	}

	needed := make(map[string]bool, len(state.Adopted))

	for _, adoption := range state.Adopted {
		needed[adoption.Promotion] = true
	}

	oldest := engine.settings.Now().Add(-engine.settings.Age)
	newest := len(names) - 1

	var total int64

	for index, name := range slices.Backward(names) {
		size, err := engine.measure(path.Join(backupsPath, name))

		if err != nil {
			return err
		}

		recent := newest-index < engine.settings.Backups || created(name).After(oldest)

		if index == newest || needed[name] || (recent && total+size <= engine.settings.Space) {
			total += size

			continue
		}

		if err := engine.state.erase(path.Join(backupsPath, name)); err != nil {
			return fmt.Errorf("prune backup: %w", err)
		}
	}

	return nil
}

func (engine *Engine) measure(directory string) (int64, error) {
	var total int64

	err := fs.WalkDir(engine.state.root.FS(), directory, func(_ string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return err
		}

		info, err := entry.Info()

		if err != nil {
			return err
		}

		total += info.Size()

		return nil
	})

	return total, err
}

// list returns directory names in creation order, which their time-based prefix encodes.
func (engine *Engine) list(directory string) ([]string, error) {
	entries, err := fs.ReadDir(engine.state.root.FS(), directory)

	if err != nil {
		return nil, fmt.Errorf("list %s: %w", directory, err)
	}

	names := make([]string, 0, len(entries))

	for _, entry := range entries {
		if entry.IsDir() {
			names = append(names, entry.Name())
		}
	}

	slices.Sort(names)

	return names, nil
}

// created reads the time encoded in a tree or promotion name. An unknown name counts as old.
func created(name string) time.Time {
	prefix, _, _ := strings.Cut(name, "-")
	instant, err := strconv.ParseInt(prefix, 10, 64)

	if err != nil {
		return time.Time{}
	}

	return time.Unix(0, instant)
}
