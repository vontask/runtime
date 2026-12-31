package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/vontask/runtime/internal/release"
)

const (
	installsPath = "installs"

	installName = "install.json"

	// installLimit bounds how many files and empty folders one installation may have.
	installLimit = 200_000
)

// Installation is what one run of an install procedure produced. The application may change the live copies of its files
// afterwards, so they are neither inspected for drift nor owned like the files of a release.
type Installation struct {
	ID string `json:"id"`

	// Key identifies the procedure with its values. Two runs of one key may still produce different files.
	Key string `json:"key"`

	Files []Entry `json:"files"`

	// Folders lists directories that were left empty, which many applications expect to exist.
	Folders []string `json:"folders,omitempty"`

	Size int64 `json:"size"`
}

// Fingerprint identifies a rendered procedure by everything that can change what it produces.
func Fingerprint(procedure release.Procedure) (string, error) {
	procedure.Limits = release.Limits{}
	procedure.TimeoutSeconds = 0
	procedure.Repeatable = false

	content, err := json.Marshal(procedure)

	return release.HashContent(content), err
}

// Installed returns the finished installation of a key, preferring the one in use. It fails with ErrUnavailable when
// there is none.
func (engine *Engine) Installed(key string) (Installation, error) {
	state, err := engine.State()

	if err != nil {
		return Installation{}, err
	}

	names, err := engine.list(installsPath)

	if err != nil {
		return Installation{}, err
	}

	slices.Reverse(names)

	for _, name := range append([]string{state.Active.Install}, names...) {
		if name == "" {
			continue
		}

		found, err := engine.installation(name)

		if err != nil || found.Key != key {
			continue
		}

		// Nothing is read from the one in use, so its content need not be verified again.
		if name == state.Active.Install || engine.prove(found.ID, found.Files) == nil {
			return found, nil
		}
	}

	return Installation{}, fmt.Errorf("%w: installation %s", ErrUnavailable, key)
}

// Sealed reports whether an installation is finished and still what its procedure produced.
func (engine *Engine) Sealed(id string) bool {
	found, err := engine.installation(id)

	return err == nil && engine.prove(id, found.Files) == nil
}

// Stage creates an empty directory for a procedure to fill, and returns its identifier and absolute path. Anybody may
// write there, because the procedure's user is not known. The directories above are private.
func (engine *Engine) Stage() (string, string, error) {
	id, err := engine.name()

	if err != nil {
		return "", "", err
	}

	target := path.Join(installsPath, id, contentName)

	if err := engine.state.mkdir(target); err != nil {
		return "", "", fmt.Errorf("create installation: %w", err)
	}

	if err := engine.state.root.Chmod(target, 0o777); err != nil {
		return "", "", fmt.Errorf("create installation: %w", err)
	}

	return id, filepath.Join(engine.state.root.Name(), filepath.FromSlash(target)), nil
}

// Seal records what the procedure left in its directory. An installation counts only after that.
func (engine *Engine) Seal(ctx context.Context, id, key string) (Installation, error) {
	sealed := Installation{ID: id, Key: key, Files: []Entry{}}
	directory := path.Join(installsPath, id)

	if err := engine.collect(ctx, &sealed); err != nil {
		return Installation{}, fmt.Errorf("record installation: %w", err)
	}

	if err := engine.checkRoom(sealed.Size); err != nil {
		return Installation{}, err
	}

	digest, err := engine.state.encode(path.Join(directory, installName), sealed)

	if err != nil {
		return Installation{}, fmt.Errorf("record installation: %w", err)
	}

	_, err = engine.state.replace(path.Join(directory, readyName), strings.NewReader(digest), 0o600, "")

	return sealed, err
}

// Abandon deletes an installation that was not finished.
func (engine *Engine) Abandon(id string) error {
	return engine.state.erase(path.Join(installsPath, id))
}

