package host

import (
	"container/list"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/experimental"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"

	"github.com/vontask/runtime/sdk/plugin/abi"
)

// Config configures a Runtime. Zero values take the documented defaults.
type Config struct {
	MaxConcurrentCalls int
	MaxQueuedCalls     int
	MaxCacheBytes      int

	// MaxActiveMemoryBytes bounds the sum of the guest memory limits of all
	// calls running at once, so that many concurrent calls cannot reserve more
	// memory than the server can afford.
	MaxActiveMemoryBytes int

	// CompileDeadline bounds one module compilation.
	CompileDeadline time.Duration

	Breaker BreakerConfig
	Clock   Clock
}

// Normalize fills zero fields with defaults and validates their ranges.
func (c Config) Normalize() (Config, error) {
	normalized := c

	if normalized.MaxConcurrentCalls == 0 {
		normalized.MaxConcurrentCalls = DefaultGlobalConcurrency
	}

	if normalized.MaxQueuedCalls == 0 {
		normalized.MaxQueuedCalls = DefaultGlobalQueue
	}

	if normalized.MaxCacheBytes == 0 {
		normalized.MaxCacheBytes = DefaultCacheBytes
	}

	if normalized.MaxActiveMemoryBytes == 0 {
		normalized.MaxActiveMemoryBytes = DefaultGlobalMemoryBytes
	}

	if normalized.CompileDeadline == 0 {
		normalized.CompileDeadline = DefaultCompileDeadline
	}

	if normalized.MaxConcurrentCalls < 0 || normalized.MaxConcurrentCalls > MaxGlobalConcurrency {
		return Config{}, fmt.Errorf("global concurrency is %d, allowed range is 1 to %d", normalized.MaxConcurrentCalls, MaxGlobalConcurrency)
	}

	if normalized.MaxQueuedCalls < 0 || normalized.MaxQueuedCalls > MaxGlobalQueue {
		return Config{}, fmt.Errorf("global queue is %d, allowed range is 1 to %d", normalized.MaxQueuedCalls, MaxGlobalQueue)
	}

	if normalized.MaxCacheBytes < 0 || normalized.MaxCacheBytes > MaxCacheBytes {
		return Config{}, fmt.Errorf("module cache is %d bytes, allowed range is 1 to %d", normalized.MaxCacheBytes, MaxCacheBytes)
	}

	if normalized.MaxActiveMemoryBytes < 0 || normalized.MaxActiveMemoryBytes > MaxGlobalMemoryBytes {
		return Config{}, fmt.Errorf("global active memory is %d bytes, allowed range is 1 to %d", normalized.MaxActiveMemoryBytes, MaxGlobalMemoryBytes)
	}

	if normalized.CompileDeadline < 0 || normalized.CompileDeadline > MaxCompileDeadline {
		return Config{}, fmt.Errorf("compile deadline is %s, allowed range is 1ms to %s", normalized.CompileDeadline, MaxCompileDeadline)
	}

	breaker, err := normalized.Breaker.Normalize()
	if err != nil {
		return Config{}, err
	}

	normalized.Breaker = breaker
	if normalized.Clock == nil {
		normalized.Clock = systemClock{}
	}

	return normalized, nil
}

// Runtime owns the WebAssembly engine, its bounded compiled module cache and
// the concurrency limits shared by every backend it loads. It knows nothing of
// storage, HTTP handlers or Runtime's public API; those are supplied through
// Caller.
type Runtime struct {
	config Config
	clock  Clock
	global *limiter

	mu          sync.Mutex
	closed      bool
	buckets     map[uint32]*bucket
	entries     map[cacheKey]*cacheEntry
	live        map[*cacheEntry]struct{}
	invocations map[string]*invocation
	lru         *list.List
	footprint   int
	active      map[uint64]context.CancelFunc
	inflight    int
	idle        chan struct{}
	nextID      atomic.Uint64

	compiles        chan struct{}
	compiling       map[cacheKey]*compileCall
	compileAttempts atomic.Int64
}

