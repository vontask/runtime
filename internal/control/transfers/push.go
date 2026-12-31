package transfers

import (
	"context"
	"errors"
	"io"
	"net/http"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/protocol"
)

// Parts returns the runs of content that a target holds at present, as reported by the receiver.
func (handler *Handler) Parts(
	ctx context.Context,
	workspace uuid.UUID,
	id uuid.UUID,
) ([]protocol.TransferSpan, error) {
	found, err := find(ctx, handler.pool, workspace, id, false)

	if err != nil {
		return nil, err
	}

	return handler.holdings(ctx, found)
}

// Push sends one part from the server as the client end of a transfer to an agent. The caller holds the author in the
// context if the transfer requires one. It returns the transfer after the part has been taken.
func (handler *Handler) Push(
	ctx context.Context,
	workspace uuid.UUID,
	id uuid.UUID,
	offset int64,
	digest string,
	size int64,
	content io.Reader,
) (*Transfer, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPut, "/", content)

	if err != nil {
		return nil, err
	}

	request.ContentLength = size

	writer := discard{}
	found, err := handler.Write(writer, request, workspace, id, Part{Offset: offset, Digest: digest, Strict: true})

	if err != nil {
		var known *fault.Error

		if errors.As(err, &known) && known.Code == codeUnwanted {
			return find(ctx, handler.pool, workspace, id, false)
		}

		return nil, err
	}

	return found, nil
}

type discard struct{}

func (discard) Header() http.Header { return http.Header{} }

func (discard) Write(content []byte) (int, error) { return len(content), nil }

func (discard) WriteHeader(int) {}
