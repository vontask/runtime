package server

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/build"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/keyring"
	"github.com/vontask/runtime/internal/control/storage"
	"github.com/vontask/runtime/internal/update"
)

const trialInterval = time.Second

// trial holds a new version back until its updater has accepted it. Returning to the copy of the database loses nothing
// as long as this version has changed nothing.
type trial struct {
	pool *pgxpool.Pool

	depot *storage.Depot

	ring *keyring.Ring

	mailbox *update.Mailbox

	version string
}

func newTrial(
	pool *pgxpool.Pool, depot *storage.Depot, ring *keyring.Ring, mailbox *update.Mailbox,
) *trial {
	return &trial{pool: pool, depot: depot, ring: ring, mailbox: mailbox, version: build.Version()}
}

// examine checks everything that a start does not check already.
func (trial *trial) examine(ctx context.Context) error {
	limited, cancel := context.WithTimeout(ctx, 10*time.Second)

	defer cancel()

	inspection, err := database.Inspect(limited, trial.pool)

	if err != nil {
		return errors.New("the database could not be read")
	}

	if inspection.Pending > 0 {
		return fmt.Errorf("%d migrations have not been applied", inspection.Pending)
	}

	if _, err := trial.ring.Active(limited, trial.pool); err != nil {
		return errors.New("the master key of the database could not be used")
	}

	moved, err := trial.depot.Moved(limited)

	if err != nil {
		return errors.New("the asset storage could not be read")
	}

	if len(moved) > 0 {
		return errors.New("the asset storage has another location than before")
	}

	return nil
}

// hold returns nil once this version may work. It returns at once outside a trial.
func (trial *trial) hold(ctx context.Context) error {
	for {
		current, err := trial.mailbox.Trial(trial.version)

		if err == nil && current == nil {
			return nil
		}

		if err == nil {
			answer := update.Answer{ID: current.ID, Version: trial.version}

			if problem := trial.examine(ctx); problem != nil {
				answer.Problem = problem.Error()
			} else {
				answer.Healthy = true
			}

			err = trial.mailbox.Respond(answer)
		}

		if err != nil {
			return fmt.Errorf("exchange with the updater: %w", err)
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(trialInterval):
		}
	}
}

// confirm tells an updater that returned to this version that it works.
func (trial *trial) confirm(ctx context.Context) error {
	if trial.mailbox == nil {
		return nil
	}

	status, err := trial.mailbox.Status()

	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("read the status of the updater: %w", err)
	}

	last := status.Replacement

	if last == nil || last.Ended() || last.Stage != update.StageRestoring || last.From != trial.version {
		return nil
	}

	if err := trial.examine(ctx); err != nil {
		return err
	}

	return trial.mailbox.Respond(update.Answer{ID: last.ID, Version: trial.version, Healthy: true})
}

// guard answers only whether the process lives while a trial lasts.
func (server *Server) guard(next http.Handler) http.Handler {
	refusal := fault.New(
		http.StatusServiceUnavailable, "updating", "The Runtime server is being updated. Try again in a moment.",
	)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if server.trying.Load() && r.URL.Path != "/healthz" {
			w.Header().Set("Retry-After", "5")

			httpapi.Fail(w, r, refusal)

			return
		}

		next.ServeHTTP(w, r)
	})
}
