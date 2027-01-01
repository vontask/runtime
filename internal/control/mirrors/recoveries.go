package mirrors

import (
	"context"
	"fmt"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/identity"
)

const recoveryColumns = `r.id, r.url, r.branch, r.commit, r.source, r.dry_run, r.state, r.code, r.message, r.draft_id,
	r.author_kind, r.author_id, r.author_name, r.created_at, r.started_at, r.finished_at, r.updated_at,
	(SELECT count(*) FROM mirror_recovery_items i WHERE i.recovery_id = r.id),
	(SELECT count(*) FROM mirror_recovery_items i WHERE i.recovery_id = r.id AND i.status = 'applied'),
	(SELECT count(*) FROM mirror_recovery_items i WHERE i.recovery_id = r.id AND i.status = 'missing'),
	(SELECT count(*) FROM mirror_recovery_items i WHERE i.recovery_id = r.id AND i.status = 'skipped'),
	(SELECT count(*) FROM mirror_recovery_items i WHERE i.recovery_id = r.id AND i.status = 'failed')`

func scanRecovery(row pgx.CollectableRow) (generated.MirrorRecovery, error) {
	var found generated.MirrorRecovery

	err := row.Scan(
		&found.ID, &found.URL, &found.Branch, &found.Commit, &found.Source, &found.DryRun, &found.State, &found.Code,
		&found.Message, &found.DraftID, &found.Author.Kind, &found.Author.ID, &found.Author.Name, &found.CreatedAt,
		&found.StartedAt, &found.FinishedAt, &found.UpdatedAt, &found.Total, &found.Applied, &found.Missing,
		&found.Skipped, &found.Failed,
	)

	return found, err
}

func findRecovery(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	id uuid.UUID,
) (generated.MirrorRecovery, error) {
	const statement = "SELECT " + recoveryColumns + " FROM mirror_recoveries r WHERE r.workspace_id = $1 AND r.id = $2"

	found, err := collect(ctx, source, scanRecovery, statement, workspace, id)

	if err != nil {
		return generated.MirrorRecovery{}, err
	}

	if len(found) == 0 {
		return generated.MirrorRecovery{}, fault.Missing("recovery")
	}

	return found[0], nil
}

func (handler *Handler) ListMirrorRecoveries(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	params generated.ListMirrorRecoveriesParams,
) {
	const statement = "SELECT " + recoveryColumns + ` FROM mirror_recoveries r
		WHERE r.workspace_id = $1 AND ($2::uuid IS NULL OR r.id < $2) ORDER BY r.id DESC LIMIT $3`

	ctx := r.Context()

	if err := admit(ctx, handler.pool, workspace, access.WorkspaceManage); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	before, err := httpapi.Position[uuid.UUID](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit(params.Limit)
	found, err := collect(ctx, handler.pool, scanRecovery, statement, workspace, before, limit+1)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items, next, err := httpapi.Paginate(found, limit, func(recovery generated.MirrorRecovery) uuid.UUID {
		return recovery.ID
	})

	respond(w, r, http.StatusOK, generated.MirrorRecoveryPage{Items: items, NextCursor: next}, err)
}

func (handler *Handler) GetMirrorRecovery(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.MirrorRecoveryPath,
) {
	ctx := r.Context()

	if err := admit(ctx, handler.pool, workspace, access.WorkspaceManage); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	found, err := findRecovery(ctx, handler.pool, workspace, id)

	respond(w, r, http.StatusOK, found, err)
}

func (handler *Handler) ListMirrorRecoveryItems(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.MirrorRecoveryPath,
	params generated.ListMirrorRecoveryItemsParams,
) {
	const statement = `
		SELECT i.id, i.kind, i.action, i.status, i.name, i.scope_path, i.environment, i.source_id, i.scope_id,
			i.environment_id, i.target_id, i.version, i.digest, i.size, i.uses, i.code
		FROM mirror_recovery_items i
		WHERE i.recovery_id = $1 AND ($2::uuid IS NULL OR i.id > $2) AND ($3::text IS NULL OR i.kind = $3)
			AND ($4::text IS NULL OR i.status = $4)
		ORDER BY i.id LIMIT $5`

	ctx := r.Context()

	if err := admit(ctx, handler.pool, workspace, access.WorkspaceManage); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if _, err := findRecovery(ctx, handler.pool, workspace, id); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	after, err := httpapi.Position[uuid.UUID](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit(params.Limit)

	found, err := collect(ctx, handler.pool, func(row pgx.CollectableRow) (item generated.MirrorRecoveryItem, err error) {
		err = row.Scan(
			&item.ID, &item.Kind, &item.Action, &item.Status, &item.Name, &item.ScopePath, &item.Environment,
			&item.SourceID, &item.ScopeID, &item.EnvironmentID, &item.TargetID, &item.Version, &item.Digest, &item.Size,
			&item.Uses, &item.Code,
		)
		item.Message = explain(item.Code)

		return item, err
	}, statement, id, after, params.Kind, params.Status, limit+1)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items, next, err := httpapi.Paginate(found, limit, func(item generated.MirrorRecoveryItem) uuid.UUID {
		return item.ID
	})

	respond(w, r, http.StatusOK, generated.MirrorRecoveryItemPage{Items: items, NextCursor: next}, err)
}

func (handler *Handler) CreateMirrorRecovery(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
) {
	ctx := r.Context()

	var body generated.MirrorRecoveryCreate
	var created generated.MirrorRecovery

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		created, err = request(ctx, tx, workspace, body)

		return err
	})

	respond(w, r, http.StatusCreated, created, err)
}

