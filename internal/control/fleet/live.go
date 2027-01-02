package fleet

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/configuration"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/events"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/releases"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/resolve"
)

const (
	// liveInterval is also how long a burst of revisions has to become one deployment.
	liveInterval = 5 * time.Second

	// waitingDelay is how long a target rests that waits for something other than an approval.
	waitingDelay = 15 * time.Second

	// blockedDelay is how long a blocked target rests before it is compared again, because its policies may have
	// changed without a revision.
	blockedDelay = time.Minute
)

// Subscriptions says where policy asks for published configuration to be applied without a request.
type Subscriptions interface {
	// List returns the workspaces that may have such a place.
	List(ctx context.Context, source database.Source) ([]uuid.UUID, error)

	// Select returns the places that apply some of their files, each with the paths it does so for.
	Select(
		ctx context.Context,
		source database.Source,
		workspace uuid.UUID,
		places []Place,
	) (map[Place]Selector, error)
}

// Place is an application in an environment.
type Place struct {
	Application uuid.UUID

	Environment uuid.UUID
}

// Selector reports whether published changes of a file may be applied while the application runs.
type Selector func(path string) bool

// follower is a target in a workspace where live application is in use.
type follower struct {
	target uuid.UUID

	place Place

	archived bool

	// known is whether something was recorded for the target before.
	known bool

	// due is whether the revision, the active release, or time asks for another look.
	due bool
}

// verdict is what live application found for a target.
type verdict struct {
	state generated.LiveApplicationState

	revision int64

	code string

	message string

	path string

	deployment *uuid.UUID
}

// review looks at one locked target.
type review struct {
	handler *Handler

	tx pgx.Tx

	now time.Time

	target *target

	selects Selector

	// started is whether a deployment began, so the target has to be reconciled.
	started bool
}

// history is what the target's deployments say about who decided last.
type history struct {
	// head is the workspace's newest revision.
	head int64

	// decided is the newest revision that any deployment of the target was requested with. Nothing up to it is
	// applied again, so a rollback, a failure, and a cancelled or rejected deployment all keep their effect.
	decided int64

	// outcome is the state of the last such deployment.
	outcome string

	// waiting is live application's own deployment that has not been approved.
	waiting *uuid.UUID

	// digest identifies the waiting deployment's release.
	digest string

	// stale is whether another release became active while that deployment waited, so it can no longer start.
	stale bool
}

// RunLive applies published configuration until the context ends. Several servers may run it at once.
func (handler *Handler) RunLive(ctx context.Context) {
	if handler.subscriptions == nil {
		return
	}

	ticker := time.NewTicker(liveInterval)

	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}

		if err := handler.ApplyRevisions(ctx); err != nil && ctx.Err() == nil {
			slog.ErrorContext(ctx, "Published configuration could not be applied.", "error", err)
		}
	}
}

// ApplyRevisions looks once at every target whose policy applies published configuration by itself. A failing workspace
// or target does not stop the others.
func (handler *Handler) ApplyRevisions(ctx context.Context) error {
	const leftover = "SELECT DISTINCT workspace_id FROM live_applications"

	workspaces, err := handler.subscriptions.List(ctx, handler.pool)

	if err != nil {
		return err
	}

	// A workspace that has just lost its last policy still has records to remove.
	former, err := collectRows(ctx, handler.pool, pgx.RowTo[uuid.UUID], "find live applications", leftover)

	if err != nil {
		return err
	}

	for _, workspace := range former {
		if !slices.Contains(workspaces, workspace) {
			workspaces = append(workspaces, workspace)
		}
	}

	for _, workspace := range workspaces {
		if err := handler.followWorkspace(ctx, workspace); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}

			slog.ErrorContext(
				ctx, "Published configuration could not be applied in a workspace.", "workspace", workspace, "error", err,
			)
		}
	}

	return nil
}

