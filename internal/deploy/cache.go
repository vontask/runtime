package deploy

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// Fetch downloads the content with the given digest. The cache verifies what it returns.
type Fetch func(ctx context.Context, digest string) (io.ReadCloser, error)

// Cache keeps verified content by digest for every instance on an agent. It is safe for concurrent use.
type Cache struct {
	directory string
	limit     int64
	fetch     Fetch
	retrieve  Retrieve

	// mutex guards every field below, including the usage counts in each record.
	mutex   sync.Mutex
	records map[string]*record
	total   int64
	uses    int64
}

// record describes one object. Its err and size are settled once ready is closed.
type record struct {
	ready chan struct{}
	err   error
	size  int64
	used  int64
	users int
}

// Object is an open cached file. The cache cannot evict it until it is closed.
type Object struct {
	*os.File

	release func()
}

// Close allows the object to be evicted.
func (object *Object) Close() error {
	if err := object.File.Close(); err != nil {
		return err
	}

	object.release()

	return nil
}

// NewCache indexes the objects already in directory and removes what it cannot resume. The cache evicts the least
// recently used objects once their total size exceeds limit.
func NewCache(directory string, limit int64, fetch Fetch) (*Cache, error) {
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return nil, fmt.Errorf("create object cache: %w", err)
	}

	entries, err := os.ReadDir(directory)

	if err != nil {
		return nil, fmt.Errorf("read object cache: %w", err)
	}

	cache := &Cache{directory: directory, limit: limit, fetch: fetch, records: make(map[string]*record)}
	infos := make([]os.FileInfo, 0, len(entries))

	for _, entry := range entries {
		if _, partial := parsePartial(entry.Name()); partial {
			continue
		}

		if !validDigest(entry.Name()) {
			_ = os.RemoveAll(filepath.Join(directory, entry.Name()))

			continue
		}

		if info, err := entry.Info(); err == nil {
			infos = append(infos, info)
		}
	}

	slices.SortFunc(infos, func(first, second os.FileInfo) int {
		return first.ModTime().Compare(second.ModTime())
	})

	settled := make(chan struct{})

	close(settled)

	for _, info := range infos {
		cache.uses++
		cache.total += info.Size()
		cache.records[info.Name()] = &record{ready: settled, size: info.Size(), used: cache.uses}
	}

	cache.evict()
	cache.prune()

	return cache, nil
}

// Open returns the object, downloading it first when necessary. Concurrent callers for one digest share a download.
func (cache *Cache) Open(ctx context.Context, digest string, size int64) (*Object, error) {
	return cache.open(ctx, digest, size, cache.download)
}

// supply stores verified content under its digest.
type supply func(ctx context.Context, digest string, size int64) error

func (cache *Cache) open(ctx context.Context, digest string, size int64, obtain supply) (*Object, error) {
	if !validDigest(digest) || size < 0 {
		return nil, fmt.Errorf("%w: invalid object reference %q", ErrInvalid, digest)
	}

	for {
		current, exists := cache.claim(digest)

		if !exists {
			cache.load(ctx, digest, size, current, obtain)
		}

		select {
		case <-ctx.Done():
			cache.settle(current)

			return nil, ctx.Err()
		case <-current.ready:
		}

		if err := current.err; err != nil {
			cache.settle(current)

			// Another caller's cancellation says nothing about this one.
			if exists && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
				continue
			}

			return nil, err
		}

		if current.size != size {
			cache.settle(current)

			return nil, fmt.Errorf("%w: object %s has %d bytes, expected %d", ErrInvalid, digest, current.size, size)
		}

		file, err := os.Open(cache.locate(digest))

		if err == nil {
			instant := time.Now()

			// The modification time carries the eviction order across a restart. Losing it costs a download at worst.
			_ = os.Chtimes(file.Name(), instant, instant)

			return &Object{File: file, release: func() { cache.settle(current) }}, nil
		}

		cache.settle(current)

		if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("open cached object: %w", err)
		}

		cache.discard(digest, current)
	}
}

