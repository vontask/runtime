package sensitive

import (
	"path"
)

// spread is the segment that stands for any number of segments, including none.
const spread = "**"

// matches compares segments of a path or a key. A * stays within one segment. It remembers one position to return to,
// which is enough because a later ** can take over everything that an earlier one could.
func matches(pattern []string, segments []string) bool {
	part, index := 0, 0
	resume, taken := -1, 0

	for index < len(segments) {
		if part < len(pattern) && pattern[part] == spread {
			resume, taken = part, index
			part++

			continue
		}

		if part < len(pattern) && fits(pattern[part], segments[index]) {
			part++
			index++

			continue
		}

		if resume < 0 {
			return false
		}

		taken++

		part, index = resume+1, taken
	}

	for part < len(pattern) && pattern[part] == spread {
		part++
	}

	return part == len(pattern)
}

// fits also compares literally, since a key may hold characters that have a meaning in patterns. A key may contain a
// slash, which * does not match in a path.
func fits(pattern string, segment string) bool {
	if pattern == segment || pattern == "*" {
		return true
	}

	matched, err := path.Match(pattern, segment)

	return err == nil && matched
}
