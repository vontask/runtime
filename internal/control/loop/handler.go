// Package loop turns what agents find in live files into configuration, and people's decisions into rulings for agents.
//
// It has no store of configuration and no way to publish of its own. Every change passes through a draft, the same
// checks, and the same gate as an edit by a person.
package loop

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/configuration"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/governance"
	"github.com/vontask/runtime/internal/release"
)

// Resolver returns the policy in effect at each place. It must read through the source it receives, because Loop
// relies on the answer inside the transaction that publishes.
type Resolver func(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	places []governance.LoopPlace,
) (map[governance.LoopPlace]governance.LoopPolicy, error)

// Proposals opens and ends proposals of drafts, and records exceptions from the recognition of credentials.
type Proposals interface {
	ProposeDraft(ctx context.Context, workspace uuid.UUID, draft uuid.UUID, reason string) (uuid.UUID, error)

	ExtendProposal(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, draft uuid.UUID) error

	RetractProposal(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, draft uuid.UUID, comment string) error

	ExemptCredentials(ctx context.Context, exemption governance.Exemption) error
}

// Bundles issues new policy bundles to agents within the transaction that changed a ruling.
type Bundles interface {
	Refresh(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, agents []uuid.UUID) error
}

// Vault returns secret values. Loop compares content with them and keeps none outside it.
type Vault interface {
	Open(
		ctx context.Context,
		source database.Source,
		workspace uuid.UUID,
		references []release.Secret,
	) (map[release.Secret]string, error)

	// FillStage stores a credential that an agent delivered until the change that needs it is published.
	FillStage(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, stage uuid.UUID, value string) error

	OpenStages(
		ctx context.Context,
		source database.Source,
		workspace uuid.UUID,
		stages []uuid.UUID,
	) (map[uuid.UUID]string, error)
}

type Options struct {
	Drafts *configuration.Handler

	Proposals Proposals

	Bundles Bundles

	Vault Vault

	// Uploads brings changed binaries into asset storage. Without it, they wait.
	Uploads Uploads

	// Inventories holds the new files that policy may ask to adopt. Without it, nothing is adopted.
	Inventories Inventories

	Resolver Resolver

	// PollInterval is how often Loop looks for work. It defaults to two seconds.
	PollInterval time.Duration

	Logger *slog.Logger
}

// Handler records observations, reconciles them with configuration, and serves decisions about them.
type Handler struct {
	pool *pgxpool.Pool

	drafts *configuration.Handler

	proposals Proposals

	bundles Bundles

	vault Vault

	uploads Uploads

	inventories Inventories

	resolve Resolver

	pollInterval time.Duration

	logger *slog.Logger

	// wake starts a reconciliation without waiting for the next look at the database.
	wake chan struct{}
}

func NewHandler(pool *pgxpool.Pool, options Options) *Handler {
	handler := &Handler{
		pool:         pool,
		drafts:       options.Drafts,
		proposals:    options.Proposals,
		bundles:      options.Bundles,
		vault:        options.Vault,
		uploads:      options.Uploads,
		inventories:  options.Inventories,
		resolve:      options.Resolver,
		pollInterval: options.PollInterval,
		logger:       options.Logger,
		wake:         make(chan struct{}, 1),
	}

	if handler.pollInterval <= 0 {
		handler.pollInterval = defaultPollInterval
	}

	return handler
}

const (
	defaultPollInterval = 2 * time.Second

	reviewInterval = 30 * time.Second

	pruneInterval = time.Hour
)

// Run reconciles until the context ends. Any number of servers may run it.
func (handler *Handler) Run(ctx context.Context) {
	poll := time.NewTicker(handler.pollInterval)

	defer poll.Stop()

	prune := time.NewTicker(pruneInterval)

	defer prune.Stop()

	review := time.NewTicker(reviewInterval)

	defer review.Stop()

	handler.resumeStranded(ctx)

	for {
		for ctx.Err() == nil {
			worked, err := handler.ReconcileNext(ctx)

			if err != nil && ctx.Err() == nil {
				handler.logger.WarnContext(ctx, "Live changes could not be reconciled.", "error", err)
			}

			if !worked {
				break
			}
		}

		select {
		case <-ctx.Done():
			return
		case <-handler.wake:
		case <-poll.C:
		case <-review.C:
			if err := handler.ReviewConditions(ctx); err != nil && ctx.Err() == nil {
				handler.logger.WarnContext(ctx, "Live change issues could not be reviewed.", "error", err)
			}
		case <-prune.C:
			if err := handler.PruneChanges(ctx); err != nil && ctx.Err() == nil {
				handler.logger.WarnContext(ctx, "Old live changes could not be pruned.", "error", err)
			}

			handler.resumeStranded(ctx)
		}
	}
}

func (handler *Handler) resumeStranded(ctx context.Context) {
	if err := handler.ResumeChanges(ctx); err != nil && ctx.Err() == nil {
		handler.logger.WarnContext(ctx, "Stranded live changes could not be resumed.", "error", err)
	}
}

func (handler *Handler) wakeUp() {
	select {
	case handler.wake <- struct{}{}:
	default:
	}
}

// ResumeAssets makes every open change and new file that needs the bytes of a file due again. Whoever verified an upload, gave up on
// it, or decided about its content calls it in the same transaction.
func (handler *Handler) ResumeAssets(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, digest string) error {
	const statement = `
		WITH waiting AS (
			SELECT t.application_id, t.environment_id FROM loop_targets t
			WHERE t.workspace_id = $1 AND (EXISTS (
				SELECT 1 FROM loop_changes c WHERE c.application_id = t.application_id
					AND c.environment_id = t.environment_id AND c.current AND c.state = ANY ($3)
					AND (c.digest = $2 OR c.successor->>'digest' = $2)
			) OR EXISTS (
				SELECT 1 FROM instances i JOIN discovery_files f ON f.instance_id = i.id
				WHERE i.application_id = t.application_id AND i.environment_id = t.environment_id AND f.digest = $2
					AND f.adoption IN ('waiting', 'held', 'proposed')
			)) ORDER BY t.application_id, t.environment_id FOR UPDATE
		)
		UPDATE loop_targets t SET touched = touched + 1, due_at = now() FROM waiting w
		WHERE t.application_id = w.application_id AND t.environment_id = w.environment_id`

	if _, err := tx.Exec(ctx, statement, workspace, digest, openStates); err != nil {
		return fmt.Errorf("resume live changes: %w", err)
	}

	return nil
}
