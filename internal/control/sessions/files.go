package sessions

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"mime"
	"net/http"
	"path"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/protocol/channel"
)

const (
	textLimit = 1 << 20

	// transferLifetime allows the largest file to pass over a slow connection.
	transferLifetime = 6 * time.Hour

	// stallTimeout is how long one read from a client or one write to it may take.
	stallTimeout = time.Minute

	// requestLimit keeps the opening message of a session within one frame.
	requestLimit = 24 << 10
)

// ListFiles is not audited, because it returns names and nothing of what the files hold.
func (handler *Handler) ListFiles(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	instance generated.InstancePath,
	params generated.ListFilesParams,
) {
	request := protocol.FileRequest{
		Action: protocol.FileList, Volume: optional(params.Volume, ""), Path: optional(params.Path, ""),
	}
	reply, opened, err := handler.inspect(r, workspace, instance, request)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	defer opened.Close()

	entries := make([]generated.FileEntry, 0, len(reply.Entries))

	for _, entry := range reply.Entries {
		full := path.Join(request.Path, entry.Name)

		visible, protected := opened.admitted.visible(request.Volume, full)
		if !visible {
			continue
		}

		described := describeEntry(entry)

		if protected {
			value := true
			described.Protected = &value
		}

		if entry.Rendered && entry.Kind == "file" && !opened.admitted.reveal {
			masked := "[redacted]"

			described.Preview = &masked
		}

		entries = append(entries, described)
	}

	httpapi.Respond(w, r, http.StatusOK, generated.FileListing{
		Path: request.Path, Entries: entries, Truncated: reply.Truncated,
	})
}

// inspection is a file session that has answered. Content may still follow.
type inspection struct {
	*passage

	admitted visit
}

func (handler *Handler) inspect(
	r *http.Request,
	workspace uuid.UUID,
	instance uuid.UUID,
	request protocol.FileRequest,
) (protocol.FileReply, *inspection, error) {
	var reply protocol.FileReply

	admitted, err := handler.admit(r.Context(), workspace, instance, access.FileRead)

	if err == nil {
		err = CheckVolume(r.Context(), handler.pool, instance, admitted.agent, request.Volume)
	}

	if err != nil {
		return reply, nil, err
	}

	lifetime := requestLifetime

	if request.Action == protocol.FileRead {
		lifetime = transferLifetime
	}

	lifetime += searchTime(request.Filter)

	opened, err := handler.open(r, admitted, lifetime, protocol.Session{
		Access: protocol.AccessFileRead, File: &request,
	})

	if err != nil {
		return reply, nil, err
	}

	err = opened.Finish()

	if err == nil {
		err = channel.ReadMessage(opened, &reply)
	}

	if err == nil && request.Action == protocol.FileRead && (reply.Entry == nil || reply.Entry.Size < 0) {
		err = channel.ErrViolation
	}

	if err == nil && reply.Entry != nil && reply.Entry.Rendered && !admitted.reveal {
		err = fault.New(
			http.StatusForbidden, "secret_protected", "The file may contain secrets, which need permission to reveal them.",
		)
	}

	if err != nil {
		err = opened.explain(err)

		opened.Close()

		return reply, nil, err
	}

	return reply, &inspection{passage: opened, admitted: admitted}, nil
}

// disclose audits that the caller is about to receive a file's content.
func (handler *Handler) disclose(
	ctx context.Context,
	action string,
	request protocol.FileRequest,
	opened *inspection,
	entry protocol.FileEntry,
) error {
	details := map[string]any{"path": request.Path, "size": entry.Size, "rendered": entry.Rendered}

	if request.Volume != "" {
		details["volume"] = request.Volume
	}

	return handler.record(ctx, opened.admitted, audit.Record{Action: action, Kind: "file", Details: details})
}

// ReadFile returns text that a person can edit.
func (handler *Handler) ReadFile(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	instance generated.InstancePath,
	params generated.ReadFileParams,
) {
	text, err := handler.readText(r, workspace, instance, params)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	w.Header().Set("Cache-Control", "no-store")

	httpapi.Respond(w, r, http.StatusOK, text)
}

