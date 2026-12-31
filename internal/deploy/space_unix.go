//go:build unix

package deploy

import "syscall"

func freeSpace(directory string) (int64, error) {
	var status syscall.Statfs_t

	if err := syscall.Statfs(directory, &status); err != nil {
		return 0, err
	}

	return int64(status.Bavail) * int64(status.Bsize), nil
}
