package tree

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// filesDurable is false because persistTree writes the whole copy to disk at once, which is far quicker for many small
// files.
const filesDurable = false

// unblocked makes opening a pipe return at once instead of waiting for somebody to write to it.
const unblocked = syscall.O_NONBLOCK

// lastChange names the file itself and the last change to anything about it, which no application can set.
func lastChange(info fs.FileInfo) string {
	status, able := info.Sys().(*syscall.Stat_t)

	if !able {
		return ""
	}

	return fmt.Sprintf("%d %d %d.%d", status.Dev, status.Ino, status.Ctim.Sec, status.Ctim.Nsec)
}

// persistTree returns once the file system that holds the directory has written everything to disk.
func persistTree(directory string) error {
	file, err := os.Open(directory)

	if err != nil {
		return err
	}

	return errors.Join(unix.Syncfs(int(file.Fd())), file.Close())
}
