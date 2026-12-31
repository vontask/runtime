package identity

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/credential"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

const (
	resetLifetime = time.Hour

	resetLimit = 20

	prefixReset = "vtx_"
)

func (handler *Handler) ListUsers(w http.ResponseWriter, r *http.Request, params generated.ListUsersParams) {
	const statement = `
		SELECT u.id, u.email, u.name, u.administrator, u.created_at, u.password_hash IS NOT NULL,
			EXISTS (SELECT 1 FROM second_factors f WHERE f.user_id = u.id AND f.confirmed_at IS NOT NULL),
			ARRAY(
				SELECT p.name FROM identities i JOIN identity_providers p ON p.id = i.provider_id
				WHERE i.user_id = u.id ORDER BY p.name
			)
		FROM users u WHERE ($1::uuid IS NULL OR u.id > $1) AND ($2::text IS NULL OR u.email = lower($2))
		ORDER BY u.id LIMIT $3`

	ctx := r.Context()

	if _, err := supervise(ctx); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	after, err := httpapi.Position[uuid.UUID](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit(params.Limit)
	rows, err := handler.pool.Query(ctx, statement, after, params.Email, limit+1)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list users: %w", err))

		return
	}

	users, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (account generated.UserAccount, err error) {
		user := &account.User

		err = row.Scan(
			&user.ID, &user.Email, &user.Name, &user.Administrator, &account.CreatedAt, &account.Password,
			&account.SecondFactor, &account.Providers,
		)

		return account, err
	})

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list users: %w", err))

		return
	}

	items, next, err := httpapi.Paginate(users, limit, func(account generated.UserAccount) uuid.UUID {
		return account.User.ID
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.UserPage{Items: items, NextCursor: next})
}

func (handler *Handler) CreateAccountReset(w http.ResponseWriter, r *http.Request, id uuid.UUID) {
	ctx := r.Context()

	if _, err := supervise(ctx); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var body generated.AccountResetCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var reset generated.AccountReset

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if _, err := recent(ctx, tx); err != nil {
			return err
		}

		var found bool

		if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM users WHERE id = $1)", id).Scan(&found); err != nil {
			return fmt.Errorf("read user: %w", err)
		}

		if !found {
			return fault.Missing("user")
		}

		var err error

		reset, err = issue(ctx, tx, id, body.ClearSecondFactors)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	w.Header().Set("Cache-Control", "no-store")
	httpapi.Respond(w, r, http.StatusCreated, reset)
}

// ResetAccount issues a reset code to somebody with access to the server itself. It works when nobody can sign in.
func ResetAccount(ctx context.Context, pool *pgxpool.Pool, address string, clear bool) (generated.AccountReset, error) {
	var reset generated.AccountReset

	email, err := Email(address)

	if err != nil {
		return reset, err
	}

	err = database.Transact(ctx, pool, func(tx pgx.Tx) error {
		var id uuid.UUID

		err := tx.QueryRow(ctx, "SELECT id FROM users WHERE email = $1", email).Scan(&id)

		if errors.Is(err, pgx.ErrNoRows) {
			return fault.Missing("account")
		}

		if err != nil {
			return fmt.Errorf("read user: %w", err)
		}

		reset, err = issue(ctx, tx, id, clear)

		return err
	})

	return reset, err
}

// issue replaces the account's reset code. The account keeps working until somebody uses the code.
func issue(ctx context.Context, tx pgx.Tx, user uuid.UUID, clear bool) (generated.AccountReset, error) {
	const statement = `
		INSERT INTO account_resets (user_id, digest, clears_factors, expires_at) VALUES ($1, $2, $3, $4)
		ON CONFLICT (user_id) DO UPDATE SET digest = excluded.digest, clears_factors = excluded.clears_factors,
			created_at = now(), expires_at = excluded.expires_at`

	code, digest := credential.Generate(prefixReset)

	reset := generated.AccountReset{Code: code, ExpiresAt: time.Now().UTC().Add(resetLifetime)}

	if _, err := tx.Exec(ctx, statement, user, digest, clear, reset.ExpiresAt); err != nil {
		return reset, fmt.Errorf("store account reset: %w", err)
	}

	return reset, proclaim(ctx, tx, audit.Record{
		Action:   "account.reset_issued",
		Kind:     "user",
		Resource: user,
		Details:  map[string]any{"clearsSecondFactors": clear},
	})
}