// maxConcurrentCompiles bounds how many distinct modules may be compiled at the same time.
const maxConcurrentCompiles = 2

type compileCall struct {
	done chan struct{}
	err  error
}

type cacheKey struct {
	digest [32]byte
	pages  uint32
}

type cacheEntry struct {
	key        cacheKey
	bucket     *bucket
	compiled   wazero.CompiledModule
	size       int
	tableBytes int64
	refs       int
	cached     bool
	destroyed  bool
	elem       *list.Element
}

type bucket struct {
	pages   uint32
	runtime wazero.Runtime
	wasi    map[string]api.FunctionDefinition
	entries int
	refs    int
	closed  bool
}

type closeAction struct {
	compiled wazero.CompiledModule
	bucket   *bucket
	closes   bool
}

// NewRuntime creates a runtime with the given configuration.
func NewRuntime(ctx context.Context, config Config) (*Runtime, error) {
	normalized, err := config.Normalize()
	if err != nil {
		return nil, err
	}

	runtime := &Runtime{
		config:      normalized,
		clock:       normalized.Clock,
		global:      newMemoryLimiter(normalized.MaxConcurrentCalls, normalized.MaxQueuedCalls, int64(normalized.MaxActiveMemoryBytes)),
		buckets:     make(map[uint32]*bucket),
		entries:     make(map[cacheKey]*cacheEntry),
		live:        make(map[*cacheEntry]struct{}),
		invocations: make(map[string]*invocation),
		lru:         list.New(),
		active:      make(map[uint64]context.CancelFunc),
		idle:        closedChannel(),
		compiles:    make(chan struct{}, maxConcurrentCompiles),
		compiling:   make(map[cacheKey]*compileCall),
	}

	return runtime, nil
}

func closedChannel() chan struct{} {
	ch := make(chan struct{})
	close(ch)

	return ch
}

// Open checks a WebAssembly backend against the v0alpha1 ABI, compiles it and
// caches the compiled module while the cache has room for its estimated
// footprint. It returns a Module that owns its own circuit breaker and
// concurrency limiter. Invalid modules are refused with an *Error.
func (r *Runtime) Open(ctx context.Context, source []byte, limits Limits) (*Module, error) {
	if len(source) == 0 {
		return nil, hostError(KindInvalidModule, "open", "module is empty")
	}

	normalized, err := limits.Normalize()
	if err != nil {
		return nil, hostError(KindInvalid, "open", "%s", err.Error())
	}

	if err := ctx.Err(); err != nil {
		return nil, contextError(ctx)
	}

	if len(source) > MaxModuleBytes {
		return nil, hostError(KindLimit, "open", "module size %d exceeds limit of %d bytes", len(source), MaxModuleBytes)
	}

	sourceCopy := append([]byte(nil), source...)
	digest := sha256.Sum256(sourceCopy)

	compiledSource, hasTable, err := validateModule(sourceCopy)
	if err != nil {
		return nil, err
	}

	tableBytes := int64(0)
	if hasTable {
		tableBytes = MaxModuleTableEntries * TableEntryBytes
	}

	pages := memoryPages(normalized.MemoryBytes)
	key := cacheKey{digest: digest, pages: pages}

	for {
		r.mu.Lock()
		if r.closed {
			r.mu.Unlock()

			return nil, hostError(KindClosed, "open", "runtime is shut down")
		}

		if entry := r.entries[key]; entry != nil {
			r.touchLocked(entry)
			entry.refs++
			r.mu.Unlock()

			return r.newModule(entry, normalized), nil
		}

		if call := r.compiling[key]; call != nil {
			r.mu.Unlock()

			select {
			case <-call.done:
				if call.err != nil {
					if leaderContextFailure(call.err) && ctx.Err() == nil {
						continue
					}

					return nil, call.err
				}

				continue
			case <-ctx.Done():
				return nil, contextError(ctx)
			}
		}

		call := &compileCall{done: make(chan struct{})}
		r.compiling[key] = call
		r.mu.Unlock()

		entry, err := r.compileOnce(ctx, compiledSource, key, pages, tableBytes, call)
		if err != nil {
			return nil, err
		}

		return r.newModule(entry, normalized), nil
	}
}

