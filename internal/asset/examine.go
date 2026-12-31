package asset

import (
	"bytes"
	"cmp"
	"context"
	"crypto/md5"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

const (
	grantPut = "s3:PutObject"

	grantGet = "s3:GetObject"

	grantDelete = "s3:DeleteObject"

	grantAbort = "s3:AbortMultipartUpload"

	grantParts = "s3:ListMultipartUploadParts"

	grantList = "s3:ListBucket"

	grantUploads = "s3:ListBucketMultipartUploads"
)

// errStop ends a walk that has seen enough.
var errStop = errors.New("enough objects were listed")

// trial is one self-test of a bucket.
type trial struct {
	*Remote

	client *s3.Client

	suite suite
}

// Probe tests every operation that Runtime uses. Its objects and uploads are removed again as far as the key allows.
func (store *Remote) Probe(ctx context.Context, key string) Report {
	small, large, direct := key+"/small", key+"/large", key+"/direct"
	content := generate(64)
	trial := &trial{Remote: store, client: store.current.Load().client}
	tests := &trial.suite

	defer func() {
		limited, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanLimit)

		defer cancel()

		if tests.fatal {
			return
		}

		for _, name := range []string{small, large, direct} {
			_ = store.Discard(limited, name)
		}
	}()

	listed := tests.run(StepList, grantList, func() error {
		_, err := trial.first(ctx)

		return err
	})

	written := tests.run(StepWrite, grantPut, func() error {
		_, err := trial.client.PutObject(ctx, &s3.PutObjectInput{
			Bucket: &store.bucket, Key: store.locate(small), Body: bytes.NewReader(content),
		})

		return err
	})

	if !written {
		for _, name := range []string{
			StepRead, StepMultipart, StepParts, StepUploads, StepAbort, StepDigest, StepConditional, StepDelete,
		} {
			tests.skip(name)
		}

		return tests.report
	}

	tests.run(StepRead, grantGet, func() error {
		return check(ctx, store, small, content)
	})

	trial.multipart(ctx, large)

	tests.run(StepAbort, grantAbort, func() error {
		return trial.abort(ctx, direct)
	})
	tests.run(StepDigest, grantPut, func() error {
		return trial.refuse(ctx, direct)
	})
	tests.run(StepConditional, grantPut, func() error {
		return trial.condition(ctx, small)
	})
	tests.run(StepDelete, grantDelete, func() error {
		_, err := trial.client.DeleteObject(ctx, &s3.DeleteObjectInput{
			Bucket: &store.bucket, Key: store.locate(small),
		})

		// Without the permission to list, a store may refuse to say that an object is missing.
		if err != nil || !listed {
			return err
		}

		return absent(ctx, store, small)
	})

	return tests.report
}

// Sample reads one byte of the first object that the listing shows.
func (store *Remote) Sample(ctx context.Context) Report {
	trial := &trial{Remote: store, client: store.current.Load().client}
	tests := &trial.suite

	var found string

	listed := tests.run(StepList, grantList, func() (err error) {
		found, err = trial.first(ctx)

		return err
	})

	if !listed || found == "" {
		tests.skip(StepRead)

		return tests.report
	}

	tests.run(StepRead, grantGet, func() error {
		object, err := trial.client.GetObject(ctx, &s3.GetObjectInput{
			Bucket: &store.bucket, Key: store.locate(found), Range: aws.String("bytes=0-0"),
		})

		// An empty object has no first byte, and an archived one has to be requested first. The key may read both.
		if hasCode(err, "InvalidRange", "InvalidObjectState") {
			return nil
		}

		if err != nil {
			return err
		}

		return object.Body.Close()
	})

	return tests.report
}

// first returns the key of any object below the prefix, or an empty one when there is none.
func (trial *trial) first(ctx context.Context) (string, error) {
	var found string

	err := trial.Walk(ctx, "", func(keys []string) error {
		if len(keys) > 0 {
			found = keys[0]
		}

		return errStop
	})

	if errors.Is(err, errStop) {
		err = nil
	}

	return found, err
}

