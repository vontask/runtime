package tree

import "io/fs"

// Owner returns nothing, because Windows has no numeric owners to carry to another machine.
func Owner(fs.FileInfo) string {
	return ""
}

// Assign leaves an entry to the agent, as Owner explains.
func Assign(string, string) error {
	return nil
}

func owned(fs.FileInfo, string) bool {
	return true
}
