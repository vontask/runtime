package deploy

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"syscall"
)

// tenant is the user an application runs as when something other than Runtime made its directory. A negative user means
// that the system has no such owners.
type tenant struct {
	user  int
	group int
}

// openTenancy opens live files in a directory that belongs to somebody else. It never creates the directory or changes
// it, because its absence means that the path is wrong.
func openTenancy(settings Settings) (*volume, error) {
	info, err := os.Lstat(settings.Files)

	if err != nil {
		return nil, fmt.Errorf("inspect %s directory: %w", FilesDirectory, err)
	}

	if !info.IsDir() || !filepath.IsAbs(settings.Files) {
		return nil, fmt.Errorf("%w: %s is not an absolute directory", ErrObstructed, settings.Files)
	}

	owner := readTenant(info)

	if user := os.Geteuid(); user > 0 && owner.user >= 0 && user != owner.user {
		return nil, fmt.Errorf("run the agent as root or as user %d, which owns %s", owner.user, settings.Files)
	}

	root, err := os.OpenRoot(settings.Files)

	if err != nil {
		return nil, fmt.Errorf("open %s directory: %w", FilesDirectory, err)
	}

	return &volume{
		root: root, name: FilesDirectory, hook: settings.Hook, mode: 0o700, volatile: settings.volatile, owner: &owner,
	}, nil
}

// permit returns the mode of a live file. An application whose user is known needs no access for everybody else.
func (store *volume) permit(executable bool) fs.FileMode {
	if store.owner != nil {
		return stateMode(executable)
	}

	return liveMode(executable)
}

// Location returns the absolute path of the live files.
func (engine *Engine) Location() string {
	return engine.files.root.Name()
}

// Evacuate moves everything from one directory into another, across filesystems when it has to. Links are moved and
// never followed. It may be repeated after an interruption, because an entry leaves source only once it is complete.
// Nothing else may change either directory meanwhile.
func Evacuate(source, target string) error {
	entries, err := os.ReadDir(source)

	if err != nil {
		return err
	}

	for _, entry := range entries {
		from := filepath.Join(source, entry.Name())
		copied := filepath.Join(target, entry.Name())

		if err := os.RemoveAll(copied); err != nil {
			return err
		}

		err := os.Rename(from, copied)

		if errors.Is(err, syscall.EXDEV) {
			if err = duplicate(source, target, entry.Name()); err == nil {
				err = os.RemoveAll(from)
			}
		}

		if err != nil {
			return fmt.Errorf("move %q: %w", entry.Name(), err)
		}
	}

	return nil
}

// duplicate copies one entry with everything below it. Pipes, sockets, and devices have no content to keep.
func duplicate(source, target, name string) error {
	origin, err := os.OpenRoot(source)

	if err != nil {
		return err
	}

	defer origin.Close()

	copied, err := os.OpenRoot(target)

	if err != nil {
		return err
	}

	defer copied.Close()

	var folders []string

	err = fs.WalkDir(origin.FS(), name, func(item string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		switch entry.Type() {
		case fs.ModeDir:
			folders = append(folders, item)

			return copied.Mkdir(item, 0o700)
		case fs.ModeSymlink:
			destination, err := origin.Readlink(item)

			if err != nil {
				return err
			}

			if err := copied.Symlink(destination, item); err != nil {
				return err
			}

			return bequeath(origin, copied, item)
		case 0:
			if err := transcribe(origin, copied, path.Clean(item)); err != nil {
				return err
			}

			return bequeath(origin, copied, item)
		default:
			return nil
		}
	})

	if err != nil {
		return err
	}

	// A folder may forbid new entries, so it gets its access once they are all there.
	for _, folder := range slices.Backward(folders) {
		if err := bequeath(origin, copied, folder); err != nil {
			return err
		}
	}

	return nil
}

// bequeath gives a copied entry the owner and the mode of its original. Only root can change an owner.
func bequeath(origin, copied *os.Root, name string) error {
	info, err := origin.Lstat(name)

	if err != nil {
		return err
	}

	if owner := readTenant(info); owner.user >= 0 && os.Geteuid() == 0 {
		if err := copied.Lchown(name, owner.user, owner.group); err != nil {
			return err
		}
	}

	if info.Mode()&fs.ModeSymlink != 0 {
		return nil
	}

	return copied.Chmod(name, info.Mode().Perm())
}

// transcribe flushes the copy, because the original is deleted next.
func transcribe(origin, copied *os.Root, name string) error {
	source, err := origin.Open(name)

	if err != nil {
		return err
	}

	defer source.Close()

	info, err := source.Stat()

	if err != nil {
		return err
	}

	target, err := copied.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, stateMode(info.Mode()&0o100 != 0))

	if err != nil {
		return err
	}

	_, err = io.Copy(target, source)

	if err == nil {
		err = target.Sync()
	}

	return errors.Join(err, target.Close())
}
