package sftp

import (
	"errors"
	"io"
	"net/http"
	"os"
	"path"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/fault"
)

type locationKind int

const (
	locRoot locationKind = iota
	locWorkspaces
	locWorkspace
	locInstances
	locInstance
	locReal
	locVolumes
)

// location is a path in the SFTP namespace. Real paths name a file or folder in an instance's live directory or in
// one of its volumes.
type location struct {
	kind locationKind

	workspaceSlug string

	instance uuid.UUID

	// volume is empty for the live directory.
	volume string

	rel string
}

func (location location) real() bool {
	return location.kind == locReal
}

// parsePath turns an SFTP path into a location. Traversal components are refused rather than cleaned away.
func parsePath(name string) (location, error) {
	if name == "" {
		name = "/"
	}

	if !strings.HasPrefix(name, "/") || strings.ContainsRune(name, '\x00') {
		return location{}, refusal(0, "invalid_path", "The path must be absolute.")
	}

	for _, component := range strings.Split(name, "/") {
		if component == ".." || component == "." {
			return location{}, refusal(0, "path_traversal", "Paths may not contain . or .. components.")
		}
	}

	cleaned := path.Clean(name)

	if strings.HasSuffix(name, "/") && cleaned != "/" {
		cleaned += "/"
	}

	trimmed := strings.TrimSuffix(strings.TrimPrefix(cleaned, "/"), "/")
	if trimmed == "" {
		return location{kind: locRoot}, nil
	}

	parts := strings.Split(trimmed, "/")
	if parts[0] != "workspaces" {
		return location{}, errNoSuchFile
	}

	switch len(parts) {
	case 1:
		return location{kind: locWorkspaces}, nil
	case 2:
		return location{kind: locWorkspace, workspaceSlug: parts[1]}, nil
	case 3:
		if parts[2] != "instances" {
			return location{}, errNoSuchFile
		}

		return location{kind: locInstances, workspaceSlug: parts[1]}, nil
	case 4:
		if parts[2] != "instances" {
			return location{}, errNoSuchFile
		}

		instance, err := uuid.Parse(parts[3])

		if err != nil {
			return location{}, errNoSuchFile
		}

		return location{kind: locInstance, workspaceSlug: parts[1], instance: instance}, nil
	}

	if parts[2] != "instances" {
		return location{}, errNoSuchFile
	}

	instance, err := uuid.Parse(parts[3])

	if err != nil {
		return location{}, errNoSuchFile
	}

	switch parts[4] {
	case "live":
		return location{
			kind: locReal, workspaceSlug: parts[1], instance: instance, rel: strings.Join(parts[5:], "/"),
		}, nil
	case "volumes":
		if len(parts) == 5 {
			return location{kind: locVolumes, workspaceSlug: parts[1], instance: instance}, nil
		}

		if parts[5] == "" {
			return location{}, errNoSuchFile
		}

		return location{
			kind: locReal, workspaceSlug: parts[1], instance: instance, volume: parts[5],
			rel: strings.Join(parts[6:], "/"),
		}, nil
	default:
		return location{}, errNoSuchFile
	}
}

// entryInfo adapts a Runtime file entry to the os.FileInfo that an SFTP listing carries.
type entryInfo struct {
	name    string
	size    int64
	mode    os.FileMode
	modTime time.Time
	sys     any
}

func (info entryInfo) Name() string       { return info.name }
func (info entryInfo) Size() int64        { return info.size }
func (info entryInfo) Mode() os.FileMode  { return info.mode }
func (info entryInfo) ModTime() time.Time { return info.modTime }
func (info entryInfo) IsDir() bool        { return info.mode.IsDir() }
func (info entryInfo) Sys() any           { return info.sys }

func directoryInfo(name string) entryInfo {
	return entryInfo{name: name, mode: os.ModeDir | 0o755, modTime: time.Unix(0, 0).UTC()}
}

// lister is one open directory listing. Close releases the connection's open-file slot.
type lister struct {
	entries []os.FileInfo
	release func()
}

func (listing *lister) ListAt(target []os.FileInfo, offset int64) (int, error) {
	if offset >= int64(len(listing.entries)) {
		return 0, io.EOF
	}

	count := copy(target, listing.entries[offset:])

	if offset+int64(count) >= int64(len(listing.entries)) {
		return count, io.EOF
	}

	return count, nil
}

func (listing *lister) Close() error {
	if listing.release != nil {
		listing.release()
		listing.release = nil
	}

	return nil
}

// isAbort reports whether a recovered value is net/http's private abort signal from a streaming handler.
func isAbort(value any) bool {
	err, ok := value.(error)

	return ok && errors.Is(err, http.ErrAbortHandler)
}

func translateFault(err error) error {
	var failure *fault.Error

	if errors.As(err, &failure) {
		return mapFailure(failure.Status, failure.Code)
	}

	return refusal(0, "failed", "The request could not be completed.")
}