// Forget removes an object whose content no longer matches its digest, so the next Open downloads it again.
func (cache *Cache) Forget(digest string) {
	cache.mutex.Lock()

	current := cache.records[digest]

	cache.mutex.Unlock()

	if current != nil {
		cache.discard(digest, current)
	}
}

func (cache *Cache) claim(digest string) (*record, bool) {
	cache.mutex.Lock()

	defer cache.mutex.Unlock()

	current, exists := cache.records[digest]

	if !exists {
		current = &record{ready: make(chan struct{})}
		cache.records[digest] = current
	}

	cache.uses++
	current.used = cache.uses
	current.users++

	return current, exists
}

func (cache *Cache) settle(current *record) {
	cache.mutex.Lock()

	defer cache.mutex.Unlock()

	current.users--

	cache.evict()
}

func (cache *Cache) discard(digest string, current *record) {
	cache.mutex.Lock()

	defer cache.mutex.Unlock()

	if cache.records[digest] != current {
		return
	}

	select {
	case <-current.ready:
	default:
		// Another caller is already downloading a replacement.
		return
	}

	delete(cache.records, digest)

	cache.total -= current.size

	_ = os.Remove(cache.locate(digest))
}

// evict requires the mutex, except during construction. Objects in use may keep the cache above its limit.
func (cache *Cache) evict() {
	if cache.total <= cache.limit {
		return
	}

	var idle []string

	for digest, current := range cache.records {
		if current.users == 0 {
			idle = append(idle, digest)
		}
	}

	slices.SortFunc(idle, func(first, second string) int {
		return cmp.Compare(cache.records[first].used, cache.records[second].used)
	})

	for _, digest := range idle {
		if cache.total <= cache.limit {
			return
		}

		if err := os.Remove(cache.locate(digest)); err != nil && !errors.Is(err, os.ErrNotExist) {
			continue
		}

		cache.total -= cache.records[digest].size

		delete(cache.records, digest)
	}
}

func (cache *Cache) load(ctx context.Context, digest string, size int64, current *record, obtain supply) {
	cache.reserve(size)

	err := obtain(ctx, digest, size)

	cache.mutex.Lock()

	defer cache.mutex.Unlock()

	if err != nil {
		current.err = err
		cache.total -= size

		delete(cache.records, digest)
	} else {
		current.size = size
	}

	close(current.ready)
}

// reserve makes room before the bytes arrive, so that a large download does not first exceed the limit.
func (cache *Cache) reserve(size int64) {
	cache.mutex.Lock()

	defer cache.mutex.Unlock()

	cache.total += size

	cache.evict()
}

func (cache *Cache) download(ctx context.Context, digest string, size int64) error {
	body, err := cache.fetch(ctx, digest)

	if err != nil {
		return fmt.Errorf("download object %s: %w", digest, err)
	}

	defer body.Close()

	file, err := os.CreateTemp(cache.directory, "download-*.part")

	if err != nil {
		return fmt.Errorf("create object: %w", err)
	}

	defer os.Remove(file.Name())

	hash := sha256.New()

	// One extra byte is enough to detect an oversized response without storing it.
	count, err := io.Copy(io.MultiWriter(file, hash), io.LimitReader(body, size+1))

	if err == nil && (count != size || hex.EncodeToString(hash.Sum(nil)) != digest) {
		err = ErrMismatch
	}

	if err == nil {
		err = file.Sync()
	}

	if closing := file.Close(); err == nil {
		err = closing
	}

	if err == nil {
		err = os.Rename(file.Name(), cache.locate(digest))
	}

	if err != nil {
		return fmt.Errorf("download object %s: %w", digest, err)
	}

	return nil
}

func (cache *Cache) locate(digest string) string {
	return filepath.Join(cache.directory, digest)
}

func validDigest(digest string) bool {
	if len(digest) != sha256.Size*2 {
		return false
	}

	for _, letter := range digest {
		if (letter < '0' || letter > '9') && (letter < 'a' || letter > 'f') {
			return false
		}
	}

	return true
}
