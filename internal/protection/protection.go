// Package protection decides which paths templates and administrators set aside from delegated file access. It is
// pure: the same rules and path always give the same answer on the server and on an agent.
//
// Paths use forward slashes and are relative to the live directory, or to the named volume. A rule protects its path
// and everything beneath it. In a path segment, * matches any run of characters and ? matches any one character.
// Character classes, brace expansion, escapes, and a segment that is exactly ** are refused so that matching remains
// bounded and easy to explain.
package protection

import (
	"cmp"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

const (
	// PatternLimit bounds the protected declarations of one template.
	PatternLimit = 100

	// PathLimit bounds one protected pattern.
	PathLimit = 1024

	// Live is the volume name that stands for the instance's live directory.
	Live = ""

	// Everywhere is the volume name that stands for the live directory and every volume.
	Everywhere = "*"
)

// ErrInvalid reports a rule that cannot be used.
var ErrInvalid = errors.New("invalid protected path")

var volumeName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// Pattern is a protected path declared by a template or an administrator. An empty path protects the whole place,
// which is the live directory or the volume. Volume "*" stands for every place; otherwise an empty volume names the
// live directory and a name selects that volume.
type Pattern struct {
	Volume string `json:"volume,omitempty"`

	Path string `json:"path"`
}

// Rule is a pattern with the source that protects it. Source is safe to show: it names a template version or an
// administrator rule and never a secret value.
type Rule struct {
	Volume string `json:"volume,omitempty"`

	Path string `json:"path"`

	Source string `json:"source,omitempty"`
}

// Origin names the source for a person.
func (rule Rule) Origin() string {
	return cmp.Or(rule.Source, "a protection rule")
}

// Same reports whether two lists protect the same paths, whatever their sources are called.
func Same(first []Rule, second []Rule) bool {
	return slices.EqualFunc(first, second, func(left Rule, right Rule) bool {
		return left.Volume == right.Volume && left.Path == right.Path
	})
}

// Validate reports whether a pattern can be enforced.
func Validate(pattern Pattern) error {
	if err := checkVolume(pattern.Volume); err != nil {
		return err
	}

	if len(pattern.Path) > PathLimit || !utf8.ValidString(pattern.Path) {
		return fmt.Errorf("%w: the path is not valid UTF-8 or is too long", ErrInvalid)
	}

	for _, letter := range pattern.Path {
		if unicode.IsControl(letter) {
			return fmt.Errorf("%w: the path contains a control character", ErrInvalid)
		}
	}

	if pattern.Path == "" || pattern.Path == "." {
		return nil
	}

	if strings.ContainsAny(pattern.Path, `\:`) || strings.HasPrefix(pattern.Path, "/") {
		return fmt.Errorf("%w: the path must be relative and use forward slashes", ErrInvalid)
	}

	for index, segment := range strings.Split(pattern.Path, "/") {
		switch {
		case segment == "" || segment == "." || segment == "..":
			return fmt.Errorf("%w: the path must not contain empty, dot, or parent segments", ErrInvalid)
		case segment == "**" || strings.Contains(segment, "**"):
			return fmt.Errorf("%w: a segment may use * and ? but not **", ErrInvalid)
		case strings.HasSuffix(segment, ".") || strings.HasSuffix(segment, " "):
			return fmt.Errorf("%w: a segment cannot end with a dot or space", ErrInvalid)
		case strings.ContainsAny(segment, "<>\"|[]{}\\"):
			return fmt.Errorf("%w: the path contains a character that is not valid on every filesystem", ErrInvalid)
		case index == 0 && strings.EqualFold(segment, ".runtime"):
			return fmt.Errorf("%w: the .runtime path is reserved", ErrInvalid)
		}
	}

	return nil
}

func checkVolume(volume string) error {
	if volume == "" || volume == "*" {
		return nil
	}

	if !volumeName.MatchString(volume) {
		return fmt.Errorf("%w: the volume name is invalid", ErrInvalid)
	}

	return nil
}

// canonical folds a path for comparison, so that case and Unicode spelling cannot reach a protected path another way.
// Separators are normalised as well. It returns slash-separated segments without a leading dot or slash.
func canonical(name string) []string {
	replaced := strings.ReplaceAll(name, `\`, "/")
	cleaned := path.Clean("/" + replaced)

	trimmed := strings.TrimPrefix(cleaned, "/")
	if trimmed == "" || trimmed == "." {
		return nil
	}

	folded := strings.ToLower(norm.NFC.String(trimmed))

	return strings.Split(folded, "/")
}

// splitPattern returns the folded segments of a pattern. A root pattern returns nil with root true.
func splitPattern(name string) ([]string, bool, error) {
	if name == "" || name == "." {
		return nil, true, nil
	}

	segments := strings.Split(name, "/")
	folded := make([]string, len(segments))

	for index, segment := range segments {
		folded[index] = strings.ToLower(norm.NFC.String(segment))
	}

	return folded, false, nil
}

// segmentMatch reports whether one folded name matches one folded pattern segment. A pattern containing a literal
// prefix can be rejected before the more expensive rune walk.
func segmentMatch(pattern string, name string) bool {
	if !strings.ContainsAny(pattern, "*?") {
		return pattern == name
	}

	patternRunes := []rune(pattern)

	matched := make([]bool, len(patternRunes)+1)
	matched[0] = true

	for _, letter := range name {
		next := make([]bool, len(patternRunes)+1)

		for index := 0; index < len(patternRunes); index++ {
			if !matched[index] {
				continue
			}

			switch patternRunes[index] {
			case '*':
				next[index] = true
				next[index+1] = true
			case '?':
				next[index+1] = true
			default:
				if patternRunes[index] == letter {
					next[index+1] = true
				}
			}
		}

		// A trailing star may absorb every remaining character.
		for index := len(patternRunes) - 1; index >= 0; index-- {
			if next[index] && patternRunes[index] == '*' {
				next[index+1] = true
			}
		}

		matched = next
	}

	return matched[len(patternRunes)]
}

func prefixMatches(pattern []string, name []string) bool {
	if len(pattern) > len(name) {
		return false
	}

	for index := range pattern {
		if !segmentMatch(pattern[index], name[index]) {
			return false
		}
	}

	return true
}

type compiled struct {
	rule Rule

	volume string

	volumeAll bool

	segments []string

	root bool
}

func (compiled compiled) covers(volume string, name []string) bool {
	if !compiled.volumeAll && compiled.volume != volume {
		return false
	}

	if compiled.root {
		return true
	}

	// A rule protects its path and every descendant, so matching a prefix of the name is enough.
	if len(name) < len(compiled.segments) {
		return false
	}

	return prefixMatches(compiled.segments, name[:len(compiled.segments)])
}

func (compiled compiled) intersects(volume string, name []string) bool {
	if compiled.covers(volume, name) {
		return true
	}

	if !compiled.volumeAll && compiled.volume != volume {
		return false
	}

	if compiled.root || len(compiled.segments) <= len(name) {
		return false
	}

	return prefixMatches(name, compiled.segments)
}

// Set is a compiled group of rules. A zero Set protects nothing.
type Set struct {
	rules []compiled
}

// New compiles rules. An invalid rule is an error rather than silently ignored, because a broken protection must not
// become an open door.
func New(rules []Rule) (*Set, error) {
	set := &Set{rules: make([]compiled, 0, len(rules))}

	for _, rule := range rules {
		pattern := Pattern{Volume: rule.Volume, Path: rule.Path}
		if err := Validate(pattern); err != nil {
			return nil, err
		}

		segments, root, err := splitPattern(rule.Path)
		if err != nil {
			return nil, err
		}

		set.rules = append(set.rules, compiled{
			rule: rule, volume: strings.ToLower(rule.Volume), volumeAll: rule.Volume == "*",
			segments: segments, root: root,
		})
	}

	return set, nil
}

// Empty reports whether no rule protects anything.
func (set *Set) Empty() bool {
	return set == nil || len(set.rules) == 0
}

// Match returns the first rule that protects the path. A path beneath a protected directory is protected.
func (set *Set) Match(volume string, name string) (Rule, bool) {
	if set.Empty() {
		return Rule{}, false
	}

	foldedVolume := strings.ToLower(volume)
	segments := canonical(name)

	for _, rule := range set.rules {
		if rule.covers(foldedVolume, segments) {
			return rule.rule, true
		}
	}

	return Rule{}, false
}

// Overlaps returns the first rule that could protect the path or anything beneath it. It refuses operations on a
// folder that contains protected data as well as on protected data itself.
func (set *Set) Overlaps(volume string, name string) (Rule, bool) {
	if set.Empty() {
		return Rule{}, false
	}

	foldedVolume := strings.ToLower(volume)
	segments := canonical(name)

	for _, rule := range set.rules {
		if rule.intersects(foldedVolume, segments) {
			return rule.rule, true
		}
	}

	return Rule{}, false
}

// Rules returns a copy of the rules the set was built from.
func (set *Set) Rules() []Rule {
	if set == nil {
		return nil
	}

	rules := make([]Rule, 0, len(set.rules))

	for _, rule := range set.rules {
		rules = append(rules, rule.rule)
	}

	return rules
}

// Combined returns the rules in a stable order, removing duplicates that have the same pattern and source.
func Combined(groups ...[]Rule) []Rule {
	var all []Rule

	for _, group := range groups {
		all = append(all, group...)
	}

	slices.SortStableFunc(all, func(left, right Rule) int {
		switch {
		case left.Volume != right.Volume:
			return strings.Compare(left.Volume, right.Volume)
		case left.Path != right.Path:
			return strings.Compare(left.Path, right.Path)
		default:
			return strings.Compare(left.Source, right.Source)
		}
	})

	return slices.CompactFunc(all, func(left, right Rule) bool {
		return left.Volume == right.Volume && left.Path == right.Path && left.Source == right.Source
	})
}