func (handler *Handler) followWorkspace(ctx context.Context, workspace uuid.UUID) error {
	const statement = `
		SELECT t.id, t.application_id, t.environment_id, e.archived_at IS NOT NULL, l.target_id IS NOT NULL,
			l.target_id IS NULL OR l.revision <> w.revision OR l.release_id IS DISTINCT FROM t.active_release_id
				OR l.state = 'applying' OR (l.state = 'blocked' AND l.checked_at <= $2)
				OR (l.state = 'waiting' AND l.checked_at <= $3 AND NOT EXISTS (SELECT 1 FROM deployments d
					WHERE d.id = l.deployment_id AND d.state = 'awaiting_approval'))
		FROM targets t JOIN environments e ON e.id = t.environment_id
		JOIN workspaces w ON w.id = t.workspace_id
		LEFT JOIN live_applications l ON l.target_id = t.id
		WHERE t.workspace_id = $1 ORDER BY t.id`

	scan := func(row pgx.CollectableRow) (item follower, err error) {
		place := &item.place
		err = row.Scan(
			&item.target, &place.Application, &place.Environment, &item.archived, &item.known, &item.due,
		)

		return item, err
	}

	now, err := handler.clock(ctx, handler.pool)

	if err != nil {
		return err
	}

	followers, err := collectRows(
		ctx, handler.pool, scan, "find targets to compare", statement, workspace, now.Add(-blockedDelay),
		now.Add(-waitingDelay),
	)

	if err != nil {
		return err
	}

	places := make([]Place, 0, len(followers))

	for _, item := range followers {
		if !item.archived {
			places = append(places, item.place)
		}
	}

	selected, err := handler.subscriptions.Select(ctx, handler.pool, workspace, places)

	if err != nil {
		return err
	}

	for _, item := range followers {
		covered := !item.archived && selected[item.place] != nil

		if (covered && !item.due) || (!covered && !item.known) {
			continue
		}

		if err := handler.reviewTarget(ctx, item.target); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}

			slog.ErrorContext(
				ctx, "Published configuration could not be applied to a deployment target.", "target", item.target, "error", err,
			)
		}
	}

	return nil
}

// reviewTarget compares one target with the newest revision and records what came of it. Whatever the caller found out
// without the lock is read again.
func (handler *Handler) reviewTarget(ctx context.Context, id uuid.UUID) error {
	limited, cancel := context.WithTimeout(ctx, reconcileTimeout)

	defer cancel()

	limited = access.Attach(limited, access.Loop)

	started := false

	err := database.Transact(limited, handler.pool, func(tx pgx.Tx) error {
		started = false

		locked, err := lockTarget(limited, tx, id, true)

		if err != nil || locked == nil {
			return err
		}

		now, err := handler.clock(limited, tx)

		if err != nil {
			return err
		}

		current := &review{handler: handler, tx: tx, now: now, target: locked}
		place := Place{Application: locked.application, Environment: locked.environment}

		if !locked.archived {
			selected, err := handler.subscriptions.Select(limited, tx, locked.workspace, []Place{place})

			if err != nil {
				return err
			}

			current.selects = selected[place]
		}

		if current.selects == nil {
			return current.forget(limited)
		}

		found, err := current.decide(limited)

		if err != nil {
			return err
		}

		started = current.started

		return current.record(limited, found)
	})

	if err == nil && started {
		handler.settleTarget(ctx, id)
	}

	return err
}

