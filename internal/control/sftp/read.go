package sftp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"
	pkgsftp "github.com/pkg/sftp"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// downloadWriter adapts a streaming Runtime download to an io.Reader through a pipe. The first successful status
// releases the reader at once; any refusal is captured as a JSON error before the reader is released.
type downloadWriter struct {
	pw *io.PipeWriter

	header http.Header

	status int

	body bytes.Buffer

	started bool

	ready chan struct{}

	done chan struct{}

	once sync.Once
}

func (writer *downloadWriter) Header() http.Header {
	return writer.header
}

func (writer *downloadWriter) WriteHeader(status int) {
	if writer.status != 0 {
		return
	}

	writer.status = status

	if status >= 200 && status < 300 {
		writer.started = true
		writer.signalReady()
	}
}

func (writer *downloadWriter) Write(content []byte) (int, error) {
	if writer.status == 0 {
		writer.WriteHeader(http.StatusOK)
	}

	if writer.started {
		return writer.pw.Write(content)
	}

	return writer.body.Write(content)
}

func (writer *downloadWriter) signalReady() {
	writer.once.Do(func() { close(writer.ready) })
}

func (writer *downloadWriter) finish() {
	_ = writer.pw.Close()
	writer.signalReady()
}

func (writer *downloadWriter) failure() error {
	status := writer.status
	if status == 0 {
		status = http.StatusOK
	}

	if status >= 200 && status < 300 {
		return nil
	}

	var body generated.ErrorBody

	if err := json.Unmarshal(writer.body.Bytes(), &body); err == nil && body.Error.Code != "" {
		return mapFailure(status, body.Error.Code)
	}

	return mapFailure(status, "request_failed")
}

type readHandle struct {
	handler *sftpHandlers

	loc location

	workspace uuid.UUID

	ctx context.Context

	cancel context.CancelFunc

	release func()

	mu sync.Mutex

	stream *downloadWriter

	reader *io.PipeReader

	pos int64

	closed bool
}

func (handler *sftpHandlers) Fileread(request *pkgsftp.Request) (io.ReaderAt, error) {
	loc, err := parsePath(request.Filepath)

	if err != nil {
		return nil, err
	}

	if !loc.real() || loc.rel == "" {
		return nil, errNoSuchFile
	}

	ctx, cancel := handler.conn.operationContext(request.Context(), 6*time.Hour)

	if err := handler.conn.verify(ctx); err != nil {
		cancel()

		return nil, translateFault(err)
	}

	workspace, err := handler.authorize(ctx, loc, access.FileRead)

	if err != nil {
		cancel()

		return nil, err
	}

	release, ok := handler.conn.acquireHandle()
	if !ok {
		cancel()

		return nil, refusal(0, "too_many_open_files", "")
	}

	handle := &readHandle{
		handler: handler, loc: loc, workspace: workspace, ctx: ctx, cancel: cancel, release: release,
	}

	if err := handle.start(); err != nil {
		handle.cancel()
		release()

		return nil, err
	}

	return handle, nil
}

func (handle *readHandle) start() error {
	reader, writer := io.Pipe()
	stream := &downloadWriter{
		pw: writer, header: http.Header{}, ready: make(chan struct{}), done: make(chan struct{}),
	}

	params := generated.DownloadFileParams{
		Path: handle.loc.rel, Volume: optional(handle.loc.volume),
	}

	request, err := http.NewRequestWithContext(handle.ctx, http.MethodGet, "http://sftp.internal/", nil)

	if err != nil {
		_ = reader.Close()
		_ = writer.Close()

		return refusal(0, "request_failed", "")
	}

	go func() {
		defer close(stream.done)

		defer func() {
			if recovered := recover(); recovered != nil && !isAbort(recovered) {
				_ = writer.CloseWithError(errors.New("download failed"))
			}

			stream.finish()
		}()

		handle.handler.server().sessions.DownloadFile(
			stream, request, handle.workspace, handle.loc.instance, params,
		)
	}()

	select {
	case <-stream.ready:
	case <-handle.ctx.Done():
		handle.cancel()
		_ = reader.CloseWithError(handle.ctx.Err())
		<-stream.done

		return mapFailure(0, "session_lost")
	}

	if !stream.started {
		<-stream.done

		_ = reader.Close()

		if err := stream.failure(); err != nil {
			return err
		}

		return refusal(0, "request_failed", "")
	}

	handle.mu.Lock()
	handle.stream = stream
	handle.reader = reader
	handle.mu.Unlock()

	return nil
}

