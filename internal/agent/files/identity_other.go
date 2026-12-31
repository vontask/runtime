//go:build unix && !linux

package files

import (
	"fmt"
	"io/fs"
	"syscall"
)

func identity(info fs.FileInfo) string {
	status, able := info.Sys().(*syscall.Stat_t)

	if !able {
		return ""
	}

	return fmt.Sprintf("%d %d", status.Dev, status.Ino)
}
