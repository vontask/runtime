package extension

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/Masterminds/semver/v3"
)

const (
	maxVersionLength = 128
	maxRangeLength   = 256
	maxRangeClauses  = 32
)

// prereleasePattern finds a comparator that names a prerelease, such as >=0.1.0-alpha.2. A hyphen range has spaces
// around its hyphen and does not match.
var prereleasePattern = regexp.MustCompile(`[0-9xX*]-[0-9A-Za-z]`)

// Version is one strict semantic version.
type Version struct {
	parsed *semver.Version
}

// ParseVersion parses a strict semantic version such as 1.4.2 or 2.0.0-rc.1.
func ParseVersion(text string) (Version, error) {
	if text == "" {
		return Version{}, fmt.Errorf("version is required")
	}

	if len(text) > maxVersionLength {
		return Version{}, fmt.Errorf("version is longer than %d characters", maxVersionLength)
	}

	parsed, err := semver.StrictNewVersion(text)

	if err != nil {
		return Version{}, fmt.Errorf("version %q is not a semantic version: %w", text, err)
	}

	return Version{parsed: parsed}, nil
}

// String returns the canonical version text, or the empty string for a zero Version.
func (version Version) String() string {
	if version.parsed == nil {
		return ""
	}

	return version.parsed.Original()
}

// Valid reports whether the version was parsed.
func (version Version) Valid() bool {
	return version.parsed != nil
}

// Compare orders two versions by semantic version precedence, ignoring build metadata.
func (version Version) Compare(other Version) int {
	if version.parsed == nil || other.parsed == nil {
		return 0
	}

	return version.parsed.Compare(other.parsed)
}

// Major returns the major version number.
func (version Version) Major() uint64 {
	if version.parsed == nil {
		return 0
	}

	return version.parsed.Major()
}

// Minor returns the minor version number.
func (version Version) Minor() uint64 {
	if version.parsed == nil {
		return 0
	}

	return version.parsed.Minor()
}

// Patch returns the patch version number.
func (version Version) Patch() uint64 {
	if version.parsed == nil {
		return 0
	}

	return version.parsed.Patch()
}

// Prerelease returns the prerelease suffix without the leading hyphen.
func (version Version) Prerelease() string {
	if version.parsed == nil {
		return ""
	}

	return version.parsed.Prerelease()
}

// Metadata returns the build metadata without the leading plus sign.
func (version Version) Metadata() string {
	if version.parsed == nil {
		return ""
	}

	return version.parsed.Metadata()
}

// Range is a parsed semantic version range using ^, ~, comparisons, exact versions, and ||.
type Range struct {
	text        string
	constraints *semver.Constraints
}

// ParseRange parses a semantic version range. Clauses are joined with || for alternatives.
func ParseRange(text string) (Range, error) {
	if text == "" {
		return Range{}, fmt.Errorf("version range is required")
	}

	if len(text) > maxRangeLength {
		return Range{}, fmt.Errorf("version range is longer than %d characters", maxRangeLength)
	}

	clauses := strings.Split(text, "||")

	if len(clauses) > maxRangeClauses {
		return Range{}, fmt.Errorf("version range has more than %d alternatives", maxRangeClauses)
	}

	for _, clause := range clauses {
		if strings.TrimSpace(clause) == "" {
			return Range{}, fmt.Errorf("version range has an empty alternative")
		}
	}

	constraints, err := semver.NewConstraint(text)

	if err != nil {
		return Range{}, fmt.Errorf("version range %q is not valid: %w", text, err)
	}

	return Range{text: text, constraints: constraints}, nil
}

// String returns the original range text.
func (versionRange Range) String() string {
	return versionRange.text
}

// Valid reports whether the range was parsed.
func (versionRange Range) Valid() bool {
	return versionRange.constraints != nil
}

// Matches reports whether version satisfies the range.
func (versionRange Range) Matches(version Version) bool {
	if versionRange.constraints == nil || version.parsed == nil {
		return false
	}

	return versionRange.constraints.Check(version.parsed)
}

// MatchesServerVersion reports whether a server of this version satisfies the range. Semantic version ranges leave out
// prereleases, so a prerelease server also satisfies a range that admits the release it leads to. A range that names a
// prerelease itself is compared exactly.
func (versionRange Range) MatchesServerVersion(server Version) bool {
	if versionRange.Matches(server) {
		return true
	}

	if server.Prerelease() == "" || prereleasePattern.MatchString(versionRange.text) {
		return false
	}

	release := semver.New(server.Major(), server.Minor(), server.Patch(), "", "")

	return versionRange.Matches(Version{parsed: release})
}
