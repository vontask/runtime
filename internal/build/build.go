// Package build reports which source a binary was built from.
package build

import (
	"regexp"
	"runtime/debug"
	"strings"
)

// Release builds set these with -ldflags "-X github.com/vontask/runtime/internal/build.version=...".
var (
	version string
	commit  string
	date    string
)

var pseudoVersion = regexp.MustCompile(`\d{14}-([0-9a-f]{12})`)

type details struct {
	version string
	commit  string
	date    string
}

var current = resolve(details{version, commit, date}, debug.ReadBuildInfo)

// Version returns the release version without a leading "v", or 0.0.0-dev+<commit>[.dirty] for other builds.
func Version() string {
	return current.version
}

// Commit returns the full source revision, or an empty string when the build did not record it.
func Commit() string {
	return current.commit
}

// Date returns the RFC 3339 time of the build or its commit, or an empty string when unknown.
func Date() string {
	return current.date
}

func resolve(linked details, read func() (*debug.BuildInfo, bool)) details {
	var revision, committed, module string
	var modified bool

	info, ok := read()

	if ok {
		module = info.Main.Version

		for _, setting := range info.Settings {
			switch setting.Key {
			case "vcs.revision":
				revision = setting.Value
			case "vcs.time":
				committed = setting.Value
			case "vcs.modified":
				modified = setting.Value == "true"
			}
		}
	}

	resolved := details{
		version: strings.TrimPrefix(linked.version, "v"),
		commit:  linked.commit,
		date:    linked.date,
	}

	if resolved.commit == "" {
		resolved.commit = revision
	}

	if resolved.date == "" {
		resolved.date = committed
	}

	if resolved.version == "" {
		resolved.version = derive(module, resolved.commit, modified)
	}

	return resolved
}

func derive(module, revision string, modified bool) string {
	pseudo := pseudoVersion.FindStringSubmatch(module)

	// A module fetched at a tag carries no VCS settings, so its module version is the only identity.
	if pseudo == nil && strings.HasPrefix(module, "v") && !strings.Contains(module, "+dirty") && !modified {
		return strings.TrimPrefix(module, "v")
	}

	if revision == "" && pseudo != nil {
		revision = pseudo[1]
	}

	if revision == "" {
		return "0.0.0-dev"
	}

	derived := "0.0.0-dev+" + revision[:min(len(revision), 7)]

	if modified {
		derived += ".dirty"
	}

	return derived
}
