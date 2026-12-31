//go:build unix

package deploy

import (
	"io/fs"
	"syscall"
)

// unblocked keeps the opening of a pipe from waiting for its other end.
const unblocked = syscall.O_NONBLOCK

func readTenant(info fs.FileInfo) tenant {
	status, able := info.Sys().(*syscall.Stat_t)

	if !able {
		return tenant{user: -1, group: -1}
	}

	return tenant{user: int(status.Uid), group: int(status.Gid)}
}
