// Package workflows owns reusable definitions of ordered steps, their schedules, and the runs that carry them out.
//
// A run resolves its targets when it starts and records them with provenance. Server replicas claim schedules and
// runs through the database, so no process holds authority in memory, and a restarted server resumes the work of a
// run whose claim lapsed. Every step is authorised for each instance at execution time, in the name of the run's
// author, and deployment steps create ordinary deployments that pass the governance gate.
package workflows

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/protocol"
)

const (
	defaultPollInterval = time.Second

	defaultClaimDuration = protocol.LeaseDuration

	defaultScheduleGrace = time.Minute

	defaultRetryDelay = 500 * time.Millisecond

	defaultCapacity = 8
)

// Member is one instance a scope currently contains.
type Member struct {
	Instance uuid.UUID

	Application uuid.UUID

	Environment uuid.UUID

	Name string

	Ordinal int
}

// Membership resolves the instances of a scope when a run starts. The base implementation follows homes: an
// application belongs to every scope in its lineage. Included groups, included applications, included instances and
// rules can replace this implementation without changing runs.
type Membership interface {
	Instances(ctx context.Context, source database.Source, workspace uuid.UUID, scope uuid.UUID) ([]Member, error)
}

// ScopeMembership resolves a scope to every instance of an application in its lineage.
type ScopeMembership struct{}

// Instances returns the active instances whose application lives in the scope or beneath it.
func (ScopeMembership) Instances(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	scope uuid.UUID,
) ([]Member, error) {
	const statement = `
		SELECT i.id, i.application_id, i.environment_id, i.name, i.ordinal
		FROM instances i JOIN scopes a ON a.id = i.application_id AND a.workspace_id = i.workspace_id
		WHERE i.workspace_id = $1 AND i.removed_at IS NULL AND $2 = ANY (a.lineage)
		ORDER BY i.id`

	rows, err := source.Query(ctx, statement, workspace, scope)

	if err != nil {
		return nil, fmt.Errorf("resolve workflow scope: %w", err)
	}

	members, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Member, error) {
		var member Member

		err := row.Scan(&member.Instance, &member.Application, &member.Environment, &member.Name, &member.Ordinal)

		return member, err
	})

	if err != nil {
		return nil, fmt.Errorf("resolve workflow scope: %w", err)
	}

	return members, nil
}

// PowerRequest asks for a lifecycle command on one instance.
type PowerRequest struct {
	Workspace uuid.UUID

	Instance uuid.UUID

	Application uuid.UUID

	Environment uuid.UUID

	Action string

	// Key identifies the work so that repeating it after a restart adopts the same operation.
	Key string
}

// CommandRequest asks for one console line. The line must never be logged or recorded.
type CommandRequest struct {
	Workspace uuid.UUID

	Instance uuid.UUID

	Application uuid.UUID

	Environment uuid.UUID

	Line string

	Key string
}

// BackupRequest asks for a backup of one instance.
type BackupRequest struct {
	Workspace uuid.UUID

	Instance uuid.UUID

	Application uuid.UUID

	Environment uuid.UUID

	Label string

	Key string
}

// DeployRequest asks for an ordinary deployment of a release to its application and environment.
type DeployRequest struct {
	Workspace uuid.UUID

	Application uuid.UUID

	Environment uuid.UUID

	Release uuid.UUID

	Key string
}

// Work is accepted work that ends only when the work itself ends or the context is cancelled.
type Work interface {
	// Reference is the ID of the underlying operation, deployment, or backup, or the zero ID when there is none.
	Reference() uuid.UUID

	// Wait blocks until the work ends, fails, or ctx ends.
	Wait(ctx context.Context) error
}

// Commander sends one console line to an instance through the existing command mechanism.
type Commander interface {
	SendCommand(ctx context.Context, workspace uuid.UUID, instance uuid.UUID, line string) error
}

// BackupAction is the narrow interface a backups capability implements for workflow backup steps. The server wires
// an implementation into its action adapter; tests supply a fake. The returned Work must finish when the backup
// itself has finished, not when it was requested.
type BackupAction interface {
	Backup(ctx context.Context, request BackupRequest) (Work, error)
}

// Actions carries out the steps that touch an instance or a release. Implementations must treat a repeated Key as
// the same work: a run may be resumed by another server after a crash.
type Actions interface {
	Power(ctx context.Context, request PowerRequest) (Work, error)

	Command(ctx context.Context, request CommandRequest) error

	Backup(ctx context.Context, request BackupRequest) (Work, error)

	Deploy(ctx context.Context, request DeployRequest) (Work, error)
}

// MissingActions makes steps that need an action fail with a clear code until the capability is wired.
type MissingActions struct{}

type missingWork struct{}

func (missingWork) Reference() uuid.UUID { return uuid.Nil }

func (missingWork) Wait(context.Context) error { return actionsUnavailable() }

