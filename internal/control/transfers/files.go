package transfers

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/protections"
	"github.com/vontask/runtime/internal/control/sessions"
	"github.com/vontask/runtime/internal/protection"
	"github.com/vontask/runtime/internal/protocol"
)

// Purposes of transfers between a client and the files of an instance.
const (
	PurposeUpload = "upload"

	PurposeDownload = "download"
)

// interactive is the class of transfers for which a person waits.
const interactive = 2

// BeginFileTransfer begins an upload or a download, or returns the caller's unfinished upload of the same file.
func (handler *Handler) BeginFileTransfer(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	instance generated.InstancePath,
	params generated.BeginFileTransferParams,
) {
	var body generated.FileTransferCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	// The agent has the last word, but nobody has to wait for it to learn of a path that can lead nowhere.
	if !fs.ValidPath(body.Path) {
		httpapi.Fail(w, r, fault.Unprocessable("path_invalid", "The path is not valid."))

		return
	}

	details := Details{
		Volume: value(params.Volume), Path: body.Path, Managed: value(body.Managed) && value(params.Volume) == "",
		Replace: value(body.Replace) || body.Expected != nil, Expected: body.Expected, Snapshot: value(body.Snapshot),
		Archive: value(body.Archive),
	}

	var begun *Transfer
	var created bool

	ctx := r.Context()

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		var err error

		if body.Direction == generated.FileTransferCreateDirectionUpload {
			begun, created, err = handler.beginUpload(ctx, tx, workspace, instance, body, details)
		} else {
			begun, err = handler.beginDownload(ctx, tx, workspace, instance, body, details)
			created = true
		}

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	status := http.StatusOK

	if created {
		status = http.StatusCreated
	}

	httpapi.Respond(w, r, status, begun.present())
}

func (handler *Handler) beginUpload(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	instance uuid.UUID,
	body generated.FileTransferCreate,
	details Details,
) (*Transfer, bool, error) {
	// The lock keeps two equal requests from beginning two uploads.
	const lock = "SELECT pg_advisory_xact_lock(hashtextextended('uploads' || $1::text || $2::text, 0))"

	const search = `
		SELECT t.id FROM transfers t JOIN transfer_ends e ON e.transfer_id = t.id AND e.side = 'target'
		WHERE t.workspace_id = $1 AND t.author_id = $2 AND t.purpose = $3 AND t.finished_at IS NULL AND t.size = $4
			AND e.instance_id = $5 AND e.placement = $6 AND e.details = $7 AND t.digest = $8
		ORDER BY t.id DESC LIMIT 1`

	if body.Size == nil {
		return nil, false, fault.Invalid("An upload needs its size.").Detailed(map[string]any{"field": "size"})
	}

	if details.Snapshot || details.Archive {
		return nil, false, fault.Invalid("Only a download can use a snapshot or an archive.")
	}

	target, err := handler.place(ctx, tx, workspace, instance, access.FileWrite, details)

	if err != nil {
		return nil, false, err
	}

	author := access.Current(ctx)

	// Without a digest nobody can tell whether two files are the same.
	if body.Digest != nil {
		if _, err := tx.Exec(ctx, lock, instance, author.ID); err != nil {
			return nil, false, fmt.Errorf("lock uploads: %w", err)
		}

		found, err := collect(
			ctx, tx, pgx.RowTo[uuid.UUID], search, workspace, author.ID, PurposeUpload, *body.Size, instance, target.Placement,
			target.Details, *body.Digest,
		)

		if err != nil {
			return nil, false, err
		}

		if len(found) > 0 {
			begun, err := find(ctx, tx, workspace, found[0], false)

			return begun, false, err
		}
	}

	policies, err := handler.judge(ctx, tx, workspace, &target)

	if err != nil {
		return nil, false, err
	}

	begun, err := handler.Begin(ctx, tx, Draft{
		Workspace: workspace, Purpose: PurposeUpload, Class: interactive, Source: End{Kind: KindClient}, Target: target,
		Size: body.Size, Digest: value(body.Digest),
	})

	if err != nil {
		return nil, false, err
	}

	record := describeFile(begun, &begun.Target, "file.change_requested")

	if policies != nil {
		record.Policies = policies
	}

	return begun, true, audit.Write(ctx, tx, record)
}

func (handler *Handler) beginDownload(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	instance uuid.UUID,
	body generated.FileTransferCreate,
	details Details,
) (*Transfer, error) {
	if body.Size != nil || body.Digest != nil || details.Replace || details.Managed {
		return nil, fault.Invalid("Only an upload can declare its content or replace a file.")
	}

	if details.Snapshot && details.Archive {
		return nil, fault.Invalid("An archive cannot use a snapshot.")
	}

	source, err := handler.place(ctx, tx, workspace, instance, access.FileRead, details)

	if err != nil {
		return nil, err
	}

	begun, err := handler.Begin(ctx, tx, Draft{
		Workspace: workspace, Purpose: PurposeDownload, Class: interactive, Source: source, Target: End{Kind: KindClient},
	})

	if err != nil {
		return nil, err
	}

	// The agent measures the content at once, so that the client can begin to receive it.
	if err := attend(ctx, tx, begun); err != nil {
		return nil, err
	}

	return begun, nil
}

