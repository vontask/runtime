//go:build !windows

package update

import (
	"errors"
	"fmt"
	"os"
)

// syncDirectory makes a rename survive a loss of power.
func syncDirectory(path string) error {
	directory, err := os.Open(path)

	if err != nil {
		return fmt.Errorf("open directory: %w", err)
	}

	if err := errors.Join(directory.Sync(), directory.Close()); err != nil {
		return fmt.Errorf("flush directory: %w", err)
	}

	return nil
}
