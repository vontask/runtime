// Package release defines the immutable result of resolving configuration for one application and environment.
package release

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Format identifies the manifest layout. Agents refuse a format they do not know.
const Format = 1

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

	Environment map[string]string `json:"environment,omitempty"`

	Ports []Port `json:"ports,omitempty"`

	// Mount is the absolute path where the instance's files appear inside the application.
	Mount string `json:"mount,omitempty"`

	Resources Resources `json:"resources,omitzero"`

	Readiness Readiness `json:"readiness,omitzero"`

	// StopSeconds is the time allowed for a graceful stop. Zero uses the provider's default.
	StopSeconds int `json:"stopSeconds,omitempty"`

	// Live allows promotion while the application is running.
	Live bool `json:"live,omitempty"`
}

// Port publishes an application port. A zero Host asks the provider to choose one.
type Port struct {
	Name string `json:"name"`

	Container int `json:"container"`

	Host int `json:"host,omitempty"`

	Protocol string `json:"protocol,omitempty"`
}

// Resources are reserved during placement. Zero means unspecified and reserves nothing.
type Resources struct {
	MemoryBytes int64 `json:"memoryBytes,omitempty"`

	CPUMillis int64 `json:"cpuMillis,omitempty"`
}

// Readiness decides when a started application counts as ready. Kind is running, tcp, or http.
// An empty kind means running.
type Readiness struct {
	Kind string `json:"kind,omitempty"`

	Port string `json:"port,omitempty"`

	Path string `json:"path,omitempty"`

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
