// Package asset stores large immutable files outside the database, on a local filesystem or in S3-compatible storage.
package asset

import (
	"context"
	"errors"
	"io"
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

	// Locate returns a short-lived address that reads one object, or an empty one when only Open can read it. A name
	// asks browsers to save the object under it. The address is a credential, so it must never be logged.
	Locate(ctx context.Context, key string, name string) (string, error)

	// Discard removes an object and every trace of an unfinished upload to its key. Removing nothing succeeds.
	Discard(ctx context.Context, key string) error
}
