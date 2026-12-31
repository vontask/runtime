package release

import (
	"path"
	"strings"
)

// MatchPath compares segment by segment. In the pattern, * stays within one segment and a lone ** stands for any number
// of segments, including none. An empty pattern matches every path, and an invalid one matches none.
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
