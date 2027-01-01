package discovery

import (
	"slices"
	"strings"

	"github.com/vontask/runtime/internal/protocol"
)

// spread is the segment that stands for any number of segments, including none.
const spread = "/**"

// pattern matches live paths as every other path pattern of a policy does. It also decides which folders to enter.
type pattern struct {
	source string

	// stems are the beginnings of the pattern after which something must follow. A folder that one of them covers may
	// therefore hold a match.
	stems []string
}

func parsePattern(source string) pattern {
	var stems []string

	for index, character := range source {
		if character == '/' {
			stems = append(stems, source[:index])
		}
	}

	if source == "**" || strings.HasSuffix(source, spread) {
		stems = append(stems, source)
	}

	return pattern{source: source, stems: stems}
}

func (pattern pattern) matches(name string) bool {
	return protocol.MatchPath(pattern.source, name)
}

// reaches reports whether the pattern could cover something inside the folder.
func (pattern pattern) reaches(folder string) bool {
	return slices.ContainsFunc(pattern.stems, func(stem string) bool { return protocol.MatchPath(stem, folder) })
}

// fills reports whether the pattern covers everything inside the folder.
func (pattern pattern) fills(folder string) bool {
	return (pattern.source == "**" || strings.HasSuffix(pattern.source, spread)) && pattern.matches(folder)
}