// permit checks who wants to recover. Only a plan does without a recent sign-in.
func permit(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, dryRun bool) error {
	if err := authorise(ctx, tx, workspace); err != nil {
		return err
	}

	if dryRun {
		return nil
	}

	return identity.RequireFresh(ctx, tx)
}

// choose returns the mirror that a recovery reads, which must not write to the same branch meanwhile.
func choose(ctx context.Context, tx pgx.Tx, workspace uuid.UUID) (generated.Mirror, error) {
	found, err := hold(ctx, tx, workspace)

	if err != nil {
		return found, err
	}

	if found.Enabled {
		return found, fault.Conflict("mirror_enabled", "Disable the mirror before you recover from its repository.")
	}

	if found.Credential == nil {
		return found, fault.Conflict(codeCredential, messages[codeCredential])
	}

	return found, nil
}

func request(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	body generated.MirrorRecoveryCreate,
) (generated.MirrorRecovery, error) {
	const store = `
		INSERT INTO mirror_recoveries (id, workspace_id, url, branch, commit, dry_run, author_kind, author_id, author_name,
			author_owner_id, author_owner_name)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, nullif($10, '00000000-0000-0000-0000-000000000000'::uuid),
			nullif($11, ''))`

	var empty generated.MirrorRecovery

	dryRun := body.DryRun == nil || *body.DryRun

	if err := permit(ctx, tx, workspace, dryRun); err != nil {
		return empty, err
	}

	mirror, err := choose(ctx, tx, workspace)

	if err != nil {
		return empty, err
	}

	if err := refuseContent(ctx, tx, workspace); err != nil {
		return empty, err
	}

	id, err := uuid.NewV7()

	if err != nil {
		return empty, fmt.Errorf("create recovery ID: %w", err)
	}

	author := access.Current(ctx)

	_, err = tx.Exec(
		ctx, store, id, workspace, mirror.URL, mirror.Branch, body.Commit, dryRun, author.Kind, author.Identifier(),
		author.Name, author.Owner, author.OwnerName,
	)

	if database.Constraint(err) == "mirror_recoveries_active" {
		return empty, busy()
	}

	if err != nil {
		return empty, fmt.Errorf("create mirror recovery: %w", err)
	}

	return announce(ctx, tx, workspace, id, "mirror_recovery.created", map[string]any{"dryRun": dryRun})
}

func busy() error {
	return fault.Conflict("recovery_active", "Another recovery has not finished yet. Continue or cancel it first.")
}

func announce(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	id uuid.UUID,
	action string,
	details map[string]any,
) (generated.MirrorRecovery, error) {
	found, err := findRecovery(ctx, tx, workspace, id)

	if err != nil {
		return found, err
	}

	details["host"], details["branch"] = hostOf(found.URL), found.Branch

	if found.Commit != nil {
		details["commit"] = *found.Commit
	}

	return found, audit.Write(ctx, tx, audit.Record{
		Workspace: workspace, Action: action, Kind: "mirror_recovery", Resource: id, Details: details,
	})
}

// step changes a locked recovery.
type step func(ctx context.Context, tx pgx.Tx, found generated.MirrorRecovery) (generated.MirrorRecovery, error)

func (handler *Handler) proceed(
	w http.ResponseWriter,
	r *http.Request,
	workspace uuid.UUID,
	id uuid.UUID,
	admit func(ctx context.Context, tx pgx.Tx) error,
	change step,
) {
	const lock = "SELECT 1 FROM mirror_recoveries WHERE workspace_id = $1 AND id = $2 FOR UPDATE"

	ctx := r.Context()

	var changed generated.MirrorRecovery

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if err := admit(ctx, tx); err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, lock, workspace, id); err != nil {
			return fmt.Errorf("lock mirror recovery: %w", err)
		}

		found, err := findRecovery(ctx, tx, workspace, id)

		if err != nil {
			return err
		}

		changed, err = change(ctx, tx, found)

		return err
	})

	respond(w, r, http.StatusOK, changed, err)
}

