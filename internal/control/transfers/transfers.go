// Package transfers moves large files between clients, agents, and storage.
//
// Every change to a transfer locks its row first and the rows of its ends afterwards. No part of a transfer depends on
// the memory of one server, except for the bytes that are passing through it.
package transfers

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/time/rate"

	"github.com/vontask/runtime/internal/asset"
	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/replica"
	"github.com/vontask/runtime/internal/control/sessions"
	"github.com/vontask/runtime/internal/protection"
)

const (
	// PartLimit is more than any part has. The size that the transfer was given is what a part must have.
	PartLimit = 5 << 30

	// PathReplica is below which one server accepts parts from another.
	PathReplica = "/replica/v1/transfers"

	replicaPurpose = "vontask runtime replica transfers v1"

	// bufferSize bounds what the server holds of each part.
	bufferSize = 256 << 10

	// stallLimit ends a connection that carries nothing.
	stallLimit = time.Minute

	watchInterval = 5 * time.Second
)

// Limits are what the operator allows. Zero means no limit for Size and Rate. Direct and Storage are routes beside the
// relay, which is always allowed.
type Limits struct {
	Direct bool

	Storage bool

	Size int64

	Parts int

	Slots int

	Rate int64

	Expiry time.Duration

	Workspace int
}

// Defaults returns the limits that apply unless the operator chooses others.
func Defaults() Limits {
	return Limits{Direct: true, Storage: true, Parts: 4, Slots: 32, Expiry: 24 * time.Hour, Workspace: 100}
}

// Publisher owns the objects that transfers of one purpose write to storage.
type Publisher interface {
	// Store returns the storage of a profile, or an error when it cannot be used. An empty name stands for the profile
	// that new objects go to.
	Store(ctx context.Context, profile string) (asset.Store, error)

	// Present reports whether equal content is stored already, which makes the transfer's own object unnecessary.
	Present(ctx context.Context, source database.Source, transfer *Transfer) (bool, error)

	// Publish makes verified content available in the transaction that ends the transfer. Finished says that the store
	// holds the transfer's own object. Publish returns whether it has taken that object over, or ErrReplaced when the
	// content found by Present has gone.
	Publish(ctx context.Context, tx pgx.Tx, transfer *Transfer, finished bool) (bool, error)
}

// Verifier is a publisher whose objects may receive parts that did not pass through the server. Nothing may use such an
// object before Confirm.
type Verifier interface {
	Publisher

	// Offers reports whether clients may send parts to the storage of a profile themselves.
	Offers(ctx context.Context, profile string) (bool, error)

	// Declare announces complete content whose digest only its author vouches for.
	Declare(ctx context.Context, tx pgx.Tx, transfer *Transfer) error

	// Confirm makes declared content available once the server has calculated its digest. Like Publish, it returns whether
	// it has taken the object over.
	Confirm(ctx context.Context, tx pgx.Tx, transfer *Transfer) (bool, error)

	// Reject makes declared content unusable for good.
	Reject(ctx context.Context, tx pgx.Tx, transfer *Transfer, code string) error
}

// ErrReplaced means that content which seemed to be stored already was collected before it could be used.
var ErrReplaced = errors.New("stored content was collected")

// Gate judges changes to files that a release owns.
type Gate interface {
	AdmitEdit(
		ctx context.Context,
		reader database.Source,
		workspace uuid.UUID,
		place access.Place,
		names []string,
	) ([]map[string]any, error)
}

// Options holds what transfers borrow from the rest of the control plane.
type Options struct {
	Limits Limits

	// Gate may be nil when nothing changes files of instances.
	Gate Gate

	// Rules resolves the effective template and administrator protections of one instance.
	Rules func(
		ctx context.Context,
		source database.Source,
		workspace uuid.UUID,
		instance uuid.UUID,
	) ([]protection.Rule, error)

	// Archives limits folders that are packed while they are sent.
	Archives sessions.Archives

	// Address is where other servers reach this one, or empty when there are none.
	Address string

	Masters func() ([][]byte, error)

	// Roots replaces the system's certificates when it is set.
	Roots *x509.CertPool

	// Closing ends long polls when the server shuts down.
	Closing <-chan struct{}

	Logger *slog.Logger
}

// Handler serves transfers to people and to agents.
type Handler struct {
	pool *pgxpool.Pool

	limits Limits

	gate Gate

	rules func(
		ctx context.Context,
		source database.Source,
		workspace uuid.UUID,
		instance uuid.UUID,
	) ([]protection.Rule, error)

	archives sessions.Archives

	address string

	signer *replica.Signer

	client *http.Client

	closing <-chan struct{}

	logger *slog.Logger

	publishers map[string]Publisher

	signals *switchboard

	slots *slots

	rate *rate.Limiter

	mutex sync.Mutex

	// desks are the receivers that wait at this server, and queues the parts that wait for those before them.
	desks map[uuid.UUID]*desk

	queues map[uuid.UUID]int

	// arrivals wakes a verifier when an upload has been completed at this server.
	arrivals chan struct{}
}