// multipart follows an upload through the server, with a second part so that the first has the size of a real one.
func (trial *trial) multipart(ctx context.Context, key string) {
	content := generate(probeSize + 1)
	whole := Whole{Key: key, Size: int64(len(content))}
	tests := &trial.suite

	begun := tests.run(StepMultipart, grantPut, func() (err error) {
		if whole.Session, err = trial.Begin(ctx, key); err != nil {
			return err
		}

		for index, piece := range [][]byte{content[:probeSize], content[probeSize:]} {
			part := Part{Key: key, Session: whole.Session, Number: index + 1, Offset: int64(index * probeSize)}
			tag, err := trial.Write(ctx, part, piece)

			if err != nil {
				return err
			}

			whole.Tags = append(whole.Tags, tag)
		}

		return nil
	})

	if !begun {
		tests.skip(StepParts)
		tests.skip(StepUploads)

		return
	}

	tests.run(StepParts, grantParts, func() error {
		return trial.countParts(ctx, whole)
	})
	tests.run(StepUploads, grantUploads, func() error {
		return trial.findUpload(ctx, whole)
	})

	// The upload has to be finished for its first step to have succeeded.
	err := trial.Finish(ctx, whole)

	if err == nil {
		err = check(ctx, trial.Remote, key, content)
	}

	if err == nil {
		return
	}

	for index := range tests.report.Steps {
		step := &tests.report.Steps[index]

		if step.Name == StepMultipart {
			step.Outcome = OutcomeFailed
			step.Cause = err
			step.Code, step.Message = Explain(err, grantPut)
		}
	}
}

func (trial *trial) countParts(ctx context.Context, whole Whole) error {
	listed, err := trial.client.ListParts(ctx, &s3.ListPartsInput{
		Bucket: &trial.bucket, Key: trial.locate(whole.Key), UploadId: &whole.Session,
	})

	if err != nil {
		return err
	}

	if len(listed.Parts) != len(whole.Tags) {
		return &defect{code: "parts_differ", message: "The store does not list the parts that it accepted."}
	}

	return nil
}

func (trial *trial) findUpload(ctx context.Context, whole Whole) error {
	listed, err := trial.client.ListMultipartUploads(ctx, &s3.ListMultipartUploadsInput{
		Bucket: &trial.bucket, Prefix: trial.locate(whole.Key),
	})

	if err != nil {
		return err
	}

	// Cloudflare R2 lists an upload under another ID each time, and accepts all of them.
	for _, upload := range listed.Uploads {
		if aws.ToString(upload.Key) == *trial.locate(whole.Key) {
			return nil
		}
	}

	return &defect{code: "uploads_differ", message: "The store does not list a multipart upload that it began."}
}

func (trial *trial) abort(ctx context.Context, key string) error {
	session, err := trial.Begin(ctx, key)

	if err != nil {
		return err
	}

	part := Part{Key: key, Session: session, Number: 1}

	if _, err := trial.Write(ctx, part, generate(64)); err != nil {
		return err
	}

	_, err = trial.client.AbortMultipartUpload(ctx, &s3.AbortMultipartUploadInput{
		Bucket: &trial.bucket, Key: trial.locate(key), UploadId: &session,
	})

	if err != nil {
		return err
	}

	if _, err := trial.Write(ctx, part, generate(64)); err == nil {
		return &defect{code: "upload_remains", message: "The store still accepts parts of an upload that was aborted."}
	}

	return nil
}

