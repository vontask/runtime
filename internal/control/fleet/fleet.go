// Package fleet owns agents, targets, instances, operations, and deployments.
//
// Every change to a target's instances happens while its row is locked, in the order target, workspace placement lock,
// and operation. A transaction that takes them in another order can deadlock.
package fleet

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

const (
	reconcileInterval = 3 * time.Second

	reconcileTimeout = time.Minute
)

// Clock returns the time that leases and freshness are judged by. The source is the transaction in progress.
type Clock func(ctx context.Context, source database.Source) (time.Time, error)

// Loader returns a release's manifest and its digest.
type Loader func(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	id uuid.UUID,
) (release.Manifest, string, error)

// Reader returns stored content by digest. The fleet has already established that the agent may read it.
type Reader func(ctx context.Context, source database.Source, workspace uuid.UUID, digest string) ([]byte, error)

// Vault opens pinned secret versions. The fleet calls it only for an operation it has just leased.
type Vault interface {
	Open(
		ctx context.Context,
		source database.Source,
		workspace uuid.UUID,
		references []release.Secret,
	) (map[release.Secret]string, error)
}

// Policies supplies the signed policy that agents apply to live changes.
type Policies interface {
	// CurrentVersion returns zero for an agent without a bundle.
	CurrentVersion(ctx context.Context, workspace uuid.UUID, agent uuid.UUID) (int64, error)

	ReadBundle(ctx context.Context, agent uuid.UUID) (protocol.SignedBundle, error)

	// PinKey returns the public key that signs bundles.
	PinKey(ctx context.Context, tx pgx.Tx) (string, error)
}

// Registries opens the access to the registry an image comes from. It returns nil for a registry without one.
type Registries interface {
	Open(ctx context.Context, source database.Source, workspace uuid.UUID, image string) (*protocol.Registry, error)
}

// Options holds what the fleet borrows from the rest of the control plane.
type Options struct {
	// Address is where agents reach the server.
	Address string

	Loader Loader

	Reader Reader

	// Assets supplies asset content. Without one, a release that uses assets cannot be staged.
	Assets Assets

	Vault Vault

	// Registries supplies access to private images. Without it, agents pull only public ones.
	Registries Registries

	// Clock defaults to the database's clock, so that replicas agree about time.
	Clock Clock

	// Gate judges deployments before they start. Without one, nothing needs approval.
	Gate Gate

	// Subscriptions says where published configuration is applied by itself. Without it, that happens nowhere.
	Subscriptions Subscriptions

	// Sessions keeps agents' session channels. Without it, agents have none.
	Sessions Sessions

	// Transfers moves large files. Without it, agents take part in none.
	Transfers Transfers

	// Inventories receives the results of searches for unmanaged files. Without it, agents cannot send any.
	Inventories Inventories

	// Observations stores what agents found in live files. Without it, agents report none.
	Observations Observations

	// Deliveries stores credentials that policy bundles asked for. Without it, none are accepted.
	Deliveries Observations

	// Updates exchanges updates with agents. Without it, agents are updated by hand.
	Updates Observations

	// Policies supplies policy bundles. Without it, agents have none.
	Policies Policies

	// Obligations reads what policies may have to do to an instance. Without it, any provider that can run an instance
	// may hold it.
	Obligations Obligations

	// Settling bounds the final incremental pass of a relocation. Zero uses 30 minutes.
	Settling time.Duration

	// Permits answers agents that ask before they replace the data of an instance. Without it they never go ahead.
	Permits Permits

	// Policy judges administrative changes such as the retention rule for moved data.
	Policy access.Gate
	// Settle decides about an instance that a change of its labels brought within reach of a grant on a group.
	// Without it, such an instance waits for approval.
	Settle func(ctx context.Context, tx pgx.Tx, workspace uuid.UUID) error

	// Refuse records an attempt that was denied, outside the transaction that failed.
	Refuse func(ctx context.Context, record audit.Record)

	// Verify repeats authentication for streams. Without it, a stream still rechecks its permission and placement.
	Verify func(*http.Request) error

	// Closing ends long polls when the server shuts down.
	Closing <-chan struct{}
}

// Handler serves the fleet's public endpoints. Gateway serves its agents.
type Handler struct {
	pool *pgxpool.Pool

	address string

	loader Loader

	reader Reader

	assets Assets

	vault Vault

	registries Registries

	clock Clock

	gate Gate

	subscriptions Subscriptions

	sessions Sessions

	transfers Transfers

	inventories Inventories

	observations Observations

	deliveries Observations

	updates Observations

	policies Policies

	obligations Obligations

	settling time.Duration

	permits Permits

	policy access.Gate
	settle func(ctx context.Context, tx pgx.Tx, workspace uuid.UUID) error

	refuse func(ctx context.Context, record audit.Record)

	grace grace

	watch watch

	verify func(*http.Request) error

	closing <-chan struct{}

	signals *switchboard
}

