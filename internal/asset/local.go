package asset

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"time"
)

const (
	objectsPath = "objects"

	stagingPath = "staging"

	// attempts covers another request removing a directory that has just become empty.
	attempts = 5

	pause = 10 * time.Millisecond
)

// Local keeps objects on a filesystem that every control plane process shares.
type Local struct {
	directory string
}

// NewLocal prepares the directory. Uploads are staged inside it, so that finishing one is a rename.
func NewLocal(directory string) (*Local, error) {
	for _, name := range []string{objectsPath, stagingPath} {
		if err := os.MkdirAll(filepath.Join(directory, name), 0o700); err != nil {
			return nil, fmt.Errorf("create asset directory: %w", err)
		}
	}

	return &Local{directory: directory}, nil
}

// OpenLocal reads an existing directory and creates nothing in it.
func OpenLocal(directory string) (*Local, error) {
	info, err := os.Stat(filepath.Join(directory, objectsPath))

	if err != nil {
		return nil, fmt.Errorf("open object directory: %w", err)
	}

	if !info.IsDir() {
		return nil, fmt.Errorf("open object directory: %w", fs.ErrInvalid)
	}

	return &Local{directory: directory}, nil
}

// Begin needs no session, because the key names the staging file.
func (store *Local) Begin(context.Context, string) (string, error) {
	return "local", nil
}

func (store *Local) Write(_ context.Context, part Part, content []byte) (string, error) {
	staged := store.staged(part.Key)
	file, err := os.OpenFile(staged, os.O_CREATE|os.O_WRONLY, 0o600)

	if err != nil {
		return "", fmt.Errorf("open staged asset: %w", err)
	}

	_, err = file.WriteAt(content, part.Offset)

	if err == nil {
		err = file.Sync()
	}

	if err := errors.Join(err, file.Close()); err != nil {
		return "", fmt.Errorf("write staged asset: %w", err)
	}

	if part.Offset == 0 {
		return "", flush(filepath.Dir(staged))
	}

	return "", nil
}

func (store *Local) Finish(_ context.Context, whole Whole) error {
	staged, target := store.staged(whole.Key), store.locate(whole.Key)
	info, err := os.Stat(target)

	if err == nil && info.Size() == whole.Size {
		return nil
	}

	if err := seal(staged, whole.Size); err != nil {
		return fmt.Errorf("finish staged asset: %w", err)
	}

	for attempt := 1; ; attempt++ {
		err := os.MkdirAll(filepath.Dir(target), 0o700)

		if err == nil {
			err = os.Rename(staged, target)
		}

		if err == nil {
			break
		}

		// Windows refuses access to a directory while it is being removed.
		if attempt == attempts || (!errors.Is(err, fs.ErrNotExist) && !errors.Is(err, fs.ErrPermission)) {
			return fmt.Errorf("publish asset: %w", err)
		}

		time.Sleep(pause)
	}

	// Every new directory needs its own flush before the object is certain to survive a crash.
	for directory := path.Dir(whole.Key); ; directory = path.Dir(directory) {
		if err := flush(filepath.Join(store.directory, objectsPath, filepath.FromSlash(directory))); err != nil {
			return err
		}

		if directory == "." {
			return nil
		}
	}
}

// seal removes bytes that a crash left after the last recorded part.
func seal(staged string, size int64) error {
	file, err := os.OpenFile(staged, os.O_WRONLY, 0)

	if err != nil {
		return err
	}

	info, err := file.Stat()

	if err == nil && info.Size() < size {
		err = io.ErrUnexpectedEOF
	}

	if err == nil {
		err = file.Truncate(size)
	}

	if err == nil {
		err = file.Sync()
	}

	return errors.Join(err, file.Close())
}

