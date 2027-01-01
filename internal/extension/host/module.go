package host

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/sys"

	"github.com/vontask/runtime/sdk/plugin/abi"
)

// Module is a loaded backend with its own limits, concurrency limiter and
// circuit breaker. It is safe for concurrent use by multiple goroutines.
type Module struct {
	runtime *Runtime
	entry   *cacheEntry
	limits  Limits
	breaker *breaker
	limiter *limiter

	mu     sync.Mutex
	closed bool
}

func newModule(r *Runtime, entry *cacheEntry, limits Limits) *Module {
	return &Module{
		runtime: r,
		entry:   entry,
		limits:  limits,
		breaker: newBreaker(r.config.Breaker, r.clock),
		limiter: newLimiter(limits.ConcurrentCalls, limits.QueuedCalls),
	}
}

// Limits returns the normalized limits this module was opened with.
func (m *Module) Limits() Limits {
	return m.limits
}

// Circuit returns a snapshot of this module's circuit breaker state.
func (m *Module) Circuit() BreakerStatus {
	return m.breaker.status()
}

// Reset closes an open circuit and clears its failure window so a person can
// retry immediately. It does not change the total failure count.
func (m *Module) Reset() {
	m.breaker.reset()
}

// Close releases this module's reference to its compiled backend. A later
// Invoke returns a closed error. Releasing is safe to repeat.
func (m *Module) Close(ctx context.Context) error {
	m.mu.Lock()
	closed := m.closed
	m.closed = true
	m.mu.Unlock()

	if closed {
		return nil
	}

	r := m.runtime
	r.mu.Lock()
	m.entry.refs--
	actions := r.dropEntryLocked(m.entry)
	r.mu.Unlock()
	runCloseActions(ctx, actions)

	return nil
}

// Invoke sends one JSON request to a fresh instance of the backend and returns
// the JSON result. Every invocation gets a clean instance, its own limits and
// the caller for all host calls. Failures are returned as *Error values.
func (m *Module) Invoke(ctx context.Context, request abi.Request, caller Caller) (json.RawMessage, error) {
	if caller == nil {
		return nil, invalidError("caller is required")
	}

	m.mu.Lock()
	closed := m.closed
	m.mu.Unlock()
	if closed {
		return nil, hostError(KindClosed, "invoke", "module is closed")
	}

	if err := ctx.Err(); err != nil {
		return nil, contextError(ctx)
	}

	payload, err := json.Marshal(request)
	if err != nil {
		return nil, invalidError("encode request: %v", err)
	}

	if len(payload) > m.limits.RequestBytes {
		return nil, hostError(KindLimit, "invoke", "request size %d exceeds limit of %d bytes", len(payload), m.limits.RequestBytes)
	}

	allowed, trial, status := m.breaker.allow()
	if !allowed {
		message := "circuit is open"
		if status.Reason != "" {
			message += ": " + status.Reason
		}

		if !status.Retry.IsZero() {
			message += fmt.Sprintf("; retry after %s", status.Retry.Format(time.RFC3339))
		}

		return nil, &Error{Kind: KindCircuitOpen, Op: "invoke", Message: message}
	}

	releaseModule, err := m.limiter.acquire(ctx)
	if err != nil {
		m.breaker.abandon(trial)

		return nil, err
	}

	defer releaseModule()

	releaseGlobal, err := m.runtime.global.acquireMemory(ctx, int64(m.limits.MemoryBytes)+m.entry.tableBytes)
	if err != nil {
		m.breaker.abandon(trial)

		return nil, err
	}

	defer releaseGlobal()

	baseCtx, timeoutCancel := context.WithTimeout(ctx, m.limits.CallDeadline)
	callCtx, cancel := context.WithCancel(baseCtx)
	defer timeoutCancel()

	_, unregister, err := m.runtime.registerInvocation(cancel)
	if err != nil {
		cancel()
		m.breaker.abandon(trial)

		return nil, err
	}

	result, hostFailed, invokeErr := m.execute(callCtx, payload, caller)
	unregister()

	if invokeErr == nil && hostFailed {
		m.breaker.fail(trial, "host call failed")

		return result, nil
	}

	if invokeErr == nil {
		m.breaker.success(trial)

		return result, nil
	}

	if !shouldCountFailure(invokeErr) {
		if trial {
			m.breaker.abandon(true)
		}

		return nil, invokeErr
	}

	m.breaker.fail(trial, invokeErr.Error())

	return nil, invokeErr
}

