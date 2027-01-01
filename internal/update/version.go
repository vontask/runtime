// Package update describes the releases of Runtime: how their versions compare, what their manifests contain, and how a
// release is proved to be genuine. It also defines the files that a component exchanges with its updater.
package update

import (
	"cmp"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Channel is a stream of releases that an installation can follow.
type Channel string

const (
	ChannelStable Channel = "stable"

	ChannelBeta Channel = "beta"

	ChannelAlpha Channel = "alpha"
)

// Policy says which releases are installed without a request.
type Policy string

const (
	PolicyOff Policy = "off"

	PolicyPatch Policy = "patch"

	PolicyMinor Policy = "minor"

	PolicyAll Policy = "all"
)

const number = `(0|[1-9][0-9]{0,8})`

var versionPattern = regexp.MustCompile(
	`^` + number + `\.` + number + `\.` + number + `(?:-(alpha|beta|rc)\.` + number + `)?$`,
)

// Version is a released version. Its zero value is no version.
type Version struct {
	major int
	minor int
	patch int

	// suffix is alpha, beta, rc, or empty. The names sort in the order of their precedence.
	suffix string
	serial int
}

// ParseVersion accepts only versions that Runtime releases. A development build is not one of them.
func ParseVersion(text string) (Version, error) {
	parts := versionPattern.FindStringSubmatch(text)

	if parts == nil {
		return Version{}, fmt.Errorf("%q is not a version such as 1.2.3 or 1.2.3-beta.1", text)
	}

	var numbers [4]int

	for index, part := range []string{parts[1], parts[2], parts[3], cmp.Or(parts[5], "0")} {
		value, err := strconv.Atoi(part)

		if err != nil {
			return Version{}, fmt.Errorf("read version %q: %w", text, err)
		}

		numbers[index] = value
	}

	return Version{
		major: numbers[0], minor: numbers[1], patch: numbers[2], suffix: parts[4], serial: numbers[3],
	}, nil
}

func (version Version) String() string {
	var text strings.Builder

	fmt.Fprintf(&text, "%d.%d.%d", version.major, version.minor, version.patch)

	if version.suffix != "" {
		fmt.Fprintf(&text, "-%s.%d", version.suffix, version.serial)
	}

	return text.String()
}

// Compare follows the precedence of Semantic Versioning, so a version comes after its pre-releases.
func (version Version) Compare(other Version) int {
	order := cmp.Or(
		cmp.Compare(version.major, other.major),
		cmp.Compare(version.minor, other.minor),
		cmp.Compare(version.patch, other.patch),
	)

	if order != 0 {
		return order
	}

	if version.suffix == "" || other.suffix == "" {
		return cmp.Compare(len(other.suffix), len(version.suffix))
	}

	return cmp.Or(cmp.Compare(version.suffix, other.suffix), cmp.Compare(version.serial, other.serial))
}

// Channel returns where the version is published.
func (version Version) Channel() Channel {
	switch version.suffix {
	case "":
		return ChannelStable
	case "alpha":
		return ChannelAlpha
	default:
		return ChannelBeta
	}
}

// Offers reports whether an installation on the channel is offered a release of another.
func (channel Channel) Offers(other Channel) bool {
	switch channel {
	case ChannelAlpha:
		return true
	case ChannelBeta:
		return other != ChannelAlpha
	default:
		return other == ChannelStable
	}
}

// Admits reports whether the policy installs a higher version without a request.
func (policy Policy) Admits(from Version, to Version) bool {
	if to.Compare(from) <= 0 {
		return false
	}

	switch policy {
	case PolicyAll:
		return true
	case PolicyMinor:
		return to.major == from.major
	case PolicyPatch:
		return to.major == from.major && to.minor == from.minor
	default:
		return false
	}
}
