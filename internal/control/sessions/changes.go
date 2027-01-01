package sessions

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/fleet"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/protections"
	"github.com/vontask/runtime/internal/outbound"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/protocol/channel"
)

// change is one change to live files, as the caller asked for it.
type change struct {
	protocol.FileRequest

	// action names the outcome in the audit log.
	action string

	// managed allows files that the active release owns to change.
	managed bool

	// whole is true when the change can reach files that the request does not name.
	whole bool

	lifetime time.Duration

	// body is the content that follows the request, if any.
	body io.Reader

	// source is the scheme and host of a fetched address, without its path or query.
	source string
}

// paths lists what the request names.
func (change change) paths() []string {
	var names []string

	for _, name := range append([]string{change.Path, change.Target}, change.Paths...) {
		if name != "" {
			names = append(names, name)
		}
	}

	return names
}

// WriteFile stores text that a person edited.
func (handler *Handler) WriteFile(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	instance generated.InstancePath,
	params generated.WriteFileParams,
) {
	var body generated.FileWrite

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if len(body.Content) > textLimit {
		httpapi.Fail(w, r, fault.Invalid("The text is larger than 1 MiB. Upload the file instead."))

		return
	}

	handler.change(w, r, workspace, instance, change{
		FileRequest: protocol.FileRequest{
			Action: protocol.FileWrite, Volume: optional(params.Volume, ""), Path: body.Path, Expected: body.Expected, Limit: textLimit,
			Replace: optional(body.Replace, false) || body.Expected != nil,
		},
		action: "file.written", managed: optional(body.Managed, false), lifetime: requestLifetime,
		body: strings.NewReader(body.Content),
	})
}

// UploadFile stores the request's body.
func (handler *Handler) UploadFile(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	instance generated.InstancePath,
	params generated.UploadFileParams,
) {
	handler.change(w, r, workspace, instance, change{
		FileRequest: protocol.FileRequest{
			Action: protocol.FileWrite, Volume: optional(params.Volume, ""), Path: params.Path, Digest: optional(params.Digest, ""), Limit: handler.Limit,
			Replace: optional(params.Replace, false),
		},
		action: "file.uploaded", managed: optional(params.Managed, false), lifetime: transferLifetime, body: r.Body,
	})
}

// CreateFolder creates one folder.
func (handler *Handler) CreateFolder(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	instance generated.InstancePath,
	params generated.CreateFolderParams,
) {
	var body generated.FolderCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	handler.change(w, r, workspace, instance, change{
		FileRequest: protocol.FileRequest{
			Action: protocol.FileFolder, Volume: optional(params.Volume, ""), Path: body.Path,
		},
		action: "file.folder_created", lifetime: requestLifetime,
	})
}

// MoveFile moves or renames a file or a folder.
func (handler *Handler) MoveFile(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	instance generated.InstancePath,
	params generated.MoveFileParams,
) {
	var body generated.FileMove

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	handler.change(w, r, workspace, instance, change{
		FileRequest: protocol.FileRequest{
			Action: protocol.FileMove, Volume: optional(params.Volume, ""), Path: body.Path, Target: body.Target, Replace: optional(body.Replace, false),
		},
		action: "file.moved", managed: optional(body.Managed, false), whole: true, lifetime: requestLifetime,
	})
}

// DeleteFiles deletes files and folders.
func (handler *Handler) DeleteFiles(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	instance generated.InstancePath,
	params generated.DeleteFilesParams,
) {
	var body generated.FileDelete

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	handler.change(w, r, workspace, instance, change{
		FileRequest: protocol.FileRequest{
			Action: protocol.FileDelete, Volume: optional(params.Volume, ""), Paths: body.Paths,
		},
		action: "file.deleted", managed: optional(body.Managed, false), whole: true, lifetime: transferLifetime,
	})
}

// CompressFiles packs files into an archive.
func (handler *Handler) CompressFiles(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	instance generated.InstancePath,
	params generated.CompressFilesParams,
) {
	var body generated.FileCompress

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	handler.change(w, r, workspace, instance, change{
		FileRequest: protocol.FileRequest{
			Action: protocol.FileCompress, Volume: optional(params.Volume, ""), Paths: body.Paths, Target: body.Target,
			Replace: optional(body.Replace, false), Limit: handler.Archives.Bytes, Entries: handler.Archives.Entries,
		},
		action: "file.compressed", lifetime: transferLifetime,
	})
}