func NewHandler(pool *pgxpool.Pool, options Options) *Handler {
	limits := options.Limits

	// Servers reach each other directly, so a proxy from the environment does not apply.
	transport := &http.Transport{
		TLSClientConfig:     &tls.Config{RootCAs: options.Roots, MinVersion: tls.VersionTLS12},
		DialContext:         (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
		TLSHandshakeTimeout: 10 * time.Second,
		MaxIdleConnsPerHost: limits.Slots,
		IdleConnTimeout:     time.Minute,
		WriteBufferSize:     bufferSize,
		ForceAttemptHTTP2:   false,
	}

	handler := &Handler{
		pool: pool, limits: limits, gate: options.Gate, rules: options.Rules, archives: options.Archives, address: options.Address, signer: replica.NewSigner(replicaPurpose, options.Masters),
		client: &http.Client{Transport: transport}, closing: options.Closing,
		logger: options.Logger, publishers: map[string]Publisher{}, signals: newSwitchboard(pool),
		slots: newSlots(limits.Slots), desks: map[uuid.UUID]*desk{}, queues: map[uuid.UUID]int{},
		arrivals: make(chan struct{}, 1),
	}

	if limits.Rate > 0 {
		handler.rate = rate.NewLimiter(rate.Limit(limits.Rate), int(max(limits.Rate/4, bufferSize)))
	}

	return handler
}

// Adopt names the owner of the objects of one purpose. Call it before the handler serves anything.
func (handler *Handler) Adopt(purpose string, publisher Publisher) {
	handler.publishers[purpose] = publisher
}

// Lifetime is how long a transfer is kept without progress.
func (handler *Handler) Lifetime() time.Duration {
	return handler.limits.Expiry
}

// Run watches claims and cleans up until the context ends. Several servers may run it at once.
func (handler *Handler) Run(ctx context.Context) {
	var tasks sync.WaitGroup

	tasks.Go(func() { handler.signals.run(ctx) })
	tasks.Go(func() { handler.objectLoop(ctx) })

	for range verifiers {
		tasks.Go(func() { handler.verify(ctx) })
	}

	tasks.Go(func() {
		every(ctx, watchInterval, func() {
			if err := errors.Join(handler.retire(ctx), handler.settle(ctx)); err != nil && ctx.Err() == nil {
				handler.logger.WarnContext(ctx, "Interrupted transfers could not be updated.", "error", err)
			}
		})
	})

	tasks.Go(func() {
		var swept time.Time

		every(ctx, cleanInterval, func() {
			if err := handler.Clean(ctx); err != nil && ctx.Err() == nil {
				handler.logger.WarnContext(ctx, "What transfers left behind could not be deleted.", "error", err)
			}

			if time.Since(swept) < sweepInterval {
				return
			}

			swept = time.Now()

			if err := handler.Sweep(ctx); err != nil && ctx.Err() == nil {
				handler.logger.WarnContext(ctx, "Forgotten uploads in storage could not be ended.", "error", err)
			}
		})
	})

	tasks.Wait()
}

// Occupy waits for one of the places for parts that pass through this server. The caller releases it. Class says who
// goes first, from 0 for the assets of a deployment to 3 for work that nobody waits for.
func (handler *Handler) Occupy(ctx context.Context, class int, workspace uuid.UUID, work uuid.UUID) (func(), error) {
	return handler.slots.take(ctx, class, workspace, work)
}

// Throttle waits until the limit of bytes for each second allows the next ones. Count is at most 256 KiB.
func (handler *Handler) Throttle(ctx context.Context, count int) error {
	if handler.rate == nil {
		return nil
	}

	return handler.rate.WaitN(ctx, count)
}

func (handler *Handler) locate(ctx context.Context, transfer *Transfer) (Publisher, asset.Store, error) {
	publisher := handler.publishers[transfer.Purpose]

	if publisher == nil || transfer.profile == nil {
		return nil, nil, fmt.Errorf("transfers for %q have no storage", transfer.Purpose)
	}

	store, err := publisher.Store(ctx, *transfer.profile)

	return publisher, store, err
}

// wait returns when something changed, when it is time to look again, or when the deadline passed, which returns false.
func (handler *Handler) wait(ctx context.Context, signal <-chan struct{}, deadline time.Time) (bool, error) {
	timer := time.NewTimer(min(time.Until(deadline), pollInterval))

	defer timer.Stop()

	select {
	case <-ctx.Done():
		return false, ctx.Err()
	case <-handler.closing:
		return false, nil
	case <-signal:
	case <-timer.C:
	}

	return time.Now().Before(deadline), nil
}

func every(ctx context.Context, interval time.Duration, work func()) {
	ticker := time.NewTicker(interval)

	defer ticker.Stop()

	for ctx.Err() == nil {
		work()

		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
}

func busy(delay time.Duration) error {
	refused := fault.New(
		http.StatusTooManyRequests, "transfer_limit", "Too many parts are waiting. Try again shortly.",
	)

	refused.Wait = delay

	return refused
}
