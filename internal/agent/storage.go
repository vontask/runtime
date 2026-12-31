package agent

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

// block is how many report sequences are reserved by one write to disk.
const block = 1000

// credentials is the agent's identity with one control plane. It is stored before enrolment, so a request whose
// response was lost can be repeated with the same credential.
type credentials struct {
	Address string `json:"address"`

	// Token is the digest of the token the credential was created for. Another token starts another enrolment.
	Token string `json:"token,omitempty"`

	Credential string `json:"credential"`

	// Identity is empty until the control plane has confirmed the enrolment.
	Identity protocol.Identity `json:"identity"`
}

// Outbox keeps finished results on disk until the control plane accepts or rejects them.
type Outbox struct {
	directory string
}

type parcel struct {
	Operation string `json:"operation"`

	Result protocol.Result `json:"result"`

	path string
}

// Save must return before the result is sent, so a crash cannot lose finished work.
func (outbox *Outbox) Save(operation string, result protocol.Result) error {
	name := fmt.Sprintf("%s-%d.json", operation, result.Attempt)

	return writeRecord(filepath.Join(outbox.directory, name), parcel{Operation: operation, Result: result})
}

// List returns the waiting results, oldest first.
func (outbox *Outbox) List() ([]parcel, error) {
	entries, err := os.ReadDir(outbox.directory)

	if err != nil {
		return nil, fmt.Errorf("read outbox: %w", err)
	}

	infos := make([]fs.FileInfo, 0, len(entries))

	for _, entry := range entries {
		if info, err := entry.Info(); err == nil && strings.HasSuffix(entry.Name(), ".json") {
			infos = append(infos, info)
		}
	}

	slices.SortFunc(infos, func(first, second fs.FileInfo) int {
		return cmp.Or(first.ModTime().Compare(second.ModTime()), strings.Compare(first.Name(), second.Name()))
	})

	parcels := make([]parcel, 0, len(infos))

	for _, info := range infos {
		item := parcel{path: filepath.Join(outbox.directory, info.Name())}

		if err := readRecord(item.path, &item); err != nil {
			// Writes are atomic, so an unreadable result was damaged later and can never be delivered.
			_ = os.Remove(item.path)

			continue
		}

		parcels = append(parcels, item)
	}

	return parcels, nil
}

// Drop removes a result the control plane has settled.
func (outbox *Outbox) Drop(item parcel) error {
	if err := os.Remove(item.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	return nil
}

// Sequence numbers reports. It never repeats a number after a restart, though it may skip some.
type Sequence struct {
	path string

	mutex    sync.Mutex
	current  int64
	reserved int64
}

// Next returns a number greater than every earlier one.
func (sequence *Sequence) Next() (int64, error) {
	sequence.mutex.Lock()

	defer sequence.mutex.Unlock()

	if sequence.reserved == 0 {
		err := readRecord(sequence.path, &sequence.reserved)

		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return 0, fmt.Errorf("read report sequence: %w", err)
		}

		sequence.current = sequence.reserved
	}

	if sequence.current >= sequence.reserved {
		reserved := sequence.current + block

		if err := writeRecord(sequence.path, reserved); err != nil {
			return 0, fmt.Errorf("reserve report sequence: %w", err)
		}

		sequence.reserved = reserved
	}

	sequence.current++

	return sequence.current, nil
}

// errCorrupt means that a record was read but holds something other than what was written.
var errCorrupt = errors.New("the record is damaged")

func readRecord(path string, target any) error {
	content, err := os.ReadFile(path)

	if err != nil {
		return err
	}

	if err := json.Unmarshal(content, target); err != nil {
		return fmt.Errorf("decode %s: %w: %w", filepath.Base(path), errCorrupt, err)
	}

	return nil
}

// quarantine copies a damaged record to a name that starts with prefix and depends on its content, so a repeated copy
// changes nothing.
func quarantine(path, prefix string) error {
	content, err := os.ReadFile(path)

	if err != nil {
		return err
	}

	return writeContent(prefix+"."+release.HashContent(content)[:12]+".damaged", content)
}

// writeRecord replaces a private file atomically and flushes it.
func writeRecord(path string, value any) error {
	content, err := json.Marshal(value)

	if err != nil {
		return err
	}

	return writeContent(path, content)
}

func writeContent(path string, content []byte) error {
	directory := filepath.Dir(path)
	file, err := os.CreateTemp(directory, ".record-*.tmp")

	if err != nil {
		return err
	}

	defer os.Remove(file.Name())

	_, err = file.Write(content)

	if err == nil {
		err = file.Sync()
	}

	if closing := file.Close(); err == nil {
		err = closing
	}

	if err == nil {
		err = os.Rename(file.Name(), path)
	}

	if err != nil || runtime.GOOS == "windows" {
		return err
	}

	parent, err := os.Open(directory)

	if err != nil {
		return err
	}

	return errors.Join(parent.Sync(), parent.Close())
}
