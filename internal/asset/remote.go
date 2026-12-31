package asset

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
)

// AddressLifetime covers starting a download or the upload of a part. One that has started may outlive its address.
const AddressLifetime = 15 * time.Minute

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

	// File is where Secret was read from, so that Refresh can read it again. Empty keeps Secret for good.
	File string

	// Path selects path-style addressing, which most self-hosted servers need.
	Path bool

	// Client sends every request to the store. Nil uses the default of the SDK.
	Client *http.Client
}

// link holds the clients that belong to one secret.
type link struct {
	client *s3.Client

	signer *s3.PresignClient
}

// Remote keeps objects in S3-compatible storage. Agents download from it directly.
type Remote struct {
	current atomic.Pointer[link]

	bucket string

	prefix string

	// mutex protects access, whose secret Refresh replaces.
	mutex sync.Mutex

	access Access
}

// NewRemote sends nothing. A wrong setting is reported by the first operation that needs it.
func NewRemote(access Access) *Remote {
	store := &Remote{bucket: access.Bucket, prefix: access.Prefix, access: access}

	store.current.Store(connect(access))

	return store
}

func connect(access Access) *link {
	dial := func(endpoint string) *s3.Client {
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

		// A nil pointer in the interface would not count as absent.
		if access.Client != nil {
			options.HTTPClient = access.Client
		}

		return s3.New(options)
	}

	public := access.Public

	if public == "" {
		public = access.Endpoint
	}

	return &link{client: dial(access.Endpoint), signer: s3.NewPresignClient(dial(public))}
}

// Refresh reads the secret's file again and reports whether it changed. A failure keeps the previous secret.
func (store *Remote) Refresh() (bool, error) {
	store.mutex.Lock()

	defer store.mutex.Unlock()

	if store.access.File == "" {
		return false, nil
	}

	secret, err := ReadSecret(store.access.File)

	if err != nil || secret == store.access.Secret {
		return false, err
	}

	store.access.Secret = secret

	// The SDK caches signing keys by access key ID, so a client would go on signing with the previous secret.
	store.current.Store(connect(store.access))

	return true, nil
}

func (store *Remote) Begin(ctx context.Context, key string) (string, error) {
	started, err := store.current.Load().client.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{
		Bucket: &store.bucket, Key: store.locate(key), ContentType: aws.String("application/octet-stream"),
	})

	if err != nil {
		return "", fmt.Errorf("start multipart upload: %w", err)
	}

	return aws.ToString(started.UploadId), nil
}

func (store *Remote) Write(ctx context.Context, part Part, content []byte) (string, error) {
	written, err := store.current.Load().client.UploadPart(ctx, &s3.UploadPartInput{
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

	_, failure := store.current.Load().client.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{
		Bucket: &store.bucket, Key: key, UploadId: &whole.Session,
		MultipartUpload: &types.CompletedMultipartUpload{Parts: parts},
	})

	// A lost response leaves a finished object behind, so the object decides rather than the error.
	found, err := store.current.Load().client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: &store.bucket, Key: key})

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

	object, err := store.current.Load().client.GetObject(ctx, input)

	if hasCode(err, "NoSuchKey", "NotFound") {
		return nil, ErrMissing
	}

	if err != nil {
		return nil, fmt.Errorf("open asset: %w", err)
	}

	return object.Body, nil
}

// Measure returns the size of an object.
func (store *Remote) Measure(ctx context.Context, key string) (int64, error) {
	found, err := store.current.Load().client.HeadObject(ctx, &s3.HeadObjectInput{
		Bucket: &store.bucket, Key: store.locate(key),
	})

	if hasCode(err, "NoSuchKey", "NotFound") {
		return 0, ErrMissing
	}

	if err != nil {
		return 0, fmt.Errorf("measure asset: %w", err)
	}

	return aws.ToInt64(found.ContentLength), nil
}

// Save stores a small object in one request. Where the store supports conditions, an existing object stays as it is.
func (store *Remote) Save(ctx context.Context, key string, content []byte) error {
	put := func(condition *string) error {
		_, err := store.current.Load().client.PutObject(ctx, &s3.PutObjectInput{
			Bucket: &store.bucket, Key: store.locate(key), Body: bytes.NewReader(content), IfNoneMatch: condition,
		})

		return err
	}

	err := put(aws.String("*"))

	if hasCode(err, "PreconditionFailed", "ConditionalRequestConflict") {
		return nil
	}

	if hasCode(err, "NotImplemented", "InvalidArgument", "InvalidRequest") {
		err = put(nil)
	}

	if err != nil {
		return fmt.Errorf("save object: %w", err)
	}

	return nil
}