// proclaim records an action on an account in the installation and in every workspace that the account belongs to.
// Whoever can enter an account can act in all of them.
func proclaim(ctx context.Context, tx pgx.Tx, record audit.Record) error {
	rows, err := tx.Query(ctx, "SELECT workspace_id FROM members WHERE user_id = $1 ORDER BY 1", record.Resource)

	if err != nil {
		return fmt.Errorf("read memberships: %w", err)
	}

	workspaces, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])

	if err != nil {
		return fmt.Errorf("read memberships: %w", err)
	}

	for _, workspace := range append([]uuid.UUID{uuid.Nil}, workspaces...) {
		record.Workspace = workspace

		if err := audit.Write(ctx, tx, record); err != nil {
			return err
		}
	}

	return nil
}

func (handler *Handler) CompleteAccountReset(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	var body generated.AccountRecovery

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if err := handler.recover(ctx, r, body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusNoContent, nil)
}

func (handler *Handler) recover(ctx context.Context, r *http.Request, body generated.AccountRecovery) error {
	const read = "SELECT EXISTS (SELECT 1 FROM account_resets WHERE digest = $1 AND expires_at > now())"

	const use = `
		DELETE FROM account_resets r USING users u
		WHERE u.id = r.user_id AND r.digest = $1 AND r.expires_at > now() RETURNING u.id, u.name, r.clears_factors`

	rejected := fault.New(http.StatusUnauthorized, "code_rejected", "This reset code is not valid or has expired.")
	budget := Budget{Key: "reset\n" + origin(r), Uses: resetLimit, Span: attemptWindow}
	digest := credential.Digest(body.Code)

	if err := Spend(ctx, handler.pool, budget); err != nil {
		return err
	}

	var valid bool

	// Checked before hashing the password, which is expensive.
	if err := handler.pool.QueryRow(ctx, read, digest).Scan(&valid); err != nil {
		return fmt.Errorf("read account reset: %w", err)
	}

	if !valid {
		return rejected
	}

	hash, err := Hash(ctx, body.Password)

	if err != nil {
		return err
	}

	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		var clears bool

		principal := access.Principal{Kind: access.KindUser}

		err := tx.QueryRow(ctx, use, digest).Scan(&principal.ID, &principal.Name, &clears)

		if errors.Is(err, pgx.ErrNoRows) {
			return rejected
		}

		if err != nil {
			return fmt.Errorf("use account reset: %w", err)
		}

		statements := []string{
			"UPDATE users SET password_hash = $2 WHERE id = $1",
			"DELETE FROM known_browsers WHERE user_id = $1",
		}

		if clears {
			statements = append(
				statements,
				"DELETE FROM second_factors WHERE user_id = $1",
				"DELETE FROM recovery_codes WHERE user_id = $1",
			)
		}

		for index, statement := range statements {
			arguments := []any{principal.ID}

			if index == 0 {
				arguments = append(arguments, hash)
			}

			if _, err := tx.Exec(ctx, statement, arguments...); err != nil {
				return fmt.Errorf("recover account: %w", err)
			}
		}

		if err := revoke(ctx, tx, principal.ID, uuid.Nil); err != nil {
			return err
		}

		return proclaim(access.Attach(ctx, principal), tx, audit.Record{
			Action:   "account.recovered",
			Kind:     "user",
			Resource: principal.ID,
			Details:  map[string]any{"clearedSecondFactors": clears},
		})
	})
}
