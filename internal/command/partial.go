package command

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/client"
)

// origin is what a download was asked for. Only a request for the same continues it.
type origin struct {
	Space uuid.UUID `json:"workspaceId"`

	Instance uuid.UUID `json:"instanceId"`

	Volume string `json:"volume,omitempty"`

	Path string `json:"path"`

	Archive bool `json:"archive,omitempty"`

	Snapshot bool `json:"snapshot,omitempty"`
}

// name is what the downloaded file is called unless the user says otherwise.
func (origin origin) name() string {
	name := path.Base(path.Clean(origin.Path))

	if !origin.Archive {
		return name
	}

	if name == "." || name == "/" {
		name = first(origin.Volume, "files")
	}

	return name + ".tar.gz"
}

// partial is a download that is not complete. It lies beside its destination with a note of what has arrived.
type partial struct {
	path string

	file *os.File

	mutex sync.Mutex

	// asked is the offset before which every missing part has been asked for.
	asked int64

	note partialNote
}

type partialNote struct {
	Origin origin `json:"origin"`

	Transfer uuid.UUID `json:"transferId"`

	// Reached is how much has arrived without a gap, and Ahead the sizes of the parts after it by their offsets.
	Reached int64 `json:"reached"`

	Ahead map[int64]int64 `json:"ahead,omitempty"`

	// Digest is set once everything has arrived.
	Digest string `json:"digest,omitempty"`
}

func contentPath(target string) string {
	return filepath.Join(filepath.Dir(target), "."+filepath.Base(target)+".download")
}

func notePath(target string) string {
	return contentPath(target) + ".json"
}

// openPartial returns what an earlier run has left for the same request, or nothing.
func openPartial(target string, origin origin) *partial {
	content, err := os.ReadFile(notePath(target))

	if err != nil {
		return nil
	}

	found := &partial{path: target}

	if json.Unmarshal(content, &found.note) != nil || found.note.Origin != origin {
		return nil
	}

	if found.file, err = os.OpenFile(contentPath(target), os.O_RDWR, 0); err != nil {
		return nil
	}

	return found
}

func createPartial(target string, origin origin, transfer uuid.UUID) (*partial, error) {
	file, err := os.OpenFile(contentPath(target), os.O_CREATE|os.O_TRUNC|os.O_RDWR, 0o600)

	if err != nil {
		return nil, err
	}

	created := &partial{path: target, file: file, note: partialNote{Origin: origin, Transfer: transfer}}

	if err := created.save(); err != nil {
		return nil, errors.Join(err, file.Close())
	}

	return created, nil
}

func (partial *partial) save() error {
	content, err := json.Marshal(partial.note)

	if err != nil {
		return err
	}

	temporary := notePath(partial.path) + ".tmp"

	if err := os.WriteFile(temporary, content, 0o600); err != nil {
		return err
	}

	return os.Rename(temporary, notePath(partial.path))
}

func (partial *partial) next(size *int64, part int64) (int64, bool) {
	partial.mutex.Lock()

	defer partial.mutex.Unlock()

	offset := max(partial.asked, partial.note.Reached)

	for partial.note.Ahead[offset] > 0 {
		offset += part
	}

	if size != nil && offset >= *size {
		return 0, false
	}

	partial.asked = offset + part

	return offset, true
}

func (partial *partial) take(offset int64, content []byte) error {
	if _, err := partial.file.WriteAt(content, offset); err != nil {
		return err
	}

	// The note must never promise what the disk does not have.
	if err := partial.file.Sync(); err != nil {
		return err
	}

	partial.mutex.Lock()

	defer partial.mutex.Unlock()

	note := &partial.note

	if note.Ahead == nil {
		note.Ahead = map[int64]int64{}
	}

	note.Ahead[offset] = int64(len(content))

	for size := note.Ahead[note.Reached]; size > 0; size = note.Ahead[note.Reached] {
		delete(note.Ahead, note.Reached)

		note.Reached += size
	}

	return partial.save()
}

func (partial *partial) digest() (string, error) {
	whole := sha256.New()

	if _, err := io.Copy(whole, io.NewSectionReader(partial.file, 0, partial.note.Reached)); err != nil {
		return "", err
	}

	partial.note.Digest = hex.EncodeToString(whole.Sum(nil))

	return partial.note.Digest, partial.save()
}

