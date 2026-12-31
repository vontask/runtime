package deploy

import (
	"fmt"
	"path"
	"strings"
	"time"
)

// Stale lists rendered content made before the given time that neither the active nor the last known good release
// needs: whole trees and installations, and backups of files that values were substituted into. It lists nothing while a
// promotion is unfinished.
func (engine *Engine) Stale(before time.Time) ([]string, error) {
	pending, err := engine.Pending()

	if err != nil || pending {
		return nil, err
	}

	state, err := engine.State()

	if err != nil {
		return nil, err
	}

	names, err := engine.list(treesPath)

	if err != nil {
		return nil, err
	}

	var stale []string

	for _, name := range names {
		if name != state.Active.Tree && name != state.Good.Tree && created(name).Before(before) {
			stale = append(stale, path.Join(treesPath, name))
		}
	}

	names, err = engine.list(installsPath)

	if err != nil {
		return nil, err
	}

	// A procedure receives secrets too, and may have written them anywhere.
	for _, name := range names {
		if name != state.Active.Install && name != state.Good.Install && created(name).Before(before) {
			stale = append(stale, path.Join(installsPath, name))
		}
	}

	rendered, kept, err := engine.exposed()

	if err != nil {
		return nil, err
	}

	err = engine.scan(rendered, kept, func(name string) error {
		promotion, _, _ := strings.Cut(strings.TrimPrefix(name, backupsPath+"/"), "/")

		if created(promotion).Before(before) {
			stale = append(stale, name)
		}

		return nil
	})

	return stale, err
}

// Discard erases what Stale listed. Nothing may have been prepared or promoted in between.
func (engine *Engine) Discard(stale []string) error {
	for _, name := range stale {
		if err := engine.state.erase(name); err != nil {
			return fmt.Errorf("erase %s: %w", name, err)
		}
	}

	return engine.state.flush(".")
}