// place returns the transfer end with the file restrictions that the agent must enforce.
func (handler *Handler) place(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	instance uuid.UUID,
	permission access.Permission,
	details Details,
) (End, error) {
	const search = `
		SELECT application_id, environment_id, agent_id, placement FROM instances
		WHERE workspace_id = $1 AND id = $2 AND removed_at IS NULL`

	end := End{Kind: KindAgent, Permission: permission, Instance: instance, Details: details, Environment: &uuid.UUID{}}

	var agent *uuid.UUID

	err := tx.QueryRow(ctx, search, workspace, instance).Scan(&end.Scope, end.Environment, &agent, &end.Placement)

	if errors.Is(err, pgx.ErrNoRows) {
		return End{}, fault.Missing("instance")
	}

	if err != nil {
		return End{}, fmt.Errorf("read instance: %w", err)
	}

	var failure *fault.Error

	err = admit(ctx, tx, workspace, &end)

	if errors.As(err, &failure) && failure.Status == http.StatusNotFound {
		return End{}, fault.Missing("instance")
	}

	if err != nil {
		return End{}, err
	}

	if agent == nil {
		return End{}, fault.Conflict("instance_unplaced", "The instance has not been placed on an agent yet.")
	}

	end.Agent = *agent

	if err := sessions.CheckVolume(ctx, tx, instance, end.Agent, details.Volume); err != nil {
		return End{}, err
	}

	permitted, err := protections.Permit(ctx, tx, workspace, instance)

	if err != nil {
		return End{}, err
	}

	guard, err := protection.New(permitted.Rules)

	if err != nil {
		return End{}, fmt.Errorf("compile protected paths: %w", err)
	}

	match := guard.Match

	if details.Archive {
		match = guard.Overlaps
	}

	if rule, covered := match(details.Volume, details.Path); covered {
		return End{}, protections.Refuse(details.Volume, details.Path, rule)
	}

	end.Details.Protected = permitted.Rules
	end.Details.Reveal = permitted.Reveal && permission == access.FileRead

	return end, nil
}

// describeFile records what a transfer does with a file, under the instance that holds it.
func describeFile(transfer *Transfer, end *End, action string) audit.Record {
	details := map[string]any{"path": end.Details.Path, "transferId": transfer.ID}

	if transfer.Size != nil {
		details["size"] = *transfer.Size
	}

	if end.Details.Volume != "" {
		details["volume"] = end.Details.Volume
	}

	if end.side == protocol.TransferTarget {
		details["action"] = protocol.FileWrite
		details["managed"] = end.Details.Managed
	} else {
		details["archive"] = end.Details.Archive
		details["rendered"] = end.Details.Rendered
	}

	return audit.Record{
		Workspace: transfer.Workspace, Action: action, Kind: "file", Resource: end.Instance, Scope: end.Scope,
		Environment: end.Environment, Details: details,
	}
}

// settleUpload records in the author's name how the change ended that an upload asked for.
func settleUpload(ctx context.Context, tx pgx.Tx, transfer *Transfer) error {
	if transfer.Purpose != PurposeUpload || (transfer.State != stateSucceeded && transfer.State != stateFailed) {
		return nil
	}

	record := describeFile(transfer, &transfer.Target, "file.uploaded")

	if transfer.State == stateFailed {
		record.Outcome, record.Code = audit.Failed, value(transfer.Code)
	}

	return audit.Write(access.Attach(ctx, transfer.Author), tx, record)
}

// disclose records that the author receives the content of a file. It does so once, before the first byte.
func (handler *Handler) disclose(ctx context.Context, found *Transfer) error {
	return handler.alter(ctx, found.Workspace, found.ID, func(tx pgx.Tx, transfer *Transfer) error {
		if err := ended(transfer); err != nil {
			return err
		}

		if transfer.Source.Details.Disclosed {
			return nil
		}

		transfer.Source.Details.Disclosed = true

		if err := audit.Write(ctx, tx, describeFile(transfer, &transfer.Source, "file.downloaded")); err != nil {
			return err
		}

		return annotate(ctx, tx, transfer)
	})
}

// learnRendered notes that the source holds something Runtime rendered. An author who already receives it is recorded
// again, because the first record says otherwise.
func learnRendered(ctx context.Context, tx pgx.Tx, transfer *Transfer) error {
	details := &transfer.Source.Details
	details.Rendered = true

	if details.Disclosed {
		record := describeFile(transfer, &transfer.Source, "file.downloaded")

		if err := audit.Write(access.Attach(ctx, transfer.Author), tx, record); err != nil {
			return err
		}
	}

	return annotate(ctx, tx, transfer)
}

func annotate(ctx context.Context, tx pgx.Tx, transfer *Transfer) error {
	const statement = "UPDATE transfer_ends SET details = $2 WHERE transfer_id = $1 AND side = 'source'"

	if _, err := tx.Exec(ctx, statement, transfer.ID, transfer.Source.Details); err != nil {
		return fmt.Errorf("describe source of transfer: %w", err)
	}

	return nil
}
