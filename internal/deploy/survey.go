package deploy

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"time"
)

// markerName is the directory that shows that live files belong to an instance of Runtime. No release and no person can
// name a path in it.
const markerName = ".runtime"

// Signature describes a file as it was read. Its digest holds as long as the rest stays the same.
type Signature struct {
	Size int64 `json:"size"`

	Modified time.Time `json:"modified"`

	Executable bool `json:"executable,omitempty"`

	Digest string `json:"digest"`
}

// Finding is the live state of one managed file.
type Finding struct {
	Path string

	Entry Entry

	Signature Signature

	Missing bool

	// Special is true when a link, a folder, or something else that is not a file stands at the path or above it.
	Special bool

	// Failure is why the file could not be read this time. Nothing is known about its content then.
	Failure error
}

// Differs reports whether the file is known to have other content or another mode than the active release.
func (found Finding) Differs() bool {
	if found.Failure != nil {
		return false
	}

	current := finding{kind: regular, digest: found.Signature.Digest, executable: found.Signature.Executable}

	return found.Missing || found.Special || !current.matches(found.Entry)
}

// Survey looks at every managed file, and reads only those whose size, time, or mode differ from the known signature.
// Without known signatures it reads them all, which also finds a change that kept both size and time.
func (engine *Engine) Survey(known map[string]Signature) ([]Finding, error) {
	state, err := engine.State()

	if err != nil {
		return nil, err
	}

	findings := make([]Finding, 0, len(state.Files))
	folders := map[string]bool{".": true}

	for _, entry := range state.Files {
		found := Finding{Path: entry.Path, Entry: entry}
		clear, err := engine.passable(path.Dir(entry.Path), folders)

		if err == nil && clear {
			err = engine.observe(&found, known[entry.Path])
		}

		if errors.Is(err, fs.ErrNotExist) {
			found.Missing = true
		} else if err != nil {
			found.Failure = fmt.Errorf("read %q: %w", entry.Path, err)
		} else if !clear {
			found.Special = true
		}

		findings = append(findings, found)
	}

	return findings, nil
}

// passable answers like reachable and remembers each folder, because most files share theirs.
func (engine *Engine) passable(folder string, known map[string]bool) (bool, error) {
	if clear, exists := known[folder]; exists {
		return clear, nil
	}

	clear, err := engine.passable(path.Dir(folder), known)

	if err != nil || !clear {
		return clear, err
	}

	info, err := engine.files.root.Lstat(folder)

	if err != nil {
		return false, err
	}

	known[folder] = info.IsDir()

	return known[folder], nil
}

func (engine *Engine) observe(found *Finding, known Signature) error {
	info, err := engine.files.root.Lstat(found.Path)

	if err != nil {
		return err
	}

	mode := info.Mode()

	if !mode.IsRegular() {
		found.Special = true

		return nil
	}

	// The size and time from before the reading make the next survey notice a write that overlapped with it.
	found.Signature = Signature{
		Size:       info.Size(),
		Modified:   info.ModTime(),
		Executable: mode&0o100 != 0,
		Digest:     known.Digest,
	}

	if known.Digest != "" && known.Size == info.Size() && known.Modified.Equal(info.ModTime()) &&
		known.Executable == found.Signature.Executable {
		return nil
	}

	found.Signature.Digest, _, err = engine.files.hash(found.Path)

	return err
}

// Marked reports whether the live directory still carries Runtime's own directory. Without it, the files may have been
// wiped or replaced as a whole. An instance whose last promotion did not leave one yet counts as marked.
func (engine *Engine) Marked() (bool, error) {
	state, err := engine.State()

	if err != nil || !state.Marked {
		return err == nil, err
	}

	// An open handle keeps leading to the former directory after another has taken its place.
	named, err := os.Stat(engine.files.root.Name())

	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}

	if err != nil {
		return false, err
	}

	opened, err := engine.files.root.Stat(".")

	if err != nil {
		return false, err
	}

	if !os.SameFile(named, opened) {
		return false, nil
	}

	info, err := engine.files.root.Lstat(markerName)

	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}

	return err == nil && info.IsDir(), err
}

// unmark removes the directory unless somebody put something into it.
func (engine *Engine) unmark() error {
	entries, err := fs.ReadDir(engine.files.root.FS(), markerName)

	if err != nil || len(entries) > 0 {
		return nil //nolint:nilerr // Whatever stands there instead belongs to the application, and holds no secret.
	}

	return engine.files.remove(markerName)
}

// mark leaves Runtime's directory among the live files. Something else at its place stays, and Marked reports it.
func (engine *Engine) mark() error {
	if err := engine.files.mkdir(markerName); err != nil && !errors.Is(err, ErrObstructed) {
		return fmt.Errorf("mark live files: %w", err)
	}

	return nil
}