// ErrExists reports a key that already holds an object.
var ErrExists = errors.New("the object exists already")

// Lock asks the store to keep an object from being deleted or replaced until a time.
type Lock struct {
	// Mode is GOVERNANCE or COMPLIANCE.
	Mode string

	Until time.Time
}

// Create stores a new small object and returns ErrExists for a key that is taken. A store that does not support
// conditions replaces the object, so the caller must look first.
func (store *Remote) Create(ctx context.Context, key string, content []byte, lock *Lock) error {
	// A locked object needs a digest.
	sum := md5.Sum(content)

	put := func(condition *string) error {
		input := &s3.PutObjectInput{
			Bucket: &store.bucket, Key: store.locate(key), Body: bytes.NewReader(content), IfNoneMatch: condition,
			ContentMD5: aws.String(base64.StdEncoding.EncodeToString(sum[:])),
		}

		if lock != nil {
			input.ObjectLockMode = types.ObjectLockMode(lock.Mode)
			input.ObjectLockRetainUntilDate = &lock.Until
		}

		_, err := store.current.Load().client.PutObject(ctx, input)

		return err
	}

	err := put(aws.String("*"))

	if hasCode(err, "PreconditionFailed", "ConditionalRequestConflict") {
		return ErrExists
	}

	if hasCode(err, "NotImplemented") {
		err = put(nil)
	}

	if err != nil {
		return fmt.Errorf("create object: %w", err)
	}

	return nil
}

// Walk passes the keys of finished objects below a prefix in batches. An error from visit ends it.
func (store *Remote) Walk(ctx context.Context, prefix string, visit func([]string) error) error {
	below := *store.locate(prefix)

	if below != "" {
		below += "/"
	}

	base := store.prefix

	if base != "" {
		base += "/"
	}

	pages := s3.NewListObjectsV2Paginator(store.current.Load().client, &s3.ListObjectsV2Input{
		Bucket: &store.bucket, Prefix: &below,
	})

	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)

		if err != nil {
			return fmt.Errorf("list objects: %w", err)
		}

		keys := make([]string, len(page.Contents))

		for index, object := range page.Contents {
			keys[index] = strings.TrimPrefix(aws.ToString(object.Key), base)
		}

		if err := visit(keys); err != nil {
			return err
		}
	}

	return nil
}

func (store *Remote) Locate(ctx context.Context, key string, name string) (string, error) {
	input := &s3.GetObjectInput{Bucket: &store.bucket, Key: store.locate(key)}

	if name != "" {
		input.ResponseContentDisposition = aws.String(Disposition(name))
	}

	signed, err := store.current.Load().signer.PresignGetObject(ctx, input, s3.WithPresignExpires(AddressLifetime))

	if err != nil {
		return "", fmt.Errorf("sign asset address: %w", err)
	}

	return signed.URL, nil
}

// Origin is what a page must be allowed to connect to before it can upload.
func (store *Remote) Origin() string {
	signed, err := store.current.Load().signer.PresignGetObject(
		context.Background(), &s3.GetObjectInput{Bucket: &store.bucket, Key: store.locate("origin")},
	)

	if err != nil {
		return ""
	}

	address, err := url.Parse(signed.URL)

	if err != nil {
		return ""
	}

	return address.Scheme + "://" + address.Host
}

func (store *Remote) Discard(ctx context.Context, key string) error {
	located := store.locate(key)
	client := store.current.Load().client

	// An upload whose session was never recorded can only be found by its key.
	pages := s3.NewListMultipartUploadsPaginator(client, &s3.ListMultipartUploadsInput{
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

			_, err := store.current.Load().client.AbortMultipartUpload(ctx, &s3.AbortMultipartUploadInput{
				Bucket: &store.bucket, Key: located, UploadId: upload.UploadId,
			})

			if err != nil && !hasCode(err, "NoSuchUpload") {
				return fmt.Errorf("abort multipart upload: %w", err)
			}
		}
	}

	_, err := store.current.Load().client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &store.bucket, Key: located})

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
