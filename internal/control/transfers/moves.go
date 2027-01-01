package transfers

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fleet"
)

// Purposes of transfers that carry the data of an instance between agents.
const (
	PurposeRelocate = "relocate"

	PurposeClone = "clone"
)

// BeginTree records a transfer between two agents for a relocation or a clone. The caller has already authorised
// the request in the name of the author stored in the request.
func (handler *Handler) BeginTree(ctx context.Context, request fleet.TreeTransferRequest) (uuid.UUID, error) {
	ctx = access.Attach(ctx, request.Author)
	environment := request.Environment
	details := Details{TreeID: request.TreeID, TreePass: request.TreePass, TreeCommit: request.TreeCommit}
	source := End{
		Kind: KindAgent, Scope: request.Scope, Environment: &environment, Permission: access.FileWrite,
		Agent: request.SourceAgent, Instance: request.SourceInstance, Placement: request.SourcePlacement,
		Details: details,
	}
	target := End{
		Kind: KindAgent, Scope: request.Scope, Environment: &environment, Permission: access.FileWrite,
		Agent: request.TargetAgent, Instance: request.TargetInstance, Placement: request.TargetPlacement,
		Details: details,
	}

	var id uuid.UUID

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		begun, err := handler.Begin(ctx, tx, Draft{
			Workspace: request.Workspace, Purpose: request.Purpose, Class: request.Class, Source: source, Target: target,
		})

		if err == nil {
			id = begun.ID
		}

		return err
	})

	return id, err
}

// TreeOutcome returns the state and failure code of a transfer without checking who asks.
func (handler *Handler) TreeOutcome(ctx context.Context, workspace uuid.UUID, id uuid.UUID) (string, string, error) {
	found, err := find(ctx, handler.pool, workspace, id, false)

	if err != nil {
		return "", "", err
	}

	return found.State, value(found.Code), nil
}

// CancelTree ends a transfer for a reason that the caller names, or does nothing once it has ended.
func (handler *Handler) CancelTree(ctx context.Context, workspace uuid.UUID, id uuid.UUID, code string) error {
	return handler.alter(access.Attach(ctx, access.System), workspace, id, func(tx pgx.Tx, transfer *Transfer) error {
		if transfer.Ended() {
			return nil
		}

		if transfer.settled() {
			return settled(transfer)
		}

		return finish(access.Attach(ctx, access.System), tx, transfer, stateCancelled, code)
	})
}

func isTreePurpose(purpose string) bool {
	return purpose == PurposeRelocate || purpose == PurposeClone
}
