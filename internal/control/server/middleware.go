package server

import (
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/metrics"
	"github.com/vontask/runtime/internal/control/transfers"
	"github.com/vontask/runtime/internal/extension"
	"github.com/vontask/runtime/internal/protocol"
)

const (
	bodyLimit = 4 << 20

	responseTimeout = time.Minute
)

// recorder notes the status for the request log. Unwrap keeps flushing and deadlines available to handlers.
type recorder struct {
	http.ResponseWriter

	status int
}

func (recorder *recorder) WriteHeader(status int) {
	if recorder.status == 0 {
		recorder.status = status
	}

	recorder.ResponseWriter.WriteHeader(status)
}

func (recorder *recorder) Write(content []byte) (int, error) {
	if recorder.status == 0 {
		recorder.status = http.StatusOK
	}

	return recorder.ResponseWriter.Write(content)
}

func (recorder *recorder) Unwrap() http.ResponseWriter {
	return recorder.ResponseWriter
}

// heaviest returns the size of the largest file that may arrive in one request. The free space of a machine is the only
// other limit.
func heaviest(limits transfers.Limits) int64 {
	if limits.Size == 0 {
		return math.MaxInt64 - 1
	}

	return limits.Size
}

// chooseLimit allows larger bodies only for parts of transfers and uploads to an instance, whose handlers read the body after
// they have authorised the caller.
func chooseLimit(r *http.Request, largest int64) int64 {
	path := strings.TrimPrefix(r.URL.Path, basePath+"/workspaces/")

	part := strings.HasSuffix(path, "/content") &&
		(strings.Contains(path, "/uploads/") || strings.Contains(path, "/transfers/"))

	relayed := strings.HasPrefix(r.URL.Path, protocol.PathTransfers+"/") ||
		strings.HasPrefix(r.URL.Path, transfers.PathReplica+"/")

	if r.Method == http.MethodPost &&
		(r.URL.Path == basePath+"/extensions/packages" || r.URL.Path == basePath+"/extensions/packages/inspect") {
		return extension.MaxArchiveBytes
	}

	if r.Method == http.MethodPut && (part || relayed) {
		return transfers.PartLimit
	}

	if r.Method == http.MethodPut && strings.Contains(path, "/instances/") && strings.HasSuffix(path, "/files/content") {
		// One more byte tells content that is too large from content that ends exactly there.
		return largest + 1
	}

	return bodyLimit
}

// observe assigns the request ID, limits the request, contains panics, and logs the outcome. It never logs paths with
// query strings, headers, or bodies.
func observe(logger *slog.Logger, requests *metrics.Requests, largest int64, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		id := uuid.NewString()

		r = r.WithContext(httpapi.Correlate(r.Context(), id))
		r.Body = http.MaxBytesReader(w, r.Body, chooseLimit(r, largest))

		header := w.Header()
		header.Set("X-Request-ID", id)
		header.Set("X-Content-Type-Options", "nosniff")
		header.Set("Referrer-Policy", "same-origin")
		header.Set("X-Frame-Options", "DENY")

		recorded := &recorder{ResponseWriter: w}

		// Streams and long polls extend this deadline themselves.
		_ = http.NewResponseController(w).SetWriteDeadline(started.Add(responseTimeout))

		defer func() {
			failure := recover()

			cause, _ := failure.(error)
			aborted := errors.Is(cause, http.ErrAbortHandler)

			if failure != nil && !aborted {
				logger.ErrorContext(
					r.Context(), "Request panicked.",
					"panic", fmt.Sprint(failure), "requestId", id, "stack", string(debug.Stack()),
				)

				if recorded.status == 0 {
					httpapi.Fail(recorded, r, errors.New("panic while handling request"))
				}
			}

			level := slog.LevelInfo

			if recorded.status >= http.StatusInternalServerError {
				level = slog.LevelWarn
			}

			// The router has set the pattern. The path itself could hold anything.
			requests.Record(r.Method, r.Pattern, recorded.status, time.Since(started))

			logger.Log(
				r.Context(), level, "Request completed.",
				"requestId", id, "method", r.Method, "path", r.URL.Path, "status", recorded.status,
				"durationMs", time.Since(started).Milliseconds(),
			)

			if aborted {
				panic(failure)
			}
		}()

		next.ServeHTTP(recorded, r)
	})
}
