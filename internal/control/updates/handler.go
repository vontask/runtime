// Package updates plans and follows updates of the control plane and the agents of the installation. It only ever names
// a version: the updater of each component decides whether a release is genuine and whether it works.
package updates

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/events"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/update"
	"github.com/vontask/runtime/internal/update/trust"
)

// Options holds what a Handler needs besides the database.
type Options struct {
	// Version is that of the running server.
	Version string

	// Source is where releases are looked for. Without one, every check fails.
	Source update.Source

	Verifier *trust.Verifier

	// Mailbox belongs to the updater of this server and is nil when there is none.
	Mailbox *update.Mailbox

	// Discard removes a copy of the database.
	Discard func(ctx context.Context, name string) error

	// Interval is the time between two looks at the active run.
	Interval time.Duration

	Logger *slog.Logger
}

// Handler serves updates to installation administrators and carries out their runs.
type Handler struct {
	pool    *pgxpool.Pool
	options Options

	// wake asks the loop to look again at once.
	wake chan struct{}
}

// NewHandler starts nothing. Run carries out the runs.
func NewHandler(pool *pgxpool.Pool, options Options) *Handler {
	if options.Interval == 0 {
		options.Interval = 5 * time.Second
	}

	return &Handler{pool: pool, options: options, wake: make(chan struct{}, 1)}
}

// development reports whether this build can be compared with no release.
func (handler *Handler) development() bool {
	_, err := update.ParseVersion(handler.options.Version)

	return err != nil
}

func (handler *Handler) stir() {
	select {
	case handler.wake <- struct{}{}:
	default:
	}
}

// administer runs an operation only for an installation administrator, because updates affect every workspace.
func administer[Result any](
	w http.ResponseWriter, r *http.Request, status int, work func(context.Context) (Result, error),
) {
	if !access.Current(r.Context()).Administrator {
		httpapi.Fail(w, r, fault.Forbidden("Only an installation administrator can manage updates."))

		return
	}

	result, err := work(r.Context())

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, status, result)
}

// change runs work while nobody else changes the settings or a run.
func (handler *Handler) change(ctx context.Context, work func(pgx.Tx) error) error {
	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT FROM update_settings FOR UPDATE"); err != nil {
			return fmt.Errorf("lock updates: %w", err)
		}

		return work(tx)
	})
}

func readClock(ctx context.Context, source database.Source) (time.Time, error) {
	var now time.Time

	if err := source.QueryRow(ctx, "SELECT clock_timestamp()").Scan(&now); err != nil {
		return time.Time{}, fmt.Errorf("read clock: %w", err)
	}

	return now, nil
}

// announce sends an event without details to every workspace.
func announce(ctx context.Context, tx pgx.Tx, kind string, resource uuid.UUID) error {
	rows, err := tx.Query(ctx, "SELECT id FROM workspaces ORDER BY id")

	if err != nil {
		return fmt.Errorf("list workspaces: %w", err)
	}

	workspaces, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])

	if err != nil {
		return fmt.Errorf("list workspaces: %w", err)
	}

	for _, workspace := range workspaces {
		err := events.Append(ctx, tx, events.Event{Workspace: workspace, Type: kind, Resource: resource})

		if err != nil {
			return err
		}
	}

	return nil
}

// record writes to the log of the installation, which no workspace can read.
func record(ctx context.Context, tx pgx.Tx, action string, resource uuid.UUID, details map[string]any) error {
	return audit.Write(ctx, tx, audit.Record{Action: action, Kind: "update", Resource: resource, Details: details})
}

// status reads what the updater of this server published.
func (handler *Handler) status() (update.Status, bool) {
	if handler.options.Mailbox == nil {
		return update.Status{}, false
	}

	status, err := handler.options.Mailbox.Status()

	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		handler.options.Logger.Warn("The status of the updater could not be read.", "error", err)
	}

	return status, err == nil
}

func (handler *Handler) describeUpdater() generated.Updater {
	if handler.options.Mailbox == nil {
		return generated.Updater{State: generated.UpdaterMissing}
	}

	status, present := handler.status()

	// An updater announces itself as soon as it starts, so there is none that has never done so.
	if !present {
		return generated.Updater{State: generated.UpdaterMissing}
	}

	described := generated.Updater{
		State: generated.UpdaterReady, Kind: new(generated.UpdaterKind(status.Kind)),
		Version: new(status.Updater), ReportedAt: new(status.ReportedAt),
	}

	switch {
	case time.Since(status.ReportedAt) > update.Silence:
		described.State = generated.UpdaterSilent
	case status.Replacement != nil && !status.Replacement.Ended():
		described.State = generated.UpdaterBusy
	}

	return described
}

// describeActor returns nil when nobody is recorded.
func describeActor(kind *string, id *uuid.UUID, name *string) *generated.Actor {
	if kind == nil || name == nil {
		return nil
	}

	return &generated.Actor{Kind: generated.ActorKind(*kind), ID: id, Name: *name}
}

// GetUpdates returns the overview of the installation.
func (handler *Handler) GetUpdates(w http.ResponseWriter, r *http.Request) {
	administer(w, r, http.StatusOK, handler.overview)
}

func (handler *Handler) overview(ctx context.Context) (generated.UpdateOverview, error) {
	found, err := handler.load(ctx, handler.pool)

	if err != nil {
		return generated.UpdateOverview{}, err
	}

	overview := generated.UpdateOverview{
		Version: handler.options.Version, Development: handler.development(), Channel: found.settings.Channel,
		Pin: found.settings.Pin, Updater: found.updater, Agents: found.summarise(), Notices: found.notices(),
		CheckedAt: found.check.succeeded,
	}

	if installed, err := update.ParseVersion(handler.options.Version); err == nil {
		overview.InstalledChannel = new(generated.UpdateChannel(installed.Channel()))
	}

	if found.check.code != nil {
		overview.CheckFailure = &generated.UpdateNotice{Code: *found.check.code, Message: *found.check.message}
	}

	if available := found.available(); available != nil {
		overview.Available = new(found.describe(*available))
	}

	active, err := findRun(ctx, handler.pool, "r.finished_at IS NULL")

	if err != nil {
		return generated.UpdateOverview{}, err
	}

	last, err := findRun(ctx, handler.pool, "r.finished_at IS NOT NULL")

	if err != nil {
		return generated.UpdateOverview{}, err
	}

	if last != nil {
		overview.LastRun = new(last.describe())
	}

	if active != nil {
		overview.ActiveRun = new(active.describe())

		return overview, nil
	}

	chosen, err := handler.elect(ctx, handler.pool, found)

	if err != nil {
		return generated.UpdateOverview{}, err
	}

	if chosen != nil {
		open, next := found.calendar.look(found.now)

		if open {
			next = found.now.UTC()
		}

		overview.NextAutomaticAt = &next
	}

	return overview, nil
}
