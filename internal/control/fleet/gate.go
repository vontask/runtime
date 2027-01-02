package fleet

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/idempotency"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/resolve"
)

// awaiting is the state of a deployment that has not started, or that the gate held again.
const awaiting = "awaiting_approval"

// errGate marks an operation that cannot be issued because its deployment could not be judged.
var errGate = errors.New("deployment gate unavailable")

// Gate decides whether a deployment may start, and again whether each of its operations may be issued to an agent. It
// runs in the transaction that does so, while the target is locked.
type Gate interface {
	Judge(ctx context.Context, tx pgx.Tx, candidate Candidate) (Ruling, error)
}

// Candidate is a deployment that asks to start. Nothing in it can change without a new deployment.
type Candidate struct {
	Workspace uuid.UUID

	Deployment uuid.UUID

	Target uuid.UUID

	Application uuid.UUID

	Environment uuid.UUID

	Release uuid.UUID

	// Digest identifies the release's content as it was when the deployment was requested. Agents receive nothing else.
	Digest string

	Settings Settings

	// Author requested the deployment. The principal in the context may be somebody else who starts it later.
	Author access.Principal

	// live is whether the application keeps running while its files are replaced.
	live bool

	// previous is the active release at the time of the request. It is set before the start only for a live deployment.
	previous *uuid.UUID
}

// Settings are what a target says about how a release reaches its instances. The number of replicas is not one of them,
// because scaling needs no approval.
type Settings struct {
	Provider string `json:"provider"`

	Labels map[string]string `json:"labels"`

	Allowance int `json:"maxUnavailable"`
}

// Decision is what a gate says about a candidate. The zero value is not a decision and starts nothing.
type Decision string

const (
	DecisionAllow Decision = "allow"

	// DecisionHold keeps the deployment waiting until StartDeployment is called again.
	DecisionHold Decision = "hold"

	DecisionRefuse Decision = "refuse"
)

// Ruling explains a decision. Code and Message are shown to people, so they must not contain a secret value.
type Ruling struct {
	Decision Decision

	// Code is the stable error code of a refusal.
	Code string

	Message string

	// Policies describes the policy versions that decided, for the audit log.
	Policies []map[string]any
}

// createDeployment records a request to deploy a release. It returns the deployment and the target to reconcile, which
// is zero when a repeated key created nothing.
func (handler *Handler) createDeployment(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	release uuid.UUID,
	choice deploymentChoice,
	key *string,
) (uuid.UUID, uuid.UUID, error) {
	const find = `
		SELECT r.application_id, r.environment_id, r.digest, t.id, r.expired_at IS NOT NULL FROM releases r
		LEFT JOIN targets t ON t.application_id = r.application_id AND t.environment_id = r.environment_id
		WHERE r.workspace_id = $1 AND r.id = $2 FOR SHARE OF r`

	var application, environment uuid.UUID
	var digest string
	var target *uuid.UUID
	var expired bool

	// The lock keeps retention from expiring a release that this transaction is about to need.
	err := tx.QueryRow(ctx, find, workspace, release).Scan(&application, &environment, &digest, &target, &expired)

	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, uuid.Nil, fault.Missing("release")
	}

	if err != nil {
		return uuid.Nil, uuid.Nil, fmt.Errorf("read release: %w", err)
	}

	request := access.Request{
		Workspace: workspace, Permission: access.DeploymentCreate, Scope: application, Environment: &environment,
	}

	if err := requireResource(ctx, tx, request, "release"); err != nil {
		return uuid.Nil, uuid.Nil, err
	}

	id, err := uuid.NewV7()

	if err != nil {
		return uuid.Nil, uuid.Nil, fmt.Errorf("create deployment ID: %w", err)
	}

	id, created, err := idempotency.Reserve(ctx, tx, idempotency.Claim{
		Workspace: workspace,
		Action:    "deployment.create",
		Key:       key,
		Body:      choice.describe(release),
		Resource:  id,
	})

	if err != nil || !created {
		return id, uuid.Nil, err
	}

	if expired {
		return uuid.Nil, uuid.Nil, fault.Conflict(
			"release_expired", "Retention no longer keeps this release's assets. Create a new release instead.",
		)
	}

	if target == nil {
		return uuid.Nil, uuid.Nil, fault.Conflict(
			"target_missing", "Set the application's number of instances and what they run with in this environment before deploying.",
		)
	}

	owner, err := lockTarget(ctx, tx, *target, false)

	if err != nil {
		return uuid.Nil, uuid.Nil, err
	}

	if owner == nil {
		return uuid.Nil, uuid.Nil, fault.Missing("target")
	}

	now, err := handler.clock(ctx, tx)
	if err != nil {
		return uuid.Nil, uuid.Nil, err
	}

	held, err := targetHeld(ctx, tx, workspace, application, environment, now)
	if err != nil {
		return uuid.Nil, uuid.Nil, err
	}
	if held {
		return uuid.Nil, uuid.Nil, fault.Conflict("instance_held", "An instance of this deployment target is on hold.")
	}

	if err := handler.checkImage(ctx, tx, owner, release); err != nil {
		return uuid.Nil, uuid.Nil, err
	}

	if choice.live {
		if err := handler.checkLive(ctx, tx, owner, release); err != nil {
			return uuid.Nil, uuid.Nil, err
		}
	}

	err = handler.insertDeployment(ctx, tx, owner, draft{
		id:      id,
		kind:    generated.DeploymentKindRelease,
		release: release,
		digest:  digest,
		author:  access.Current(ctx),
		live:    choice.live,
		hooks:   choice.hooks,
	})

	if err != nil {
		return uuid.Nil, uuid.Nil, err
	}

	return id, owner.id, handler.StartDeployment(ctx, tx, workspace, id)
}

