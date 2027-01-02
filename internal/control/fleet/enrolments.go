package fleet

import (
	"context"
	"errors"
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

// defaultLifetime is in minutes.
const defaultLifetime = 60

func (handler *Handler) ListEnrolments(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	params generated.ListEnrolmentsParams,
) {
	const statement = `
		SELECT id, name, expires_at, created_at FROM enrolments
		WHERE workspace_id = $1 AND ($2::uuid IS NULL OR id > $2) AND used_at IS NULL AND revoked_at IS NULL
			AND expires_at > $3
		ORDER BY id LIMIT $4`

	ctx := r.Context()
	request := access.Request{Workspace: workspaceID, Permission: access.AgentManage}

	if err := access.Require(ctx, handler.pool, request); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	after, err := httpapi.Position[uuid.UUID](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	now, err := handler.clock(ctx, handler.pool)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit(params.Limit)

	enrolments, err := collectRows(
		ctx, handler.pool, scanEnrolment, "list enrolments", statement, workspaceID, after, now, limit+1,
	)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items, next, err := httpapi.Paginate(enrolments, limit, func(enrolment generated.Enrolment) uuid.UUID {
		return enrolment.ID
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.EnrolmentPage{Items: items, NextCursor: next})
}

func (handler *Handler) CreateEnrolment(w http.ResponseWriter, r *http.Request, workspaceID generated.WorkspaceID) {
	ctx := r.Context()

	var body generated.EnrolmentCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	value, digest := credential.Generate(credential.PrefixEnrolment)

	var enrolment generated.Enrolment

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		enrolment, err = handler.storeEnrolment(ctx, tx, workspaceID, body, digest)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	w.Header().Set("Cache-Control", "no-store")

	httpapi.Respond(w, r, http.StatusCreated, generated.EnrolmentCreated{
		Enrolment: enrolment, Token: value, ServerURL: handler.address,
	})
}

func (handler *Handler) storeEnrolment(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	body generated.EnrolmentCreate,
	digest []byte,
) (generated.Enrolment, error) {
	const statement = `
		INSERT INTO enrolments (id, workspace_id, name, digest, created_at, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6) RETURNING id, name, expires_at, created_at`

	request := access.Request{Workspace: workspace, Permission: access.AgentManage}

	if err := access.Require(ctx, tx, request); err != nil {
		return generated.Enrolment{}, err
	}

	id, err := uuid.NewV7()

	if err != nil {
		return generated.Enrolment{}, fmt.Errorf("create enrolment ID: %w", err)
	}

	now, err := handler.clock(ctx, tx)

	if err != nil {
		return generated.Enrolment{}, err
	}

	minutes := defaultLifetime

	if body.LifetimeMinutes != nil {
		minutes = *body.LifetimeMinutes
	}

	expiry := now.Add(time.Duration(minutes) * time.Minute)

	enrolment, err := collectOne(
		ctx, tx, scanEnrolment, "enrolment", statement, id, workspace, body.Name, digest, now, expiry,
	)

	if err != nil {
		return generated.Enrolment{}, err
	}

	return enrolment, audit.Write(ctx, tx, audit.Record{
		Workspace: workspace,
		Action:    "enrolment.created",
		Kind:      "enrolment",
		Resource:  id,
		Details:   map[string]any{"name": body.Name, "expiresAt": expiry},
	})
}

func (handler *Handler) RevokeEnrolment(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	enrolmentID uuid.UUID,
) {
	const find = `
		SELECT used_at IS NOT NULL, revoked_at IS NOT NULL FROM enrolments
		WHERE workspace_id = $1 AND id = $2 FOR UPDATE`

	const revoke = "UPDATE enrolments SET revoked_at = $2 WHERE id = $1"

	ctx := r.Context()

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		request := access.Request{Workspace: workspaceID, Permission: access.AgentManage}

		if err := access.Require(ctx, tx, request); err != nil {
			return err
		}

		var used, revoked bool

		err := tx.QueryRow(ctx, find, workspaceID, enrolmentID).Scan(&used, &revoked)

		if errors.Is(err, pgx.ErrNoRows) {
			return fault.Missing("enrolment")
		}

		if err != nil {
			return fmt.Errorf("read enrolment: %w", err)
		}

		if used {
			return fault.Conflict("enrolment_used", "A machine has already used this token. Revoke the machine instead.")
		}

		if revoked {
			return nil
		}

		now, err := handler.clock(ctx, tx)

		if err != nil {
			return err
		}

		if err := runStatement(ctx, tx, "revoke enrolment", revoke, enrolmentID, now); err != nil {
			return err
		}

		return audit.Write(ctx, tx, audit.Record{
			Workspace: workspaceID, Action: "enrolment.revoked", Kind: "enrolment", Resource: enrolmentID,
		})
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func scanEnrolment(row pgx.CollectableRow) (generated.Enrolment, error) {
	var enrolment generated.Enrolment

	err := row.Scan(&enrolment.ID, &enrolment.Name, &enrolment.ExpiresAt, &enrolment.CreatedAt)

	return enrolment, err
}