// decide applies the newest revision, or says why it does not.
func (review *review) decide(ctx context.Context) (verdict, error) {
	owner := review.target

	past, err := review.recall(ctx)

	if err != nil {
		return verdict{}, err
	}

	found := verdict{revision: past.head}

	if owner.active == nil {
		return found.turn("waiting", "release_missing", "Deploy the application once before changes are applied."), nil
	}

	current, err := loadRollout(ctx, review.tx, owner)

	if err != nil {
		return verdict{}, err
	}

	if current != nil {
		found.deployment = &current.id

		if current.live {
			return found.turn("applying", "", ""), nil
		}

		return found.turn("waiting", "deployment_running", "Another deployment has not finished."), nil
	}

	next, refusal, err := review.compose(ctx, nil)

	if err != nil {
		return verdict{}, err
	}

	if refusal != "" {
		return found.turn("blocked", "release_invalid", refusal), nil
	}

	found.revision = next.Revision

	wanted, digest, err := release.EncodeManifest(next.Result.Manifest)

	if err != nil {
		return verdict{}, err
	}

	if past.waiting != nil && past.digest == digest && !past.stale {
		found.deployment = past.waiting

		return found.turn("waiting", "approval_required", "The deployment waits for approval."), nil
	}

	if past.waiting != nil {
		if err := review.withdraw(ctx, *past.waiting); err != nil {
			return verdict{}, err
		}
	}

	active, former, err := review.handler.loader(ctx, review.tx, owner.workspace, *owner.active)

	if err != nil {
		return verdict{}, fmt.Errorf("load release %s: %w", *owner.active, err)
	}

	if former == digest {
		return found.turn("current", "", ""), nil
	}

	// The stored manifest went through JSON as well, so both sides have to before they are compared.
	var manifest release.Manifest

	if err := json.Unmarshal(wanted, &manifest); err != nil {
		return verdict{}, fmt.Errorf("decode release manifest: %w", err)
	}

	change, err := review.contrast(ctx, active, manifest, next.Result.Content)

	if err != nil {
		return verdict{}, err
	}

	if !change.restarts && len(change.paths) == 0 {
		return found.turn("current", "", ""), nil
	}

	settled, err := review.superseded(ctx, past, next.Revision, digest)

	if err != nil {
		return verdict{}, err
	}

	if settled {
		return found.turn("paused", "deployment_"+past.outcome, explainPause(past.outcome)), nil
	}

	if change.binary != "" {
		found.path = change.binary

		return found.turn(
			"blocked", "restart_required",
			"A running application may hold a changed binary open, so only an ordinary deployment replaces it.",
		), nil
	}

	if change.restarts {
		return found.turn(
			"blocked", "restart_required",
			"The revision changes more than files, so only an ordinary deployment applies it.",
		), nil
	}

	for _, path := range change.paths {
		if !review.selects(path) {
			found.path = path

			return found.turn(
				"blocked", "path_manual",
				"The revision also changes a file whose policy leaves deployment to people.",
			), nil
		}
	}

	suspended, err := review.suspended(ctx)

	if err != nil {
		return verdict{}, err
	}

	if suspended {
		return found.turn(
			"blocked", "loop_suspended",
			"Live changes are suspended for this application and environment, so only an ordinary deployment applies changes.",
		), nil
	}

	held, ready, err := review.inspect(ctx, found)

	if err != nil || !ready {
		return held, err
	}

	return review.promote(ctx, found, next)
}

func (found verdict) turn(state generated.LiveApplicationState, code string, message string) verdict {
	found.state = state
	found.code = code
	found.message = message

	return found
}

func explainPause(outcome string) string {
	const suffix = " Live application continues with the next revision that changes the application."

	switch outcome {
	case "failed":
		return "The last deployment failed." + suffix
	case "cancelled":
		return "The last deployment was cancelled or rejected." + suffix
	}

	return "Another release was deployed after this revision." + suffix
}

// recall reads the target's deployments. A deployment that live application withdrew was nobody's decision and has no
// revision.
func (review *review) recall(ctx context.Context) (history, error) {
	const newest = "SELECT revision FROM workspaces WHERE id = $1"

	const own = `
		SELECT id, release_digest, previous_release_id IS DISTINCT FROM $3 FROM deployments
		WHERE application_id = $1 AND environment_id = $2 AND state = 'awaiting_approval' AND live
			AND rollback_of IS NULL
		ORDER BY id DESC LIMIT 1`

	// Reversals share the revision of the deployment that they undo, which says why there is one.
	const last = `
		SELECT head_revision, state FROM deployments
		WHERE application_id = $1 AND environment_id = $2 AND kind = 'release'
			AND NOT (live AND state = 'awaiting_approval' AND rollback_of IS NULL)
		ORDER BY head_revision DESC, rollback_of IS NOT NULL, id DESC LIMIT 1`

	var past history

	owner := review.target

	if err := review.tx.QueryRow(ctx, newest, owner.workspace).Scan(&past.head); err != nil {
		return history{}, fmt.Errorf("read newest revision: %w", err)
	}

	row := review.tx.QueryRow(ctx, own, owner.application, owner.environment, owner.active)

	if err := row.Scan(&past.waiting, &past.digest, &past.stale); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return history{}, fmt.Errorf("read waiting deployment: %w", err)
	}

	row = review.tx.QueryRow(ctx, last, owner.application, owner.environment)

	if err := row.Scan(&past.decided, &past.outcome); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return history{}, fmt.Errorf("read last deployment: %w", err)
	}

	return past, nil
}

