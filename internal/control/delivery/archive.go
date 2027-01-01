package delivery

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"time"

	smithyhttp "github.com/aws/smithy-go/transport/http"

	"github.com/vontask/runtime/internal/asset"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// bucket is what writing to a bucket needs.
type bucket interface {
	Open(ctx context.Context, key string, offset int64) (io.ReadCloser, error)

	Create(ctx context.Context, key string, content []byte, lock *asset.Lock) error
}

// archive writes a batch as one compressed object that is never replaced, and reads it back before it counts. A repeat of
// the same batch has the same key, so it finds its own object.
func (pump *Pump) archive(ctx context.Context, claimed job, batch audit.Batch) *Failure {
	secret, err := pump.open(ctx, claimed)

	if err != nil || claimed.storage == nil {
		return &Failure{Code: CodeCredential}
	}

	settings := *claimed.storage
	access := asset.Access{
		Bucket: settings.Bucket, Endpoint: claimed.address, Region: settings.Region, Identifier: settings.AccessKeyID,
		Secret: secret, Path: settings.PathStyle != nil && *settings.PathStyle,
		// The same client as for endpoints, so the same addresses are refused.
		Client: pump.client,
	}

	if settings.Prefix != nil {
		access.Prefix = *settings.Prefix
	}

	key := objectKey(claimed, batch.Through)

	return deposit(ctx, asset.NewRemote(access), key, batch.Content, lockOf(settings, time.Now()))
}

// objectKey names the object of the sequences after the position up to the end of the batch.
func objectKey(claimed job, through int64) string {
	return path.Join(claimed.chain.String(), fmt.Sprintf("%020d-%020d.ndjson.gz", claimed.sequence+1, through))
}

func lockOf(settings generated.DestinationStorage, now time.Time) *asset.Lock {
	if settings.LockDays == nil {
		return nil
	}

	mode := generated.Governance

	if settings.LockMode != nil {
		mode = *settings.LockMode
	}

	return &asset.Lock{Mode: strings.ToUpper(string(mode)), Until: now.UTC().AddDate(0, 0, *settings.LockDays)}
}

func deposit(ctx context.Context, target bucket, key string, content []byte, lock *asset.Lock) *Failure {
	held, err := matches(ctx, target, key, content)

	switch {
	case err == nil && held:
		return nil
	case err == nil:
		return &Failure{Code: codeConflict}
	case !errors.Is(err, asset.ErrMissing):
		return refusal(err)
	}

	var packed bytes.Buffer

	writer := gzip.NewWriter(&packed)

	// Writing to memory does not fail.
	_, _ = writer.Write(content)
	_ = writer.Close()

	if err := target.Create(ctx, key, packed.Bytes(), lock); err != nil && !errors.Is(err, asset.ErrExists) {
		return refusal(err)
	}

	held, err = matches(ctx, target, key, content)

	switch {
	case errors.Is(err, asset.ErrMissing):
		return &Failure{Code: codeUnverified}
	case err != nil:
		return refusal(err)
	case !held:
		return &Failure{Code: codeUnverified}
	}

	return nil
}

// matches reports whether the object holds exactly the content. It compares what is compressed, because another release
// may compress the same lines differently.
func matches(ctx context.Context, target bucket, key string, content []byte) (bool, error) {
	object, err := target.Open(ctx, key, 0)

	if err != nil {
		return false, err
	}

	defer object.Close()

	stored, err := io.ReadAll(io.LimitReader(object, int64(len(content))+batchBytes))

	if err != nil {
		return false, err
	}

	reader, err := gzip.NewReader(bytes.NewReader(stored))

	if err != nil {
		return false, nil
	}

	unpacked, err := io.ReadAll(io.LimitReader(reader, int64(len(content))+1))

	return err == nil && bytes.Equal(unpacked, content), nil
}

// refusal says why storage did not take a request. What it answered is neither stored nor logged.
func refusal(err error) *Failure {
	var answered *smithyhttp.ResponseError

	if !errors.As(err, &answered) || answered.HTTPStatusCode() == 0 || errors.Is(err, ErrAddress) {
		return &Failure{Code: Classify(err)}
	}

	switch status := answered.HTTPStatusCode(); {
	case status >= 300 && status < 400:
		return &Failure{Code: codeRedirected, Status: status}
	default:
		return &Failure{Code: codeRejected, Status: status}
	}
}