func (handle *readHandle) ReadAt(target []byte, offset int64) (int, error) {
	handle.mu.Lock()
	defer handle.mu.Unlock()

	if handle.closed {
		return 0, refusal(0, "file_closed", "")
	}

	if offset < 0 {
		return 0, refusal(0, "invalid_offset", "")
	}

	if handle.stream == nil || offset < handle.pos {
		if err := handle.restartLocked(); err != nil {
			return 0, err
		}
	}

	if offset > handle.pos {
		wanted := offset - handle.pos

		skipped, err := io.CopyN(io.Discard, handle.reader, wanted)
		handle.pos += skipped

		if err != nil {
			if errors.Is(err, io.EOF) {
				return 0, io.EOF
			}

			return 0, refusal(0, "read_failed", "")
		}
	}

	read, err := handle.reader.Read(target)
	handle.pos += int64(read)

	if err != nil {
		if errors.Is(err, io.EOF) {
			return read, io.EOF
		}

		return read, refusal(0, "read_failed", "")
	}

	return read, nil
}

func (handle *readHandle) restartLocked() error {
	handle.closeStreamLocked()

	reader, writer := io.Pipe()
	stream := &downloadWriter{
		pw: writer, header: http.Header{}, ready: make(chan struct{}), done: make(chan struct{}),
	}

	params := generated.DownloadFileParams{
		Path: handle.loc.rel, Volume: optional(handle.loc.volume),
	}

	request, err := http.NewRequestWithContext(handle.ctx, http.MethodGet, "http://sftp.internal/", nil)

	if err != nil {
		_ = reader.Close()
		_ = writer.Close()

		return refusal(0, "request_failed", "")
	}

	go func() {
		defer close(stream.done)

		defer func() {
			if recovered := recover(); recovered != nil && !isAbort(recovered) {
				_ = writer.CloseWithError(errors.New("download failed"))
			}

			stream.finish()
		}()

		handle.handler.server().sessions.DownloadFile(
			stream, request, handle.workspace, handle.loc.instance, params,
		)
	}()

	<-stream.ready

	if !stream.started {
		<-stream.done

		_ = reader.Close()

		if err := stream.failure(); err != nil {
			return err
		}

		return refusal(0, "request_failed", "")
	}

	handle.stream = stream
	handle.reader = reader
	handle.pos = 0

	return nil
}

func (handle *readHandle) closeStreamLocked() {
	if handle.reader != nil {
		_ = handle.reader.CloseWithError(io.ErrClosedPipe)
	}

	handle.reader = nil
	handle.stream = nil
	handle.pos = 0
}

// Close ends the download session and frees the connection's open-file slot.
func (handle *readHandle) Close() error {
	handle.mu.Lock()

	if handle.closed {
		handle.mu.Unlock()

		return nil
	}

	handle.closed = true
	stream := handle.stream
	reader := handle.reader
	handle.closeStreamLocked()
	handle.mu.Unlock()

	handle.cancel()

	if reader != nil {
		_ = reader.CloseWithError(io.ErrClosedPipe)
	}

	if stream != nil {
		select {
		case <-stream.done:
		case <-time.After(5 * time.Second):
		}
	}

	if handle.release != nil {
		handle.release()
		handle.release = nil
	}

	return nil
}
