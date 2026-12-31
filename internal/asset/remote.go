package asset

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"path"
	"strconv"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
)

// addressLifetime covers starting a download. A transfer that has started may outlive its address.
const addressLifetime = 15 * time.Minute

// Access configures S3-compatible storage. Never log it.
type Access struct {
	Bucket string

	// Endpoint is empty for AWS.
	Endpoint string

	// Public is the endpoint that agents and browsers use when they reach storage by another address.
	Public string

	Region string

	// Prefix separates this installation from others that share the bucket.
	Prefix string

	Identifier string

	Secret string

	// Path selects path-style addressing, which most self-hosted servers need.
	Path bool
}

// Remote keeps objects in S3-compatible storage. Agents download from it directly.
type Remote struct {
	client *s3.Client

	signer *s3.PresignClient

	bucket string

	prefix string
}

// NewRemote sends nothing. A wrong setting is reported by the first operation that needs it.
func NewRemote(access Access) *Remote {
	connect := func(endpoint string) *s3.Client {
		options := s3.Options{
			Region:       access.Region,
			Credentials:  credentials.NewStaticCredentialsProvider(access.Identifier, access.Secret, ""),
			UsePathStyle: access.Path,

			// Several compatible servers reject the optional checksums. The control plane verifies a digest itself.
			RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
			ResponseChecksumValidation: aws.ResponseChecksumValidationWhenRequired,
		}

		if endpoint != "" {
			options.BaseEndpoint = &endpoint
		}

		return s3.New(options)
	}

	public := access.Public

	if public == "" {
		public = access.Endpoint
	}

	return &Remote{
		client: connect(access.Endpoint),
		signer: s3.NewPresignClient(connect(public)),
		bucket: access.Bucket,
		prefix: access.Prefix,
	}
}

func (store *Remote) Begin(ctx context.Context, key string) (string, error) {
	started, err := store.client.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{
		Bucket: &store.bucket, Key: store.locate(key), ContentType: aws.String("application/octet-stream"),
	})

	if err != nil {
		return "", fmt.Errorf("start multipart upload: %w", err)
	}

	return aws.ToString(started.UploadId), nil
}

func (store *Remote) Write(ctx context.Context, part Part, content []byte) (string, error) {
	written, err := store.client.UploadPart(ctx, &s3.UploadPartInput{
		Bucket:        &store.bucket,
		Key:           store.locate(part.Key),
		UploadId:      &part.Session,
		PartNumber:    aws.Int32(int32(part.Number)),
		ContentLength: aws.Int64(int64(len(content))),
		Body:          bytes.NewReader(content),
	})

	if err != nil {
		return "", fmt.Errorf("upload part: %w", err)
	}

	return aws.ToString(written.ETag), nil
}

func (store *Remote) Finish(ctx context.Context, whole Whole) error {
	parts := make([]types.CompletedPart, len(whole.Tags))

	for index := range whole.Tags {
		parts[index] = types.CompletedPart{ETag: &whole.Tags[index], PartNumber: aws.Int32(int32(index + 1))}
	}

	key := store.locate(whole.Key)

	_, failure := store.client.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{
		Bucket: &store.bucket, Key: key, UploadId: &whole.Session,
		MultipartUpload: &types.CompletedMultipartUpload{Parts: parts},
	})

	// A lost response leaves a finished object behind, so the object decides rather than the error.
	found, err := store.client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: &store.bucket, Key: key})

	if err != nil {
		return fmt.Errorf("finish multipart upload: %w", errors.Join(failure, err))
	}

	if size := aws.ToInt64(found.ContentLength); size != whole.Size {
		return fmt.Errorf("finished asset has %d bytes, expected %d", size, whole.Size)
	}

	return nil
}

func (store *Remote) Open(ctx context.Context, key string, offset int64) (io.ReadCloser, error) {
	input := &s3.GetObjectInput{Bucket: &store.bucket, Key: store.locate(key)}

	if offset > 0 {
		input.Range = aws.String("bytes=" + strconv.FormatInt(offset, 10) + "-")
	}

	object, err := store.client.GetObject(ctx, input)

	if hasCode(err, "NoSuchKey", "NotFound") {
		return nil, ErrMissing
	}

	if err != nil {
		return nil, fmt.Errorf("open asset: %w", err)
	}

	return object.Body, nil
}

func (store *Remote) Locate(ctx context.Context, key string, name string) (string, error) {
	input := &s3.GetObjectInput{Bucket: &store.bucket, Key: store.locate(key)}

	if name != "" {
		input.ResponseContentDisposition = aws.String(Disposition(name))
	}

	signed, err := store.signer.PresignGetObject(ctx, input, s3.WithPresignExpires(addressLifetime))

	if err != nil {
		return "", fmt.Errorf("sign asset address: %w", err)
	}

	return signed.URL, nil
}

func (store *Remote) Discard(ctx context.Context, key string) error {
	located := store.locate(key)

	// An upload whose session was never recorded can only be found by its key.
	pages := s3.NewListMultipartUploadsPaginator(store.client, &s3.ListMultipartUploadsInput{
		Bucket: &store.bucket, Prefix: located,
	})

	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)

		if err != nil {
			return fmt.Errorf("list multipart uploads: %w", err)
		}

		for _, upload := range page.Uploads {
			if aws.ToString(upload.Key) != *located {
				continue
			}

			_, err := store.client.AbortMultipartUpload(ctx, &s3.AbortMultipartUploadInput{
				Bucket: &store.bucket, Key: located, UploadId: upload.UploadId,
			})

			if err != nil && !hasCode(err, "NoSuchUpload") {
				return fmt.Errorf("abort multipart upload: %w", err)
			}
		}
	}

	_, err := store.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &store.bucket, Key: located})

	if err != nil && !hasCode(err, "NoSuchKey", "NotFound") {
		return fmt.Errorf("remove asset: %w", err)
	}

	return nil
}

func (store *Remote) locate(key string) *string {
	located := path.Join(store.prefix, key)

	return &located
}

// Disposition makes a browser save content instead of showing it.
func Disposition(name string) string {
	return mime.FormatMediaType("attachment", map[string]string{"filename": name})
}

func hasCode(err error, codes ...string) bool {
	var failure smithy.APIError

	if !errors.As(err, &failure) {
		return false
	}

	for _, code := range codes {
		if failure.ErrorCode() == code {
			return true
		}
	}

	return false
}
