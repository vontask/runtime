package extensions

import (
	"container/list"
	"sync"

	"github.com/vontask/runtime/internal/extension"
)

type cacheEntry struct {
	digest  string
	archive *extension.Archive
	element *list.Element
}

type archiveCache struct {
	mutex   sync.Mutex
	limit   int
	current int
	entries map[string]*cacheEntry
	order   *list.List
}

func newArchiveCache(limit int) *archiveCache {
	return &archiveCache{limit: limit, entries: map[string]*cacheEntry{}, order: list.New()}
}

func (cache *archiveCache) fetch(digest string) (*extension.Archive, bool) {
	cache.mutex.Lock()

	defer cache.mutex.Unlock()

	entry, found := cache.entries[digest]

	if !found {
		return nil, false
	}

	cache.order.MoveToFront(entry.element)

	return entry.archive, true
}

func (cache *archiveCache) store(digest string, archive *extension.Archive) {
	size := archive.SizeBytes

	if size <= 0 || size > cache.limit {
		return
	}

	cache.mutex.Lock()

	defer cache.mutex.Unlock()

	if existing, found := cache.entries[digest]; found {
		cache.order.MoveToFront(existing.element)

		return
	}

	for cache.current+size > cache.limit {
		oldest := cache.order.Back()

		if oldest == nil {
			break
		}

		entry := oldest.Value.(*cacheEntry)

		cache.order.Remove(oldest)

		delete(cache.entries, entry.digest)

		cache.current -= entry.archive.SizeBytes
	}

	entry := &cacheEntry{digest: digest, archive: archive}
	entry.element = cache.order.PushFront(entry)
	cache.entries[digest] = entry
	cache.current += size
}