// compose resolves a revision, or the newest one. The text is the reason why it cannot be released, or empty.
func (review *review) compose(
	ctx context.Context,
	revision *int64,
) (configuration.Resolution, string, error) {
	owner := review.target

	resolved, err := configuration.ResolveRevision(
		ctx, review.tx, owner.workspace, owner.application, owner.environment, revision,
	)

	var failure *fault.Error

	if errors.As(err, &failure) && failure.Status < http.StatusInternalServerError {
		return configuration.Resolution{}, cmp.Or(failure.Message, failure.Code), nil
	}

	return resolved, "", err
}

// superseded reports whether somebody decided about this configuration already. A later revision counts as new only if
// it changes what the application would receive, so an unrelated one never undoes a rollback.
func (review *review) superseded(
	ctx context.Context,
	past history,
	revision int64,
	digest string,
) (bool, error) {
	if revision <= past.decided {
		return true, nil
	}

	if past.decided == 0 {
		return false, nil
	}

	seen, refusal, err := review.compose(ctx, &past.decided)

	if err != nil || refusal != "" {
		return false, err
	}

	_, former, err := release.EncodeManifest(seen.Result.Manifest)

	return former == digest, err
}

// suspended reports whether Loop stopped after files were lost. Another revision could hide what happened, or overwrite
// what is left.
func (review *review) suspended(ctx context.Context) (bool, error) {
	const find = `
		SELECT EXISTS (SELECT 1 FROM loop_targets
			WHERE application_id = $1 AND environment_id = $2 AND suspended_at IS NOT NULL)`

	var stopped bool

	owner := review.target

	if err := review.tx.QueryRow(ctx, find, owner.application, owner.environment).Scan(&stopped); err != nil {
		return false, fmt.Errorf("read suspension: %w", err)
	}

	return stopped, nil
}

// difference is what differs between two releases of an application.
type difference struct {
	// restarts is whether anything differs that a running application cannot take over.
	restarts bool

	// paths are the files whose rendered content or attributes would change, in order.
	paths []string

	// binary is the first of them that a running application may hold open, or empty.
	binary string
}

// contrast compares what the releases put in place, not how they say it. A new secret version alone is no published
// change, but it counts for a file or a definition that uses it. The content is that of the later release.
func (review *review) contrast(
	ctx context.Context,
	before release.Manifest,
	after release.Manifest,
	content map[string][]byte,
) (difference, error) {
	applied := after.Workload
	applied.Hooks.Changes = nil

	workload, err := json.Marshal(applied)

	if err != nil {
		return difference{}, fmt.Errorf("encode workload: %w", err)
	}

	altered := compareVariables(before.Variables, after.Variables)

	// Change hooks of the new release apply, and a difference in them alone changes nothing that runs.
	running, wanted := before.Workload, after.Workload
	running.Hooks.Changes, wanted.Hooks.Changes = nil, nil

	// An upgrade runs before every release that defines one starts, which needs a stopped application.
	change := difference{
		restarts: !reflect.DeepEqual(running, wanted) || after.Workload.Upgrade != nil ||
			mentions(workload, altered),
	}

	former := make(map[string]release.File, len(before.Files))
	binaries := map[string]bool{}

	for _, file := range before.Files {
		former[file.Path] = file
	}

	for _, file := range after.Files {
		earlier, present := former[file.Path]

		delete(former, file.Path)

		if !present || earlier != file {
			change.paths = append(change.paths, file.Path)
			binaries[file.Path] = file.Asset || earlier.Asset || !readable(content[file.Digest])

			continue
		}

		if !file.Template || len(altered) == 0 {
			continue
		}

		template, err := review.handler.reader(ctx, review.tx, review.target.workspace, file.Digest)

		if err != nil {
			return difference{}, fmt.Errorf("read template %s: %w", file.Path, err)
		}

		if mentions(template, altered) {
			change.paths = append(change.paths, file.Path)
		}
	}

	for path, file := range former {
		change.paths = append(change.paths, path)
		binaries[path] = file.Asset
	}

	slices.Sort(change.paths)

	if first := slices.IndexFunc(change.paths, func(path string) bool { return binaries[path] }); first >= 0 {
		change.binary = change.paths[first]
	}

	return change, nil
}

func readable(content []byte) bool {
	return utf8.Valid(content) && !bytes.ContainsRune(content, 0)
}

// compareVariables returns the names whose value differs or that only one side has.
func compareVariables(before []release.Variable, after []release.Variable) map[string]bool {
	altered := map[string]bool{}
	former := make(map[string]release.Variable, len(before))

	for _, variable := range before {
		former[variable.Name] = variable
		altered[variable.Name] = true
	}

	for _, variable := range after {
		altered[variable.Name] = !reflect.DeepEqual(former[variable.Name], variable)
	}

	maps.DeleteFunc(altered, func(_ string, differs bool) bool { return !differs })

	return altered
}

