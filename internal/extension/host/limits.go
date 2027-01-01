package host

import (
	"fmt"
	"time"
)

// Default and maximum limits from the extensions contract.
const (
	DefaultMemoryBytes = 64 << 20
	MaxMemoryBytes     = 256 << 20

	DefaultCallDeadline = 10 * time.Second
	MaxCallDeadline     = 60 * time.Second

	DefaultConcurrentCalls = 4
	MaxConcurrentCalls     = 16

	DefaultQueuedCalls = 16
	MaxQueuedCalls     = 64

	DefaultRequestBytes = 1 << 20
	MaxRequestBytes     = 1 << 20

	DefaultResponseBytes = 1 << 20
	MaxResponseBytes     = 1 << 20

	// DefaultLogBytes is the total log output allowed for one invocation.
	// MaxLogBytes is its upper bound.
	DefaultLogBytes = 64 << 10
	MaxLogBytes     = 1 << 20

	DefaultLineBytes = 4 << 10
	MaxLineBytes     = 8 << 10

	DefaultHostCalls = 64
	MaxHostCalls     = 64

	// DefaultGlobalConcurrency and DefaultGlobalQueue bound all plugins
	// together in one server. They are not part of the activation limits table.
	DefaultGlobalConcurrency = 64
	MaxGlobalConcurrency     = 256

	DefaultGlobalQueue = 256
	MaxGlobalQueue     = 1024

	// DefaultGlobalMemoryBytes bounds the guest memory reserved by every
	// running call in one server. MaxGlobalMemoryBytes is its upper bound.
	DefaultGlobalMemoryBytes = 1 << 30
	MaxGlobalMemoryBytes     = 4 << 30

	// DefaultCompileDeadline bounds how long one module compilation may run.
	DefaultCompileDeadline = 10 * time.Second
	MaxCompileDeadline     = 60 * time.Second

	// Module shape limits keep a small hostile module from making the compiler
	// allocate without bound or compile for a long time.
	MaxModuleBytes           = 16 << 20
	MaxModuleTypes           = 16384
	MaxModuleImports         = 512
	MaxModuleFunctions       = 32768
	MaxModuleGlobals         = 16384
	MaxModuleExports         = 1024
	MaxModuleTables          = 1
	MaxModuleTableEntries    = 1 << 16
	TableEntryBytes          = 8
	MaxModuleElementSegments = 4096
	MaxModuleDataSegments    = 262144
	MaxModuleElementBytes    = 4 << 20

	// DefaultCacheBytes is chosen from measurements of compiled Go guests so
	// that the cache holds several realistic Go backends. Cache entries are
	// charged an estimate of their compiled footprint, not their source size.
	DefaultCacheBytes = 256 << 20
	MaxCacheBytes     = 1 << 30

	DefaultFailureThreshold = 5
	MaxFailureThreshold     = 5

	DefaultFailureWindow = time.Minute
	MaxFailureWindow     = time.Minute

	DefaultCooldown = time.Minute
	MaxCooldown     = time.Minute

	DefaultMaxCooldown = time.Hour
	MaxCooldownCap     = time.Hour
)

// Limits bounds one activation's backend execution. A zero field takes the
// matching default. Values above the documented maximum are refused by
// Normalize rather than silently clamped.
type Limits struct {
	MemoryBytes     int
	CallDeadline    time.Duration
	ConcurrentCalls int
	QueuedCalls     int
	RequestBytes    int
	ResponseBytes   int
	LogBytes        int
	LineBytes       int
	HostCalls       int
}

// DefaultLimits returns the documented defaults for an activation's backend.
func DefaultLimits() Limits {
	return Limits{
		MemoryBytes:     DefaultMemoryBytes,
		CallDeadline:    DefaultCallDeadline,
		ConcurrentCalls: DefaultConcurrentCalls,
		QueuedCalls:     DefaultQueuedCalls,
		RequestBytes:    DefaultRequestBytes,
		ResponseBytes:   DefaultResponseBytes,
		LogBytes:        DefaultLogBytes,
		LineBytes:       DefaultLineBytes,
		HostCalls:       DefaultHostCalls,
	}
}