func leaderContextFailure(err error) bool {
	kind := KindOf(err)
	if kind == KindCancelled {
		return true
	}

	var typed *Error

	return kind == KindDeadline && errors.As(err, &typed) && typed.Op == "invoke"
}

func (r *Runtime) compileOnce(
	ctx context.Context,
	source []byte,
	key cacheKey,
	pages uint32,
	tableBytes int64,
	call *compileCall,
) (*cacheEntry, error) {
	finish := func(err error) {
		r.mu.Lock()
		delete(r.compiling, key)
		call.err = err
		close(call.done)
		r.mu.Unlock()
	}

	select {
	case r.compiles <- struct{}{}:
	default:
		err := hostError(
			KindLimit, "open", "compilation refused: %d compilations are already running", cap(r.compiles),
		)
		finish(err)

		return nil, err
	}
	defer func() { <-r.compiles }()

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		err := hostError(KindClosed, "open", "runtime is shut down")
		finish(err)

		return nil, err
	}

	b, err := r.acquireBucketLocked(ctx, pages)
	if err != nil {
		r.mu.Unlock()
		finish(err)

		return nil, err
	}
	r.mu.Unlock()

	entry, compileErr := r.compile(ctx, source, key, b)

	r.mu.Lock()
	b.refs--

	if compileErr != nil {
		cleanup := r.maybeCloseBucketLocked(b)
		r.mu.Unlock()
		finish(compileErr)
		runCloseActions(ctx, cleanup)

		return nil, compileErr
	}

	entry.size = estimateCompiledBytes(len(source))
	entry.tableBytes = tableBytes

	if r.closed {
		cleanup := r.maybeCloseBucketLocked(b)
		r.mu.Unlock()
		runCloseActions(ctx, append(cleanup, closeAction{compiled: entry.compiled}))
		err := hostError(KindClosed, "open", "runtime is shut down")
		finish(err)

		return nil, err
	}

	if existing := r.entries[key]; existing != nil {
		cleanup := r.maybeCloseBucketLocked(b)
		r.touchLocked(existing)
		existing.refs++
		r.mu.Unlock()
		runCloseActions(ctx, append(cleanup, closeAction{compiled: entry.compiled}))
		finish(nil)

		return existing, nil
	}

	entry.refs = 1
	entry.cached = true
	entry.elem = r.lru.PushFront(entry)
	r.entries[key] = entry
	r.live[entry] = struct{}{}
	entry.bucket.entries++
	r.footprint += entry.size

	evicted := r.evictLocked()
	r.mu.Unlock()
	runCloseActions(ctx, evicted)
	finish(nil)

	return entry, nil
}

func (r *Runtime) acquireBucketLocked(ctx context.Context, pages uint32) (*bucket, error) {
	if existing := r.buckets[pages]; existing != nil {
		existing.refs++

		return existing, nil
	}

	runtime := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfig().
		WithCloseOnContextDone(true).
		WithMemoryLimitPages(pages))

	wasiCompiled, err := wasi_snapshot_preview1.NewBuilder(runtime).Compile(ctx)
	if err != nil {
		_ = runtime.Close(ctx)

		return nil, hostError(KindInvalidModule, "open", "compile WASI: %v", err)
	}

	wasiFunctions := wasiCompiled.ExportedFunctions()
	if _, err := runtime.InstantiateModule(ctx, wasiCompiled, wazero.NewModuleConfig().WithName(wasiModule)); err != nil {
		_ = runtime.Close(ctx)

		return nil, hostError(KindInvalidModule, "open", "instantiate WASI: %v", err)
	}

	hostBuilder := runtime.NewHostModuleBuilder(abi.HostModule).
		NewFunctionBuilder().
		WithFunc(r.hostCall).
		Export(abi.HostFunction)

	if _, err := hostBuilder.Instantiate(ctx); err != nil {
		_ = runtime.Close(ctx)

		return nil, hostError(KindInvalidModule, "open", "instantiate host module: %v", err)
	}

	created := &bucket{pages: pages, runtime: runtime, wasi: wasiFunctions, refs: 1}
	r.buckets[pages] = created

	return created, nil
}