func NewHandler(pool *pgxpool.Pool, options Options) *Handler {
	clock := options.Clock

	if clock == nil {
		clock = readClock
	}

	return &Handler{
		pool:          pool,
		address:       options.Address,
		subscriptions: options.Subscriptions,
		loader:        options.Loader,
		reader:        options.Reader,
		assets:        options.Assets,
		vault:         options.Vault,
		registries:    options.Registries,
		clock:         clock,
		settle:        options.Settle,
		gate:          options.Gate,
		sessions:      options.Sessions,
		transfers:     options.Transfers,
		inventories:   options.Inventories,
		observations:  options.Observations,
		updates:       options.Updates,
		deliveries:    options.Deliveries,
		policies:      options.Policies,
		obligations:   options.Obligations,
		settling:      options.Settling,
		permits:       options.Permits,
		policy:        options.Policy,
		refuse:        options.Refuse,
		verify:        options.Verify,
		closing:       options.Closing,
		signals:       newSwitchboard(pool),
	}
}

func readClock(ctx context.Context, source database.Source) (time.Time, error) {
	var now time.Time

	if err := source.QueryRow(ctx, "SELECT clock_timestamp()").Scan(&now); err != nil {
		return time.Time{}, fmt.Errorf("read database clock: %w", err)
	}

	return now, nil
}

// RunLoops expires leases and reconciles targets until the context ends. Several servers may run it at once.
func (handler *Handler) RunLoops(ctx context.Context) {
	listening := make(chan struct{})

	go func() {
		defer close(listening)

		handler.signals.run(ctx)
	}()

	signal, leave := handler.signals.join(uuid.Nil)

	defer leave()

	ticker := time.NewTicker(reconcileInterval)

	defer ticker.Stop()

	for ctx.Err() == nil {
		if err := handler.ExpireLeases(ctx); err != nil && ctx.Err() == nil {
			slog.ErrorContext(ctx, "Expired leases could not be recovered.", "error", err)
		}

		if err := handler.ReconcileTargets(ctx); err != nil && ctx.Err() == nil {
			slog.ErrorContext(ctx, "Deployment targets could not be reconciled.", "error", err)
		}

		if err := handler.AdvanceMigrations(ctx); err != nil && ctx.Err() == nil {
			slog.ErrorContext(ctx, "Relocations could not be advanced.", "error", err)
		}

		if err := handler.AnnounceAgents(ctx); err != nil && ctx.Err() == nil {
			slog.ErrorContext(ctx, "Agents could not be announced.", "error", err)
		}

		select {
		case <-ctx.Done():
		case <-signal:
		case <-ticker.C:
		}
	}

	<-listening
}

// collectRows runs a query and adds the action to any error.
func collectRows[Item any](
	ctx context.Context,
	source database.Source,
	scan pgx.RowToFunc[Item],
	action string,
	statement string,
	arguments ...any,
) ([]Item, error) {
	rows, err := source.Query(ctx, statement, arguments...)

	if err != nil {
		return nil, fmt.Errorf("%s: %w", action, err)
	}

	items, err := pgx.CollectRows(rows, scan)

	if err != nil {
		return nil, fmt.Errorf("%s: %w", action, err)
	}

	return items, nil
}

// collectOne returns not_found for the resource when the query has no row.
func collectOne[Item any](
	ctx context.Context,
	source database.Source,
	scan pgx.RowToFunc[Item],
	resource string,
	statement string,
	arguments ...any,
) (Item, error) {
	var none Item

	items, err := collectRows(ctx, source, scan, "read "+resource, statement, arguments...)

	if err != nil {
		return none, err
	}

	if len(items) == 0 {
		return none, fault.Missing(resource)
	}

	return items[0], nil
}

func runStatement(
	ctx context.Context,
	source database.Source,
	action string,
	statement string,
	arguments ...any,
) error {
	if _, err := source.Exec(ctx, statement, arguments...); err != nil {
		return fmt.Errorf("%s: %w", action, err)
	}

	return nil
}

// requireResource authorises like access.Require but never reveals which lookup hid the resource.
func requireResource(ctx context.Context, source database.Source, request access.Request, resource string) error {
	err := access.Require(ctx, source, request)

	var failure *fault.Error

	if errors.As(err, &failure) && failure.Code == "not_found" {
		return fault.Missing(resource)
	}

	return err
}

// cleanText makes text from an agent storable and bounded.
func cleanText(text string, limit int) string {
	text = strings.ToValidUTF8(strings.ReplaceAll(text, "\x00", ""), "")

	if len(text) <= limit {
		return text
	}

	return strings.ToValidUTF8(text[:limit], "") + "…"
}

func optionalText(text string) *string {
	if text == "" {
		return nil
	}

	return &text
}

// CheckLabels limits how many labels something has and how long they are.
func CheckLabels(labels map[string]string) error {
	const count = 64
	const length = 256

	if len(labels) > count {
		return fault.Invalid(fmt.Sprintf("At most %d labels are allowed.", count))
	}

	for key, value := range labels {
		if key == "" || len(key) > length || len(value) > length || strings.ContainsRune(key+value, 0) {
			return fault.Invalid(fmt.Sprintf("Label names and values can have at most %d characters.", length))
		}
	}

	return nil
}
