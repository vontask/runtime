package configuration

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

const draftColumns = `d.id, d.title, d.state, d.base_revision, d.revision,
	(SELECT count(*) FROM draft_changes counted WHERE counted.draft_id = d.id), d.author_kind, d.author_id,
	d.author_name, d.created_at, d.updated_at`

// ReadableDraft returns a condition that keeps a draft, d, only when the caller may read every change in it. An empty
// draft is visible to its author alone. Parameters are the acting author's ID and the caller's roles, starting at
// first.
func ReadableDraft(ctx context.Context, first int) string {
	return `(d.author_kind = '` + access.Author(ctx).Kind + `' AND d.author_id = $` + strconv.Itoa(first) + ` OR EXISTS (
			SELECT 1 FROM draft_changes held_change WHERE held_change.draft_id = d.id
		)) AND NOT EXISTS (
			SELECT 1 FROM draft_changes c
			WHERE c.draft_id = d.id AND NOT ` + access.ScopedClause(ctx, "c.scope_id", "c.environment_id", first) + `)`
}

func (handler *Handler) ListDrafts(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	params generated.ListDraftsParams,
) {
	ctx := r.Context()

	statement := `
		SELECT ` + draftColumns + ` FROM drafts d
		WHERE d.workspace_id = $1 AND ($2::uuid IS NULL OR d.id < $2) AND ($3::text IS NULL OR d.state = $3)
			AND ` + ReadableDraft(ctx, 4) + `
		ORDER BY d.id DESC LIMIT $6`

	if err := access.Anywhere(ctx, handler.pool, workspace, access.ConfigRead); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	before, err := httpapi.Position[uuid.UUID](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit(params.Limit)
	subject := access.Author(ctx).ID
	roles := access.Allowed(ctx, access.ConfigRead)

	rows, err := handler.pool.Query(ctx, statement, workspace, before, params.State, subject, roles, limit+1)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list drafts: %w", err))

		return
	}

	drafts, err := pgx.CollectRows(rows, scanDraft)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list drafts: %w", err))

		return
	}

	items, next, err := httpapi.Paginate(drafts, limit, func(draft generated.Draft) uuid.UUID {
		return draft.ID
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.DraftPage{Items: items, NextCursor: next})
}

func (handler *Handler) CreateDraft(w http.ResponseWriter, r *http.Request, workspace generated.WorkspaceID) {
	ctx := r.Context()

	var body generated.DraftCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if err := checkText("title", body.Title); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var draft generated.Draft

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		draft, err = startDraft(ctx, tx, workspace, body.Title)

		if err != nil {
			return err
		}

		return recordDraft(ctx, tx, workspace, draft.ID, "draft.created", nil)
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusCreated, draft)
}

// startDraft creates an empty draft. The caller records it with recordDraft.
func startDraft(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, title string) (generated.Draft, error) {
	const statement = `
		INSERT INTO drafts AS d (id, workspace_id, title, base_revision, author_kind, author_id, author_name)
		SELECT $2, id, $3, revision, $4, $5, $6 FROM workspaces WHERE id = $1
		RETURNING ` + draftColumns

	// A mandate is asked about each change instead, because an empty draft has no place.
	if _, ok := entrusted(ctx); !ok {
		if err := access.Anywhere(ctx, tx, workspace, access.ConfigWrite); err != nil {
			return generated.Draft{}, err
		}
	}

	id, err := uuid.NewV7()

	if err != nil {
		return generated.Draft{}, fmt.Errorf("create draft ID: %w", err)
	}

	author := access.Author(ctx)

	rows, err := tx.Query(ctx, statement, workspace, id, title, author.Kind, author.Identifier(), author.Name)

	if err != nil {
		return generated.Draft{}, fmt.Errorf("create draft: %w", err)
	}

	draft, err := pgx.CollectExactlyOneRow(rows, scanDraft)

	if err != nil {
		return generated.Draft{}, fmt.Errorf("create draft: %w", err)
	}

	return draft, nil
}

func (handler *Handler) GetDraft(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.DraftPath,
) {
	draft, err := findDraft(r.Context(), handler.pool, workspace, id)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, draft)
}

func (handler *Handler) DiscardDraft(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.DraftPath,
) {
	const statement = "UPDATE drafts SET state = 'discarded', updated_at = now() WHERE id = $1"

	ctx := r.Context()

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		draft, err := lockDraft(ctx, tx, workspace, id)

		if err != nil {
			return err
		}

		if !ownsDraft(ctx, draft) {
			if err := requireChanges(ctx, tx, workspace, id, access.ConfigWrite); err != nil {
				return err
			}
		}

		if draft.State == generated.Discarded {
			return nil
		}

		if draft.State != generated.Open {
			return closedDraft()
		}

		if _, err := tx.Exec(ctx, statement, id); err != nil {
			return fmt.Errorf("discard draft: %w", err)
		}

		return recordDraft(ctx, tx, workspace, id, "draft.discarded", nil)
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusNoContent, nil)
}

func findDraft(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	id uuid.UUID,
) (generated.Draft, error) {
	statement := `
		SELECT ` + draftColumns + ` FROM drafts d WHERE d.workspace_id = $1 AND d.id = $2 AND ` + ReadableDraft(ctx, 3)

	if mandate, ok := entrusted(ctx); ok {
		return findEntrusted(ctx, source, workspace, id, mandate)
	}

	if err := access.Anywhere(ctx, source, workspace, access.ConfigRead); err != nil {
		return generated.Draft{}, err
	}

	subject := access.Author(ctx).ID
	roles := access.Allowed(ctx, access.ConfigRead)

	rows, err := source.Query(ctx, statement, workspace, id, subject, roles)

	if err != nil {
		return generated.Draft{}, fmt.Errorf("read draft: %w", err)
	}

	draft, err := pgx.CollectExactlyOneRow(rows, scanDraft)

	if errors.Is(err, pgx.ErrNoRows) {
		return generated.Draft{}, fault.Missing("draft")
	}

	if err != nil {
		return generated.Draft{}, fmt.Errorf("read draft: %w", err)
	}

	return draft, nil
}

