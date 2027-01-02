// Package recoveries backs up the control plane itself and restores it on a machine that has none. It decides when a
// backup is made and what belongs to it. The package internal/recovery defines how it is stored.
package recoveries

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/settings"
)

// defaultInterval is the time between two looks at the schedule and the queue.
const defaultInterval = 15 * time.Second

// Options holds what a Handler needs besides the database.
type Options struct {
	Creator Creator

	Settings settings.Recovery

	// Interval is the time between two looks at the schedule. Zero keeps the default.
	Interval time.Duration

	Logger *slog.Logger
}

// Handler serves the backups of the control plane to installation administrators and makes them on schedule.
type Handler struct {
	pool *pgxpool.Pool

	options Options

	// wake asks the loop to look again at once.
	wake chan struct{}
}

// NewHandler starts nothing. Run makes the backups.
func NewHandler(pool *pgxpool.Pool, options Options) *Handler {
	if options.Interval == 0 {
		options.Interval = defaultInterval
	}

	return &Handler{pool: pool, options: options, wake: make(chan struct{}, 1)}
}

func (handler *Handler) stir() {
	select {
	case handler.wake <- struct{}{}:
	default:
	}
}

// Holds reports whether a backup is being made whose copy of the database could refer to assets that were discarded
// since.
func Holds(ctx context.Context, source database.Source) (bool, error) {
	const statement = "SELECT EXISTS (SELECT FROM recovery_runs WHERE state = 'running' AND leased_until > clock_timestamp())"

	var held bool

	err := source.QueryRow(ctx, statement).Scan(&held)

	return held, err
}

// administer runs an operation only for an installation administrator, because a backup covers every workspace.
func administer[Result any](
	w http.ResponseWriter,
	r *http.Request,
	status int,
	work func(context.Context) (Result, error),
) {
	if !access.Current(r.Context()).Administrator {
		httpapi.Fail(w, r, fault.Forbidden("Only an installation administrator can manage backups of Runtime."))

		return
	}

	result, err := work(r.Context())

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, status, result)
}

// record writes to the log of the installation, which no workspace can read.
func record(ctx context.Context, tx pgx.Tx, entry audit.Record) error {
	entry.Kind = "recovery"

	return audit.Write(ctx, tx, entry)
}
