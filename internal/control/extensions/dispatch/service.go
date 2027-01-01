// Package dispatch runs plugin backends for activations, serves their host calls, and delivers their events and
// schedules. It owns the WebAssembly engine for one server and never stores activation management state.
package dispatch

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/vontask/runtime/internal/control/secrets"
	"github.com/vontask/runtime/internal/extension/host"
	"github.com/vontask/runtime/internal/outbound"
)

const (
	defaultIdle          = 2 * time.Minute
	defaultPoll          = time.Second
	defaultLease         = 30 * time.Second
	defaultFreshness     = 10 * time.Minute
	defaultPruneInterval = time.Minute
	defaultFetchTimeout  = 10 * time.Second
	maxResponseBytes     = 1 << 20
	maxStoredValueBytes  = 1 << 20
	maxStorageKeyBytes   = 512
	maxStorageListLimit  = 200
	defaultStorageLimit  = 100
	pruneRetention       = 7 * 24 * time.Hour
	maxDeliveryAttempts  = 8
	maxScheduledAttempts = 8
)

// Options configures a dispatch service for one server.
type Options struct {
	// Disabled makes the process behave as though extensions are off, without changing the database.
	Disabled bool

	Logger *slog.Logger

	Vault *secrets.Vault

	// Registry receives the bounded plugin metrics when it is not nil.
	Registry prometheus.Registerer

	// Permit replaces the outbound address policy. It is intended for tests; nil refuses internal and reserved
	// addresses.
	Permit func(netip.Addr) bool

	Idle          time.Duration
	PollInterval  time.Duration
	Lease         time.Duration
	Freshness     time.Duration
	PruneInterval time.Duration
	FetchTimeout  time.Duration
}

// Service runs plugin backends and their background work for one server.
type Service struct {
	pool    *pgxpool.Pool
	options Options
	logger  *slog.Logger

	runtime       *host.Runtime
	modules       *moduleCache
	outbound      *outbound.Client
	fetchTimeout  time.Duration
	lease         time.Duration
	freshness     time.Duration
	pollInterval  time.Duration
	pruneInterval time.Duration

	enabled atomic.Bool

	apiMu sync.RWMutex
	api   http.Handler

	callsMu sync.Mutex
	calls   map[uuid.UUID]map[*callHandle]struct{}

	metrics *pluginMetrics
}

type callHandle struct {
	activation uuid.UUID
	cancel     context.CancelFunc
}

// New builds a dispatch service. It compiles no plugin and starts no goroutine.
func New(pool *pgxpool.Pool, options Options) (*Service, error) {
	logger := options.Logger
	if logger == nil {
		logger = slog.Default()
	}

	runtime, err := host.NewRuntime(context.Background(), host.Config{})
	if err != nil {
		return nil, fmt.Errorf("create plugin runtime: %w", err)
	}

	service := &Service{
		pool: pool, options: options, logger: logger, runtime: runtime,
		modules:       newModuleCache(runtime, options.Idle),
		outbound:      outbound.NewClient(options.Permit),
		fetchTimeout:  valueOrDefault(options.FetchTimeout, defaultFetchTimeout),
		lease:         valueOrDefault(options.Lease, defaultLease),
		freshness:     valueOrDefault(options.Freshness, defaultFreshness),
		pollInterval:  valueOrDefault(options.PollInterval, defaultPoll),
		pruneInterval: valueOrDefault(options.PruneInterval, defaultPruneInterval),
		calls:         make(map[uuid.UUID]map[*callHandle]struct{}),
	}
	service.enabled.Store(!options.Disabled)
	service.metrics = newPluginMetrics(options.Registry)

	return service, nil
}

func valueOrDefault(value, fallback time.Duration) time.Duration {
	if value <= 0 {
		return fallback
	}

	return value
}

// SetAPI gives the service the server's own request handler for api.request host calls.
func (service *Service) SetAPI(handler http.Handler) {
	service.apiMu.Lock()
	service.api = handler
	service.apiMu.Unlock()
}

func (service *Service) apiHandler() http.Handler {
	service.apiMu.RLock()
	defer service.apiMu.RUnlock()

	return service.api
}