func mentions(content []byte, names map[string]bool) bool {
	if len(names) == 0 {
		return false
	}

	return slices.ContainsFunc(resolve.Scan(content), func(reference resolve.Reference) bool {
		return names[reference.Name]
	})
}

// inspect reports whether every instance can take the change without a restart, and otherwise what is in the way.
func (review *review) inspect(ctx context.Context, found verdict) (verdict, bool, error) {
	// An earlier live deployment that did not reach every instance left some of them with its files.
	const reached = `
		SELECT release_id FROM deployments
		WHERE application_id = $1 AND environment_id = $2 AND live AND previous_release_id = $3`

	const incapable = `
		SELECT i.name FROM instances i JOIN agents a ON a.id = i.agent_id
		WHERE i.application_id = $1 AND i.environment_id = $2 AND i.removed_at IS NULL AND NOT i.desired_removed
			AND a.revoked_at IS NULL AND a.protocol IS NOT NULL AND NOT $3 = ANY (a.capabilities)
		ORDER BY i.ordinal LIMIT 1`

	owner := review.target

	outdated, err := collectRows(
		ctx, review.tx, pgx.RowTo[string], "find agents without live deployment", incapable,
		owner.application, owner.environment, protocol.CapabilityLive,
	)

	if err != nil {
		return verdict{}, false, err
	}

	if len(outdated) != 0 {
		return found.turn(
			"blocked", "agent_unsupported",
			"The agent of "+outdated[0]+" would restart the application. Update it or deploy the application.",
		), false, nil
	}

	settled, err := collectRows(
		ctx, review.tx, pgx.RowTo[uuid.UUID], "find live releases", reached,
		owner.application, owner.environment, *owner.active,
	)

	if err != nil {
		return verdict{}, false, err
	}

	settled = append(settled, *owner.active)

	items, err := loadReplicas(ctx, review.tx, owner, review.now)

	if err != nil {
		return verdict{}, false, err
	}

	errands, err := loadErrands(ctx, review.tx, owner)

	if err != nil {
		return verdict{}, false, err
	}

	for _, item := range items {
		if item.removed || item.severed {
			continue
		}

		busy := slices.ContainsFunc(errands, func(errand errand) bool { return errand.instance == item.id })
		steady := item.observed != nil && slices.Contains(settled, *item.observed)

		if busy || !steady || !item.reachable || (item.running && !item.available) {
			return found.turn(
				"waiting", "instance_unavailable", "Waiting for "+item.name+" to be ready with the active release.",
			), false, nil
		}
	}

	return found, true, nil
}

// promote creates the release and its deployment. A refusal by the gate leaves neither.
func (review *review) promote(
	ctx context.Context,
	found verdict,
	next configuration.Resolution,
) (verdict, error) {
	const read = "SELECT state, coalesce(message, '') FROM deployments WHERE id = $1"

	var state, message string

	owner := review.target
	id, err := uuid.NewV7()

	if err != nil {
		return verdict{}, fmt.Errorf("create deployment ID: %w", err)
	}

	err = pgx.BeginFunc(ctx, review.tx, func(tx pgx.Tx) error {
		created, err := releases.Store(ctx, tx, owner.workspace, owner.application, owner.environment, next)

		if err != nil {
			return err
		}

		err = review.handler.insertDeployment(ctx, tx, owner, draft{
			id:      id,
			kind:    generated.DeploymentKindRelease,
			release: created.ID,
			digest:  created.Digest,
			author:  access.Loop,
			live:    true,
			// Somebody may have published another revision since this one was resolved.
			revision: &next.Revision,
		})

		if err != nil {
			return err
		}

		if err := review.handler.StartDeployment(ctx, tx, owner.workspace, id); err != nil {
			return err
		}

		if err := tx.QueryRow(ctx, read, id).Scan(&state, &message); err != nil {
			return fmt.Errorf("read deployment: %w", err)
		}

		return nil
	})

	var failure *fault.Error

	if errors.As(err, &failure) && failure.Status < http.StatusInternalServerError {
		return found.turn("blocked", failure.Code, failure.Message), nil
	}

	if err != nil {
		return verdict{}, fmt.Errorf("apply revision %d: %w", next.Revision, err)
	}

	found.deployment = &id

	if state == awaiting {
		return found.turn("waiting", "approval_required", message), nil
	}

	review.started = true

	return found.turn("applying", "", ""), nil
}