// refuse sends parts the way a client with an address does. The store must refuse one that differs from the digest in
// the signed header, accept the right one, and finish the upload.
func (trial *trial) refuse(ctx context.Context, key string) error {
	missing := func(code string, message string) error {
		return &lack{defect{code: code, message: message}}
	}

	session, err := trial.Begin(ctx, key)

	if err != nil {
		return err
	}

	content := generate(64)
	sum := md5.Sum(content)
	digest := base64.StdEncoding.EncodeToString(sum[:])
	part := Part{Key: key, Session: session, Number: 1}

	status, _, err := trial.send(ctx, part, digest, generate(len(content)))

	if err != nil {
		return err
	}

	if status < http.StatusBadRequest {
		return missing("digest_ignored", "The store accepted a part with a wrong digest, so nobody may upload to it directly.")
	}

	status, tag, err := trial.send(ctx, part, digest, content)

	if err != nil {
		return err
	}

	if status != http.StatusOK {
		return missing("address_refused", "The store refused a part that was sent to a signed address.")
	}

	_, err = trial.client.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{
		Bucket: &trial.bucket, Key: trial.locate(key), UploadId: &session,
		MultipartUpload: &types.CompletedMultipartUpload{Parts: []types.CompletedPart{
			{ETag: &tag, PartNumber: aws.Int32(1)},
		}},
	})

	if err != nil {
		return err
	}

	return check(ctx, trial.Remote, key, content)
}

// send uploads a part to a signed address and returns the status and the entity tag.
func (trial *trial) send(ctx context.Context, part Part, digest string, content []byte) (int, string, error) {
	signer, size := s3.NewPresignClient(trial.client), int64(len(content))
	signed, err := signPart(ctx, signer, trial.bucket, *trial.locate(part.Key), part, size, digest)

	if err != nil {
		return 0, "", err
	}

	request, err := http.NewRequestWithContext(ctx, signed.Method, signed.URL, bytes.NewReader(content))

	// The error would repeat the address, which is a credential.
	if err != nil {
		return 0, "", errors.New("build request for a signed address")
	}

	request.Header = signed.SignedHeader.Clone()

	client := cmp.Or(trial.access.Client, http.DefaultClient)
	response, err := client.Do(request)

	if err != nil {
		return 0, "", &defect{code: "unreachable", message: "The store cannot be reached or did not answer in time."}
	}

	defer response.Body.Close()

	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 64<<10))

	return response.StatusCode, response.Header.Get("ETag"), nil
}

// signPart returns an address that accepts only content with this size and MD5 digest. The digest stays a signed header, because
// a store might ignore it in the query. MD5 is what every examined store checks, and Cloudflare R2 refuses the header for
// SHA-256. It finds damage. Forgery is found by the server, which verifies the whole object before it is published.
func signPart(
	ctx context.Context,
	signer *s3.PresignClient,
	bucket string,
	located string,
	part Part,
	size int64,
	digest string,
) (*v4.PresignedHTTPRequest, error) {
	signed, err := signer.PresignUploadPart(ctx, &s3.UploadPartInput{
		Bucket: &bucket, Key: &located, UploadId: &part.Session, PartNumber: aws.Int32(int32(part.Number)),
		ContentMD5: &digest, ContentLength: &size,
	}, s3.WithPresignExpires(AddressLifetime), func(options *s3.PresignOptions) {
		options.Presigner = v4.NewSigner(func(settings *v4.SignerOptions) {
			settings.DisableHeaderHoisting = true
			settings.DisableURIPathEscaping = true
		})
	})

	if err != nil {
		return nil, fmt.Errorf("sign part address: %w", err)
	}

	return signed, nil
}

// condition finishes an upload to a key that exists, which a store that supports conditions refuses.
func (trial *trial) condition(ctx context.Context, key string) error {
	session, err := trial.Begin(ctx, key)

	if err != nil {
		return err
	}

	tag, err := trial.Write(ctx, Part{Key: key, Session: session, Number: 1}, generate(64))

	if err != nil {
		return err
	}

	_, err = trial.client.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{
		Bucket: &trial.bucket, Key: trial.locate(key), UploadId: &session, IfNoneMatch: aws.String("*"),
		MultipartUpload: &types.CompletedMultipartUpload{Parts: []types.CompletedPart{
			{ETag: &tag, PartNumber: aws.Int32(1)},
		}},
	})

	if hasCode(err, "PreconditionFailed") {
		return nil
	}

	if err != nil && !hasCode(err, "NotImplemented", "InvalidArgument", "InvalidRequest") {
		return err
	}

	return &lack{defect{code: "condition_ignored", message: "The store does not refuse to replace an existing object."}}
}
