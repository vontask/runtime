package membership

import (
	"context"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"strings"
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
		SELECT t.id, t.name, u.id, u.name, t.created_at, t.expires_at, t.last_used_at, t.networks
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
		var networks []netip.Prefix

		err = row.Scan(
			&token.ID,
			&token.Name,
			&token.OwnerID,
			&token.OwnerName,
			&token.CreatedAt,
			&token.ExpiresAt,
			&token.LastUsedAt,
			&networks,
		)

		token.Networks = display(networks)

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
		INSERT INTO tokens (id, workspace_id, name, digest, expires_at, owner_id, networks)
		VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING created_at, (SELECT name FROM users WHERE id = $6)`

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

	networks, err := parse(body.Networks)

	if err != nil {
		httpapi.Fail(w, r, err)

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

		if err := inherit(ctx, tx, &token, &networks); err != nil {
			return err
		}

		token.Networks = display(networks)

		row := tx.QueryRow(ctx, statement, id, workspace, body.Name, digest, token.ExpiresAt, token.OwnerID, networks)

		if err := row.Scan(&token.CreatedAt, &token.OwnerName); err != nil {
			return fmt.Errorf("create token: %w", err)
		}

		details := map[string]any{"name": body.Name}

		if token.Networks != nil {
			details["networks"] = *token.Networks
		}

		return audit.Write(ctx, tx, audit.Record{
			Workspace: workspace,
			Action:    "token.created",
			Kind:      "token",
			Resource:  id,
			Details:   details,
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

// parse accepts networks and single addresses. An IPv4 address written as IPv6 becomes IPv4, which is how callers are
// compared.
func parse(list *[]string) ([]netip.Prefix, error) {
	networks := []netip.Prefix{}

	if list == nil {
		return networks, nil
	}

	for _, text := range *list {
		network, err := netip.ParsePrefix(text)

		if !strings.Contains(text, "/") {
			var address netip.Addr

			address, err = netip.ParseAddr(text)
			address = address.Unmap()

			if err == nil && address.Zone() == "" {
				network, err = address.Prefix(address.BitLen())
			}
		}

		if err != nil || !network.IsValid() || network.Addr().Is4In6() {
			return nil, fault.Invalid("Each network must be an address or a range, such as 10.0.0.0/8.")
		}

		network = network.Masked()

		if !slices.Contains(networks, network) {
			networks = append(networks, network)
		}
	}

	return networks, nil
}

func display(networks []netip.Prefix) *[]string {
	if len(networks) == 0 {
		return nil
	}

	list := make([]string, len(networks))

	for index, network := range networks {
		list[index] = network.String()
	}

	return &list
}

// inherit keeps a token from creating one that works for longer or from more places than itself.
func inherit(ctx context.Context, tx pgx.Tx, token *generated.Token, networks *[]netip.Prefix) error {
	principal := access.Current(ctx)

	if principal.Kind != access.KindToken {
		return nil
	}

	var limits []netip.Prefix
	var expiry *time.Time

	row := tx.QueryRow(ctx, "SELECT networks, expires_at FROM tokens WHERE id = $1", principal.ID)

	if err := row.Scan(&limits, &expiry); err != nil {
		return fmt.Errorf("read limits of token: %w", err)
	}

	if expiry != nil {
		if token.ExpiresAt == nil {
			token.ExpiresAt = expiry
		}

		if token.ExpiresAt.After(*expiry) {
			return fault.Forbidden("A token cannot create another that expires later than itself.")
		}
	}

	if len(limits) == 0 {
		return nil
	}

	if len(*networks) == 0 {
		*networks = limits
	}

	for _, network := range *networks {
		covered := slices.ContainsFunc(limits, func(limit netip.Prefix) bool {
			return limit.Bits() <= network.Bits() && limit.Contains(network.Addr())
		})

		if !covered {
			return fault.Forbidden("A token cannot create another that works from more networks than itself.")
		}
	}

	return nil
}
