package deploy

import (
	"fmt"

	"github.com/vontask/runtime/internal/release"
)

// spare stays free for records, rendered templates, and the application itself.
const spare = 32 << 20

// checkSpace refuses a release before work starts when its downloads, its tree, and the live files that promotion
// writes would not fit. It reserves nothing, so a disk that fills up later still fails the operation safely.
func (engine *Engine) checkSpace(files []release.File) error {
	inquire := engine.settings.Free

	if inquire == nil {
		inquire = freeSpace
	}

	free, err := inquire(engine.settings.Directory)

	if err != nil {
		return nil //nolint:nilerr // A filesystem that cannot say how much is free must not prevent every deployment.
	}

	type identity struct {
		path   string
		digest string
	}

	live := map[identity]bool{}

	if active, err := engine.Active(); err == nil {
		for _, entry := range active.Files {
			live[identity{path: entry.Path, digest: entry.Digest}] = true
		}
	}

	counted := map[string]bool{}
	needed := int64(spare)
	written := int64(spare)

	for _, file := range files {
		needed += file.Size

		if !live[identity{path: file.Path, digest: file.Digest}] {
			needed += file.Size
			written += file.Size
		}

		if !counted[file.Digest] {
			needed += engine.settings.Objects.remaining(file.Digest, file.Size)
		}

		counted[file.Digest] = true
	}

	if needed > free {
		return fmt.Errorf("%w: the release needs %d bytes and %d are free", ErrSpace, needed, free)
	}

	if engine.settings.Files == "" {
		return nil
	}

	// The supplied directory may be on another disk.
	if free, err := inquire(engine.settings.Files); err == nil && written > free {
		return fmt.Errorf("%w: the live files need %d bytes and %d are free", ErrSpace, written, free)
	}

	return nil
}
