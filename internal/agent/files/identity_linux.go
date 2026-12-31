package files

import (
	"fmt"
	"io/fs"
	"syscall"
)

// identity names the file itself and the last change to anything about it, which no application can set.
func identity(info fs.FileInfo) string {
	status, able := info.Sys().(*syscall.Stat_t)

	if !able {
		return ""
	}

	return fmt.Sprintf("%d %d %d.%d", status.Dev, status.Ino, status.Ctim.Sec, status.Ctim.Nsec)
}
