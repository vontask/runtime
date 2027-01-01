package transfer

import (
	"crypto/sha256"
	"encoding"
	"errors"
	"fmt"
	"hash"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/vontask/runtime/internal/protocol"
)

// formatDigest names how Go saves the state of SHA-256. Bytes hashed in another format are hashed again.
const formatDigest = "go-sha256"

// record is what survives a restart. It is written before anything it describes exists.
type record struct {
	Transfer protocol.Transfer `json:"transfer"`

	// Hashed is how many bytes from the beginning State covers.
	Hashed int64 `json:"hashed"`

	State []byte `json:"state,omitempty"`

	Format string `json:"format,omitempty"`

	// Pending holds the digest of every part that is received but not yet covered.
	Pending map[int64]string `json:"pending,omitempty"`

	// Stamp identifies the content of a source.
	Stamp string `json:"stamp,omitempty"`

	// Digest is set before the content is put in place.
	Digest string `json:"digest,omitempty"`

	// Touched is when the transfer last made progress here.
	Touched time.Time `json:"touched"`
}

// Store reads and replaces small files durably.
type Store struct {
	Read func(path string, target any) error

	Write func(path string, value any) error
}

// journal keeps one record for each end that this agent has begun.
type journal struct {
	directory string

	store Store

	// mutex serialises replacement and listing, because Windows refuses to rename a file that is being read.
	mutex sync.Mutex
}

func (journal *journal) path(transfer protocol.Transfer) string {
	return filepath.Join(journal.directory, transfer.ID+"-"+string(transfer.Side)+".json")
}

// load returns the record of an earlier attempt, or an empty one. A damaged record only costs the work it described.
func (journal *journal) load(transfer protocol.Transfer) *record {
	journal.mutex.Lock()

	defer journal.mutex.Unlock()

	found := &record{}

	if journal.store.Read(journal.path(transfer), found) != nil || !continues(found.Transfer, transfer) {
		found = &record{}
	}

	if found.Pending == nil {
		found.Pending = map[int64]string{}
	}

	found.Transfer = transfer

	return found
}

// continues reports whether two attempts deal with the same content in the same parts.
func continues(earlier protocol.Transfer, current protocol.Transfer) bool {
	same := earlier.ID == current.ID && earlier.Side == current.Side && earlier.File.InstanceID == current.File.InstanceID &&
		earlier.File.Placement == current.File.Placement && earlier.File.Path == current.File.Path

	return same && (current.Side == protocol.TransferSource || earlier.PartSize == current.PartSize)
}

func (journal *journal) save(record *record) error {
	journal.mutex.Lock()

	defer journal.mutex.Unlock()

	record.Touched = time.Now()

	if err := journal.store.Write(journal.path(record.Transfer), record); err != nil {
		return fmt.Errorf("save progress of transfer: %w", err)
	}

	return nil
}

func (journal *journal) forget(transfer protocol.Transfer) error {
	journal.mutex.Lock()

	defer journal.mutex.Unlock()

	if err := os.Remove(journal.path(transfer)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove record of transfer: %w", err)
	}

	return nil
}

// list returns every record that can be read, and removes the others.
func (journal *journal) list() ([]*record, error) {
	journal.mutex.Lock()

	defer journal.mutex.Unlock()

	entries, err := os.ReadDir(journal.directory)

	if err != nil {
		return nil, fmt.Errorf("list transfers: %w", err)
	}

	var records []*record

	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}

		found := &record{}
		path := filepath.Join(journal.directory, entry.Name())

		if journal.store.Read(path, found) != nil || found.Transfer.ID == "" {
			_ = os.Remove(path)

			continue
		}

		records = append(records, found)
	}

	return records, nil
}

// resume returns the saved calculation, or a new one that begins with the first byte.
func (record *record) resume() hash.Hash {
	whole := sha256.New()

	if record.Hashed == 0 {
		return whole
	}

	if record.Format == formatDigest && whole.(encoding.BinaryUnmarshaler).UnmarshalBinary(record.State) == nil {
		return whole
	}

	record.Hashed, record.State = 0, nil

	return sha256.New()
}

func (record *record) keep(whole hash.Hash, hashed int64) error {
	state, err := whole.(encoding.BinaryMarshaler).MarshalBinary()

	if err != nil {
		return fmt.Errorf("save digest: %w", err)
	}

	record.State, record.Format, record.Hashed = state, formatDigest, hashed

	return nil
}

// spans returns the received runs in order.
func (record *record) spans() []protocol.TransferSpan {
	var spans []protocol.TransferSpan

	if record.Hashed > 0 {
		spans = append(spans, protocol.TransferSpan{Size: record.Hashed})
	}

	offsets := make([]int64, 0, len(record.Pending))

	for offset := range record.Pending {
		offsets = append(offsets, offset)
	}

	slices.Sort(offsets)

	for _, offset := range offsets {
		size := partSize(record.Transfer, offset)

		if last := len(spans) - 1; last >= 0 && spans[last].Offset+spans[last].Size == offset {
			spans[last].Size += size

			continue
		}

		spans = append(spans, protocol.TransferSpan{Offset: offset, Size: size})
	}

	return spans
}

// missing returns how many bytes have not arrived yet.
func (record *record) missing() int64 {
	remaining := *record.Transfer.Size - record.Hashed

	for offset := range record.Pending {
		remaining -= partSize(record.Transfer, offset)
	}

	return remaining
}

func partSize(transfer protocol.Transfer, offset int64) int64 {
	return min(transfer.PartSize, *transfer.Size-offset)
}
