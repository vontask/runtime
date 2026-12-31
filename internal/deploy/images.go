package deploy

import (
	"errors"
	"slices"
)

// Images lists the container images of the releases that this instance runs or can return to by itself.
func (engine *Engine) Images() ([]string, error) {
	state, err := engine.State()

	if err != nil {
		return nil, err
	}

	var images []string

	for _, pointer := range []Pointer{state.Active, state.Good, state.Previous} {
		if pointer.Tree == "" {
			continue
		}

		tree, err := engine.Find(pointer.Tree)

		// The previous release may have been erased because it was kept for long enough.
		if errors.Is(err, ErrUnavailable) {
			continue
		}

		if err != nil {
			return nil, err
		}

		workload, err := engine.Workload(tree)

		if err != nil {
			return nil, err
		}

		if workload.Image != "" && !slices.Contains(images, workload.Image) {
			images = append(images, workload.Image)
		}
	}

	return images, nil
}