// queue hands a recovery to the workers. Whoever continues it becomes its author, because it goes on with their
// permissions.
func queue(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	id uuid.UUID,
	dryRun bool,
	skipMissing bool,
) error {
	const statement = `
		UPDATE mirror_recoveries SET state = 'queued', dry_run = $2, skip_missing = $3, code = NULL, message = NULL,
			finished_at = NULL, lease_id = NULL, leased_until = NULL, updated_at = now(), author_kind = $4, author_id = $5,
			author_name = $6, author_owner_id = nullif($7, '00000000-0000-0000-0000-000000000000'::uuid),
			author_owner_name = nullif($8, '')
		WHERE id = $1`

	if _, err := choose(ctx, tx, workspace); err != nil {
		return err
	}

	author := access.Current(ctx)
	_, err := tx.Exec(
		ctx, statement, id, dryRun, skipMissing, author.Kind, author.Identifier(), author.Name, author.Owner,
		author.OwnerName,
	)

	if database.Constraint(err) == "mirror_recoveries_active" {
		return busy()
	}

	if err != nil {
		return fmt.Errorf("queue mirror recovery: %w", err)
	}

	return nil
}

func (handler *Handler) ExecuteMirrorRecovery(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.MirrorRecoveryPath,
) {
	admit := func(ctx context.Context, tx pgx.Tx) error {
		return permit(ctx, tx, workspace, false)
	}

	handler.proceed(w, r, workspace, id, admit, func(
		ctx context.Context,
		tx pgx.Tx,
		found generated.MirrorRecovery,
	) (generated.MirrorRecovery, error) {
		if !found.DryRun {
			return found, nil
		}

		if found.State != generated.MirrorRecoverySucceeded {
			return found, fault.Conflict("plan_unfinished", "Wait until the plan is complete, and create another if it failed.")
		}

		if err := refuseContent(ctx, tx, workspace); err != nil {
			return found, err
		}

		if err := queue(ctx, tx, workspace, id, false, false); err != nil {
			return found, err
		}

		return announce(ctx, tx, workspace, id, "mirror_recovery.executed", map[string]any{})
	})
}

func (handler *Handler) ResumeMirrorRecovery(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.MirrorRecoveryPath,
) {
	var body generated.MirrorRecoveryResume

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	admit := func(ctx context.Context, tx pgx.Tx) error {
		return permit(ctx, tx, workspace, false)
	}

	handler.proceed(w, r, workspace, id, admit, func(
		ctx context.Context,
		tx pgx.Tx,
		found generated.MirrorRecovery,
	) (generated.MirrorRecovery, error) {
		if found.State != generated.MirrorRecoveryWaiting && found.State != generated.MirrorRecoveryFailed {
			return found, fault.Conflict("recovery_not_resumable", "Only a recovery that waits or has failed can continue.")
		}

		skipMissing := body.SkipMissing != nil && *body.SkipMissing

		if err := queue(ctx, tx, workspace, id, found.DryRun, skipMissing); err != nil {
			return found, err
		}

		return announce(ctx, tx, workspace, id, "mirror_recovery.resumed", map[string]any{"skipMissing": skipMissing})
	})
}

func (handler *Handler) CancelMirrorRecovery(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.MirrorRecoveryPath,
) {
	const statement = `
		UPDATE mirror_recoveries SET state = 'cancelled', finished_at = now(), lease_id = NULL, leased_until = NULL,
			updated_at = now()
		WHERE id = $1 AND state IN ('queued', 'running', 'waiting')`

	admission := func(ctx context.Context, tx pgx.Tx) error {
		return admit(ctx, tx, workspace, access.WorkspaceManage)
	}

	handler.proceed(w, r, workspace, id, admission, func(
		ctx context.Context,
		tx pgx.Tx,
		found generated.MirrorRecovery,
	) (generated.MirrorRecovery, error) {
		tag, err := tx.Exec(ctx, statement, id)

		if err != nil {
			return found, fmt.Errorf("cancel mirror recovery: %w", err)
		}

		if tag.RowsAffected() == 0 {
			return found, fault.Conflict("recovery_finished", "The recovery has already ended.")
		}

		return announce(ctx, tx, workspace, id, "mirror_recovery.cancelled", map[string]any{})
	})
}
