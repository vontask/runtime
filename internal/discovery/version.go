package discovery

import (
	"path"
	"regexp"
	"strings"
)

var (
	separator = regexp.MustCompile(`[-_ +]+`)

	number = regexp.MustCompile(`^v?\d+([.]\w+)*\w*$`)

	// qualifier belongs to a version only when it follows a number.
	qualifier = regexp.MustCompile(`^(snapshot|alpha|beta|rc|release|final|dev|build|pre|hotfix|b|git|[0-9a-f]{7,40})[.\d]*$`)
)

// StripVersion returns a path without the version in its last segment, which becomes lower case. It returns an empty
// text when nothing but a version would be left.
func StripVersion(name string) string {
	folder, base := path.Split(name)
	lowered := strings.ToLower(base)
	ending := path.Ext(lowered)

	// What follows the last dot of 1.0 is no file type.
	if number.MatchString(strings.TrimPrefix(ending, ".")) {
		ending = ""
	}

	kept := []string{}
	numbered := false

	for _, part := range separator.Split(strings.TrimSuffix(lowered, ending), -1) {
		if number.MatchString(part) {
			numbered = true

			continue
		}

		if part == "" || (numbered && qualifier.MatchString(part)) {
			continue
		}

		kept = append(kept, part)
	}

	if len(kept) == 0 {
		return ""
	}

	return folder + strings.Join(kept, "-") + ending
}

// SucceedsName reports whether two different paths name versions of the same file in the same folder.
func SucceedsName(former string, latter string) bool {
	stripped := StripVersion(former)

	return stripped != "" && former != latter && stripped == StripVersion(latter)
}
