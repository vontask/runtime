package deploy

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	partialSuffix = ".part"

	// partialAge is how long an interrupted download can be resumed.
	partialAge = 7 * 24 * time.Hour

	// barren is how many connections in a row may fail without meaningful progress.
	barren = 5

	// progress is the least that a connection must deliver to count as progress.
	progress = 1 << 20
)

// Retrieve opens the asset with the given digest from an offset. It retries opening by itself. The cache resumes after
// a body that ends early, and verifies what it received.
type Retrieve func(ctx context.Context, digest string, offset int64) (io.ReadCloser, error)

// Extend lets the cache hold assets. Call it before the first OpenAsset.
func (cache *Cache) Extend(retrieve Retrieve) {
	cache.retrieve = retrieve
}

// OpenAsset is Open for assets, whose interrupted downloads are kept and resumed, also after a restart.
func (cache *Cache) OpenAsset(ctx context.Context, digest string, size int64) (*Object, error) {
	return cache.open(ctx, digest, size, cache.collect)
}

func (cache *Cache) collect(ctx context.Context, digest string, size int64) error {
	if cache.retrieve == nil {
		return fmt.Errorf("%w: this agent cannot download assets", ErrInvalid)
	}

	cache.mutex.Lock()
	cache.prune()
	cache.mutex.Unlock()

	target := cache.locate(digest) + partialSuffix
	file, err := os.OpenFile(target, os.O_CREATE|os.O_RDWR, 0o600)

	if err != nil {
		return fmt.Errorf("create asset: %w", err)
	}

	err = cache.assemble(ctx, file, digest, size)

	if err == nil {
		err = file.Sync()
	}

	if closing := file.Close(); err == nil {
		err = closing
	}

	if err == nil {
		err = os.Rename(target, cache.locate(digest))
	}

	if errors.Is(err, ErrMismatch) {
		_ = os.Remove(target)
	}

	if err != nil {
		return fmt.Errorf("download asset %s: %w", digest, err)
	}

	return nil
}

// assemble completes the file. What an earlier attempt left is hashed again, because a crash may have torn it.
func (cache *Cache) assemble(ctx context.Context, file *os.File, digest string, size int64) error {
	sum := sha256.New()
	offset, err := io.Copy(sum, contextual{ctx: ctx, source: file})

	if err != nil {
		return fmt.Errorf("read partial asset: %w", err)
	}

	resumed := offset > 0

	for {
		if offset <= size {
			if err := cache.receive(ctx, file, sum, digest, offset, size); err != nil {
				return err
			}

			if hex.EncodeToString(sum.Sum(nil)) == digest {
				return nil
			}
		}

		if !resumed {
			return ErrMismatch
		}

		// The part left by the earlier attempt may be what is wrong, so it earns one download from the beginning.
		resumed = false
		offset = 0

		sum.Reset()

		if err := file.Truncate(0); err != nil {
			return err
		}

		if _, err := file.Seek(0, io.SeekStart); err != nil {
			return err
		}
	}
}

// receive appends the rest of the asset, over as many connections as it takes while they make progress.
func (cache *Cache) receive(
	ctx context.Context,
	file *os.File,
	sum hash.Hash,
	digest string,
	offset int64,
	size int64,
) error {
	target := &sink{file: file, sum: sum}
	failures := 0

	for offset < size {
		body, err := cache.retrieve(ctx, digest, offset)

		if err != nil {
			return err
		}

		count, err := io.Copy(target, io.LimitReader(body, size-offset))

		_ = body.Close()

		offset += count

		if target.err != nil {
			return target.err
		}

		if err := ctx.Err(); err != nil {
			return err
		}

		if offset == size {
			break
		}

		if err == nil {
			err = io.ErrUnexpectedEOF
		}

		failures++

		if count >= progress {
			failures = 0
		}

		if failures == barren {
			return err
		}
	}

	return nil
}

// sink keeps the digest in step with the file, and tells a failure of the disk from one of the network.
type sink struct {
	file *os.File

	sum hash.Hash

	err error
}

func (sink *sink) Write(content []byte) (int, error) {
	count, err := sink.file.Write(content)

	_, _ = sink.sum.Write(content[:count])

	sink.err = err

	return count, err
}

// contextual ends a long local read when the context does.
type contextual struct {
	ctx context.Context

	source io.Reader
}

func (reader contextual) Read(content []byte) (int, error) {
	if err := reader.ctx.Err(); err != nil {
		return 0, err
	}

	return reader.source.Read(content)
}

// prune removes interrupted downloads that are too old or that no longer fit beside the objects, oldest first. It
// requires the mutex, except during construction.
func (cache *Cache) prune() {
	entries, err := os.ReadDir(cache.directory)

	if err != nil {
		return
	}

	var partials []os.FileInfo

	for _, entry := range entries {
		digest, partial := parsePartial(entry.Name())

		if !partial {
			continue
		}

		// A record without an object means that the download is running, and its size is already reserved.
		if current := cache.records[digest]; current != nil && !current.settled() {
			continue
		}

		if info, err := entry.Info(); err == nil {
			partials = append(partials, info)
		}
	}

	slices.SortFunc(partials, func(first, second os.FileInfo) int {
		return second.ModTime().Compare(first.ModTime())
	})

	total := cache.total

	for _, info := range partials {
		total += info.Size()

		if total > cache.limit || time.Since(info.ModTime()) > partialAge {
			_ = os.Remove(filepath.Join(cache.directory, info.Name()))
		}
	}
}

// remaining returns how many bytes of an object still have to be downloaded.
func (cache *Cache) remaining(digest string, size int64) int64 {
	cache.mutex.Lock()

	defer cache.mutex.Unlock()

	if current := cache.records[digest]; current != nil && current.settled() {
		return 0
	}

	info, err := os.Stat(cache.locate(digest) + partialSuffix)

	if err != nil {
		return size
	}

	return max(0, size-info.Size())
}

func (record *record) settled() bool {
	select {
	case <-record.ready:
		return true
	default:
		return false
	}
}

func parsePartial(name string) (string, bool) {
	digest, found := strings.CutSuffix(name, partialSuffix)

	return digest, found && validDigest(digest)
}