// checkImage refuses a release that the provider of the target cannot run. The target may have been added, or given
// another provider, after the release was made.
func (handler *Handler) checkImage(ctx context.Context, tx pgx.Tx, owner *target, release uuid.UUID) error {
	manifest, _, err := handler.loader(ctx, tx, owner.workspace, release)

	if err != nil {
		return fmt.Errorf("load release %s: %w", release, err)
	}

	if found := resolve.CheckImage(manifest.Workload, owner.provider); len(found) > 0 {
		return fault.Unprocessable(found[0].Code, found[0].Message)
	}

	return nil
}

// draft is a deployment that is about to exist.
type draft struct {
	id uuid.UUID

	kind generated.DeploymentKind

	release uuid.UUID

	digest string

	author access.Principal

	// origin is the failed deployment that this one undoes.
	origin *uuid.UUID

	// live keeps the application running while its files are replaced.
	live bool

	// hooks is the mode chosen for change hooks, or nil.
	hooks *generated.ChangeHookMode

	// revision is the newest revision that the request knew of. It is the newest one of all when nil.
	revision *int64
}

// insertDeployment is the only way a deployment comes to exist. One that brings a release waits until StartDeployment
// has asked the gate. A restart changes nothing that the gate judges and is ready at once. The caller holds the target.
func (handler *Handler) insertDeployment(ctx context.Context, tx pgx.Tx, owner *target, draft draft) error {
	const statement = `
		INSERT INTO deployments (id, workspace_id, application_id, environment_id, release_id, settings, state,
			author_kind, author_id, author_name, created_at, release_digest, kind, failure_threshold,
			automatic_rollback, rollback_of, live, previous_release_id, head_revision, change_hooks)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18,
			coalesce($19::bigint, (SELECT revision FROM workspaces WHERE id = $2)), $20)`

	manifest, _, err := handler.loader(ctx, tx, owner.workspace, draft.release)

	if err != nil {
		return fmt.Errorf("load release %s: %w", draft.release, err)
	}

	now, err := handler.clock(ctx, tx)

	if err != nil {
		return err
	}

	state := awaiting
	author := draft.author
	rules := manifest.Workload.Rollout
	reverts := rules.Rollback

	var details map[string]any

	if draft.kind == generated.DeploymentKindRestart {
		state = "pending"
		reverts = false
		details = map[string]any{"kind": draft.kind}
	}

	if draft.origin != nil {
		details = map[string]any{"rollbackOf": draft.origin, "requestedBy": describeActor(author)}
	}

	var previous *uuid.UUID

	if draft.live {
		// The release was compared with this one, so it may only start while this one is active.
		previous = owner.active

		if details == nil {
			details = map[string]any{}
		}

		details["live"] = true
	}

	if draft.hooks != nil {
		if details == nil {
			details = map[string]any{}
		}

		details["changeHooks"] = *draft.hooks
	}

	err = runStatement(
		ctx, tx, "create deployment", statement, draft.id, owner.workspace, owner.application, owner.environment,
		draft.release, owner.settings(), state, author.Kind, author.Identifier(), author.Name, now, draft.digest,
		draft.kind, max(rules.FailureThreshold, 1), reverts, draft.origin, draft.live, previous, draft.revision,
		draft.hooks,
	)

	if err != nil {
		return err
	}

	requested := Candidate{Deployment: draft.id, Release: draft.release}

	return recordDeployment(ctx, tx, owner, requested, "deployment.created", nil, details)
}