func (handler *Handler) readText(
	r *http.Request,
	workspace uuid.UUID,
	instance uuid.UUID,
	params generated.ReadFileParams,
) (generated.FileText, error) {
	request := protocol.FileRequest{
		Action: protocol.FileRead, Volume: optional(params.Volume, ""), Path: params.Path, Limit: textLimit,
	}

	reply, opened, err := handler.inspect(r, workspace, instance, request)

	if err != nil {
		return generated.FileText{}, err
	}

	defer opened.Close()

	entry := *reply.Entry

	if entry.Size > textLimit {
		return generated.FileText{}, opened.explain(channel.ErrViolation)
	}

	content := make([]byte, entry.Size)

	if _, err := io.ReadFull(opened, content); err != nil {
		return generated.FileText{}, opened.explain(err)
	}

	if !utf8.Valid(content) {
		return generated.FileText{}, fault.Unprocessable(
			"file_not_text", "The file is not UTF-8 text. Download it instead.",
		)
	}

	if err := handler.disclose(r.Context(), "file.read", request, opened, entry); err != nil {
		return generated.FileText{}, err
	}

	digest := sha256.Sum256(content)

	return generated.FileText{
		Path: request.Path, Content: string(content), Digest: hex.EncodeToString(digest[:]), Entry: describeEntry(entry),
	}, nil
}

// DownloadFile sends a file as it is.
func (handler *Handler) DownloadFile(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	instance generated.InstancePath,
	params generated.DownloadFileParams,
) {
	control := http.NewResponseController(w)

	// The server's own deadlines suit small requests. A connection without deadlines needs none.
	_ = control.SetReadDeadline(time.Time{})

	request := protocol.FileRequest{
		Action: protocol.FileRead, Volume: optional(params.Volume, ""), Path: params.Path,
	}

	reply, opened, err := handler.inspect(r, workspace, instance, request)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	defer opened.Close()

	if err := handler.disclose(r.Context(), "file.downloaded", request, opened, *reply.Entry); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	header := w.Header()
	header.Set("Content-Type", "application/octet-stream")
	header.Set("Content-Length", strconv.FormatInt(reply.Entry.Size, 10))
	header.Set("Cache-Control", "no-store")
	header.Set("Content-Disposition", mime.FormatMediaType(
		"attachment", map[string]string{"filename": path.Base(params.Path)},
	))

	w.WriteHeader(http.StatusOK)

	// A write that waits for a slow client must not outlast the session.
	stop := context.AfterFunc(opened.ctx, func() { _ = control.SetWriteDeadline(time.Now()) })

	defer stop()

	target := deadlineWriter{ResponseWriter: w, control: control, ctx: opened.ctx}

	if _, err := io.CopyN(target, opened, reply.Entry.Size); err != nil {
		// The status is sent, so cutting the connection is the only way to show that content is missing.
		panic(http.ErrAbortHandler)
	}
}

// deadlineWriter gives every write to a client its own time.
type deadlineWriter struct {
	http.ResponseWriter

	control *http.ResponseController

	ctx context.Context
}

func (writer deadlineWriter) Write(content []byte) (int, error) {
	_ = writer.control.SetWriteDeadline(time.Now().Add(stallTimeout))

	if err := writer.ctx.Err(); err != nil {
		return 0, err
	}

	return writer.ResponseWriter.Write(content)
}

// deadlineReader gives every read from a client its own time.
type deadlineReader struct {
	source io.Reader

	control *http.ResponseController

	ctx context.Context

	// failure keeps an error of the client apart from one of the agent.
	failure error
}

func (reader *deadlineReader) Read(target []byte) (int, error) {
	_ = reader.control.SetReadDeadline(time.Now().Add(stallTimeout))

	if err := reader.ctx.Err(); err != nil {
		return 0, err
	}

	count, err := reader.source.Read(target)

	if err != nil && !errors.Is(err, io.EOF) {
		reader.failure = err
	}

	return count, err
}