func (store *Local) Open(_ context.Context, key string, offset int64) (io.ReadCloser, error) {
	file, err := os.Open(store.locate(key))

	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrMissing
	}

	if err != nil {
		return nil, fmt.Errorf("open asset: %w", err)
	}

	if _, err := file.Seek(offset, io.SeekStart); err != nil {
		return nil, errors.Join(fmt.Errorf("seek asset: %w", err), file.Close())
	}

	return file, nil
}

// Measure returns the size of an object.
func (store *Local) Measure(_ context.Context, key string) (int64, error) {
	info, err := os.Stat(store.locate(key))

	if errors.Is(err, fs.ErrNotExist) {
		return 0, ErrMissing
	}

	if err != nil {
		return 0, fmt.Errorf("measure asset: %w", err)
	}

	return info.Size(), nil
}

// Save stores a small object in one step. An existing object stays as it is where the filesystem supports hard links.
func (store *Local) Save(_ context.Context, key string, content []byte) error {
	target := store.locate(key)

	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return fmt.Errorf("create object directory: %w", err)
	}

	file, err := os.CreateTemp(filepath.Join(store.directory, stagingPath), "saved-*")

	if err != nil {
		return fmt.Errorf("stage object: %w", err)
	}

	defer os.Remove(file.Name())

	_, err = file.Write(content)

	if err == nil {
		err = file.Sync()
	}

	if err := errors.Join(err, file.Close()); err != nil {
		return fmt.Errorf("write object: %w", err)
	}

	err = os.Link(file.Name(), target)

	if errors.Is(err, fs.ErrExist) {
		return nil
	}

	if err != nil {
		err = os.Rename(file.Name(), target)
	}

	if err != nil {
		return fmt.Errorf("publish object: %w", err)
	}

	return flush(filepath.Dir(target))
}

// Walk passes the keys of finished objects below a prefix in batches. An error from visit ends it.
func (store *Local) Walk(ctx context.Context, prefix string, visit func([]string) error) error {
	const size = 1000

	var keys []string

	base := filepath.Join(store.directory, objectsPath)

	err := filepath.WalkDir(store.locate(prefix), func(name string, entry fs.DirEntry, err error) error {
		// Uploads and deletions go on meanwhile, so a directory may have gone.
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}

		if err != nil || entry.IsDir() {
			return errors.Join(err, ctx.Err())
		}

		relative, err := filepath.Rel(base, name)

		if err != nil {
			return err
		}

		keys = append(keys, filepath.ToSlash(relative))

		if len(keys) < size {
			return nil
		}

		full := keys
		keys = nil

		return visit(full)
	})

	if err != nil {
		return fmt.Errorf("list objects: %w", err)
	}

	return visit(keys)
}

// Refresh has nothing to read again.
func (store *Local) Refresh() (bool, error) {
	return false, nil
}

func (store *Local) Locate(context.Context, string, string) (string, error) {
	return "", nil
}

// Origin is empty, because clients reach a directory only through the server.
func (store *Local) Origin() string {
	return ""
}

func (store *Local) Discard(_ context.Context, key string) error {
	target := store.locate(key)

	for _, name := range []string{store.staged(key), target} {
		if err := os.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("remove asset: %w", err)
		}
	}

	// Removing a directory that still holds something fails, which is what keeps it.
	directory := filepath.Dir(target)

	if os.Remove(directory) == nil {
		_ = os.Remove(filepath.Dir(directory))
	}

	return nil
}

func (store *Local) locate(key string) string {
	return filepath.Join(store.directory, objectsPath, filepath.FromSlash(key))
}

func (store *Local) staged(key string) string {
	return filepath.Join(store.directory, stagingPath, path.Base(key))
}

func flush(directory string) error {
	// Windows cannot flush a directory and orders its metadata through the journal instead.
	if runtime.GOOS == "windows" {
		return nil
	}

	handle, err := os.Open(directory)

	if err != nil {
		return fmt.Errorf("open directory: %w", err)
	}

	if err := errors.Join(handle.Sync(), handle.Close()); err != nil {
		return fmt.Errorf("flush directory: %w", err)
	}

	return nil
}