// withdraw ends live application's own waiting deployment after a newer revision or another deployment made it pointless.
func (review *review) withdraw(ctx context.Context, id uuid.UUID) error {
	const end = `
		UPDATE deployments SET cancelling = true, state = 'cancelled', finished_at = $2, head_revision = 0,
			message = 'A newer revision or deployment replaced it before it was approved.'
		WHERE id = $1 RETURNING release_id`

	if _, err := haltDeployment(ctx, review.tx, id, true, review.now); err != nil {
		return err
	}

	content, err := collectOne(ctx, review.tx, pgx.RowTo[uuid.UUID], "deployment", end, id, review.now)

	if err != nil {
		return err
	}

	candidate := Candidate{Deployment: id, Release: content}

	return recordDeployment(ctx, review.tx, review.target, candidate, "deployment.cancelled", nil, nil)
}

// record keeps the verdict and announces it when it says something new.
func (review *review) record(ctx context.Context, found verdict) error {
	const read = `
		SELECT state, coalesce(code, ''), coalesce(path, ''), deployment_id FROM live_applications
		WHERE target_id = $1`

	const store = `
		INSERT INTO live_applications (target_id, workspace_id, revision, release_id, state, code, message, path,
			deployment_id, checked_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $10)
		ON CONFLICT (target_id) DO UPDATE SET revision = excluded.revision, release_id = excluded.release_id,
			state = excluded.state, code = excluded.code, message = excluded.message, path = excluded.path,
			deployment_id = excluded.deployment_id, checked_at = excluded.checked_at,
			updated_at = CASE WHEN $11 OR live_applications.revision <> excluded.revision THEN excluded.updated_at
				ELSE live_applications.updated_at END`

	var former verdict

	owner := review.target
	row := review.tx.QueryRow(ctx, read, owner.id)
	err := row.Scan(&former.state, &former.code, &former.path, &former.deployment)

	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("read live application: %w", err)
	}

	differs := former.state != found.state || former.code != found.code || former.path != found.path ||
		!reflect.DeepEqual(former.deployment, found.deployment)

	err = runStatement(
		ctx, review.tx, "record live application", store, owner.id, owner.workspace, found.revision, owner.active,
		found.state, optionalText(found.code), optionalText(cleanText(found.message, messageLimit)),
		optionalText(found.path), found.deployment, review.now, differs,
	)

	if err != nil || !differs {
		return err
	}

	if found.state == "blocked" {
		if err := review.complain(ctx, found); err != nil {
			return err
		}
	}

	return review.announce(ctx)
}

// complain leaves a record of a revision that somebody has to deploy, or whose refusal somebody has to resolve.
func (review *review) complain(ctx context.Context, found verdict) error {
	details := map[string]any{"revision": found.revision}

	if found.path != "" {
		details["path"] = found.path
	}

	return audit.Write(ctx, review.tx, audit.Record{
		Workspace:   review.target.workspace,
		Action:      "target.live_blocked",
		Kind:        "target",
		Resource:    review.target.id,
		Scope:       review.target.application,
		Environment: &review.target.environment,
		Outcome:     audit.Denied,
		Code:        found.code,
		Details:     details,
	})
}

// forget removes the record of a target whose policy no longer applies anything by itself. A deployment that still
// waits for approval goes with it, because the policy was its only reason.
func (review *review) forget(ctx context.Context) error {
	const remove = "DELETE FROM live_applications WHERE target_id = $1"

	past, err := review.recall(ctx)

	if err != nil {
		return err
	}

	if past.waiting != nil {
		if err := review.withdraw(ctx, *past.waiting); err != nil {
			return err
		}
	}

	if err := runStatement(ctx, review.tx, "forget live application", remove, review.target.id); err != nil {
		return err
	}

	return review.announce(ctx)
}

func (review *review) announce(ctx context.Context) error {
	return events.Append(ctx, review.tx, events.Event{
		Workspace:   review.target.workspace,
		Type:        "target.updated",
		Resource:    review.target.id,
		Scope:       review.target.application,
		Environment: &review.target.environment,
	})
}
