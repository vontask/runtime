package membership

import (
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/credential"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

func (handler *Handler) ListTokens(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	params generated.ListTokensParams,
) {
	const statement = `
		SELECT t.id, t.name, u.id, u.name, t.created_at, t.expires_at, t.last_used_at
		FROM tokens t JOIN users u ON u.id = t.owner_id
		WHERE t.workspace_id = $1 AND t.revoked_at IS NULL AND ($2::uuid IS NULL OR t.id > $2)
		ORDER BY t.id LIMIT $3`

	ctx := r.Context()

	if err := access.Anywhere(ctx, handler.pool, workspace, access.TokenManage); err != nil {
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
		httpapi.Fail(w, r, fmt.Errorf("list tokens: %w", err))

		return
	}

	tokens, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (token generated.Token, err error) {
		err = row.Scan(
			&token.ID,
			&token.Name,
			&token.OwnerID,
			&token.OwnerName,
			&token.CreatedAt,
			&token.ExpiresAt,
			&token.LastUsedAt,
		)

		return token, err
	})

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list tokens: %w", err))

		return
	}

	items, next, err := httpapi.Paginate(tokens, limit, func(token generated.Token) uuid.UUID {
		return token.ID
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.TokenPage{Items: items, NextCursor: next})
}

func (handler *Handler) CreateToken(w http.ResponseWriter, r *http.Request, workspace generated.WorkspaceID) {
	const statement = `
		INSERT INTO tokens (id, workspace_id, name, digest, expires_at, owner_id)
		VALUES ($1, $2, $3, $4, $5, $6) RETURNING created_at, (SELECT name FROM users WHERE id = $6)`

	ctx := r.Context()

	var body generated.TokenCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if body.ExpiresAt != nil && !body.ExpiresAt.After(time.Now()) {
		httpapi.Fail(w, r, fault.Invalid("The expiry must be in the future."))

		return
	}

	id, err := uuid.NewV7()

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	value, digest := credential.Generate(credential.PrefixToken)

	token := generated.Token{
		ID:        id,
		Name:      body.Name,
		ExpiresAt: body.ExpiresAt,
		OwnerID:   access.Current(ctx).Person(),
	}

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		request := access.Request{Workspace: workspace, Permission: access.TokenManage}

		if err := access.Require(ctx, tx, request); err != nil {
			return err
		}

		row := tx.QueryRow(ctx, statement, id, workspace, body.Name, digest, body.ExpiresAt, token.OwnerID)

		if err := row.Scan(&token.CreatedAt, &token.OwnerName); err != nil {
			return fmt.Errorf("create token: %w", err)
		}

		return audit.Write(ctx, tx, audit.Record{
			Workspace: workspace,
			Action:    "token.created",
			Kind:      "token",
			Resource:  id,
			Details:   map[string]any{"name": body.Name},
		})
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	w.Header().Set("Cache-Control", "no-store")

	httpapi.Respond(w, r, http.StatusCreated, generated.TokenCreated{Token: token, Value: value})
}

func (handler *Handler) RevokeToken(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id uuid.UUID,
) {
	const statement = `
		UPDATE tokens SET revoked_at = now()
		WHERE workspace_id = $1 AND id = $2 AND revoked_at IS NULL`

	ctx := r.Context()

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		request := access.Request{Workspace: workspace, Permission: access.TokenManage}

		if err := access.Require(ctx, tx, request); err != nil {
			return err
		}

		tag, err := tx.Exec(ctx, statement, workspace, id)

		if err != nil {
			return fmt.Errorf("revoke token: %w", err)
		}

		if tag.RowsAffected() == 0 {
			return fault.Missing("token")
		}

		return audit.Write(ctx, tx, audit.Record{
			Workspace: workspace,
			Action:    "token.revoked",
			Kind:      "token",
			Resource:  id,
		})
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusNoContent, nil)
}
