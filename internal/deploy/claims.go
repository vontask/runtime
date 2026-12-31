package deploy

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// Claims returns every live path that Runtime owns, and whether secrets may have been written to it. It needs no Engine
// and never waits for one. During a promotion it covers both releases, because each path may still hold either's content.
func Claims(directory string) (map[string]bool, error) {
	var journal Journal
	var state State

	// A promotion writes its journal before any file and its state before deleting the journal. Reading in this order
	// therefore misses nothing that was in place when the call began.
	for _, source := range []struct {
		name   string
		target any
	}{{journalPath, &journal}, {statePath, &state}} {
		content, err := os.ReadFile(filepath.Join(directory, StateDirectory, source.name))

		if errors.Is(err, fs.ErrNotExist) {
			continue
		}

		if err != nil {
			return nil, fmt.Errorf("read owned files: %w", err)
		}

		if err := json.Unmarshal(content, source.target); err != nil {
			return nil, fmt.Errorf("%w: read %q: %w", ErrDamaged, source.name, err)
		}
	}

	claims := make(map[string]bool, len(state.Files)+len(journal.Files))

	for _, entries := range [][]Entry{state.Files, journal.Before.Files, journal.Files} {
		for _, entry := range entries {
			claims[entry.Path] = claims[entry.Path] || entry.Rendered
		}
	}

	return claims, nil
}