func (r *Runtime) compile(ctx context.Context, source []byte, key cacheKey, b *bucket) (*cacheEntry, error) {
	r.compileAttempts.Add(1)
	compileCtx, cancel := context.WithTimeout(ctx, r.config.CompileDeadline)
	defer cancel()

	// wazero checks its context between functions only when compilation uses
	// more than one worker, so a single-worker compile would ignore cancellation
	// and a deadline until every function is done.
	compileCtx = experimental.WithCompilationWorkers(compileCtx, 2)

	compiled, err := b.runtime.CompileModule(compileCtx, source)
	if err != nil {
		if ctx.Err() != nil {
			return nil, contextError(ctx)
		}

		if compileCtx.Err() != nil {
			return nil, hostError(KindDeadline, "open", "compilation exceeded the %s deadline", r.config.CompileDeadline)
		}

		return nil, hostError(KindInvalidModule, "open", "compile module: %v", err)
	}

	if err := validateCompiled(compiled, b.wasi); err != nil {
		_ = compiled.Close(context.WithoutCancel(ctx))

		return nil, err
	}

	return &cacheEntry{key: key, bucket: b, compiled: compiled}, nil
}

// estimateCompiledBytes estimates the retained heap of one compiled module.
// TestMeasureCompiledFootprint measures wazero retaining about 1.7 times the
// source bytes for a 5.9 MiB Go guest (9.99 MB retained) and about 2.7 KiB for
// a 140 byte hand-written module. The estimate charges twice the source size
// plus 4 KiB so that both kinds are covered without undercounting.
func estimateCompiledBytes(sourceLen int) int {
	const (
		overhead = 4 << 10
		factor   = 2
	)

	return sourceLen*factor + overhead
}

func (r *Runtime) touchLocked(entry *cacheEntry) {
	if entry.elem != nil && entry.cached {
		r.lru.MoveToFront(entry.elem)
	}
}

func (r *Runtime) evictLocked() []closeAction {
	var actions []closeAction

	for r.footprint > r.config.MaxCacheBytes && r.lru.Len() > 0 {
		elem := r.lru.Back()
		entry := elem.Value.(*cacheEntry)
		r.lru.Remove(elem)
		delete(r.entries, entry.key)
		entry.cached = false
		entry.elem = nil
		r.footprint -= entry.size

		if entry.refs == 0 && !entry.destroyed {
			entry.destroyed = true
			delete(r.live, entry)
			entry.bucket.entries--

			action := closeAction{compiled: entry.compiled}
			if entry.bucket.entries == 0 && entry.bucket.refs == 0 && !entry.bucket.closed {
				entry.bucket.closed = true
				if r.buckets[entry.bucket.pages] == entry.bucket {
					delete(r.buckets, entry.bucket.pages)
				}

				action.bucket = entry.bucket
				action.closes = true
			}

			actions = append(actions, action)
		}
	}

	return actions
}

func (r *Runtime) maybeCloseBucketLocked(b *bucket) []closeAction {
	if b.entries == 0 && b.refs == 0 && !b.closed {
		b.closed = true
		if r.buckets[b.pages] == b {
			delete(r.buckets, b.pages)
		}

		return []closeAction{{bucket: b, closes: true}}
	}

	return nil
}

func (r *Runtime) newModule(entry *cacheEntry, limits Limits) *Module {
	return newModule(r, entry, limits)
}

