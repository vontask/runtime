//go:build unix

package files

import (
	"errors"
	"io/fs"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// unblocked makes opening a pipe return at once instead of waiting for somebody to write to it.
const unblocked = syscall.O_NONBLOCK

func linked(_ *os.File, info fs.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)

	return !ok || stat.Nlink != 1
}

// inherit gives an entry the owner of another. Only an agent that runs as root can, and only then is it needed.
func inherit(parent *os.Root, name string, from fs.FileInfo) error {
	status, able := from.Sys().(*syscall.Stat_t)

	if !able || os.Geteuid() != 0 {
		return nil
	}

	return parent.Lchown(name, int(status.Uid), int(status.Gid))
}

// rename acts on the two open folders, so replacing either by a link cannot redirect it.
func rename(_ *os.Root, source folder, name string, destination folder, target string) error {
	from, err := source.root.Open(".")

	if err != nil {
		return err
	}

	defer from.Close()

	into, err := destination.root.Open(".")

	if err != nil {
		return err
	}

	defer into.Close()

	err = unix.Renameat(int(from.Fd()), name, int(into.Fd()), target)

	if errors.Is(err, unix.EXDEV) {
		return refuse(CodePath, "The destination is on another file system.")
	}

	return err
}

// applyMode changes the mode of an open file, so replacing its path meanwhile cannot redirect it.
func applyMode(_ *os.Root, _ string, file *os.File, mode fs.FileMode) error {
	return file.Chmod(mode)
}

func freeSpace(directory string) (int64, error) {
	var status unix.Statfs_t

	if err := unix.Statfs(directory, &status); err != nil {
		return 0, err
	}

	return int64(status.Bavail) * int64(status.Bsize), nil
}