func shouldCountFailure(err error) bool {
	var typed *Error
	if errors.As(err, &typed) {
		switch typed.Kind {
		case KindCancelled, KindBusy, KindCircuitOpen, KindClosed, KindInvalid, KindGuest, KindHostFailure:
			return false
		}

		return true
	}

	return true
}

type invocation struct {
	runtime *Runtime
	module  *Module
	caller  Caller
	ctx     context.Context
	limits  Limits
	name    string

	hostCalls  int
	logBytes   int
	hostFailed bool

	limitErr *Error
	fatalErr *Error
	panicErr *Error

	stdout *logSink
	stderr *logSink
}

func (m *Module) execute(ctx context.Context, payload []byte, caller Caller) (result json.RawMessage, hostFailed bool, err error) {
	runtime := m.runtime
	id := runtime.nextID.Add(1)
	name := fmt.Sprintf("invocation-%d", id)

	stdout := newLogSink("info")
	stderr := newLogSink("error")
	state := &invocation{
		runtime: runtime,
		module:  m,
		caller:  caller,
		ctx:     ctx,
		limits:  m.limits,
		name:    name,
		stdout:  stdout,
		stderr:  stderr,
	}
	stdout.state = state
	stderr.state = state

	runtime.mu.Lock()
	if runtime.closed {
		runtime.mu.Unlock()

		return nil, false, hostError(KindClosed, "invoke", "runtime is shut down")
	}

	runtime.invocations[name] = state
	runtime.mu.Unlock()

	defer func() {
		recovered := recover()
		if recovered != nil {
			result = nil
			err = &Error{Kind: KindHostPanic, Op: "invoke", Message: fmt.Sprintf("panic in host code: %v", recovered)}
		}

		state.flushLogs()
		runtime.mu.Lock()
		delete(runtime.invocations, name)
		runtime.mu.Unlock()

		if err == nil {
			result, err = state.outcome(result)
		}

		hostFailed = state.hostFailed
	}()

	entry := m.entry
	bucket := entry.bucket
	compiled := entry.compiled

	config := wazero.NewModuleConfig().
		WithName(name).
		WithStartFunctions(abi.ExportInitialize).
		WithStdout(stdout).
		WithStderr(stderr).
		WithArgs()

	instance, instantiateErr := bucket.runtime.InstantiateModule(ctx, compiled, config)
	if instantiateErr != nil {
		return nil, false, state.classify(instantiateErr)
	}

	if instance != nil {
		defer func() {
			_ = instance.Close(context.WithoutCancel(ctx))
		}()
	}

	if fatal := state.firstError(); fatal != nil {
		return nil, false, fatal
	}

	if instance == nil {
		return nil, false, hostError(KindTrap, "invoke", "module did not instantiate")
	}

	memory := instance.Memory()
	if memory == nil {
		return nil, false, hostError(KindMalformed, "invoke", "module has no memory")
	}

	alloc := instance.ExportedFunction(abi.ExportAlloc)
	handle := instance.ExportedFunction(abi.ExportHandle)
	if alloc == nil || handle == nil {
		return nil, false, hostError(KindExport, "invoke", "module is missing an ABI export")
	}

	allocResults, allocErr := alloc.Call(ctx, uint64(len(payload)))
	if allocErr != nil {
		if fatal := state.firstError(); fatal != nil {
			return nil, false, fatal
		}

		return nil, false, state.classify(allocErr)
	}

	if len(allocResults) != 1 || allocResults[0] > math.MaxUint32 {
		return nil, false, hostError(KindMalformed, "invoke", "vontask_alloc returned an invalid result")
	}

	pointer := uint32(allocResults[0])
	if !inBounds(memory, pointer, uint32(len(payload))) {
		return nil, false, hostError(KindMalformed, "invoke", "vontask_alloc returned out-of-bounds range %d+%d", pointer, len(payload))
	}

	if !memory.Write(pointer, payload) {
		return nil, false, hostError(KindMalformed, "invoke", "cannot write request to guest memory")
	}

	handleResults, handleErr := handle.Call(ctx, uint64(pointer), uint64(len(payload)))
	if handleErr != nil {
		if fatal := state.firstError(); fatal != nil {
			return nil, false, fatal
		}

		return nil, false, state.classify(handleErr)
	}

	if fatal := state.firstError(); fatal != nil {
		return nil, false, fatal
	}

	if len(handleResults) != 1 {
		return nil, false, hostError(KindMalformed, "invoke", "vontask_handle returned %d values", len(handleResults))
	}

	packed := handleResults[0]
	responsePtr := uint32(packed >> 32)
	responseLen := uint32(packed)

	if int64(responseLen) > int64(m.limits.ResponseBytes) {
		return nil, false, hostError(KindLimit, "invoke", "response size %d exceeds limit of %d bytes", responseLen, m.limits.ResponseBytes)
	}

	if responseLen == 0 {
		return nil, false, hostError(KindMalformed, "invoke", "vontask_handle returned an empty response")
	}

	if !inBounds(memory, responsePtr, responseLen) {
		return nil, false, hostError(KindMalformed, "invoke", "vontask_handle returned out-of-bounds range %d+%d", responsePtr, responseLen)
	}

	data, ok := memory.Read(responsePtr, responseLen)
	if !ok {
		return nil, false, hostError(KindMalformed, "invoke", "cannot read response from guest memory")
	}

	responseBytes := append([]byte(nil), data...)
	parsed, parseErr := state.parseResponse(responseBytes)

	return parsed, false, parseErr
}