// StartDeployment is the only way a rollout begins. It asks the gate, and a deployment the gate holds stays
// awaiting_approval without an error. The caller authorises the current principal. The background loop does the rest
// after the transaction commits.
func (handler *Handler) StartDeployment(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, id uuid.UUID) error {
	const hold = "UPDATE deployments SET message = $2 WHERE id = $1"

	const start = `
		UPDATE deployments SET state = 'pending', previous_release_id = $2, message = NULL WHERE id = $1`

	// A deployment that was held part of the way keeps the instances that still have its release.
	const reset = `
		DELETE FROM deployment_steps s USING instances i
		WHERE s.deployment_id = $1 AND i.id = s.instance_id AND (s.state = 'pending'
			OR (s.state = 'succeeded' AND i.desired_release_id IS DISTINCT FROM $2))`

	candidate, owner, state, err := loadCandidate(ctx, tx, workspace, id)

	if err != nil {
		return err
	}

	if err := access.RefuseArchived(ctx, tx, workspace, candidate.Application); err != nil {
		return err
	}

	if err := checkCandidate(candidate, owner, state); err != nil {
		return err
	}

	if err := checkPredecessor(ctx, tx, candidate, owner); err != nil {
		return err
	}

	now, err := handler.clock(ctx, tx)
	if err != nil {
		return err
	}

	held, err := targetHeld(ctx, tx, workspace, owner.application, owner.environment, now)
	if err != nil {
		return err
	}
	if held {
		return fault.Conflict("instance_held", "An instance of this deployment target is on hold.")
	}

	ruling, err := handler.judgeCandidate(ctx, tx, candidate)

	if err != nil {
		return err
	}

	if ruling.Decision == DecisionRefuse {
		return fault.New(
			http.StatusForbidden, cmp.Or(ruling.Code, "deployment_refused"),
			cmp.Or(ruling.Message, "The deployment is not allowed."),
		)
	}

	if ruling.Decision == DecisionHold {
		if err := runStatement(ctx, tx, "hold deployment", hold, id, ruling.explain()); err != nil {
			return err
		}

		return recordDeployment(ctx, tx, owner, candidate, "deployment.held", ruling.Policies, nil)
	}

	now, err = handler.clock(ctx, tx)

	if err != nil {
		return err
	}

	if err := supersedeRollout(ctx, tx, owner, id, now); err != nil {
		return err
	}

	if err := runStatement(ctx, tx, "reset deployment steps", reset, id, candidate.Release); err != nil {
		return err
	}

	if err := runStatement(ctx, tx, "start deployment", start, id, owner.active); err != nil {
		return err
	}

	if err := notifyWaiter(ctx, tx, uuid.Nil); err != nil {
		return err
	}

	return recordDeployment(ctx, tx, owner, candidate, "deployment.started", ruling.Policies, map[string]any{
		"previousReleaseId": owner.active,
		"requestedBy":       describeActor(candidate.Author),
	})
}

// LaunchDeployment starts a waiting deployment or fails, for a caller who expects its requirements to be met. The
// caller authorises the current principal.
func (handler *Handler) LaunchDeployment(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, id uuid.UUID) error {
	const read = "SELECT state, coalesce(message, '') FROM deployments WHERE id = $1"

	if err := handler.StartDeployment(ctx, tx, workspace, id); err != nil {
		return err
	}

	var state, message string

	if err := tx.QueryRow(ctx, read, id).Scan(&state, &message); err != nil {
		return fmt.Errorf("read deployment: %w", err)
	}

	if state == awaiting {
		return fault.New(http.StatusForbidden, "approval_required", message)
	}

	return nil
}

