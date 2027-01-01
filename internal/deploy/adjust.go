package deploy

import (
	"bytes"
	"fmt"
	"io"
	"path"

	"github.com/vontask/runtime/internal/patch"
	"github.com/vontask/runtime/internal/release"
)

// Adjust applies settings to live files and returns the paths that changed. The application must be stopped. Every file
// is replaced as a whole, so an interruption leaves each either as it was or finished. A bounded wildcard path applies
// to each existing regular file it matches, in byte order of the path.
func (engine *Engine) Adjust(settings []release.Setting) ([]string, error) {
	var changed []string

	for _, setting := range settings {
		targets := []string{setting.Path}

		if release.IsGlobPath(setting.Path) {
			found, err := engine.files.matches(setting.Path)

			if err != nil {
				return changed, fmt.Errorf("change settings in %q: %w", setting.Path, err)
			}

			targets = found
		}

		for _, target := range targets {
			altered, err := engine.alter(setting, target)

			if err != nil {
				return changed, fmt.Errorf("change settings in %q: %w", target, err)
			}

			if altered {
				changed = append(changed, target)
			}
		}
	}

	return changed, nil
}

func (engine *Engine) alter(setting release.Setting, target string) (bool, error) {
	name := target

	if setting.Format != "" {
		name = "." + setting.Format
	}

	format, err := patch.DetectFormat(name)

	if err != nil {
		return false, err
	}

	changes, err := patch.ParsePatch(setting.Patch)

	if err != nil {
		return false, err
	}

	clear, err := engine.files.reachable(target)

	if err != nil {
		return false, err
	}

	if !clear {
		return false, ErrObstructed
	}

	base, executable, err := engine.files.recall(target)

	if err != nil {
		return false, err
	}

	// An empty file is not valid JSON, but means the same to the application as an absent one.
	if format == patch.FormatJSON && len(bytes.TrimSpace(base)) == 0 {
		base = []byte("{}\n")
	}

	content, err := patch.ApplyPatch(format, base, changes)

	if err != nil || bytes.Equal(content, base) {
		return false, err
	}

	if err := engine.files.mkdir(path.Dir(target)); err != nil {
		return false, err
	}

	_, err = engine.files.replace(target, bytes.NewReader(content), engine.files.permit(executable), "")

	return true, err
}

// recall returns the content of a small regular file, or nothing when it does not exist.
func (store *volume) recall(target string) ([]byte, bool, error) {
	found, err := store.examine(target)

	if err != nil || found.kind == absent {
		return nil, false, err
	}

	if found.kind != regular {
		return nil, false, ErrObstructed
	}

	file, err := store.root.Open(target)

	if err != nil {
		return nil, false, err
	}

	defer file.Close()

	content, err := io.ReadAll(io.LimitReader(file, patch.MaxSize+1))

	return content, found.executable, err
}
