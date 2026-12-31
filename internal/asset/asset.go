// Package asset stores large immutable files outside the database, on a local filesystem or in S3-compatible storage.
package asset

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"
)

// Purpose is one use of storage. Each has its own credentials and keys.
type Purpose string

// The names are part of object keys, so they never change.
const (
	PurposeAssets Purpose = "assets"

	PurposeTransfers Purpose = "transfers"

	PurposeBackups Purpose = "backups"

	// PurposeImports only reads what another system stored.
	PurposeImports Purpose = "imports"
)

// ErrMissing reports an object that the store does not hold.
var ErrMissing = errors.New("asset content is missing")

// Part is one consecutive piece of an upload. Numbers start at one, and every part but the last has the same size.
type Part struct {
	Key string

	Session string

	Number int

	Offset int64
}

// Whole describes a finished upload. Tags holds what Write returned for each part, in order.
type Whole struct {
	Key string

	Session string

	Tags []string

	Size int64
}

// Store holds objects under keys that are never reused for other content. The caller verifies digests, prevents
// concurrent writes to one key, and remembers sessions and tags.
type Store interface {
	// Begin prepares an upload and returns the session its parts need.
	Begin(ctx context.Context, key string) (string, error)

	// Write makes one part durable. Writing the same part again replaces it.
	Write(ctx context.Context, part Part, content []byte) (string, error)

	// Finish makes the object visible in one step. Repeating it after a lost response succeeds.
	Finish(ctx context.Context, whole Whole) error

	// Open reads an object from an offset.
	Open(ctx context.Context, key string, offset int64) (io.ReadCloser, error)

	// Measure returns the size of a finished object, or ErrMissing.
	Measure(ctx context.Context, key string) (int64, error)

	// Locate returns a short-lived address that reads one object, or an empty one when only Open can read it. A name
	// asks browsers to save the object under it. The address is a credential, so it must never be logged.
	Locate(ctx context.Context, key string, name string) (string, error)

	// Discard removes an object and every trace of an unfinished upload to its key. Removing nothing succeeds.
	Discard(ctx context.Context, key string) error
}

// Backend is a store that can also be examined as a whole. Only the storage profiles use it.
type Backend interface {
	Store

	// Save stores a small object in one step and leaves an existing one alone where the store can tell.
	Save(ctx context.Context, key string, content []byte) error

	// Walk passes the keys of finished objects below a prefix in batches. An error from visit ends it.
	Walk(ctx context.Context, prefix string, visit func(keys []string) error) error

	// Refresh reads changed credentials and reports whether there were any.
	Refresh() (bool, error)

	// Probe tests what the store can do, below a key that nothing else uses.
	Probe(ctx context.Context, key string) Report

	// Sample tests that existing objects can be listed and read. It writes nothing.
	Sample(ctx context.Context) Report
}

// ReadSecret reads a secret from a file. The error never contains the path, which may be a secret put in its place.
func ReadSecret(path string) (string, error) {
	if path == "" {
		return "", errors.New("a file is required")
	}

	content, err := os.ReadFile(path)

	var failure *fs.PathError

	if errors.As(err, &failure) {
		return "", failure.Err
	}

	if err != nil {
		return "", errors.New("the file cannot be read")
	}

	secret := strings.TrimSpace(string(content))

	if secret == "" {
		return "", errors.New("the file is empty")
	}

	return secret, nil
}