// Normalize fills zero fields with defaults and refuses negative values and
// values above their maxima. MemoryBytes is rounded up to a 64 KiB page.
func (l Limits) Normalize() (Limits, error) {
	if l == (Limits{}) {
		return DefaultLimits(), nil
	}

	limits := l

	if limits.MemoryBytes == 0 {
		limits.MemoryBytes = DefaultMemoryBytes
	}

	if limits.CallDeadline == 0 {
		limits.CallDeadline = DefaultCallDeadline
	}

	if limits.ConcurrentCalls == 0 {
		limits.ConcurrentCalls = DefaultConcurrentCalls
	}

	if limits.QueuedCalls == 0 {
		limits.QueuedCalls = DefaultQueuedCalls
	}

	if limits.RequestBytes == 0 {
		limits.RequestBytes = DefaultRequestBytes
	}

	if limits.ResponseBytes == 0 {
		limits.ResponseBytes = DefaultResponseBytes
	}

	if limits.LogBytes == 0 {
		limits.LogBytes = DefaultLogBytes
	}

	if limits.LineBytes == 0 {
		limits.LineBytes = DefaultLineBytes
	}

	if limits.HostCalls == 0 {
		limits.HostCalls = DefaultHostCalls
	}

	checks := []struct {
		name  string
		value int
		max   int
	}{
		{"memoryBytes", limits.MemoryBytes, MaxMemoryBytes},
		{"requestBytes", limits.RequestBytes, MaxRequestBytes},
		{"responseBytes", limits.ResponseBytes, MaxResponseBytes},
		{"logBytes", limits.LogBytes, MaxLogBytes},
		{"lineBytes", limits.LineBytes, MaxLineBytes},
		{"hostCalls", limits.HostCalls, MaxHostCalls},
		{"concurrentCalls", limits.ConcurrentCalls, MaxConcurrentCalls},
		{"queuedCalls", limits.QueuedCalls, MaxQueuedCalls},
	}

	for _, check := range checks {
		if check.value < 0 || check.value > check.max {
			return Limits{}, fmt.Errorf("limit %s is %d, allowed range is 1 to %d", check.name, check.value, check.max)
		}
	}

	if limits.CallDeadline < 0 || limits.CallDeadline > MaxCallDeadline {
		return Limits{}, fmt.Errorf("limit callDeadline is %s, allowed range is 1ms to %s", limits.CallDeadline, MaxCallDeadline)
	}

	if limits.MemoryBytes > 0 {
		const pageSize = 64 << 10
		limits.MemoryBytes = (limits.MemoryBytes + pageSize - 1) / pageSize * pageSize
	}

	return limits, nil
}

func memoryPages(bytes int) uint32 {
	const pageSize = 64 << 10
	pages := (bytes + pageSize - 1) / pageSize
	if pages < 1 {
		pages = 1
	}

	return uint32(pages)
}

// BreakerConfig controls the failure circuit of one activation. Zero fields
// take the contract defaults: five failures within one minute open the circuit
// for one minute, and each further opening doubles the cool-down up to one
// hour.
type BreakerConfig struct {
	Failures int
	Window   time.Duration
	Base     time.Duration
	Cap      time.Duration
}

// Normalize fills zero fields with defaults and refuses values outside their
// allowed ranges.
func (c BreakerConfig) Normalize() (BreakerConfig, error) {
	normalized := c

	if normalized.Failures == 0 {
		normalized.Failures = DefaultFailureThreshold
	}

	if normalized.Window == 0 {
		normalized.Window = DefaultFailureWindow
	}

	if normalized.Base == 0 {
		normalized.Base = DefaultCooldown
	}

	if normalized.Cap == 0 {
		normalized.Cap = DefaultMaxCooldown
	}

	if normalized.Failures < 0 || normalized.Failures > MaxFailureThreshold {
		return BreakerConfig{}, fmt.Errorf("breaker failures is %d, allowed range is 1 to %d", normalized.Failures, MaxFailureThreshold)
	}

	if normalized.Window < 0 || normalized.Window > MaxFailureWindow {
		return BreakerConfig{}, fmt.Errorf("breaker window is %s, allowed range is 1ms to %s", normalized.Window, MaxFailureWindow)
	}

	if normalized.Base < 0 || normalized.Base > MaxCooldown {
		return BreakerConfig{}, fmt.Errorf("breaker base cooldown is %s, allowed range is 1ms to %s", normalized.Base, MaxCooldown)
	}

	if normalized.Cap < 0 || normalized.Cap > MaxCooldownCap {
		return BreakerConfig{}, fmt.Errorf("breaker cooldown cap is %s, allowed range is 1ms to %s", normalized.Cap, MaxCooldownCap)
	}

	if normalized.Cap < normalized.Base {
		return BreakerConfig{}, fmt.Errorf("breaker cooldown cap %s is below the base %s", normalized.Cap, normalized.Base)
	}

	return normalized, nil
}
