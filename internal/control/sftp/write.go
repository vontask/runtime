package sftp

import (
	"context"
	"io"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/google/uuid"
	pkgsftp "github.com/pkg/sftp"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

const (
	flagRead = 0x1

	flagWrite = 0x2

	flagAppend = 0x4

	flagExcl = 0x20
)

// writeHandle stages uploaded content in a private temporary file and places it in a single atomic upload when the
// client closes the handle. A lost connection or an aborted transfer discards the temporary file without touching the
// instance.
type writeHandle struct {
	handler *sftpHandlers

	loc location

	workspace uuid.UUID

	ctx context.Context

	cancel context.CancelFunc

	release func()

	excl bool

	limit int64

	file *os.File

	mu sync.Mutex

	end int64

	closed bool

	aborted bool
}

func (handler *sftpHandlers) Filewrite(request *pkgsftp.Request) (io.WriterAt, error) {
	if request.Flags&flagWrite == 0 || request.Flags&flagRead != 0 {
		return nil, described(pkgsftp.ErrSSHFxOpUnsupported, "read_write_handles_are_not_supported")
	}

	if request.Flags&flagAppend != 0 {
		return nil, described(pkgsftp.ErrSSHFxOpUnsupported, "append_mode_is_not_supported")
	}

	loc, err := parsePath(request.Filepath)

	if err != nil {
		return nil, err
	}

	if !loc.real() || loc.rel == "" {
		return nil, refuseVirtualWrite()
	}

	ctx, cancel := handler.conn.operationContext(request.Context(), 6*time.Hour)

	if err := handler.conn.verify(ctx); err != nil {
		cancel()

		return nil, translateFault(err)
	}

	workspace, err := handler.authorize(ctx, loc, access.FileWrite)

	if err != nil {
		cancel()

		return nil, err
	}

	release, ok := handler.conn.acquireHandle()
	if !ok {
		cancel()

		return nil, refusal(0, "too_many_open_files", "")
	}

	file, err := os.CreateTemp("", "runtime-sftp-*")

	if err != nil {
		cancel()
		release()

		return nil, refusal(0, "temporary_file_failed", "")
	}

	return &writeHandle{
		handler: handler, loc: loc, workspace: workspace, ctx: ctx, cancel: cancel, release: release,
		excl: request.Flags&flagExcl != 0, limit: handler.server().limit, file: file,
	}, nil
}

func (handle *writeHandle) WriteAt(content []byte, offset int64) (int, error) {
	handle.mu.Lock()
	defer handle.mu.Unlock()

	if handle.closed || handle.aborted {
		return 0, refusal(0, "file_closed", "")
	}

	if offset < 0 {
		return 0, refusal(0, "invalid_offset", "")
	}

	end := offset + int64(len(content))

	if handle.limit > 0 && end > handle.limit {
		return 0, described(pkgsftp.ErrSSHFxFailure, "file_too_large")
	}

	written, err := handle.file.WriteAt(content, offset)

	if err != nil {
		return written, described(pkgsftp.ErrSSHFxFailure, "write_failed")
	}

	if end > handle.end {
		handle.end = end
	}

	return written, nil
}

// TransferError is called when the connection or channel fails while the handle is open.
func (handle *writeHandle) TransferError(error) {
	handle.mu.Lock()

	handle.aborted = true

	handle.mu.Unlock()
}

// Close places the upload or discards it if the transfer was aborted.
func (handle *writeHandle) Close() error {
	handle.mu.Lock()

	if handle.closed {
		handle.mu.Unlock()

		return nil
	}

	handle.closed = true
	aborted := handle.aborted
	handle.mu.Unlock()

	defer func() {
		handle.cancel()

		if handle.release != nil {
			handle.release()
			handle.release = nil
		}
	}()

	if aborted {
		handle.discard()

		return nil
	}

	handle.mu.Lock()
	_ = handle.file.Truncate(handle.end)
	_, err := handle.file.Seek(0, io.SeekStart)
	handle.mu.Unlock()

	if err != nil {
		handle.discard()

		return described(pkgsftp.ErrSSHFxFailure, "upload_failed")
	}

	replace := !handle.excl
	params := generated.UploadFileParams{
		Path: handle.loc.rel, Volume: optional(handle.loc.volume), Replace: &replace,
	}

	request, err := http.NewRequestWithContext(handle.ctx, http.MethodPost, "http://sftp.internal/", handle.file)

	if err != nil {
		handle.discard()

		return described(pkgsftp.ErrSSHFxFailure, "upload_failed")
	}

	request.Header.Set("Content-Type", "application/octet-stream")

	capture := newCapture()
	abortedByHandler := false

	func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				if !isAbort(recovered) {
					panic(recovered)
				}

				abortedByHandler = true
			}
		}()

		handle.handler.server().sessions.UploadFile(
			capture, request, handle.workspace, handle.loc.instance, params,
		)
	}()

	handle.discard()

	if abortedByHandler {
		return described(pkgsftp.ErrSSHFxFailure, "upload_failed")
	}

	return capture.result()
}

func (handle *writeHandle) discard() {
	if handle.file != nil {
		name := handle.file.Name()

		_ = handle.file.Close()
		_ = os.Remove(name)

		handle.file = nil
	}
}