// ExtractFile unpacks an archive.
func (handler *Handler) ExtractFile(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	instance generated.InstancePath,
	params generated.ExtractFileParams,
) {
	var body generated.FileExtract

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	handler.change(w, r, workspace, instance, change{
		FileRequest: protocol.FileRequest{
			Action: protocol.FileExtract, Volume: optional(params.Volume, ""), Path: body.Path, Target: optional(body.Target, ""),
			Replace: optional(body.Replace, false), Limit: handler.Archives.Bytes, Entries: handler.Archives.Entries,
		},
		action: "file.extracted", managed: optional(body.Managed, false), whole: true, lifetime: transferLifetime,
	})
}

// CopyFile copies a file or folder within the live directory or one volume.
func (handler *Handler) CopyFile(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	instance generated.InstancePath,
	params generated.CopyFileParams,
) {
	var body generated.FileCopy

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	handler.change(w, r, workspace, instance, change{
		FileRequest: protocol.FileRequest{
			Action: protocol.FileCopy, Volume: optional(params.Volume, ""), Path: body.Path, Target: body.Target,
			Replace: optional(body.Replace, false), Limit: handler.Archives.Bytes, Entries: handler.Archives.Entries,
		},
		action: "file.copied", managed: optional(body.Managed, false), whole: true, lifetime: transferLifetime,
	})
}

// ChangeFileMode changes the permission bits of a file or folder.
func (handler *Handler) ChangeFileMode(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	instance generated.InstancePath,
	params generated.ChangeFileModeParams,
) {
	var body generated.FileMode

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	mode := body.Mode

	handler.change(w, r, workspace, instance, change{
		FileRequest: protocol.FileRequest{
			Action: protocol.FileMode, Volume: optional(params.Volume, ""), Path: body.Path, Mode: &mode,
		},
		action: "file.mode_changed", managed: optional(body.Managed, false), lifetime: requestLifetime,
	})
}

// FetchFile downloads a public HTTP or HTTPS address directly onto the agent into a file or folder.
func (handler *Handler) FetchFile(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	instance generated.InstancePath,
	params generated.FetchFileParams,
) {
	var body generated.FileFetch

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	handler.change(w, r, workspace, instance, change{
		FileRequest: protocol.FileRequest{
			Action: protocol.FileFetch, Volume: optional(params.Volume, ""), Path: body.Path, URL: body.URL,
			Digest: optional(body.Digest, ""), Replace: optional(body.Replace, false), Limit: handler.Limit,
		},
		action: "file.fetched", managed: optional(body.Managed, false), whole: true, lifetime: transferLifetime,
	})
}

func (handler *Handler) change(
	w http.ResponseWriter,
	r *http.Request,
	workspace uuid.UUID,
	instance uuid.UUID,
	change change,
) {
	control := http.NewResponseController(w)

	// The session has a lifetime of its own, and the server's deadlines suit only short requests.
	_ = control.SetReadDeadline(time.Now().Add(stallTimeout))
	_ = control.SetWriteDeadline(time.Now().Add(change.lifetime + 2*stallTimeout))

	result, err := handler.perform(control, r, workspace, instance, change)

	_ = control.SetWriteDeadline(time.Now().Add(stallTimeout))

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, result)
}

func (handler *Handler) perform(
	control *http.ResponseController,
	r *http.Request,
	workspace uuid.UUID,
	instance uuid.UUID,
	change change,
) (generated.FileChange, error) {
	ctx := r.Context()

	admitted, policies, err := handler.vet(ctx, workspace, instance, &change)

	if err != nil {
		return generated.FileChange{}, err
	}

	details := func() map[string]any {
		listed := map[string]any{"action": change.Action, "paths": change.paths(), "managed": change.managed}

		if change.Volume != "" {
			listed["volume"] = change.Volume
		}

		if change.source != "" {
			listed["url"] = change.source
		}

		return listed
	}

	// The record comes first, so no change reaches an agent without one.
	entry := audit.Record{Action: "file.change_requested", Kind: "file", Details: details(), Policies: policies}

	if err := handler.record(ctx, admitted, entry); err != nil {
		return generated.FileChange{}, err
	}

	reply, err := handler.transfer(control, r, admitted, change)

	if err != nil {
		return generated.FileChange{}, err
	}

	entry = audit.Record{Action: change.action, Kind: "file", Details: details()}
	entry.Details["changed"] = reply.Changed

	// The change is made, so a client that has gone must not keep it from being recorded.
	limited, cancel := context.WithTimeout(context.WithoutCancel(ctx), storeTimeout)

	defer cancel()

	if err := handler.record(limited, admitted, entry); err != nil {
		handler.Logger.ErrorContext(
			limited, "The outcome of a file change could not be audited.", "session", admitted.id, "error", err,
		)
	}

	result := generated.FileChange{SessionID: admitted.id, Changed: reply.Changed, Skipped: reply.Skipped}

	if reply.Digest != "" {
		result.Digest = &reply.Digest
	}

	if reply.Entry != nil {
		described := describeEntry(*reply.Entry)

		result.Entry = &described
	}

	return result, nil
}

