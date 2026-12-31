package protocol

import (
	"path"
	"strings"
)

// MatchPath reports whether a policy's pattern covers a path. It compares segment by segment, so * stays within one of
// them. A lone ** stands for any number of segments, including none. An empty pattern covers every path.
func MatchPath(pattern string, name string) bool {
	if pattern == "" {
		return true
	}

	parts, names := strings.Split(pattern, "/"), strings.Split(name, "/")
	part, index := 0, 0
	resume, consumed := -1, 0

	for index < len(names) {
		if part < len(parts) && parts[part] == "**" {
			resume, consumed = part, index
			part++

			continue
		}

		if part < len(parts) {
			if matched, _ := path.Match(parts[part], names[index]); matched {
				part++
				index++

				continue
			}
		}

		if resume < 0 {
			return false
		}

		consumed++
		part, index = resume+1, consumed
	}

	for part < len(parts) && parts[part] == "**" {
		part++
	}

	return part == len(parts)
}

// ValidPattern reports whether a pattern is relative and each of its segments can match something.
func ValidPattern(pattern string) bool {
	for segment := range strings.SplitSeq(pattern, "/") {
		if _, err := path.Match(segment, ""); err != nil || segment == "" || segment == "." || segment == ".." {
			return false
		}
	}

	return !strings.ContainsRune(pattern, 0)
}

// Covers reports whether the rule decides a path, provided that no earlier rule of the mandate does.
func (rule LoopRule) Covers(name string) bool {
	return MatchPath(rule.Pattern, name) && MatchPath(rule.Within, name)
}
