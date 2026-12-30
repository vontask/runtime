---
must-read: true
---

# Code Performance

Efficient code is the default, not a later optimisation pass. Apply this guide whenever writing, refactoring or reviewing code in any language. Ordinary changes need sound judgement, not benchmarks or profiling.

When investigating slowness or resource growth, benchmarking, making or checking a performance claim, or accepting complexity in exchange for speed, also read `performance-investigation.md` and load a dedicated performance skill when one is available. Never report an unmeasured gain as fact; describe it as expected.

Enforce forward on new and intentionally changed code. Leave unrelated legacy inefficiencies alone and mention only those that materially affect the task.

## Workload And Proportion

- Infer from callers and context how often the code runs, how large its inputs grow and which thread or resource it occupies. Ask only when the answer changes the design and cannot be found.
- Take the most care with code run per request, event, tick, frame, packet, row or element, and with shared libraries whose callers are unknown. Prefer the simplest form for startup, administrative and one-off code with small, bounded inputs.
- When options differ materially, estimate operations, round trips and memory at expected scale before choosing.
- Correctness, clarity and documented contracts take precedence. When two approaches are similarly clear, use the cheaper one.
- Do not add obscure code, speculative caches, object pools, concurrency or architectural layers for a hypothetical gain.

## Computation And Memory

- Choose time and space complexity suited to realistic input growth. Avoid accidental quadratic work such as linear lookups, repeated sorting, front removal or string accumulation inside loops.
- Match data structures to the dominant access pattern: hashed for membership and lookup, ordered for ranges, contiguous for iteration, double-ended for queues. Scanning a small, bounded collection is acceptable.
- Move invariant work out of loops, stop when the answer is known and avoid repeated traversal when one clear pass suffices.
- Avoid needless copies, intermediate collections, boxing, formatting and temporary objects on frequent paths. Preserve defensive copies and immutability that protect a real boundary. Guard expensive diagnostic arguments when their output is disabled.
- Stream or page large and unbounded data. Presize collections and buffers when the size is known.
- Update derived state from what changed instead of rebuilding, resending or persisting everything, and coalesce bursts. Keep full recomputation when it is cheap or needed to recover correctness.

## Input, Output And Data Access

- Never block an event loop, main, tick, render or other latency-sensitive thread on I/O, locks or long computation. Honour thread-affinity rules when moving work elsewhere.
- Treat every query, remote call and file operation as expensive. Never issue one per element when a join, bulk operation, pipeline or prefetch is available. Bound batch sizes.
- Fetch only required rows and fields, filter and aggregate at the source, and support frequent queries with suitable indexes.
- Run independent waits concurrently with an explicit limit. Bound remote calls with timeouts. Retry only transient failures of idempotent operations, with capped backoff and jitter.
- Reuse clients, connections, pools and compiled patterns at the appropriate lifetime. Never create them per operation without reason.

## Caching, Concurrency And Lifecycle

- Cache only when repeated cost, expected reuse and tolerable staleness justify it. Every cache needs an owner, a size or lifetime bound, an invalidation rule and a key containing every input that affects the result. Collapse concurrent misses when loading is expensive.
- Add concurrency only for overlapping waits or substantial parallel work. Bound workers, queues and in-flight operations, and define what happens when they are full.
- Minimise shared mutable state. Keep critical sections short and never perform I/O or call unknown code while holding a lock. Do not synchronise data confined to one thread.
- Release resources on success, failure and cancellation. Remove listeners, tasks, subscriptions and per-entity state when their owner ends.

## Language Considerations

Check the project's runtime version before relying on version-specific behaviour.

- **Go:** Bound goroutines and channel capacity. Reuse clients, preallocate slices when the size is known and avoid retaining large backing arrays through small long-lived subslices.
- **Java:** Use primitive or enum-specific collections where boxing is significant. Never block in parallel streams, which share the common pool by default. Use virtual threads for blocking rather than CPU-bound work, never pool them, and limit the scarce resource instead. Before Java 24, blocking inside `synchronized` pins the carrier thread.
- **Kotlin:** Use eager collection operations for small inputs and `asSequence()` for large multi-step or short-circuiting chains. Prefer one operation such as `mapNotNull` or `associateBy` to chains that build discarded collections. Run blocking calls on `Dispatchers.IO` or a dedicated dispatcher.
- **Python:** Use `set` or `dict` for repeated membership, `deque` for front removal and `str.join` for accumulation. Bound `lru_cache`; `cache` is unbounded. Keep blocking calls and long computation off the `asyncio` loop, and use processes for CPU-bound code on a GIL-enabled build.
- **TypeScript:** Use `Map` and `Set` for dynamic keys and membership. Do not spread an accumulator on every `reduce` step. `Promise.all` does not limit concurrency. Keep synchronous I/O, large `JSON` operations and heavy computation off the server event loop.
