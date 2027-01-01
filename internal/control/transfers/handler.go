package transfers

import (
	"context"
	"io"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
)

func (handler *Handler) ListTransfers(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	params generated.ListTransfersParams,
) {
	statement := "SELECT " + transferColumns + ` FROM transfers t
		WHERE t.workspace_id = $4 AND ($5::uuid IS NULL OR t.id < $5) AND ($6 OR t.finished_at IS NULL)
			AND ($7::text[] IS NULL OR t.state = ANY ($7)) AND ($8::uuid IS NULL OR EXISTS (
				SELECT 1 FROM transfer_ends e WHERE e.transfer_id = t.id AND e.instance_id = $8))
			AND ` + visible + `
		ORDER BY t.id DESC LIMIT $9`

	ctx := r.Context()

	if err := handler.enter(ctx, workspace); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	before, err := httpapi.Position[uuid.UUID](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit(params.Limit)
	finished := value(params.Finished) || params.State != nil
	caller := access.Current(ctx).ID

	found, err := collect(
		ctx, handler.pool, scanTransfer, statement, caller, holders[0], holders[1], workspace, before, finished,
		value(params.State), params.InstanceID, limit+1,
	)

	if err == nil {
		err = attach(ctx, handler.pool, found, false)
	}

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	shown := make([]generated.Transfer, len(found))

	for index, transfer := range found {
		shown[index] = transfer.present()
	}

	items, next, err := httpapi.Paginate(shown, limit, func(item generated.Transfer) uuid.UUID {
		return item.ID
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.TransferPage{Items: items, NextCursor: next})
}

func (handler *Handler) GetTransfer(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.TransferPath,
) {
	found, err := handler.observe(r.Context(), workspace, id)

	respond(w, r, found, err)
}

func (handler *Handler) ListTransferParts(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.TransferPath,
) {
	found, err := handler.observe(r.Context(), workspace, id)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	parts := generated.TransferParts{Size: found.Size, PartSize: found.PartSize, Received: []generated.TransferSpan{}}

	spans, err := handler.holdings(r.Context(), found)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	for _, span := range spans {
		parts.Received = append(parts.Received, generated.TransferSpan{Offset: span.Offset, Size: span.Size})
	}

	httpapi.Respond(w, r, http.StatusOK, parts)
}

func (handler *Handler) WriteTransfer(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.TransferPath,
	params generated.WriteTransferParams,
) {
	digest, err := protocol.ParseDigest(params.ContentDigest)

	if err != nil {
		httpapi.Fail(w, r, fault.Invalid("The Content-Digest header must carry one SHA-256 digest."))

		return
	}

	found, err := handler.Write(w, r, workspace, id, Part{Offset: params.Offset, Digest: digest})

	respond(w, r, found, err)
}

func (handler *Handler) CompleteTransfer(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.TransferPath,
) {
	var body generated.TransferComplete

	if r.ContentLength != 0 {
		if err := httpapi.Decode(r, &body); err != nil {
			httpapi.Fail(w, r, err)

			return
		}
	}

	found, err := handler.Complete(w, r, workspace, id, value(body.Digest))

	respond(w, r, found, err)
}

// PauseTransfer keeps what has been received. A part that is on its way is still accepted.
func (handler *Handler) PauseTransfer(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.TransferPath,
) {
	const extend = "UPDATE transfers SET expires_at = greatest(expires_at, progressed_at + $2::interval) WHERE id = $1"

	found, err := handler.steer(r.Context(), workspace, id, func(ctx context.Context, tx pgx.Tx, transfer *Transfer) error {
		if transfer.State == statePaused {
			return nil
		}

		if transfer.settled() {
			return settled(transfer)
		}

		if _, err := tx.Exec(ctx, extend, transfer.ID, longestPause); err != nil {
			return err
		}

		if err := move(ctx, tx, transfer, statePaused, ""); err != nil {
			return err
		}

		return audit.Write(ctx, tx, describe(transfer, "transfer.paused"))
	})

	respond(w, r, found, err)
}

func (handler *Handler) ResumeTransfer(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.TransferPath,
) {
	// A new period begins, but pausing again and again cannot keep a transfer without progress for longer than one pause.
	const extend = `
		UPDATE transfers SET expires_at = least(now() + $2::interval, greatest(expires_at, progressed_at + $3::interval))
		WHERE id = $1`

	const retry = "UPDATE transfer_ends SET retry_at = NULL WHERE transfer_id = $1"

	found, err := handler.steer(r.Context(), workspace, id, func(ctx context.Context, tx pgx.Tx, transfer *Transfer) error {
		if transfer.State != statePaused {
			return nil
		}

		if _, err := tx.Exec(ctx, extend, transfer.ID, handler.limits.Expiry, longestPause); err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, retry, transfer.ID); err != nil {
			return err
		}

		if err := move(ctx, tx, transfer, stateWaiting, reasonAway); err != nil {
			return err
		}

		for _, end := range []*End{&transfer.Source, &transfer.Target} {
			if end.Kind == KindAgent {
				if err := notify(ctx, tx, end.Agent); err != nil {
					return err
				}
			}
		}

		return audit.Write(ctx, tx, describe(transfer, "transfer.resumed"))
	})

	respond(w, r, found, err)
}

func (handler *Handler) CancelTransfer(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.TransferPath,
) {
	_, err := handler.steer(r.Context(), workspace, id, Cancel)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusNoContent, nil)
}