// DescribeCandidate reads what the gate would judge, with the deployment's state. It locks and authorises nothing.
func DescribeCandidate(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, id uuid.UUID) (Candidate, string, error) {
	const read = `
		SELECT t.id, d.application_id, d.environment_id, d.state, d.release_id, d.release_digest, d.settings
		FROM deployments d
		JOIN targets t ON t.application_id = d.application_id AND t.environment_id = d.environment_id
		WHERE d.workspace_id = $1 AND d.id = $2`

	candidate := Candidate{Workspace: workspace, Deployment: id}

	var state string

	err := tx.QueryRow(ctx, read, workspace, id).Scan(
		&candidate.Target,
		&candidate.Application,
		&candidate.Environment,
		&state,
		&candidate.Release,
		&candidate.Digest,
		&candidate.Settings,
	)

	if errors.Is(err, pgx.ErrNoRows) {
		return Candidate{}, "", fault.Missing("deployment")
	}

	if err != nil {
		return Candidate{}, "", fmt.Errorf("read deployment: %w", err)
	}

	return candidate, state, nil
}

// judgeCandidate treats a gate that fails or answers unclearly as unreadable policy, never as the absence of policy.
func (handler *Handler) judgeCandidate(ctx context.Context, tx pgx.Tx, candidate Candidate) (Ruling, error) {
	if handler.gate == nil {
		return Ruling{Decision: DecisionAllow}, nil
	}

	ruling, err := handler.gate.Judge(ctx, tx, candidate)

	if err == nil {
		switch ruling.Decision {
		case DecisionAllow, DecisionHold, DecisionRefuse:
			return ruling, nil
		}

		err = fmt.Errorf("unknown decision %q", ruling.Decision)
	}

	return Ruling{}, fault.Unavailable(
		"policy_unavailable", "The deployment's policy could not be read, so nothing was started. Try again.",
		errors.Join(errGate, err),
	)
}

func (ruling Ruling) explain() string {
	return cmp.Or(ruling.Message, "The deployment waits for approval.")
}

// loadCandidate locks the target and reads the deployment with its state.
func loadCandidate(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	id uuid.UUID,
) (Candidate, *target, string, error) {
	const find = `
		SELECT t.id FROM deployments d
		JOIN targets t ON t.application_id = d.application_id AND t.environment_id = d.environment_id
		WHERE d.workspace_id = $1 AND d.id = $2`

	const read = `
		SELECT d.state, d.release_id, d.release_digest, d.settings, d.author_kind,
			coalesce(d.author_id, '00000000-0000-0000-0000-000000000000'), d.author_name, d.live,
			d.previous_release_id
		FROM deployments d WHERE d.id = $1`

	key, err := collectOne(ctx, tx, pgx.RowTo[uuid.UUID], "deployment", find, workspace, id)

	if err != nil {
		return Candidate{}, nil, "", err
	}

	owner, err := lockTarget(ctx, tx, key, false)

	if err != nil {
		return Candidate{}, nil, "", err
	}

	if owner == nil {
		return Candidate{}, nil, "", fault.Missing("deployment")
	}

	candidate := Candidate{
		Workspace:   workspace,
		Deployment:  id,
		Target:      owner.id,
		Application: owner.application,
		Environment: owner.environment,
	}

	author := &candidate.Author

	var state string

	err = tx.QueryRow(ctx, read, id).Scan(
		&state,
		&candidate.Release,
		&candidate.Digest,
		&candidate.Settings,
		&author.Kind,
		&author.ID,
		&author.Name,
		&candidate.live,
		&candidate.previous,
	)

	if err != nil {
		return Candidate{}, nil, "", fmt.Errorf("read deployment: %w", err)
	}

	return candidate, owner, state, nil
}

// checkCandidate refuses a deployment that is no longer what was requested.
func checkCandidate(candidate Candidate, owner *target, state string) error {
	if state != awaiting {
		return fault.Conflict("deployment_started", "The deployment has already started or finished.")
	}

	if owner.archived {
		return fault.Conflict("environment_archived", "Restore the environment before deploying to it.")
	}

	if !candidate.Settings.equals(owner.settings()) {
		return fault.Conflict(
			"deployment_outdated",
			"The deployment target's rollout settings changed after this deployment was requested. Create another deployment.",
		)
	}

	return nil
}