// vet authorises a change and checks what can be known before an agent sees it. It returns the policies that allowed the
// change, completes what the change says about its source, and ignores managed where it has no meaning.
func (handler *Handler) vet(
	ctx context.Context,
	workspace uuid.UUID,
	instance uuid.UUID,
	change *change,
) (visit, any, error) {
	if encoded, err := json.Marshal(change.FileRequest); err != nil || len(encoded) > requestLimit {
		return visit{}, nil, fault.Invalid("The paths are too long together. Name fewer of them at once.")
	}

	// No release owns anything in a volume.
	change.managed = change.managed && change.Volume == ""

	permissions := []access.Permission{access.FileWrite}

	// Changing what a release owns is a change to configuration, even though it lasts only until the next deployment.
	if change.managed {
		permissions = append(permissions, access.ConfigWrite)
	}

	admitted, err := handler.admit(ctx, workspace, instance, permissions...)

	if err == nil {
		err = CheckVolume(ctx, handler.pool, instance, admitted.agent, change.Volume)
	}

	if err == nil && change.Action == protocol.FileFetch {
		address, failure := outbound.CheckURL(change.URL)

		if failure != nil {
			var refusal *outbound.Error

			if errors.As(failure, &refusal) {
				err = fault.New(http.StatusUnprocessableEntity, refusal.Code, refusal.Message)
			} else {
				err = failure
			}
		} else {
			change.source = outbound.Describe(address)
			err = fleet.CheckMoving(ctx, handler.pool, admitted.instance)
		}
	}

	if err != nil {
		return visit{}, nil, err
	}

	// The check comes before the record of a change that could not happen.
	if name, rule, covered := change.Protects(admitted.guard); covered {
		return visit{}, nil, protections.Refuse(change.Volume, name, rule)
	}

	policies, err := handler.judge(ctx, admitted, *change)

	return admitted, policies, err
}

// judge asks the gate about changes to files that a release owns. The agent refuses them when nobody asked for one.
func (handler *Handler) judge(ctx context.Context, admitted visit, change change) (any, error) {
	if !change.managed {
		return nil, nil
	}

	var names []string

	if !change.whole {
		for _, name := range change.paths() {
			names = append(names, path.Clean(name))
		}
	}

	policies, err := handler.Gate.AdmitEdit(ctx, handler.pool, admitted.workspace, admitted.place, names)

	if err != nil || policies == nil {
		return nil, err
	}

	return policies, nil
}

// transfer has the agent make the change and returns its answer.
func (handler *Handler) transfer(
	control *http.ResponseController,
	r *http.Request,
	admitted visit,
	change change,
) (protocol.FileReply, error) {
	var reply protocol.FileReply

	opened, err := handler.open(r, admitted, change.lifetime, protocol.Session{
		Access: protocol.AccessFileWrite, Managed: change.managed, File: &change.FileRequest,
	})

	if err != nil {
		return reply, err
	}

	defer opened.Close()

	if change.body != nil {
		// A read that waits for a slow client must not outlast the session.
		stop := context.AfterFunc(opened.ctx, func() { _ = control.SetReadDeadline(time.Now()) })

		defer stop()

		body := &deadlineReader{source: change.body, control: control, ctx: opened.ctx}

		if _, err := io.Copy(opened, body); err != nil {
			return reply, interrupted(opened, body.failure, err)
		}
	}

	_ = control.SetReadDeadline(time.Time{})

	err = opened.Finish()

	if err == nil {
		err = channel.ReadMessage(opened, &reply)
	}

	if err != nil {
		return reply, opened.explain(err)
	}

	return reply, nil
}

// interrupted tells a body that did not arrive from a session that ended.
func interrupted(opened *passage, failure error, err error) error {
	var limit *http.MaxBytesError

	if opened.ctx.Err() != nil || failure == nil {
		return opened.explain(err)
	}

	if errors.As(failure, &limit) {
		return fault.Unprocessable("file_too_large", "The file is larger than this installation allows.")
	}

	return fault.Unprocessable("body_incomplete", "The content did not arrive completely, so nothing was changed.")
}
