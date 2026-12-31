// Package membership owns who belongs to a workspace: its members, API tokens, and the grants they hold.
package membership

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/identity"
)

// Handler serves members, grants, and tokens.
type Handler struct {
	pool *pgxpool.Pool

	gate access.Gate
}

// NewHandler takes the gate that every change to somebody's access must pass.
func NewHandler(pool *pgxpool.Pool, gate access.Gate) *Handler {
	return &Handler{pool: pool, gate: gate}
}

func (handler *Handler) ListMembers(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	params generated.ListMembersParams,
) {
	const statement = `
		SELECT u.id, u.email, u.name, m.created_at
		FROM members m JOIN users u ON u.id = m.user_id
		WHERE m.workspace_id = $1 AND ($2::uuid IS NULL OR u.id > $2)
		ORDER BY u.id LIMIT $3`

	ctx := r.Context()

	// Someone who manages access to one application still needs to find the person to grant it to.
	if err := access.Anywhere(ctx, handler.pool, workspace, access.AccessManage); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	after, err := httpapi.Position[uuid.UUID](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit(params.Limit)

	rows, err := handler.pool.Query(ctx, statement, workspace, after, limit+1)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list members: %w", err))

		return
	}

	members, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (member generated.Member, err error) {
		err = row.Scan(&member.UserID, &member.Email, &member.Name, &member.CreatedAt)

		return member, err
	})

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list members: %w", err))

		return
	}

	items, next, err := httpapi.Paginate(members, limit, func(member generated.Member) uuid.UUID {
		return member.UserID
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.MemberPage{Items: items, NextCursor: next})
}

func (handler *Handler) CreateMember(w http.ResponseWriter, r *http.Request, workspace generated.WorkspaceID) {
	ctx := r.Context()

	var body generated.MemberCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	request := access.Request{Workspace: workspace, Permission: access.AccessManage}

	// Checked before hashing so an unauthorised caller cannot consume that work.
	if err := access.Require(ctx, handler.pool, request); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	email, err := identity.Email(body.Email)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if (body.Name == nil) != (body.Password == nil) {
		httpapi.Fail(w, r, fault.Invalid("Send both a name and a password to create an account, or neither."))

		return
	}

	hash := ""

	if body.Password != nil {
		hash, err = identity.Hash(ctx, *body.Password)

		if err != nil {
			httpapi.Fail(w, r, err)

			return
		}
	}

	var member generated.Member

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if err := access.Require(ctx, tx, request); err != nil {
			return err
		}

		user := generated.User{Email: email}

		if body.Name != nil {
			user.Name = *body.Name
			user, err = identity.Create(ctx, tx, user, hash)
		} else {
			err = tx.QueryRow(ctx, "SELECT id, name FROM users WHERE email = $1", email).Scan(&user.ID, &user.Name)
		}

		if errors.Is(err, pgx.ErrNoRows) {
			return fault.Unprocessable("user_unknown", "No account uses this address. Send a name and password too.")
		}

		if err != nil {
			return err
		}

		member, err = Join(ctx, tx, workspace, user)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusCreated, member)
}

// Join adds an existing user to a workspace. The caller has already authorised the change.
func Join(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, user generated.User) (generated.Member, error) {
	const statement = "INSERT INTO members (workspace_id, user_id) VALUES ($1, $2) RETURNING created_at"

	member := generated.Member{UserID: user.ID, Email: user.Email, Name: user.Name}

	err := tx.QueryRow(ctx, statement, workspace, user.ID).Scan(&member.CreatedAt)

	if database.Constraint(err) == "members_pkey" {
		return generated.Member{}, fault.Conflict("member_exists", "This user is already a member.")
	}

	if err != nil {
		return generated.Member{}, fmt.Errorf("add member: %w", err)
	}

	return member, audit.Write(ctx, tx, audit.Record{
		Workspace: workspace,
		Action:    "member.created",
		Kind:      "member",
		Resource:  user.ID,
	})
}

func (handler *Handler) DeleteMember(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	user uuid.UUID,
) {
	ctx := r.Context()

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		return handler.RemoveMember(ctx, tx, workspace, user)
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusNoContent, nil)
}

