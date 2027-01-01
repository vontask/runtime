package protocol

import "github.com/vontask/runtime/internal/protection"

const CapabilityProtection Capability = "files.protected"

// Protects returns the path of a request that a rule covers, and that rule. An operation that takes whole folders is
// also covered by a rule for something inside them.
func (request FileRequest) Protects(set *protection.Set) (string, protection.Rule, bool) {
	if set.Empty() {
		return "", protection.Rule{}, false
	}

	sources, targets := set.Match, set.Match

	switch request.Action {
	case FileMode, FileMove, FileCopy, FileDelete, FileCompress:
		sources = set.Overlaps
	}

	switch request.Action {
	case FileMove, FileCopy:
		targets = set.Overlaps
	}

	names := request.Paths

	// An empty path is the whole place, unless the request lists its paths instead.
	if request.Path != "" || len(names) == 0 {
		names = append([]string{request.Path}, names...)
	}

	for _, name := range names {
		if rule, covered := sources(request.Volume, name); covered {
			return name, rule, true
		}
	}

	if rule, covered := targets(request.Volume, request.Target); covered && request.Target != "" {
		return request.Target, rule, true
	}

	return "", protection.Rule{}, false
}
