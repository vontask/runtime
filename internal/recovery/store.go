package recovery

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/vontask/runtime/internal/asset"
)

const (
	mebibyte = 1 << 20

	// partSize is the smallest part of an upload. Together with the number of uploads at once it bounds the memory.
	partSize = 16 * mebibyte

	// partCount is the most parts that S3 accepts for one object.
	partCount = 10_000

	// partLimit ends a request that makes no progress.
	partLimit = 15 * time.Minute
)

var (
	// ErrDamaged reports an object whose bytes are not those that the manifest describes.
	ErrDamaged = errors.New("an object of the backup is damaged")

	// ErrLarge reports content with more parts than S3 accepts.
	ErrLarge = errors.New("the content is too large for one object")
)

// Source reads backups. A Backend and an Archive are sources.
type Source interface {
	Open(ctx context.Context, key string, offset int64) (io.ReadCloser, error)

	Walk(ctx context.Context, prefix string, visit func(keys []string) error) error
}

// Target receives a backup.
type Target interface {
	// Store writes an object of unknown size and returns its size and digest. The estimate may be zero.
	Store(ctx context.Context, key string, estimate int64, source io.Reader) (Object, error)

	// Save writes a small object in one step.
	Save(ctx context.Context, key string, content []byte) error
}

// Vault is a directory or bucket that keeps backups.
type Vault struct {
	asset.Backend
}

// measure chooses parts so that content of the estimated size stays well below the limit on their number.
func measure(estimate int64) int64 {
	return max(partSize, (estimate/(partCount*9/10)/mebibyte+1)*mebibyte)
}

// Store uploads in parts, so that it holds only one of them in memory. It leaves nothing behind when it fails.
func (vault Vault) Store(ctx context.Context, key string, estimate int64, source io.Reader) (Object, error) {
	session, err := vault.Begin(ctx, key)

	if err != nil {
		return Object{}, err
	}

	meter := NewMeter(source)
	tags, err := vault.transfer(ctx, asset.Part{Key: key, Session: session}, meter, make([]byte, measure(estimate)))

	if err == nil {
		err = vault.Finish(ctx, asset.Whole{Key: key, Session: session, Tags: tags, Size: meter.Size()})
	}

	if err != nil {
		// Whatever stays after a second failure is removed by a later sweep.
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)

		defer cancel()

		return Object{}, errors.Join(err, vault.Discard(cleanup, key))
	}

	return Object{Key: key, Size: meter.Size(), Digest: meter.Digest()}, nil
}

func (vault Vault) transfer(ctx context.Context, part asset.Part, source io.Reader, buffer []byte) ([]string, error) {
	var tags []string

	for {
		count, err := io.ReadFull(source, buffer)

		if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, err
		}

		if count == 0 {
			return tags, nil
		}

		if len(tags) == partCount {
			return nil, ErrLarge
		}

		part.Number = len(tags) + 1

		limited, cancel := context.WithTimeout(ctx, partLimit)
		tag, failure := vault.Write(limited, part, buffer[:count])

		cancel()

		if failure != nil {
			return nil, failure
		}

		tags = append(tags, tag)
		part.Offset += int64(count)

		if err != nil {
			return tags, nil //nolint:nilerr // Only the end of the source is left here.
		}
	}
}

// Check reads an object completely and compares it with its description. It returns asset.ErrMissing or ErrDamaged for
// an object that cannot be restored.
func Check(ctx context.Context, source Source, object Object) error {
	body, err := source.Open(ctx, object.Key, 0)

	if err != nil {
		return err
	}

	defer body.Close()

	meter := NewMeter(body)

	if _, err := io.Copy(io.Discard, meter); err != nil {
		return fmt.Errorf("read back an object: %w", err)
	}

	if meter.Size() != object.Size || meter.Digest() != object.Digest {
		return ErrDamaged
	}

	return nil
}

// Read returns a small object.
func Read(ctx context.Context, source Source, key string) ([]byte, error) {
	// A manifest has about 250 bytes for each asset.
	const limit = 1 << 30

	body, err := source.Open(ctx, key, 0)

	if err != nil {
		return nil, err
	}

	defer body.Close()

	content, err := io.ReadAll(io.LimitReader(body, limit))

	if err != nil {
		return nil, fmt.Errorf("read %s: %w", key, err)
	}

	return content, nil
}
