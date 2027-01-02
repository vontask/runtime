package asset

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go/middleware"
)

// streamBuffer bounds what one part holds in memory.
const streamBuffer = 256 << 10

// keyPattern is the shape of the keys below the segment of a purpose, and of those that backups of the control plane have
// below the ID of their installation. Other uploads in a shared bucket are left alone.
var keyPattern = regexp.MustCompile(`^(?:[0-9a-f-]{36}/[0-9a-f]{2}/[0-9a-f]{64}/[0-9a-f-]{36}` +
	`|backups/[0-9a-f-]{36}\.(?:database|contents)\.age|assets/[0-9a-f]{2}/[0-9a-f]{64}\.[0-9a-f-]{36})$`)

// Stream makes one part durable while it is read. Writing the same part again replaces it.
func (store *Local) Stream(_ context.Context, part Part, size int64, _ string, source io.Reader) (string, error) {
	staged := store.staged(part.Key)
	file, err := os.OpenFile(staged, os.O_CREATE|os.O_WRONLY, 0o600)

	if err != nil {
		return "", fmt.Errorf("open staged asset: %w", err)
	}

	// Hiding the other methods makes the copy use the buffer.
	target := struct{ io.Writer }{io.NewOffsetWriter(file, part.Offset)}
	count, err := io.CopyBuffer(target, struct{ io.Reader }{source}, make([]byte, streamBuffer))

	if err == nil && count != size {
		err = io.ErrUnexpectedEOF
	}

	if err == nil {
		err = file.Sync()
	}

	if err := errors.Join(err, file.Close()); err != nil {
		return "", fmt.Errorf("write staged asset: %w", err)
	}

	if part.Offset == 0 {
		return "", flush(filepath.Dir(staged))
	}

	return "", nil
}

// Sign refuses, because only the server can write to a directory.
func (store *Local) Sign(context.Context, Part, int64, string) (Address, error) {
	return Address{}, ErrIndirect
}

func (store *Local) Survey(context.Context, string, string) ([]Stored, error) {
	return nil, ErrIndirect
}

// Sweep removes staged files older than a time that the callback disowns, and returns how many there were. Their names
// do not contain the prefix, so it is ignored.
func (store *Local) Sweep(
	ctx context.Context,
	_ string,
	before time.Time,
	owned func(ctx context.Context, name string) (bool, error),
) (int, error) {
	directory := filepath.Join(store.directory, stagingPath)
	entries, err := os.ReadDir(directory)

	if err != nil {
		return 0, fmt.Errorf("list staged assets: %w", err)
	}

	count := 0

	for _, entry := range entries {
		info, err := entry.Info()

		if err != nil || !info.Mode().IsRegular() || info.ModTime().After(before) {
			continue
		}

		known, err := owned(ctx, entry.Name())

		if err != nil {
			return count, err
		}

		if known {
			continue
		}

		if err := os.Remove(filepath.Join(directory, entry.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return count, fmt.Errorf("remove staged asset: %w", err)
		}

		count++
	}

	return count, nil
}

// Stream signs the digest of the part when there is one, so the store refuses other content.
func (store *Remote) Stream(
	ctx context.Context,
	part Part,
	size int64,
	digest string,
	source io.Reader,
) (string, error) {
	const unsigned = "UNSIGNED-PAYLOAD"

	if digest == "" {
		digest = unsigned
	}

	// The body can be read only once, so neither the signature nor another attempt may read it in advance.
	declare := func(options *s3.Options) {
		options.RetryMaxAttempts = 1
		options.APIOptions = append(options.APIOptions, func(stack *middleware.Stack) error {
			return stack.Initialize.Add(middleware.InitializeMiddlewareFunc("RuntimePayloadHash", func(
				ctx context.Context,
				input middleware.InitializeInput,
				next middleware.InitializeHandler,
			) (middleware.InitializeOutput, middleware.Metadata, error) {
				return next.HandleInitialize(v4.SetPayloadHash(ctx, digest), input)
			}), middleware.Before)
		})
	}

	written, err := store.current.Load().client.UploadPart(ctx, &s3.UploadPartInput{
		Bucket:        &store.bucket,
		Key:           store.locate(part.Key),
		UploadId:      &part.Session,
		PartNumber:    aws.Int32(int32(part.Number)),
		ContentLength: &size,
		Body:          struct{ io.Reader }{source},
	}, declare)

	if hasCode(err, "NoSuchUpload") {
		return "", ErrSession
	}

	if err != nil {
		return "", fmt.Errorf("upload part: %w", err)
	}

	return aws.ToString(written.ETag), nil
}

// Sign uses the endpoint that clients reach, which can differ from the server's own.
func (store *Remote) Sign(ctx context.Context, part Part, size int64, digest string) (Address, error) {
	signed, err := signPart(
		ctx, store.current.Load().signer, store.bucket, *store.locate(part.Key), part, size, digest,
	)

	if err != nil {
		return Address{}, err
	}

	// Browsers refuse to set the other signed headers, and send them by themselves.
	return Address{URL: signed.URL, Headers: map[string]string{"Content-MD5": digest}}, nil
}

func (store *Remote) Survey(ctx context.Context, key string, session string) ([]Stored, error) {
	var found []Stored

	pages := s3.NewListPartsPaginator(store.current.Load().client, &s3.ListPartsInput{
		Bucket: &store.bucket, Key: store.locate(key), UploadId: &session,
	})

	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)

		if hasCode(err, "NoSuchUpload") {
			return nil, ErrSession
		}

		if err != nil {
			return nil, fmt.Errorf("list parts: %w", err)
		}

		for _, part := range page.Parts {
			found = append(found, Stored{
				Number: int(aws.ToInt32(part.PartNumber)), Size: aws.ToInt64(part.Size), Tag: aws.ToString(part.ETag),
			})
		}
	}

	slices.SortFunc(found, func(first Stored, second Stored) int {
		return first.Number - second.Number
	})

	return found, nil
}

// Sweep aborts multipart uploads begun before a time that the callback disowns, and returns how many there were.
func (store *Remote) Sweep(
	ctx context.Context,
	prefix string,
	before time.Time,
	owned func(ctx context.Context, name string) (bool, error),
) (int, error) {
	below := path.Join(store.prefix, prefix)
	input := &s3.ListMultipartUploadsInput{Bucket: &store.bucket}

	if below != "" {
		input.Prefix = aws.String(below + "/")
	}

	count := 0
	pages := s3.NewListMultipartUploadsPaginator(store.current.Load().client, input)

	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)

		if err != nil {
			return count, fmt.Errorf("list multipart uploads: %w", err)
		}

		for _, upload := range page.Uploads {
			key := strings.TrimPrefix(strings.TrimPrefix(aws.ToString(upload.Key), below), "/")

			if !keyPattern.MatchString(key) || upload.Initiated == nil || upload.Initiated.After(before) {
				continue
			}

			known, err := owned(ctx, path.Base(key))

			if err != nil {
				return count, err
			}

			if known {
				continue
			}

			_, err = store.current.Load().client.AbortMultipartUpload(ctx, &s3.AbortMultipartUploadInput{
				Bucket: &store.bucket, Key: upload.Key, UploadId: upload.UploadId,
			})

			if err != nil && !hasCode(err, "NoSuchUpload") {
				return count, fmt.Errorf("abort multipart upload: %w", err)
			}

			count++
		}
	}

	return count, nil
}