func (engine *Engine) collect(ctx context.Context, sealed *Installation) error {
	base := path.Join(installsPath, sealed.ID, contentName)
	occupied := make(map[string]bool)

	err := fs.WalkDir(engine.state.root.FS(), base, func(name string, item fs.DirEntry, err error) error {
		if err == nil {
			err = ctx.Err()
		}

		if err != nil || name == base {
			return err
		}

		target := strings.TrimPrefix(name, base+"/")

		if !utf8.ValidString(target) {
			return fmt.Errorf("%w: a file name is not UTF-8", ErrInvalid)
		}

		if len(sealed.Files)+len(sealed.Folders) >= installLimit {
			return fmt.Errorf("%w: there are more than %d files", ErrInvalid, installLimit)
		}

		occupied[path.Dir(target)] = true

		if item.IsDir() {
			sealed.Folders = append(sealed.Folders, target)

			return nil
		}

		entry, err := engine.catalogue(name, target)

		sealed.Files = append(sealed.Files, entry)
		sealed.Size += entry.Size

		return err
	})

	sealed.Folders = slices.DeleteFunc(sealed.Folders, func(folder string) bool { return occupied[folder] })

	return err
}

func (engine *Engine) catalogue(name, target string) (Entry, error) {
	info, err := engine.state.root.Lstat(name)

	if err != nil {
		return Entry{}, err
	}

	current, err := engine.state.examine(name)

	if err != nil {
		return Entry{}, err
	}

	entry := Entry{Path: target, Digest: current.digest}

	switch current.kind {
	case regular:
		entry.Size = info.Size()
		entry.Executable = current.executable
	case link:
		entry.Link, err = engine.state.root.Readlink(name)
	default:
		err = fmt.Errorf("%w: %q is neither a file nor a link", ErrInvalid, target)
	}

	return entry, err
}

// installation reads the record of a finished installation. It does not verify file content.
func (engine *Engine) installation(id string) (Installation, error) {
	directory := path.Join(installsPath, id)
	ready, err := engine.state.root.ReadFile(path.Join(directory, readyName))

	if err != nil {
		return Installation{}, fmt.Errorf("%w: read marker of installation %s: %w", ErrDamaged, id, err)
	}

	content, err := engine.state.root.ReadFile(path.Join(directory, installName))

	if err != nil || release.HashContent(content) != string(ready) {
		return Installation{}, fmt.Errorf("%w: installation %s does not match its marker", ErrDamaged, id)
	}

	var found Installation

	if err := json.Unmarshal(content, &found); err != nil {
		return Installation{}, fmt.Errorf("%w: decode installation %s: %w", ErrDamaged, id, err)
	}

	return found, nil
}

// prove verifies the stored content of some of an installation's files.
func (engine *Engine) prove(id string, files []Entry) error {
	for _, entry := range files {
		current, err := engine.state.examine(path.Join(installsPath, id, contentName, entry.Path))

		if err != nil {
			return fmt.Errorf("%w: read installed %q: %w", ErrDamaged, entry.Path, err)
		}

		if !current.matches(entry) {
			return fmt.Errorf("%w: installed %q changed", ErrDamaged, entry.Path)
		}
	}

	return nil
}

// sources reads the installations that a promotion moves between. The files of a former one that cannot be read stay in
// place, because nothing says which of them the application has made its own.
func (engine *Engine) sources(incoming string, former []string) (Installation, []Installation, error) {
	var target Installation
	var earlier []Installation

	if incoming != "" {
		var err error

		if target, err = engine.installation(incoming); err != nil {
			return target, nil, err
		}
	}

	for _, id := range former {
		if id == "" {
			continue
		}

		if found, err := engine.installation(id); err == nil {
			earlier = append(earlier, found)
		}
	}

	return target, earlier, nil
}

// placed lists the installations whose files may be among the live ones.
func (state State) placed() []string {
	placed := append([]string{state.Active.Install}, state.Residue...)

	slices.Sort(placed)

	return slices.DeleteFunc(slices.Compact(placed), func(id string) bool { return id == "" })
}

// needs reports whether a release that is kept, or an unfinished promotion, uses the installation.
func (state State) needs(id string) bool {
	return id == state.Active.Install || id == state.Previous.Install || id == state.Good.Install ||
		slices.Contains(state.Residue, id)
}

