package release

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// FormatPatterns adds bounded wildcard paths in settings, which an agent that does not know them must refuse instead
// of writing to a literal path.
const FormatPatterns = 6

// IsGlobPath reports whether a setting path contains a wildcard.
func IsGlobPath(name string) bool {
	return strings.ContainsAny(name, "*?")
}

// CheckSettingPath accepts an exact path or a bounded wildcard pattern. A pattern matches one path segment per
// segment of the pattern: * matches any run of characters and ? matches one character. It has no **, character
// classes, braces, or escapes, and it does not match a segment that begins with a dot unless the pattern segment
// begins with a literal dot.
func CheckSettingPath(name string) error {
	if !IsGlobPath(name) {
		return CheckPath(name)
	}

	if name == "" || len(name) > 1024 || !utf8.ValidString(name) {
		return fmt.Errorf("%w: %q", ErrPath, name)
	}

	if strings.ContainsAny(name, `\:|"<>`) || strings.ContainsFunc(name, unicode.IsControl) {
		return fmt.Errorf("%w: %q", ErrPath, name)
	}

	if strings.Contains(name, "**") || strings.ContainsAny(name, "[]{}") {
		return fmt.Errorf("%w: %q", ErrPath, name)
	}

	for index, segment := range strings.Split(name, "/") {
		if segment == "" || segment == "." || segment == ".." || strings.HasSuffix(segment, ".") ||
			strings.HasSuffix(segment, " ") {
			return fmt.Errorf("%w: %q", ErrPath, name)
		}

		if index == 0 && matchSegment(foldSetting(segment), ".runtime") {
			return fmt.Errorf("%w: %q is reserved", ErrPath, ".runtime")
		}
	}

	return nil
}

// MatchSettingPath reports whether a path matches a setting path. An exact setting path matches only itself.
func MatchSettingPath(pattern, name string) bool {
	if !IsGlobPath(pattern) {
		return pattern == name
	}

	patterns := strings.Split(pattern, "/")
	names := strings.Split(name, "/")

	if len(patterns) != len(names) {
		return false
	}

	for index := range patterns {
		if !matchSegment(patterns[index], names[index]) {
			return false
		}
	}

	return true
}

// SettingPathsOverlap reports whether two setting paths could match one path, comparing case-insensitively because
// some filesystems do.
func SettingPathsOverlap(left, right string) bool {
	leftParts := strings.Split(foldSetting(left), "/")
	rightParts := strings.Split(foldSetting(right), "/")

	if len(leftParts) != len(rightParts) {
		return false
	}

	for index := range leftParts {
		if !segmentsOverlap(leftParts[index], rightParts[index]) {
			return false
		}
	}

	return true
}

// SettingPathMayMatchBelow reports whether a setting path could match a directory itself or a path beneath it.
func SettingPathMayMatchBelow(pattern, directory string) bool {
	patternParts := strings.Split(foldSetting(pattern), "/")
	directoryParts := strings.Split(foldSetting(directory), "/")

	if directory == "" {
		return true
	}

	if len(patternParts) < len(directoryParts) {
		return false
	}

	for index, part := range directoryParts {
		if !segmentsOverlap(patternParts[index], part) {
			return false
		}
	}

	return true
}

func foldSetting(text string) string {
	return strings.ToLower(strings.ToUpper(text))
}

func matchSegment(pattern, name string) bool {
	if name == "" {
		return false
	}

	if strings.HasPrefix(name, ".") && !strings.HasPrefix(pattern, ".") {
		return false
	}

	patternRunes := []rune(pattern)
	nameRunes := []rune(name)
	patternIndex, nameIndex := 0, 0
	star, mark := -1, 0

	for nameIndex < len(nameRunes) {
		switch {
		case patternIndex < len(patternRunes) &&
			(patternRunes[patternIndex] == '?' || patternRunes[patternIndex] == nameRunes[nameIndex]):
			patternIndex++
			nameIndex++
		case patternIndex < len(patternRunes) && patternRunes[patternIndex] == '*':
			star = patternIndex
			patternIndex++
			mark = nameIndex
		case star >= 0:
			patternIndex = star + 1
			mark++
			nameIndex = mark
		default:
			return false
		}
	}

	for patternIndex < len(patternRunes) && patternRunes[patternIndex] == '*' {
		patternIndex++
	}

	return patternIndex == len(patternRunes)
}

type overlapState struct {
	leftIndex  int
	rightIndex int
	consumed   bool
}

func segmentsOverlap(left, right string) bool {
	if strings.HasPrefix(left, ".") != strings.HasPrefix(right, ".") {
		return false
	}

	leftRunes := []rune(left)
	rightRunes := []rune(right)
	start := overlapState{}
	queue := []overlapState{start}
	seen := map[overlapState]bool{start: true}

	for len(queue) > 0 {
		state := queue[0]
		queue = queue[1:]

		if state.leftIndex == len(leftRunes) && state.rightIndex == len(rightRunes) && state.consumed {
			return true
		}

		next := []overlapState{}
		if state.leftIndex < len(leftRunes) && leftRunes[state.leftIndex] == '*' {
			next = append(next, overlapState{state.leftIndex + 1, state.rightIndex, state.consumed})
		}

		if state.rightIndex < len(rightRunes) && rightRunes[state.rightIndex] == '*' {
			next = append(next, overlapState{state.leftIndex, state.rightIndex + 1, state.consumed})
		}

		if state.leftIndex < len(leftRunes) && state.rightIndex < len(rightRunes) {
			leftWild := leftRunes[state.leftIndex] == '*'
			rightWild := rightRunes[state.rightIndex] == '*'
			leftChar := leftRunes[state.leftIndex]
			rightChar := rightRunes[state.rightIndex]
			compatible := leftWild || rightWild || leftChar == '?' || rightChar == '?' || leftChar == rightChar

			if compatible {
				leftAdvance := 0
				if leftChar != '*' {
					leftAdvance = 1
				}

				rightAdvance := 0
				if rightChar != '*' {
					rightAdvance = 1
				}

				next = append(next, overlapState{
					state.leftIndex + leftAdvance, state.rightIndex + rightAdvance, true,
				})
			}
		}

		for _, item := range next {
			if !seen[item] {
				seen[item] = true
				queue = append(queue, item)
			}
		}
	}

	return false
}
