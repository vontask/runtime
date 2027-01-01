// Package host runs plugin backends as WebAssembly modules with
// github.com/tetratelabs/wazero. It knows nothing about PostgreSQL, HTTP
// handlers or Runtime's public API; storage, secrets, logs, API requests and
// outbound fetches reach the server through Caller.
//
// A module is accepted only when it imports nothing beyond WASI preview 1
// without sockets and the vontask_v0alpha1.call host function, and exports
// _initialize, vontask_alloc, vontask_handle and memory with the v0alpha1
// signatures. Accepted modules are compiled once, cached by digest and memory
// limit under a byte bound, and invoked in a fresh WASI instance with no
// preopened directories, arguments, environment or sockets.
//
// Each call receives a deadline, memory limit, per-activation and global
// concurrency limits with bounded queues, request, response and log limits and
// a host call budget. Every pointer and length crossing the boundary is
// checked. Traps, exits, memory exhaustion, deadlines, malformed responses and
// host panics become typed *Error values. A circuit breaker per Module opens
// after five failures within a minute and reopens with exponential cool-down
// up to one hour.
//
// Measured on Windows amd64 with Go 1.27.3 and wazero v1.12.0, compiling a
// 5.6 MiB Go SDK guest took 1.6 s and retained about 9.5 MiB of Go heap (1.7
// times its source). A fresh instance per call took about 8.8 ms and caused
// about 16.8 MB of allocation, dominated by Go runtime initialisation inside
// the new instance; compiled code is reused from the cache. A safe future
// improvement is a bounded pool of pre-initialised, single-use instances that
// are never reset or reused: a prewarmer creates instances ahead of demand,
// each call receives one fresh instance, and the instance is closed afterwards,
// so isolation is unchanged while instantiation leaves the request path.
package host