// checkPredecessor refuses a live deployment after another release has begun to replace the one it was compared with.
func checkPredecessor(ctx context.Context, tx pgx.Tx, candidate Candidate, owner *target) error {
	if !candidate.live {
		return nil
	}

	current, err := loadRollout(ctx, tx, owner)

	if err != nil {
		return err
	}

	if current == nil && candidate.previous != nil && includes(owner.active, *candidate.previous) {
		return nil
	}

	return fault.Conflict(
		"deployment_outdated",
		"Another deployment has changed the application since this one was requested. Create another deployment.",
	)
}

// suspendRollout returns a started deployment to waiting. Work an agent already holds was allowed when it began and
// finishes. Everything else is withdrawn, and starting the deployment again continues with it.
func suspendRollout(
	ctx context.Context,
	tx pgx.Tx,
	owner *target,
	candidate Candidate,
	ruling Ruling,
	details map[string]any,
	now time.Time,
) error {
	const detach = `
		UPDATE deployment_steps s SET state = 'pending', operation_id = NULL, message = NULL
		FROM operations o WHERE s.deployment_id = $1 AND o.id = s.operation_id AND o.state = 'queued'`

	const queued = "SELECT id FROM operations WHERE deployment_id = $1 AND state = 'queued'"

	// A cancelled deployment is left for the reconciler to finish.
	const suspend = `
		UPDATE deployments SET state = 'awaiting_approval', message = $2
		WHERE id = $1 AND state IN ('pending', 'running') AND NOT cancelling RETURNING id`

	id := candidate.Deployment

	operations, err := collectRows(ctx, tx, pgx.RowTo[uuid.UUID], "find queued operations", queued, id)

	if err != nil {
		return err
	}

	if err := runStatement(ctx, tx, "detach deployment steps", detach, id); err != nil {
		return err
	}

	stopped := outcome{
		status:  protocol.StatusCancelled,
		code:    "approval_required",
		message: "The deployment waits for approval again.",
	}

	if err := cancelOperations(ctx, tx, operations, false, stopped, now); err != nil {
		return err
	}

	suspended, err := collectRows(ctx, tx, pgx.RowTo[uuid.UUID], "suspend deployment", suspend, id, ruling.explain())

	if err != nil {
		return err
	}

	if err := notifyWaiter(ctx, tx, uuid.Nil); err != nil || len(suspended) == 0 {
		return err
	}

	return recordDeployment(ctx, tx, owner, candidate, "deployment.held", ruling.Policies, details)
}

func (owner *target) settings() Settings {
	return Settings{Provider: owner.provider, Labels: owner.labels, Allowance: owner.allowance}
}

func (settings Settings) equals(other Settings) bool {
	return settings.Provider == other.Provider && settings.Allowance == other.Allowance &&
		maps.Equal(settings.Labels, other.Labels)
}

// supersedeRollout ends an unfinished rollout at once. Work an agent already holds is asked to stop, and the new
// deployment waits for it on each instance.
func supersedeRollout(ctx context.Context, tx pgx.Tx, owner *target, successor uuid.UUID, now time.Time) error {
	const statement = `
		UPDATE deployments SET state = 'cancelled', cancelling = true, message = $2, finished_at = $3 WHERE id = $1`

	current, err := loadRollout(ctx, tx, owner)

	if err != nil || current == nil {
		return err
	}

	if _, err := haltDeployment(ctx, tx, current.id, true, now); err != nil {
		return err
	}

	message := "Deployment " + successor.String() + " replaced this one."

	if err := runStatement(ctx, tx, "supersede deployment", statement, current.id, message, now); err != nil {
		return err
	}

	return recordRollout(ctx, tx, owner, current, protocol.StatusCancelled, "superseded")
}

func recordDeployment(
	ctx context.Context,
	tx pgx.Tx,
	owner *target,
	candidate Candidate,
	action string,
	policies []map[string]any,
	details map[string]any,
) error {
	// A nil list would be stored as null instead of an array.
	if policies == nil {
		policies = []map[string]any{}
	}

	return audit.Write(ctx, tx, audit.Record{
		Workspace:   owner.workspace,
		Action:      action,
		Kind:        "deployment",
		Resource:    candidate.Deployment,
		Scope:       owner.application,
		Environment: &owner.environment,
		Release:     candidate.Release,
		Policies:    policies,
		Details:     details,
	})
}