// finish gives the file its name.
func (partial *partial) finish() error {
	if err := partial.file.Close(); err != nil {
		return err
	}

	if err := vacant(partial.path); err != nil {
		return err
	}

	if err := os.Rename(contentPath(partial.path), partial.path); err != nil {
		return err
	}

	return os.Remove(notePath(partial.path))
}

func (partial *partial) discard() {
	_ = partial.file.Close()
	_ = os.Remove(contentPath(partial.path))
	_ = os.Remove(notePath(partial.path))
}

// vacant refuses a path that something already has.
func vacant(target string) error {
	if _, err := os.Lstat(target); !errors.Is(err, fs.ErrNotExist) {
		return usage(target + " already exists. Name another file with -f.")
	}

	return nil
}

// begun starts a transfer.
type begun func() (record[client.Transfer], error)

// printFile writes a download to standard output, which cannot be continued by a later run.
func (cli *console) printFile(ctx context.Context, origin origin, begin begun) error {
	transfer, err := begin()

	if err != nil {
		return err
	}

	exchange := cli.exchange(origin.Space, transfer)

	err = exchange.download(ctx, &stream{target: cli.streams.Output, whole: sha256.New()}, 1)

	if err != nil {
		limited, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)

		defer cancel()

		// Nobody can use the transfer any more. If this fails, it expires.
		_ = discard(cli.api.CancelTransfer(limited, origin.Space, transfer.value.ID))
	}

	return err
}

// saveFile downloads to a file, and continues what an earlier run has begun.
func (cli *console) saveFile(ctx context.Context, target string, origin origin, begin begun) error {
	if err := vacant(target); err != nil {
		return err
	}

	exchange, partial, err := cli.reopen(ctx, target, origin)

	if err != nil {
		return err
	}

	if partial == nil {
		transfer, err := begin()

		if err != nil {
			return err
		}

		exchange = cli.exchange(origin.Space, transfer)

		if partial, err = createPartial(target, origin, transfer.value.ID); err != nil {
			return usage(err.Error())
		}
	}

	if exchange.current().State != client.TransferStateSucceeded {
		err = exchange.download(ctx, partial, partsAtOnce)
	}

	// Another client may have completed the transfer with what it received itself.
	if err == nil && partial.note.Digest != optional(exchange.current().Digest) {
		err = &failure{
			Code: "transfer_ended", Message: "The transfer was completed elsewhere. Start again.", exit: exitConflict,
		}
	}

	if err == nil {
		return partial.finish()
	}

	if exchange.continues(err) {
		return errors.Join(err, partial.file.Close())
	}

	partial.discard()

	return err
}

// reopen returns an unfinished download of an earlier run, if the server still has its transfer.
func (cli *console) reopen(ctx context.Context, target string, origin origin) (*exchange, *partial, error) {
	partial := openPartial(target, origin)

	if partial == nil {
		return nil, nil, nil
	}

	answer, err := fetch[client.Transfer](cli.api.GetTransfer(ctx, origin.Space, partial.note.Transfer))

	var fault *failure

	if errors.As(err, &fault) && fault.exit == exitMissing {
		partial.discard()

		return nil, nil, nil
	}

	if err != nil {
		return nil, nil, errors.Join(err, partial.file.Close())
	}

	if partial.outlived(answer.value) {
		partial.discard()

		return nil, nil, nil
	}

	exchange := cli.exchange(origin.Space, answer)

	exchange.held = partial.note.Reached

	for _, size := range partial.note.Ahead {
		exchange.held += size
	}

	cli.note("Continuing after %d MiB.", exchange.held>>20)

	return exchange, partial, nil
}

// outlived reports whether nothing more can be received through the transfer.
func (partial *partial) outlived(transfer client.Transfer) bool {
	finished := transfer.State == client.TransferStateSucceeded && partial.note.Digest == ""

	return finished || unsuccessful(transfer) != nil
}

// continues reports whether another run can go on after an error, and says how.
func (exchange *exchange) continues(err error) bool {
	if !exchange.repairable(err) && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
		return false
	}

	exchange.cli.note(
		"Run the command again to continue, or give up with: runtime transfer cancel %s", exchange.current().ID,
	)

	return true
}