// Cancel ends a transfer that Lock returned. Cleanup deletes what it stored, so the deletion cannot race a late part.
func Cancel(ctx context.Context, tx pgx.Tx, transfer *Transfer) error {
	if transfer.settled() {
		return settled(transfer)
	}

	return finish(ctx, tx, transfer, stateCancelled, "")
}

// Lock returns a transfer whose rows stay locked until the transaction ends.
func Lock(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, id uuid.UUID) (*Transfer, error) {
	return find(ctx, tx, workspace, id, true)
}

// steer changes the state for somebody who may see the transfer.
func (handler *Handler) steer(
	ctx context.Context,
	workspace uuid.UUID,
	id uuid.UUID,
	change func(ctx context.Context, tx pgx.Tx, transfer *Transfer) error,
) (*Transfer, error) {
	if _, err := handler.observe(ctx, workspace, id); err != nil {
		return nil, err
	}

	err := handler.alter(ctx, workspace, id, func(tx pgx.Tx, transfer *Transfer) error {
		if transfer.Ended() {
			return ended(transfer)
		}

		return change(ctx, tx, transfer)
	})

	if err != nil {
		return nil, err
	}

	return find(ctx, handler.pool, workspace, id, false)
}

func settled(transfer *Transfer) error {
	if transfer.Verifying() {
		return fault.Conflict("transfer_verifying", "The upload is complete and is being verified.")
	}

	return fault.Conflict("transfer_placing", "The content is being put in place, which cannot be interrupted.")
}

func respond(w http.ResponseWriter, r *http.Request, found *Transfer, err error) {
	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, found.present())
}

func (transfer *Transfer) present() generated.Transfer {
	author := transfer.Author

	shown := generated.Transfer{
		ID: transfer.ID, Purpose: transfer.Purpose, State: generated.TransferState(transfer.State), Code: transfer.Code,
		Route: generated.TransferRoute(transfer.Route), Source: transfer.Source.present(), Target: transfer.Target.present(),
		Size: transfer.Size, PartSize: transfer.PartSize, Received: transfer.Received, Digest: transfer.Digest,
		Author:    generated.Actor{Kind: generated.ActorKind(author.Kind), ID: author.Identifier(), Name: author.Name},
		CreatedAt: transfer.created, StartedAt: transfer.started, ExpiresAt: transfer.expires, FinishedAt: transfer.finished,
		Verified: transfer.verified,
	}

	if transfer.Reason != nil {
		shown.Reason = new(generated.TransferReason(*transfer.Reason))
	}

	// The rate describes recent parts, and says nothing once they have stopped.
	if (transfer.State == stateRunning || transfer.Verifying()) && time.Since(transfer.progressed) < stallLimit {
		shown.Rate = transfer.rate
	}

	return shown
}

func (end *End) present() generated.TransferEnd {
	kinds := map[string]generated.TransferEndKind{
		KindClient: generated.TransferEndKindClient, KindAgent: generated.TransferEndKindInstance,
		KindObject: generated.TransferEndKindStorage,
	}

	return generated.TransferEnd{
		Kind: kinds[end.Kind], ScopeID: optional(end.Scope), EnvironmentID: end.Environment,
		InstanceID: optional(end.Instance), Volume: optional(end.Details.Volume), Path: optional(end.Details.Path),
		Archive: optional(end.Details.Archive),
	}
}

// drain reads what a sender has already put on its way, so that it receives the answer instead of a broken connection.
func drain(body io.Reader) {
	_, _ = io.CopyN(io.Discard, body, bufferSize)
}