// RemoveMember ends a membership, its grants, and the member's API tokens, as the context's principal.
func (handler *Handler) RemoveMember(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, user uuid.UUID) error {
	const read = `
		SELECT EXISTS (SELECT 1 FROM members WHERE workspace_id = $1 AND user_id = $2),
			coalesce((
				SELECT array_agg(id ORDER BY id) FROM (
					SELECT id FROM grants WHERE workspace_id = $1 AND user_id = $2
					UNION ALL SELECT id FROM instance_grants WHERE workspace_id = $1 AND user_id = $2
				) held
			), '{}')`

	const remove = "DELETE FROM members WHERE workspace_id = $1 AND user_id = $2"

	if err := access.LockGroups(ctx, tx, workspace); err != nil {
		return err
	}

	request := access.Request{Workspace: workspace, Permission: access.AccessManage}

	if err := access.Require(ctx, tx, request); err != nil {
		return err
	}

	var exists bool
	var held []uuid.UUID

	if err := tx.QueryRow(ctx, read, workspace, user).Scan(&exists, &held); err != nil {
		return fmt.Errorf("read member: %w", err)
	}

	if !exists {
		return fault.Missing("member")
	}

	err := handler.gate.AdmitChange(ctx, tx, access.Change{
		Workspace: workspace,
		Action:    "member.delete",
		Resource:  user,
		Places:    []access.Place{{}},
		Content:   map[string]any{"grants": held},
	})

	if err != nil {
		return err
	}

	if _, err := tx.Exec(ctx, remove, workspace, user); err != nil {
		return fmt.Errorf("remove member: %w", err)
	}

	if err := retain(ctx, tx, workspace); err != nil {
		return err
	}

	if err := disarm(ctx, tx, workspace, user); err != nil {
		return err
	}

	return audit.Write(ctx, tx, audit.Record{
		Workspace: workspace,
		Action:    "member.deleted",
		Kind:      "member",
		Resource:  user,
	})
}

// serialise makes changes that remove access run one at a time, so two administrators cannot remove each other.
func serialise(ctx context.Context, tx pgx.Tx, workspace uuid.UUID) error {
	if _, err := tx.Exec(ctx, "SELECT 1 FROM workspaces WHERE id = $1 FOR NO KEY UPDATE", workspace); err != nil {
		return fmt.Errorf("lock workspace: %w", err)
	}

	return nil
}

// disarm revokes the API tokens of somebody who left. They know the values, and the tokens act for them.
func disarm(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, user uuid.UUID) error {
	const statement = `
		UPDATE tokens SET revoked_at = now()
		WHERE workspace_id = $1 AND owner_id = $2 AND revoked_at IS NULL RETURNING id`

	rows, err := tx.Query(ctx, statement, workspace, user)

	if err != nil {
		return fmt.Errorf("revoke tokens: %w", err)
	}

	revoked, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])

	if err != nil {
		return fmt.Errorf("revoke tokens: %w", err)
	}

	for _, id := range revoked {
		err := audit.Write(ctx, tx, audit.Record{
			Workspace: workspace,
			Action:    "token.revoked",
			Kind:      "token",
			Resource:  id,
			Details:   map[string]any{"ownerId": user},
		})

		if err != nil {
			return err
		}
	}

	return nil
}

// retain fails when no user would administer the whole workspace. A token does not count because it can expire, and a
// mapped grant does not because the provider can take it away.
func retain(ctx context.Context, tx pgx.Tx, workspace uuid.UUID) error {
	const statement = `
		SELECT EXISTS (
			SELECT 1 FROM grants g JOIN workspaces w ON w.id = g.workspace_id AND w.root_scope_id = g.scope_id
			WHERE g.workspace_id = $1 AND g.role = 'admin' AND g.user_id IS NOT NULL AND g.environment_id IS NULL
				AND g.mapping_id IS NULL
		)`

	var retained bool

	if err := tx.QueryRow(ctx, statement, workspace).Scan(&retained); err != nil {
		return fmt.Errorf("count administrators: %w", err)
	}

	if !retained {
		return fault.Conflict("last_administrator", "The workspace must keep at least one user as its administrator.")
	}

	return nil
}
