package updater

import "io/fs"

// bestow does nothing, because a new file takes the permissions of its directory here.
func bestow(string, fs.FileInfo) error {
	return nil
}
