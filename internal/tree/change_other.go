//go:build !linux

package tree

import "io/fs"

const (
	filesDurable = true

	unblocked = 0
)

func lastChange(fs.FileInfo) string {
	return ""
}

// persistTree has nothing to do, because every file reached the disk before it got its name.
func persistTree(string) error {
	return nil
}
