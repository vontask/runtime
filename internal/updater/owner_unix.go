//go:build unix

package updater

import (
	"fmt"
	"io/fs"
	"os"
	"syscall"
)

// bestow gives a file the owner of another.
func bestow(path string, info fs.FileInfo) error {
	owner, known := info.Sys().(*syscall.Stat_t)

	if !known || int(owner.Uid) == os.Geteuid() {
		return nil
	}

	if err := os.Lchown(path, int(owner.Uid), int(owner.Gid)); err != nil {
		return fmt.Errorf("keep the owner of %s: %w", path, err)
	}

	return nil
}
