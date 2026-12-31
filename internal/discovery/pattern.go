package discovery

import (
	"path"
	"strings"
)

// spread is the segment that stands for any number of segments, including none.
const spread = "**"

// Pattern matches live paths. A * stays within one segment, as in every other path pattern of a policy.
type Pattern struct {
	parts []string
}

// ParsePatterns leaves out patterns that cannot match any path. The control plane refuses those when a policy is saved.
func ParsePatterns(sources []string) []Pattern {
	patterns := make([]Pattern, 0, len(sources))

	for _, source := range sources {
		if _, err := path.Match(source, ""); err == nil && source != "" {
			patterns = append(patterns, Pattern{parts: strings.Split(source, "/")})
		}
	}

	return patterns
}

// Matches reports whether one of the patterns covers the path.
func Matches(patterns []Pattern, name string) bool {
	for _, pattern := range patterns {
		if ended, _ := pattern.follow(name); ended {
			return true
		}
	}

	return false
}

// Reaches reports whether one of the patterns could cover something inside the folder.
func Reaches(patterns []Pattern, folder string) bool {
	for _, pattern := range patterns {
		if _, open := pattern.follow(folder); open {
			return true
		}
	}

	return false
}

// follow keeps every position in the pattern that the path can have led to. It returns whether the pattern may end
// there, and whether it may continue.
func (pattern Pattern) follow(name string) (bool, bool) {
	count := len(pattern.parts)
	reached := make([]bool, count+1)
	reached[0] = true

	pattern.skip(reached)

	for segment := range strings.SplitSeq(name, "/") {
		next := make([]bool, count+1)
		alive := false

		for index, part := range pattern.parts {
			if !reached[index] {
				continue
			}

			if part == spread {
				next[index] = true
				alive = true
			} else if matched, _ := path.Match(part, segment); matched {
				next[index+1] = true
				alive = true
			}
		}

		if !alive {
			return false, false
		}

		pattern.skip(next)

		reached = next
	}

	for _, open := range reached[:count] {
		if open {
			return reached[count], true
		}
	}

	return reached[count], false
}

// skip lets every ** stand for nothing.
func (pattern Pattern) skip(reached []bool) {
	for index, part := range pattern.parts {
		if reached[index] && part == spread {
			reached[index+1] = true
		}
	}
}
