package dispatch

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/extension"
	"github.com/vontask/runtime/internal/extension/host"
)

var errNoBackend = errors.New("the plugin has no backend")

type moduleKey struct {
	activation uuid.UUID
	version    uuid.UUID
	digest     string
	state      string
	limits     host.Limits
}

type managedModule struct {
	key      moduleKey
	module   *host.Module
	refs     int
	retired  bool
	lastUsed time.Time
}

type moduleCache struct {
	runtime *host.Runtime
	idle    time.Duration

	mu        sync.Mutex
	entries   map[uuid.UUID]*managedModule
	openLocks map[uuid.UUID]*sync.Mutex
}

func newModuleCache(runtime *host.Runtime, idle time.Duration) *moduleCache {
	if idle <= 0 {
		idle = defaultIdle
	}

	return &moduleCache{
		runtime: runtime, idle: idle,
		entries:   make(map[uuid.UUID]*managedModule),
		openLocks: make(map[uuid.UUID]*sync.Mutex),
	}
}

func limitsFor(manifest *extension.Manifest) host.Limits {
	limits := host.DefaultLimits()

	if manifest.Requests != nil {
		limits.MemoryBytes = int(manifest.Requests.EffectiveMemoryBytes())
		limits.CallDeadline = manifest.Requests.EffectiveDeadline()
	}

	return limits
}

func keyFor(act activation) moduleKey {
	return moduleKey{
		activation: act.ID, version: act.VersionID, digest: act.Digest, state: act.State,
		limits: limitsFor(&act.Manifest),
	}
}

func (cache *moduleCache) lockFor(activation uuid.UUID) *sync.Mutex {
	cache.mu.Lock()
	defer cache.mu.Unlock()

	lock := cache.openLocks[activation]
	if lock == nil {
		lock = &sync.Mutex{}
		cache.openLocks[activation] = lock
	}

	return lock
}

// Acquire returns a shared module for the activation's current version and state, opening it on first use. The
// returned release function must be called when the invocation ends.
func (cache *moduleCache) Acquire(
	ctx context.Context,
	act activation,
	load func(context.Context, activation) ([]byte, error),
) (*host.Module, func(), error) {
	key := keyFor(act)

	cache.mu.Lock()
	if entry := cache.entries[act.ID]; entry != nil && entry.key == key && !entry.retired {
		entry.refs++
		entry.lastUsed = time.Now()
		module := entry.module
		cache.mu.Unlock()

		return module, func() { cache.release(entry, ctx) }, nil
	}
	cache.mu.Unlock()

	lock := cache.lockFor(act.ID)
	lock.Lock()
	defer lock.Unlock()

	cache.mu.Lock()
	if entry := cache.entries[act.ID]; entry != nil && entry.key == key && !entry.retired {
		entry.refs++
		entry.lastUsed = time.Now()
		module := entry.module
		cache.mu.Unlock()

		return module, func() { cache.release(entry, ctx) }, nil
	}
	cache.mu.Unlock()

	var old *managedModule
	cache.mu.Lock()
	if entry := cache.entries[act.ID]; entry != nil {
		old = entry
		entry.retired = true
		delete(cache.entries, act.ID)
	}
	cache.mu.Unlock()

	if old != nil && old.refs == 0 {
		_ = old.module.Close(context.WithoutCancel(ctx))
	}

	wasm, err := load(ctx, act)
	if err != nil {
		return nil, nil, err
	}

	openCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	module, err := cache.runtime.Open(openCtx, wasm, key.limits)
	if err != nil {
		return nil, nil, err
	}

	entry := &managedModule{key: key, module: module, refs: 1, lastUsed: time.Now()}

	cache.mu.Lock()
	cache.entries[act.ID] = entry
	cache.mu.Unlock()

	return module, func() { cache.release(entry, ctx) }, nil
}

func (cache *moduleCache) release(entry *managedModule, ctx context.Context) {
	cache.mu.Lock()
	entry.refs--
	closing := entry.retired && entry.refs == 0
	if closing {
		entry.retired = false
	}
	cache.mu.Unlock()

	if closing {
		_ = entry.module.Close(context.WithoutCancel(ctx))
	}
}

// EvictIdle closes modules that no invocation has used for the idle interval.
func (cache *moduleCache) EvictIdle(ctx context.Context) {
	now := time.Now()
	cutoff := now.Add(-cache.idle)

	var closing []*managedModule

	cache.mu.Lock()
	for id, entry := range cache.entries {
		if entry.refs == 0 && entry.lastUsed.Before(cutoff) {
			entry.retired = true
			delete(cache.entries, id)
			closing = append(closing, entry)
		}
	}
	cache.mu.Unlock()

	for _, entry := range closing {
		_ = entry.module.Close(context.WithoutCancel(ctx))
	}
}

// CloseAll retires every cached module and closes those with no invocation in flight.
func (cache *moduleCache) CloseAll(ctx context.Context) error {
	cache.mu.Lock()
	closing := make([]*managedModule, 0, len(cache.entries))
	for id, entry := range cache.entries {
		entry.retired = true
		delete(cache.entries, id)
		if entry.refs == 0 {
			closing = append(closing, entry)
		}
	}
	cache.mu.Unlock()

	for _, entry := range closing {
		_ = entry.module.Close(context.WithoutCancel(ctx))
	}

	return nil
}

func (cache *moduleCache) loaded() int {
	cache.mu.Lock()
	defer cache.mu.Unlock()

	return len(cache.entries)
}

func (service *Service) loadWasm(ctx context.Context, act activation) ([]byte, error) {
	if act.Manifest.Backend == "" {
		return nil, errNoBackend
	}

	rows, err := service.pool.Query(
		ctx, "SELECT content FROM extension_package_chunks WHERE version_id = $1 ORDER BY position", act.VersionID,
	)
	if err != nil {
		return nil, fmt.Errorf("read backend archive: %w", err)
	}

	var content []byte
	for rows.Next() {
		var chunk []byte
		if err := rows.Scan(&chunk); err != nil {
			rows.Close()

			return nil, fmt.Errorf("read backend archive: %w", err)
		}

		if len(content)+len(chunk) > extension.MaxArchiveBytes {
			rows.Close()

			return nil, fmt.Errorf("backend archive is larger than %d bytes", extension.MaxArchiveBytes)
		}

		content = append(content, chunk...)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read backend archive: %w", err)
	}

	if len(content) == 0 {
		return nil, fmt.Errorf("backend archive is missing")
	}

	archive, err := extension.OpenArchive(content)
	if err != nil {
		return nil, fmt.Errorf("open backend archive: %w", err)
	}

	backend, found := archive.File(archive.Manifest.Backend)
	if !found {
		return nil, fmt.Errorf("backend file %q is missing", archive.Manifest.Backend)
	}

	return backend, nil
}
