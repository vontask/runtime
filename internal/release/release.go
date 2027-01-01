// Package release defines the immutable result of resolving configuration for one application and environment.
package release

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Format identifies the manifest layout. Agents refuse a format they do not know.
const Format = 1

// FormatAssets adds files whose bytes are in asset storage. A manifest without any keeps Format, and so its digest.
const FormatAssets = 2

// FormatHooks adds lifecycle hooks, which an agent that does not know them must refuse instead of leaving out. Such a
// manifest may also name assets.
const FormatHooks = 3

// FormatChanges adds change hooks, which an agent that does not know them must refuse instead of leaving out. Such a
// manifest may also have everything that earlier formats add.
const FormatChanges = 8

// FormatPanel refers to the values of an instance in the units of Pterodactyl and Pelican, which an agent that does not
// supply them must refuse before anything is downloaded. Such a manifest may also have everything that earlier formats
// add.
const FormatPanel = 9

// ErrPath reports a path that cannot be written safely on every supported filesystem.
var ErrPath = errors.New("invalid path")

// Manifest contains no secret values. Its digest changes only when deployed content would change.
type Manifest struct {
	Format int `json:"format"`

	Files []File `json:"files"`

	Variables []Variable `json:"variables"`

	Workload Workload `json:"workload"`
}

// File names content by the SHA-256 digest of its bytes before substitution.
type File struct {
	Path string `json:"path"`

	Digest string `json:"digest"`

	Size int64 `json:"size"`

	Executable bool `json:"executable,omitempty"`

	Template bool `json:"template,omitempty"`

	// Asset is true when the bytes are in asset storage. Such a file is never a template.
	Asset bool `json:"asset,omitempty"`
}

// Variable holds either a public literal or a reference to one exact secret version.
type Variable struct {
	Name string `json:"name"`

	Literal *string `json:"literal,omitempty"`

	Secret *Secret `json:"secret,omitempty"`
}

// Secret identifies an immutable secret version without revealing its value.
type Secret struct {
	ID string `json:"id"`

	Version int `json:"version"`
}

// Workload describes how a provider runs the application. Providers ignore fields they cannot support only when
// their capabilities say so.
type Workload struct {
	Image string `json:"image,omitempty"`

	Command []string `json:"command,omitempty"`

	// User is a numeric user, or user and group joined by a colon, that replaces the image's own.
	User string `json:"user,omitempty"`

	Environment map[string]string `json:"environment,omitempty"`

	// PanelVariables adds the environment variables that Pterodactyl and Pelican give to every server. Resolving a
	// release writes them into the environments and clears this field, so that no manifest contains it.
	PanelVariables bool `json:"panelVariables,omitempty"`

	Ports []Port `json:"ports,omitempty"`

	// Mount is the absolute path where the instance's files appear inside the application.
	Mount string `json:"mount,omitempty"`

	Resources Resources `json:"resources,omitzero"`

	Readiness Readiness `json:"readiness,omitzero"`

	// StopSeconds is the time allowed for a graceful stop. Zero uses the provider's default.
	StopSeconds int `json:"stopSeconds,omitempty"`

	// Live allows promotion while the application is running.
	Live bool `json:"live,omitempty"`

	Hooks Hooks `json:"hooks,omitzero"`

	Rollout Rollout `json:"rollout,omitzero"`

	Limits Limits `json:"limits,omitzero"`

	Volumes []Volume `json:"volumes,omitempty"`

	Crash *Crash `json:"crash,omitempty"`

	// Install fills an empty directory, whose content then becomes part of the live files.
	Install *Procedure `json:"install,omitempty"`

	// Upgrade changes the live files and volumes once before the release that defines it first starts.
	Upgrade *Procedure `json:"upgrade,omitempty"`

	Stop Halt `json:"stop,omitzero"`

	Settings []Setting `json:"settings,omitempty"`

	Metrics *Metrics `json:"metrics,omitempty"`
}

// Port publishes an application port. A zero Host asks the provider to choose one.
type Port struct {
	Name string `json:"name"`

	Container int `json:"container"`

	Host int `json:"host,omitempty"`

	// Address is the only address of the machine that publishes the port. Every address does when it is empty.
	Address string `json:"address,omitempty"`

	Protocol string `json:"protocol,omitempty"`
}

// Resources are reserved during placement, and are the limits of a workload whose Limits name none. Zero means
// unspecified and reserves nothing.
type Resources struct {
	MemoryBytes int64 `json:"memoryBytes,omitempty"`

	CPUMillis int64 `json:"cpuMillis,omitempty"`
}

// Readiness decides when a started application counts as ready. Kind is running, tcp, http, or console.
// An empty kind means running.
type Readiness struct {
	Kind string `json:"kind,omitempty"`

	Port string `json:"port,omitempty"`

	Path string `json:"path,omitempty"`

	// Pattern is a regular expression that one line of the console output has to match.
	Pattern string `json:"pattern,omitempty"`

	TimeoutSeconds int `json:"timeoutSeconds,omitempty"`
}

// HashContent returns the lowercase hexadecimal SHA-256 digest used throughout Runtime.
func HashContent(content []byte) string {
	sum := sha256.Sum256(content)

	return hex.EncodeToString(sum[:])
}

// EncodeManifest returns the canonical encoding and its digest. Files and variables must already be sorted.
func EncodeManifest(manifest Manifest) ([]byte, string, error) {
	content, err := json.Marshal(manifest)

	if err != nil {
		return nil, "", fmt.Errorf("encode manifest: %w", err)
	}

	return content, HashContent(content), nil
}

// ValidUser accepts an empty user, which keeps the image's own. Names are refused because only the image could resolve
// them.
func ValidUser(user string) bool {
	if user == "" {
		return true
	}

	parts := strings.Split(user, ":")

	return len(parts) <= 2 && !slices.ContainsFunc(parts, func(part string) bool {
		_, err := strconv.ParseUint(part, 10, 31)

		return err != nil
	})
}

// CheckPath accepts only relative slash-separated paths outside Runtime's reserved directory.
func CheckPath(path string) error {
	if path == "" || len(path) > 1024 || !utf8.ValidString(path) {
		return fmt.Errorf("%w: %q", ErrPath, path)
	}

	if strings.ContainsAny(path, `\:*?"<>|`) || strings.ContainsFunc(path, unicode.IsControl) {
		return fmt.Errorf("%w: %q", ErrPath, path)
	}

	for index, segment := range strings.Split(path, "/") {
		if segment == "" || strings.HasSuffix(segment, ".") || strings.HasSuffix(segment, " ") {
			return fmt.Errorf("%w: %q", ErrPath, path)
		}

		if index == 0 && strings.EqualFold(segment, ".runtime") {
			return fmt.Errorf("%w: %q is reserved", ErrPath, segment)
		}
	}

	return nil
}
