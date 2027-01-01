// Package imports publishes files that DVC tracks as assets.
//
// A client sends the pointers of one commit, and a server reads the objects from the storage that DVC uses, which it
// never changes. The database holds everything that another server needs to continue. Whoever changes an import locks
// its row first, then those of its transfers, and those of its entries last.
package imports

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/assets"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/storage"
	"github.com/vontask/runtime/internal/control/transfers"
)

const (
	stateSurveying = "surveying"

	stateSucceeded = "succeeded"

	stateIncomplete = "incomplete"

	stateFailed = "failed"

	stateCancelled = "cancelled"
)

const (
	entryPending = "pending"

	entryReady = "ready"

	entryRunning = "running"
)

// Codes of entries that cannot be imported, besides those of transfers.
const (
	codeDirectory transfers.Rejection = "directory_invalid"

	codeUnsafe = "path_unsafe"

	codeConflict = "name_conflict"

	codeLarge = "asset_too_large"

	codeEmpty = "empty_file"

	codeCrowded = "too_many_files"

	codeForbidden = "forbidden"

	codeExpired = "expired"
)

const (
	// capacity is how many imports one server works on.
	capacity = 8

	// openLimit is how many unfinished imports a workspace may have.
	openLimit = 20

	defaultEntries = 50_000

	pollInterval = 2 * time.Second

	cleanInterval = time.Hour

	retention = 30 * 24 * time.Hour
)

// Shelf finds the storage that DVC uses, as far as the workspace may read it.
type Shelf interface {
	Find(ctx context.Context, workspace uuid.UUID, reference string) (storage.Place, error)
}

// Options holds what imports borrow from the rest of the control plane.
type Options struct {
	Shelf Shelf

	Assets *assets.Handler

	Transfers *transfers.Handler

	// Entries is how many files one import may have. Zero stands for the usual limit.
	Entries int

	Logger *slog.Logger
}

// Handler serves imports and works on them.
type Handler struct {
	pool *pgxpool.Pool

	shelf Shelf

	content *assets.Handler

	core *transfers.Handler

	entries int

	logger *slog.Logger

	signal chan struct{}
}

func NewHandler(pool *pgxpool.Pool, options Options) *Handler {
	if options.Entries <= 0 {
		options.Entries = defaultEntries
	}

	return &Handler{
		pool: pool, shelf: options.Shelf, content: options.Assets, core: options.Transfers, entries: options.Entries,
		logger: options.Logger, signal: make(chan struct{}, 1),
	}
}

// Run works on imports until the context ends. Several servers may run it at once.
func (handler *Handler) Run(ctx context.Context) {
	var working sync.WaitGroup
	var cleaned time.Time

	places := make(chan struct{}, capacity)
	ticker := time.NewTicker(pollInterval)

	defer ticker.Stop()

	defer working.Wait()

	for ctx.Err() == nil {
		if time.Since(cleaned) >= cleanInterval {
			cleaned = time.Now()

			if err := handler.clean(ctx); err != nil && ctx.Err() == nil {
				handler.logger.WarnContext(ctx, "Old imports could not be deleted.", "error", err)
			}
		}

		for len(places) < capacity {
			found, err := handler.claim(ctx)

			if err != nil && ctx.Err() == nil {
				handler.logger.WarnContext(ctx, "Imports could not be claimed.", "error", err)
			}

			if err != nil || found == nil {
				break
			}

			places <- struct{}{}

			working.Go(func() {
				defer handler.wake()

				defer func() { <-places }()

				found.run(ctx)
			})
		}

		select {
		case <-ctx.Done():
		case <-handler.signal:
		case <-ticker.C:
		}
	}
}

// wake makes this server look for work at once.
func (handler *Handler) wake() {
	select {
	case handler.signal <- struct{}{}:
	default:
	}
}

func isCode(err error, code string) bool {
	var failure *fault.Error

	return errors.As(err, &failure) && failure.Code == code
}

// isRefused reports whether the author has lost the permission.
func isRefused(err error) bool {
	var failure *fault.Error

	return errors.As(err, &failure) && failure.Status == http.StatusForbidden
}

func optional[Value comparable](present Value) *Value {
	var zero Value

	if present == zero {
		return nil
	}

	return &present
}

func value[Value any](pointer *Value) Value {
	if pointer == nil {
		var zero Value

		return zero
	}

	return *pointer
}