// Power reports that no power action is installed.
func (MissingActions) Power(context.Context, PowerRequest) (Work, error) {
	return nil, actionsUnavailable()
}

// Command reports that no command action is installed.
func (MissingActions) Command(context.Context, CommandRequest) error { return actionsUnavailable() }

// Backup reports that no backup action is installed.
func (MissingActions) Backup(context.Context, BackupRequest) (Work, error) {
	return nil, actionsUnavailable()
}

// Deploy reports that no deployment action is installed.
func (MissingActions) Deploy(context.Context, DeployRequest) (Work, error) {
	return nil, actionsUnavailable()
}

func actionsUnavailable() error {
	return fmt.Errorf("no workflow action is installed")
}

// Options holds what the workflows domain borrows from the rest of the control plane.
type Options struct {
	// Membership resolves scopes to instances. Without one, homes are followed.
	Membership Membership

	// Actions carries out steps. Without one, every step that needs an action fails.
	Actions Actions

	// Now supplies the time used for schedules. It defaults to the system clock in UTC.
	Now func() time.Time

	// PollInterval is how often schedules are examined and running work is checked. It defaults to one second.
	PollInterval time.Duration

	// ClaimDuration bounds how long a cron cleanup may ignore a failed action. It defaults to the operation lease.
	ClaimDuration time.Duration

	// ScheduleGrace is how late a scheduled occurrence may be noticed and still run normally. It defaults to a minute.
	ScheduleGrace time.Duration

	// RetryDelay is how long a failed attempt waits before its retry. It defaults to half a second.
	RetryDelay time.Duration

	// Capacity bounds how many runs one server works on at once. It defaults to eight.
	Capacity int

	Logger *slog.Logger
}

// Handler serves workflows, runs, and schedules, and carries out queued work in the background.
type Handler struct {
	pool *pgxpool.Pool

	membership Membership

	actions Actions

	now func() time.Time

	pollInterval time.Duration

	claimDuration time.Duration

	scheduleGrace time.Duration

	retryDelay time.Duration

	capacity int

	logger *slog.Logger

	signal chan struct{}
}

// NewHandler builds a workflows handler. It starts no background work.
func NewHandler(pool *pgxpool.Pool, options Options) *Handler {
	handler := &Handler{
		pool:          pool,
		membership:    options.Membership,
		actions:       options.Actions,
		now:           options.Now,
		pollInterval:  options.PollInterval,
		claimDuration: options.ClaimDuration,
		scheduleGrace: options.ScheduleGrace,
		retryDelay:    options.RetryDelay,
		capacity:      options.Capacity,
		logger:        options.Logger,
		signal:        make(chan struct{}, 1),
	}

	if handler.membership == nil {
		handler.membership = ScopeMembership{}
	}

	if handler.actions == nil {
		handler.actions = MissingActions{}
	}

	if handler.now == nil {
		handler.now = func() time.Time { return time.Now().UTC() }
	}

	if handler.pollInterval <= 0 {
		handler.pollInterval = defaultPollInterval
	}

	if handler.claimDuration <= 0 {
		handler.claimDuration = defaultClaimDuration
	}

	if handler.scheduleGrace <= 0 {
		handler.scheduleGrace = defaultScheduleGrace
	}

	if handler.retryDelay < 0 {
		handler.retryDelay = 0
	} else if handler.retryDelay == 0 {
		handler.retryDelay = defaultRetryDelay
	}

	if handler.capacity <= 0 {
		handler.capacity = defaultCapacity
	}

	if handler.logger == nil {
		handler.logger = slog.Default()
	}

	return handler
}

// Wave wakes this server to look for schedules and runs at once.
func (handler *Handler) Wake() {
	select {
	case handler.signal <- struct{}{}:
	default:
	}
}

// Run processes schedules and executes claimed runs until the context ends. Several servers may run it at once.
func (handler *Handler) Run(ctx context.Context) {
	ticker := time.NewTicker(handler.pollInterval)
	defer ticker.Stop()

	var working sync.WaitGroup
	slots := make(chan struct{}, handler.capacity)

	defer working.Wait()

	for ctx.Err() == nil {
		if err := handler.processSchedules(ctx); err != nil && ctx.Err() == nil {
			handler.logger.WarnContext(ctx, "Workflow schedules could not be processed.", "error", err)
		}

		for len(slots) < cap(slots) {
			claimed, err := handler.claimRun(ctx)

			if err != nil && ctx.Err() == nil {
				handler.logger.WarnContext(ctx, "A workflow run could not be claimed.", "error", err)
			}

			if err != nil || claimed == nil {
				break
			}

			slots <- struct{}{}
			working.Add(1)

			go func(run *runClaim) {
				defer working.Done()
				defer func() {
					<-slots
					handler.Wake()
				}()

				handler.executeRun(ctx, run)
			}(claimed)
		}

		select {
		case <-ctx.Done():
		case <-handler.signal:
		case <-ticker.C:
		}
	}
}