// SearchFiles searches files and folders below one folder. The search text is never recorded in the audit log.
func (handler *Handler) SearchFiles(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	instance generated.InstancePath,
	params generated.SearchFilesParams,
) {
	admitted, err := handler.admit(r.Context(), workspace, instance, access.FileRead)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	root := optional(params.Path, "")
	filter := protocol.FileFilter{
		Name: optional(params.Name, ""), Content: optional(params.Content, ""),
		MinSize: params.MinSize, MaxSize: params.MaxSize, ModifiedAfter: params.ModifiedAfter,
		ModifiedBefore: params.ModifiedBefore, Managed: params.Managed, Rendered: params.Rendered,
		Drifted: params.Drifted,
	}

	if params.Kind != nil {
		filter.Kind = string(*params.Kind)
	}

	if filter.Name == "" && filter.Content == "" && filter.Kind == "" && filter.MinSize == nil &&
		filter.MaxSize == nil && filter.ModifiedAfter == nil && filter.ModifiedBefore == nil &&
		filter.Managed == nil && filter.Rendered == nil && filter.Drifted == nil {
		httpapi.Fail(w, r, fault.Invalid("A search needs at least one filter."))

		return
	}

	if err := handler.prepareSearch(r.Context(), admitted.agent, &filter, params); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	request := protocol.FileRequest{
		Action: protocol.FileSearch, Volume: optional(params.Volume, ""), Path: root, Filter: &filter,
	}

	reply, opened, err := handler.inspect(r, workspace, instance, request)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	defer opened.Close()

	kept := reply.Matches[:0]

	for _, match := range reply.Matches {
		visible, _ := opened.admitted.visible(request.Volume, path.Join(root, match.Path))

		// Only an agent that knows an older rule returns such an entry. Counting it would tell that it matched.
		if !visible {
			continue
		}

		kept = append(kept, match)
	}

	reply.Matches = kept

	names := make([]string, 0, 8)

	if filter.Name != "" {
		names = append(names, "name")
	}

	if filter.Content != "" {
		names = append(names, "content")
	}

	if filter.Kind != "" {
		names = append(names, "kind")
	}

	if filter.MinSize != nil || filter.MaxSize != nil {
		names = append(names, "size")
	}

	if filter.ModifiedAfter != nil || filter.ModifiedBefore != nil {
		names = append(names, "modified")
	}

	if filter.Managed != nil {
		names = append(names, "managed")
	}

	if filter.Rendered != nil {
		names = append(names, "rendered")
	}

	if filter.Drifted != nil {
		names = append(names, "drifted")
	}

	result := describeSearch(filter, reply)

	details := map[string]any{
		"path": root, "content": filter.Content != "", "filters": names, "limit": result.Limits.Results,
		"matches": len(reply.Matches), "truncated": reply.Truncated, "limits": result.Limits,
		"limitedBy": result.LimitedBy, "nameRegex": filter.NameRegex, "contentRegex": filter.ContentRegex,
		"caseSensitive": filter.CaseSensitive,
	}

	if request.Volume != "" {
		details["volume"] = request.Volume
	}

	if err := handler.record(r.Context(), opened.admitted, audit.Record{
		Action: "file.searched", Kind: "file", Details: details,
	}); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	matches := make([]generated.FileMatch, len(reply.Matches))

	for index, match := range reply.Matches {
		described := describeEntry(match.Entry)

		if _, protected := opened.admitted.visible(request.Volume, path.Join(root, match.Path)); protected {
			value := true
			described.Protected = &value
		}

		matches[index] = generated.FileMatch{Path: match.Path, Entry: described}

		if len(match.Lines) > 0 {
			lines := make([]generated.FileLine, len(match.Lines))

			for at, line := range match.Lines {
				lines[at] = generated.FileLine{Number: line.Number, Text: line.Text}
			}

			matches[index].Lines = &lines
		}

		if match.More {
			matches[index].MoreLines = &match.More
		}
	}

	result.Path, result.Matches = root, matches

	httpapi.Respond(w, r, http.StatusOK, result)
}

func describeEntry(entry protocol.FileEntry) generated.FileEntry {
	described := generated.FileEntry{
		Name: entry.Name, Kind: generated.FileKind(entry.Kind), Size: entry.Size, ModifiedAt: entry.ModifiedAt,
		Executable: entry.Executable, Mode: entry.Mode, Managed: entry.Managed, Drifted: entry.Drifted,
		Rendered: entry.Rendered,
	}

	if !described.Kind.Valid() {
		described.Kind = generated.EntryOther
	}

	return described
}