func inBounds(memory api.Memory, pointer, length uint32) bool {
	return uint64(pointer)+uint64(length) <= uint64(memory.Size())
}

func (inv *invocation) flushLogs() {
	if inv.stdout != nil {
		inv.stdout.Flush()
	}

	if inv.stderr != nil {
		inv.stderr.Flush()
	}
}

func (inv *invocation) firstError() *Error {
	if inv.panicErr != nil {
		return inv.panicErr
	}

	if inv.fatalErr != nil {
		return inv.fatalErr
	}

	if inv.limitErr != nil {
		return inv.limitErr
	}

	return nil
}

func (inv *invocation) outcome(result json.RawMessage) (json.RawMessage, error) {
	if fatal := inv.firstError(); fatal != nil {
		return nil, fatal
	}

	if inv.ctx.Err() != nil {
		return nil, contextError(inv.ctx)
	}

	return result, nil
}

func (inv *invocation) setLimit(format string, args ...any) {
	if inv.limitErr == nil {
		inv.limitErr = hostError(KindLimit, "invoke", format, args...)
	}
}

func (inv *invocation) setFatal(kind Kind, format string, args ...any) {
	if inv.fatalErr == nil {
		inv.fatalErr = hostError(kind, "invoke", format, args...)
	}
}

func (inv *invocation) setPanic(recovered any) {
	if inv.panicErr == nil {
		inv.panicErr = &Error{Kind: KindHostPanic, Op: "invoke", Message: fmt.Sprintf("panic in host function: %v", recovered)}
	}
}

func (inv *invocation) classify(err error) *Error {
	if err == nil {
		return nil
	}

	stderrText := ""
	if inv.stderr != nil {
		stderrText = string(inv.stderr.tail)
	}

	return classifyExecution(err, inv.ctx, stderrText)
}

