package sessions

import (
	"net/http"

	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/protection"
	"github.com/vontask/runtime/internal/protocol"
)

// protectPath refuses a request that names a protected path unless the caller is exempt.
func (handler *Handler) protectPath(admitted visit, volume string, name string) error {
	if admitted.exempt {
		return nil
	}

	rule, covered := admitted.guard.Match(volume, name)

	if !covered {
		return nil
	}

	return protectedFault(name, volume, rule)
}

// protectTree refuses an operation that could reach a protected path beneath the named path.
func (handler *Handler) protectTree(admitted visit, volume string, name string) error {
	if admitted.exempt {
		return nil
	}

	rule, covered := admitted.guard.Overlaps(volume, name)

	if !covered {
		return nil
	}

	return protectedFault(name, volume, rule)
}

func protectedFault(name string, volume string, rule protection.Rule) error {
	source := rule.Source
	if source == "" {
		source = "a protection rule"
	}

	details := map[string]any{"path": name, "source": source}

	if volume != "" {
		details["volume"] = volume
	}

	return fault.New(
		http.StatusForbidden, "path_protected", "The path \""+name+"\" is protected by "+source+".",
	).Detailed(details)
}

// protectChange applies protection rules to every operation a file change can perform.
func (handler *Handler) protectChange(admitted visit, change change) error {
	if admitted.exempt {
		return nil
	}

	volume := change.Volume

	checkPath := func(name string) error {
		return handler.protectPath(admitted, volume, name)
	}

	checkTree := func(name string) error {
		return handler.protectTree(admitted, volume, name)
	}

	switch change.Action {
	case protocol.FileWrite, protocol.FileFolder:
		return checkPath(change.Path)
	case protocol.FileMode:
		if err := checkPath(change.Path); err != nil {
			return err
		}

		return checkTree(change.Path)
	case protocol.FileMove:
		for _, check := range []func(string) error{checkPath, checkTree} {
			if err := check(change.Path); err != nil {
				return err
			}

			if err := check(change.Target); err != nil {
				return err
			}
		}

		return nil
	case protocol.FileDelete:
		for _, name := range change.Paths {
			if err := checkPath(name); err != nil {
				return err
			}

			if err := checkTree(name); err != nil {
				return err
			}
		}

		return nil
	case protocol.FileCompress:
		for _, name := range change.Paths {
			if err := checkPath(name); err != nil {
				return err
			}

			if err := checkTree(name); err != nil {
				return err
			}
		}

		return checkPath(change.Target)
	case protocol.FileExtract:
		if err := checkPath(change.Path); err != nil {
			return err
		}

		return checkPath(change.Target)
	case protocol.FileCopy:
		for _, check := range []func(string) error{checkPath, checkTree} {
			if err := check(change.Path); err != nil {
				return err
			}

			if err := check(change.Target); err != nil {
				return err
			}
		}

		return nil
	default:
		return checkPath(change.Path)
	}
}

// visible reports whether a listing or search entry may be shown, and whether it is protected for an exempt caller.
func (admitted visit) visible(volume string, name string) (bool, bool) {
	_, covered := admitted.guard.Match(volume, name)

	if !covered {
		return true, false
	}

	return admitted.exempt, true
}
