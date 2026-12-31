//go:build unix

package agent

import (
	"os"
)

// protect gives a directory, and through it everything inside, to the agent's own account.
func protect(directory string) error {
	return os.Chmod(directory, 0o700)
}