func (inv *invocation) parseResponse(data []byte) (json.RawMessage, error) {
	var envelope struct {
		Result json.RawMessage `json:"result"`
		Error  *abi.Error      `json:"error"`
	}

	if err := json.Unmarshal(data, &envelope); err != nil {
		return nil, hostError(KindMalformed, "invoke", "response is not valid JSON: %v", err)
	}

	hasResult := envelope.Result != nil
	hasError := envelope.Error != nil

	if hasResult && hasError {
		return nil, hostError(KindMalformed, "invoke", "response contains both result and error")
	}

	if !hasResult && !hasError {
		return nil, hostError(KindMalformed, "invoke", "response contains neither result nor error")
	}

	if hasError {
		if envelope.Error.Code == "" {
			return nil, hostError(KindMalformed, "invoke", "response error has an empty code")
		}

		return nil, &Error{
			Kind:    KindGuest,
			Op:      "invoke",
			Code:    envelope.Error.Code,
			Message: envelope.Error.Message,
		}
	}

	return envelope.Result, nil
}

func classifyExecution(err error, ctx context.Context, stderrText string) *Error {
	var exitErr *sys.ExitError
	if errors.As(err, &exitErr) {
		code := exitErr.ExitCode()
		switch code {
		case sys.ExitCodeDeadlineExceeded:
			return &Error{Kind: KindDeadline, Op: "invoke", Message: "invocation exceeded its deadline", Cause: err}
		case sys.ExitCodeContextCanceled:
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return &Error{Kind: KindDeadline, Op: "invoke", Message: "invocation exceeded its deadline", Cause: err}
			}

			return &Error{Kind: KindCancelled, Op: "invoke", Message: "invocation was cancelled", Cause: err}
		default:
			if code == 0 && ctx.Err() != nil {
				if errors.Is(ctx.Err(), context.DeadlineExceeded) {
					return &Error{Kind: KindDeadline, Op: "invoke", Message: "invocation exceeded its deadline", Cause: ctx.Err()}
				}

				return &Error{Kind: KindCancelled, Op: "invoke", Message: "invocation was cancelled", Cause: ctx.Err()}
			}

			if looksOutOfMemory(stderrText) || looksOutOfMemory(err.Error()) {
				return &Error{Kind: KindMemory, Op: "invoke", Message: fmt.Sprintf("guest ran out of memory with exit code %d", code)}
			}

			return &Error{Kind: KindExit, Op: "invoke", Message: fmt.Sprintf("guest exited with code %d", code)}
		}
	}

	if ctxErr := ctx.Err(); ctxErr != nil {
		if errors.Is(ctxErr, context.DeadlineExceeded) {
			return &Error{Kind: KindDeadline, Op: "invoke", Message: "invocation exceeded its deadline", Cause: ctxErr}
		}

		return &Error{Kind: KindCancelled, Op: "invoke", Message: "invocation was cancelled", Cause: ctxErr}
	}

	text := err.Error()
	if looksOutOfMemory(text) || looksOutOfMemory(stderrText) {
		return &Error{Kind: KindMemory, Op: "invoke", Message: "guest ran out of memory"}
	}

	if strings.Contains(text, "call stack exhausted") {
		return &Error{Kind: KindTrap, Op: "invoke", Message: "call stack exhausted"}
	}

	if strings.Contains(text, "memory limit") || strings.Contains(text, "exceeds memory") {
		return &Error{Kind: KindMemory, Op: "invoke", Message: truncate(firstLine(text), 512)}
	}

	return &Error{Kind: KindTrap, Op: "invoke", Message: truncate(firstLine(text), 512)}
}

func looksOutOfMemory(text string) bool {
	lower := strings.ToLower(text)
	return strings.Contains(lower, "out of memory") ||
		strings.Contains(lower, "cannot allocate memory") ||
		strings.Contains(lower, "memory limit exceeded") ||
		strings.Contains(lower, "insufficient memory") ||
		strings.Contains(lower, "mallocgc") ||
		strings.Contains(lower, "alloclarge") ||
		strings.Contains(lower, "stackalloc")
}

func firstLine(text string) string {
	if index := strings.IndexByte(text, '\n'); index >= 0 {
		return strings.TrimSpace(text[:index])
	}

	return strings.TrimSpace(text)
}

func truncate(text string, limit int) string {
	if len(text) <= limit {
		return text
	}

	return text[:limit] + "..."
}