// lockDraft serialises edits, discarding, and publication of one draft.
func lockDraft(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, id uuid.UUID) (generated.Draft, error) {
	const statement = "SELECT 1 FROM drafts WHERE workspace_id = $1 AND id = $2 FOR UPDATE"

	if _, err := tx.Exec(ctx, statement, workspace, id); err != nil {
		return generated.Draft{}, fmt.Errorf("lock draft: %w", err)
	}

	return findDraft(ctx, tx, workspace, id)
}

// editDraft is the only way to alter a draft's changes, so every edit is authorised, attributed, and recorded together.
// Apply makes the edit and returns the changes it touched.
//
// Only the author may edit. Someone else could otherwise add a change that the author may not read, which would hide
// the draft from its author.
func editDraft(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	id uuid.UUID,
	apply func() ([]record, error),
) error {
	const touch = "UPDATE drafts SET updated_at = clock_timestamp() WHERE id = $1"

	draft, err := lockDraft(ctx, tx, workspace, id)

	if err != nil {
		return err
	}

	// Only Loop has a mandate, and it finds no draft but its own. It may extend one that is under review.
	_, entrusted := entrusted(ctx)

	if !entrusted && !ownsDraft(ctx, draft) {
		return fault.Forbidden("Only the draft's author can edit it.")
	}

	if draft.State != generated.Open && (!entrusted || draft.State != generated.Submitted) {
		return closedDraft()
	}

	changes, err := apply()

	if err != nil {
		return err
	}

	if err := creditEditor(ctx, tx, workspace, id); err != nil {
		return err
	}

	if _, err := tx.Exec(ctx, touch, id); err != nil {
		return fmt.Errorf("update draft: %w", err)
	}

	for _, change := range changes {
		details := map[string]any{"changeId": *change.change, "kind": change.kind, "path": change.path}

		if change.conversion != nil {
			details["conversion"] = *change.conversion
		}

		err := audit.Write(ctx, tx, audit.Record{
			Workspace:   workspace,
			Action:      "draft.updated",
			Kind:        "draft",
			Resource:    id,
			Scope:       change.scope,
			Environment: change.environment,
			Details:     details,
		})

		if err != nil {
			return err
		}
	}

	return nil
}

// creditEditor keeps the caller as a contributor to the draft.
func creditEditor(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, id uuid.UUID) error {
	const statement = `
		INSERT INTO draft_contributors (workspace_id, draft_id, kind, principal_id, name)
		VALUES ($1, $2, $3, $4, $5) ON CONFLICT DO NOTHING`

	editor := access.Author(ctx)

	if _, err := tx.Exec(ctx, statement, workspace, id, editor.Kind, editor.ID, editor.Name); err != nil {
		return fmt.Errorf("record contributor: %w", err)
	}

	return nil
}

func ownsDraft(ctx context.Context, draft generated.Draft) bool {
	author := access.Author(ctx)

	return draft.Author.ID != nil && *draft.Author.ID == author.ID && string(draft.Author.Kind) == author.Kind
}

func closedDraft() error {
	return fault.Conflict("draft_closed", "This draft is no longer open.")
}

// requireChanges needs the permission at the scope and environment of every change in the draft.
func requireChanges(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	id uuid.UUID,
	permission access.Permission,
) error {
	statement := `
		SELECT NOT EXISTS (
			SELECT 1 FROM draft_changes c
			WHERE c.workspace_id = $1 AND c.draft_id = $2
				AND NOT ` + access.ScopedClause(ctx, "c.scope_id", "c.environment_id", 3) + `)`

	if mandate, ok := entrusted(ctx); ok {
		return admitEntrusted(ctx, source, workspace, id, permission, mandate)
	}

	var allowed bool

	subject := access.Author(ctx).ID

	err := source.QueryRow(ctx, statement, workspace, id, subject, access.Allowed(ctx, permission)).Scan(&allowed)

	if err != nil {
		return fmt.Errorf("authorise draft: %w", err)
	}

	if !allowed {
		return fault.Forbidden("You need the " + string(permission) + " permission for every change in this draft.")
	}

	return nil
}

// recordDraft limits the record and its event to readers of the root, because a draft's content is not public.
func recordDraft(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	id uuid.UUID,
	action string,
	details map[string]any,
) error {
	var root uuid.UUID

	err := tx.QueryRow(ctx, "SELECT root_scope_id FROM workspaces WHERE id = $1", workspace).Scan(&root)

	if err != nil {
		return fmt.Errorf("read root scope: %w", err)
	}

	return audit.Write(ctx, tx, audit.Record{
		Workspace: workspace,
		Action:    action,
		Kind:      "draft",
		Resource:  id,
		Scope:     root,
		Details:   details,
	})
}

func scanDraft(row pgx.CollectableRow) (generated.Draft, error) {
	var draft generated.Draft

	err := row.Scan(
		&draft.ID,
		&draft.Title,
		&draft.State,
		&draft.BaseRevision,
		&draft.Revision,
		&draft.ChangeCount,
		&draft.Author.Kind,
		&draft.Author.ID,
		&draft.Author.Name,
		&draft.CreatedAt,
		&draft.UpdatedAt,
	)

	return draft, err
}