// install plans which installed files are written and which are deleted. The files of the release take precedence. Files
// that do not differ between the installations stay as the application left them, unless force is set. Back is set when
// the target was in place before. Files that the application had changed then were never taken away.
func (change *transition) install(
	target Installation,
	former []Installation,
	retired []Entry,
	force bool,
	back bool,
) {
	released := make(map[string]bool, len(retired))
	earlier := make([]map[string]Entry, len(former))
	folders := make(map[string]bool)

	for _, entry := range retired {
		released[entry.Path] = true
	}

	for index, source := range former {
		earlier[index] = make(map[string]Entry, len(source.Files))

		for _, entry := range source.Files {
			earlier[index][entry.Path] = entry
			change.former[entry.Path] = append(change.former[entry.Path], entry.Digest)
			change.expected[entry.Path] = append(change.expected[entry.Path], entry.Digest)
		}

		for _, folder := range source.Folders {
			folders[folder] = true
		}
	}

	var placed []Entry

	for _, entry := range target.Files {
		if change.kept[entry.Path] || change.superseded(entry.Path) {
			continue
		}

		change.expected[entry.Path] = append(change.expected[entry.Path], entry.Digest)

		placed = append(placed, entry)

		if force || released[entry.Path] || !shared(entry, earlier) {
			change.installed = append(change.installed, entry)
			change.spared[entry.Path] = back && len(change.former[entry.Path]) == 0 && !released[entry.Path]
		}
	}

	for _, entry := range placed {
		change.kept[entry.Path] = true

		addParents(change.parents, entry.Path)
	}

	for _, files := range earlier {
		for name, entry := range files {
			if !change.kept[name] && !released[name] {
				change.withdrawn = append(change.withdrawn, entry)
			}
		}
	}

	slices.SortFunc(change.withdrawn, func(first, second Entry) int { return strings.Compare(first.Path, second.Path) })

	for _, folder := range target.Folders {
		if force || !folders[folder] {
			change.folders = append(change.folders, folder)
		}
	}

	change.source = target.ID
}

// shared reports whether every one of the installations has the same file.
func shared(entry Entry, installations []map[string]Entry) bool {
	for _, files := range installations {
		if found, exists := files[entry.Path]; !exists || found != entry {
			return false
		}
	}

	return len(installations) > 0
}

// withdraw deletes a file of an earlier installation that is still as it was installed. Any other is the application's.
func (engine *Engine) withdraw(change *transition, entry Entry) error {
	clear, err := engine.files.reachable(entry.Path)

	if err != nil || !clear {
		return err
	}

	current, err := engine.files.examine(entry.Path)

	if err != nil || current.kind == absent || current.digest != entry.Digest {
		return err
	}

	if err := engine.files.remove(entry.Path); err != nil {
		return err
	}

	change.promotion.Removed++

	return engine.tidy(path.Dir(entry.Path))
}

// furnish creates the empty folders of an installation where nothing is in the way.
func (engine *Engine) furnish(change *transition) error {
	for _, folder := range change.folders {
		clear, err := engine.files.reachable(folder)

		if err == nil && clear {
			err = engine.files.mkdir(folder)
		}

		if err != nil && !errors.Is(err, ErrObstructed) {
			return fmt.Errorf("create folder %q: %w", folder, err)
		}
	}

	return nil
}

// dispose deletes installations that no kept release needs. The newest one may belong to a release that is prepared.
func (engine *Engine) dispose(state State) error {
	names, err := engine.list(installsPath)

	if err != nil || len(names) == 0 {
		return err
	}

	for _, name := range names[:len(names)-1] {
		if state.needs(name) {
			continue
		}

		if err := engine.state.erase(path.Join(installsPath, name)); err != nil {
			return fmt.Errorf("prune installation: %w", err)
		}
	}

	return nil
}

// checkRoom refuses an installation whose live copy would not fit on the disk.
func (engine *Engine) checkRoom(size int64) error {
	inquire := engine.settings.Free

	if inquire == nil {
		inquire = freeSpace
	}

	free, err := inquire(engine.settings.Directory)

	if err != nil {
		return nil //nolint:nilerr // A filesystem that cannot say how much is free must not prevent every deployment.
	}

	if size+spare > free {
		return fmt.Errorf("%w: the installation needs %d bytes and %d are free", ErrSpace, size+spare, free)
	}

	return nil
}

// link creates a symbolic link beside its destination and renames it into place. The link is never followed here.
func (store *volume) link(target, destination string) error {
	staged := stagedName(target)

	if err := store.remove(staged); err != nil {
		return err
	}

	if err := store.announce("link", target); err != nil {
		return err
	}

	if err := store.root.Symlink(destination, staged); err != nil {
		return err
	}

	err := store.announce("rename", target)

	if err == nil && store.owner != nil && store.owner.user >= 0 {
		err = store.root.Lchown(staged, store.owner.user, store.owner.group)
	}

	if err == nil {
		err = store.root.Rename(staged, target)
	}

	if err != nil {
		return errors.Join(err, store.remove(staged))
	}

	return store.flush(path.Dir(target))
}