func (r *Runtime) dropEntryLocked(entry *cacheEntry) []closeAction {
	if entry.destroyed || entry.refs > 0 || entry.cached {
		return nil
	}

	entry.destroyed = true
	delete(r.live, entry)
	entry.bucket.entries--

	action := closeAction{compiled: entry.compiled}
	if entry.bucket.entries == 0 && entry.bucket.refs == 0 && !entry.bucket.closed {
		entry.bucket.closed = true
		if r.buckets[entry.bucket.pages] == entry.bucket {
			delete(r.buckets, entry.bucket.pages)
		}

		action.bucket = entry.bucket
		action.closes = true
	}

	return []closeAction{action}
}

func runCloseActions(ctx context.Context, actions []closeAction) {
	closeCtx := context.WithoutCancel(ctx)
	for _, action := range actions {
		if action.compiled != nil {
			_ = action.compiled.Close(closeCtx)
		}

		if action.closes && action.bucket != nil {
			_ = action.bucket.runtime.Close(closeCtx)
		}
	}
}

// Shutdown stops accepting new calls, waits for running calls up to the context
// limit, then cancels any remaining calls and releases engine resources. It
// returns nil when all calls finished and ctx.Err() when the wait limit
// expired. Repeated calls return nil.
func (r *Runtime) Shutdown(ctx context.Context) error {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()

		return nil
	}

	r.closed = true
	idle := r.idle
	cancels := make([]context.CancelFunc, 0, len(r.active))
	for _, cancel := range r.active {
		cancels = append(cancels, cancel)
	}

	r.mu.Unlock()

	select {
	case <-idle:
		r.closeResources(ctx)

		return nil
	case <-ctx.Done():
		for _, cancel := range cancels {
			cancel()
		}

		r.closeResources(context.WithoutCancel(ctx))

		return ctx.Err()
	}
}

func (r *Runtime) closeResources(ctx context.Context) {
	r.mu.Lock()
	buckets := r.buckets
	live := r.live
	r.buckets = make(map[uint32]*bucket)
	r.entries = make(map[cacheKey]*cacheEntry)
	r.live = make(map[*cacheEntry]struct{})
	r.lru = list.New()
	r.footprint = 0

	actions := make([]closeAction, 0, len(live)+len(buckets))
	for entry := range live {
		entry.cached = false
		entry.elem = nil
		if !entry.destroyed {
			entry.destroyed = true
			actions = append(actions, closeAction{compiled: entry.compiled})
		}
	}

	for _, b := range buckets {
		if !b.closed {
			b.closed = true
			actions = append(actions, closeAction{bucket: b, closes: true})
		}
	}

	r.mu.Unlock()
	runCloseActions(ctx, actions)
}

// registerInvocation adds a running call to the shutdown accounting and returns
// its cleanup function. It refuses calls after Shutdown started.
func (r *Runtime) registerInvocation(cancel context.CancelFunc) (uint64, func(), error) {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()

		return 0, nil, hostError(KindClosed, "invoke", "runtime is shut down")
	}

	if r.inflight == 0 {
		r.idle = make(chan struct{})
	}

	r.inflight++
	id := r.nextID.Add(1)
	r.active[id] = cancel
	r.mu.Unlock()

	unregister := func() {
		r.mu.Lock()
		delete(r.active, id)
		r.inflight--
		if r.inflight == 0 {
			close(r.idle)
		}
		r.mu.Unlock()
		cancel()
	}

	return id, unregister, nil
}

// hostCall is the single import every backend uses for host calls. It looks up
// the invocation by the module instance name and delegates to that invocation.
func (r *Runtime) hostCall(ctx context.Context, mod api.Module, ptr, length uint32) uint64 {
	invocation := r.invocationFor(mod.Name())
	if invocation == nil {
		return 0
	}

	return invocation.hostCall(mod, ptr, length)
}

func (r *Runtime) invocationFor(name string) *invocation {
	r.mu.Lock()
	defer r.mu.Unlock()

	return r.invocations[name]
}