// Run performs background collection, delivery, scheduling, pruning and state watching until the context ends.
func (service *Service) Run(ctx context.Context) {
	service.reconcileAPICompatibility(ctx)

	var tasks sync.WaitGroup

	tasks.Go(func() { service.watch(ctx) })
	tasks.Go(func() { service.repeat(ctx, service.pruneInterval, service.Prune) })
	tasks.Go(func() { service.repeat(ctx, service.pollInterval, service.collectEvents) })
	tasks.Go(func() { service.repeat(ctx, service.pollInterval, service.deliverEvents) })
	tasks.Go(func() { service.repeat(ctx, service.pollInterval, service.planSchedules) })
	tasks.Go(func() { service.repeat(ctx, service.pollInterval, service.runSchedules) })
	tasks.Go(func() { service.sweepModules(ctx) })

	tasks.Wait()

	shutdown, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()

	service.cancelAll()
	_ = service.modules.CloseAll(shutdown)
	_ = service.runtime.Shutdown(shutdown)
}

func (service *Service) repeat(ctx context.Context, interval time.Duration, work func(context.Context) error) {
	_ = work(ctx)

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := work(ctx); err != nil && ctx.Err() == nil {
				service.logger.WarnContext(ctx, "Extension background work failed.", "error", err)
			}
		}
	}
}

func (service *Service) sweepModules(ctx context.Context) {
	interval := service.modules.idle / 2
	if interval < time.Second {
		interval = time.Second
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			service.modules.EvictIdle(ctx)
		}
	}
}

func (service *Service) registerCall(activation uuid.UUID, cancel context.CancelFunc) func() {
	handle := &callHandle{activation: activation, cancel: cancel}

	service.callsMu.Lock()
	set := service.calls[activation]
	if set == nil {
		set = make(map[*callHandle]struct{})
		service.calls[activation] = set
	}
	set[handle] = struct{}{}
	service.callsMu.Unlock()

	return func() {
		service.callsMu.Lock()
		delete(service.calls[activation], handle)
		if len(service.calls[activation]) == 0 {
			delete(service.calls, activation)
		}
		service.callsMu.Unlock()
	}
}

func (service *Service) cancelActivation(activation uuid.UUID) {
	service.callsMu.Lock()
	handles := make([]*callHandle, 0, len(service.calls[activation]))
	for handle := range service.calls[activation] {
		handles = append(handles, handle)
	}
	service.callsMu.Unlock()

	for _, handle := range handles {
		handle.cancel()
	}
}

func (service *Service) cancelAll() {
	service.callsMu.Lock()
	handles := make([]*callHandle, 0)
	for _, set := range service.calls {
		for handle := range set {
			handles = append(handles, handle)
		}
	}
	service.callsMu.Unlock()

	for _, handle := range handles {
		handle.cancel()
	}
}

func (service *Service) effectiveEnabled(ctx context.Context, source interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}) (bool, error) {
	if service.options.Disabled {
		return false, nil
	}

	var enabled bool
	err := source.QueryRow(ctx, "SELECT enabled FROM extension_settings WHERE singleton").Scan(&enabled)

	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}

	if err != nil {
		return false, fmt.Errorf("read extension settings: %w", err)
	}

	service.enabled.Store(enabled)

	if !enabled {
		service.cancelAll()
	}

	return enabled, nil
}

// Prune deletes logs, event deliveries and schedule occurrences beyond retention, and old event cursors stay with
// their activations. It is safe to call on several servers at once.
func (service *Service) Prune(ctx context.Context) error {
	retention := pruneRetention.Seconds()

	if _, err := service.pool.Exec(
		ctx, "DELETE FROM extension_logs WHERE at < now() - make_interval(secs => $1)", retention,
	); err != nil {
		return fmt.Errorf("prune extension logs: %w", err)
	}

	if _, err := service.pool.Exec(
		ctx, "DELETE FROM extension_event_deliveries WHERE created_at < now() - make_interval(secs => $1)",
		retention,
	); err != nil {
		return fmt.Errorf("prune extension event deliveries: %w", err)
	}

	if _, err := service.pool.Exec(
		ctx,
		`DELETE FROM extension_schedule_occurrences
		 WHERE coalesce(finished_at, started_at, scheduled_for) < now() - make_interval(secs => $1)`,
		retention,
	); err != nil {
		return fmt.Errorf("prune extension schedule occurrences: %w", err)
	}

	return nil
}
