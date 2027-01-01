package files

import (
	"context"
	"errors"
	"io"
	"math"
	"net"
	"net/url"
	"os"
	"path"
	"strings"

	"github.com/vontask/runtime/internal/outbound"
)

// Fetch downloads a public HTTP or HTTPS address into a staged file beside its destination. The caller commits it.
// The destination may name a file, an existing folder, or a folder written with a trailing slash; a folder takes its
// name from the last segment of the address path. Nothing is extracted from an archive that is fetched.
func (tree *Tree) Fetch(
	ctx context.Context,
	source string,
	destination string,
	digest string,
	limit int64,
) (*Staged, error) {
	address, err := tree.fetcher.Check(source)

	if err != nil {
		return nil, translateFetch(err)
	}

	target, err := tree.fetchTarget(destination, address)

	if err != nil {
		return nil, err
	}

	if err := tree.admit(target); err != nil {
		return nil, err
	}

	if limit <= 0 {
		limit = math.MaxInt64
	}

	response, _, err := tree.fetcher.Get(ctx, source)

	if err != nil {
		return nil, translateFetch(err)
	}

	defer response.Body.Close()

	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, refuse(outbound.CodeFailed, "The source answered with status %d.", response.StatusCode)
	}

	if response.ContentLength > limit {
		return nil, refuse(CodeSize, "The content is larger than %d bytes.", limit)
	}

	if response.ContentLength >= 0 {
		tree.options.Meter.expect(Total{Items: 1, Bytes: response.ContentLength})
	}

	staged, err := tree.Stage(ctx, target, fetchBody{source: response.Body, ctx: ctx}, limit, digest)

	if err != nil {
		return nil, err
	}

	tree.options.Meter.addItem()

	return staged, nil
}

func translateFetch(err error) error {
	var failure *outbound.Error

	if errors.As(err, &failure) {
		return &Refusal{Code: failure.Code, Message: failure.Message}
	}

	return err
}

// fetchTarget resolves a file path, an existing folder, or a folder path with a trailing slash to a file path.
func (tree *Tree) fetchTarget(destination string, address *url.URL) (string, error) {
	if strings.HasPrefix(destination, "/") {
		return "", refuse(CodePath, "The path is not valid.")
	}

	folder := destination == "" || strings.HasSuffix(destination, "/")

	if !folder {
		if err := checkNew(destination); err != nil {
			return "", err
		}

		parent, err := tree.enter(path.Dir(destination), false)

		if err != nil {
			return "", err
		}

		info, err := parent.root.Lstat(path.Base(destination))
		parent.close()

		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", translate(err)
		}

		folder = err == nil && info.IsDir()
	}

	if !folder {
		return destination, nil
	}

	prefix := strings.TrimSuffix(destination, "/")

	if prefix != "" {
		if err := checkOld(prefix); err != nil {
			return "", err
		}

		opened, err := tree.enter(prefix, false)
		if err != nil {
			return "", err
		}

		opened.close()
	}

	name, err := fetchName(address)

	if err != nil {
		return "", err
	}

	target := name

	if prefix != "" {
		target = path.Join(prefix, name)
	}

	if err := checkNew(target); err != nil {
		return "", err
	}

	return target, nil
}

// fetchName returns the last segment of the address path, decoded and usable as one file name.
func fetchName(address *url.URL) (string, error) {
	escaped := address.EscapedPath()
	segment := escaped[strings.LastIndex(escaped, "/")+1:]
	decoded, err := url.PathUnescape(segment)

	if err != nil || decoded == "" || decoded == "." || decoded == ".." || strings.ContainsAny(decoded, `/\`) {
		return "", refuse(CodePath, "The address does not name a file that can be saved here.")
	}

	if err := checkNew(decoded); err != nil {
		return "", refuse(CodePath, "The address does not name a file that can be saved here.")
	}

	return decoded, nil
}

// fetchBody turns a read timeout of the source into a refusal that a person can understand.
type fetchBody struct {
	ctx context.Context

	source io.Reader
}

func (body fetchBody) Read(target []byte) (int, error) {
	count, err := body.source.Read(target)

	if err == nil || errors.Is(err, io.EOF) || errors.Is(err, context.Canceled) {
		return count, err
	}

	if body.ctx.Err() != nil {
		return count, body.ctx.Err()
	}

	var network net.Error

	if errors.Is(err, os.ErrDeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) ||
		(errors.As(err, &network) && network.Timeout()) {
		return count, refuse(outbound.CodeTimeout, "The source stopped sending within its time limit.")
	}

	return count, err
}
