package transfer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/protocol"
)

const partLength = 1000

func sum(content []byte) string {
	digest := sha256.Sum256(content)

	return hex.EncodeToString(digest[:])
}

func check(t *testing.T, err error) {
	t.Helper()

	if err != nil {
		t.Fatal(err)
	}
}

// server is a control plane that offers one file to one receiver.
type server struct {
	mutex   sync.Mutex
	content []byte
	digest  string
	attempt int64
	ended   bool
	placing bool
	offered bool

	fetched []int64
	results []protocol.TransferResult
	yields  []string
	queries []protocol.TransferQuery

	// damage changes a part on its way, once.
	damage map[int64]bool

	// lose makes the next renewal of the placing phase fail with a lost claim.
	lose bool
}

func (server *server) describe() protocol.Transfer {
	size := int64(len(server.content))

	return protocol.Transfer{
		ID: "one", Attempt: server.attempt, Side: protocol.TransferTarget, Purpose: "test", Route: "relay", Size: &size,
		PartSize: partLength, Parts: 4,
	}
}

func (server *server) Claim(ctx context.Context, query protocol.TransferQuery) (protocol.TransferOffer, error) {
	server.mutex.Lock()

	server.queries = append(server.queries, query)

	if server.ended && len(query.Held) > 0 {
		server.mutex.Unlock()

		return protocol.TransferOffer{Ended: query.Held}, nil
	}

	if !server.ended && !server.offered {
		server.offered = true
		server.attempt++
		transfer := server.describe()

		server.mutex.Unlock()

		return protocol.TransferOffer{Transfer: &transfer}, nil
	}

	server.mutex.Unlock()

	select {
	case <-ctx.Done():
		return protocol.TransferOffer{}, ctx.Err()
	case <-time.After(20 * time.Millisecond):
		return protocol.TransferOffer{}, nil
	}
}

func (server *server) Renew(
	_ context.Context,
	_ string,
	renewal protocol.TransferRenewal,
) (protocol.TransferDirective, error) {
	server.mutex.Lock()
	defer server.mutex.Unlock()

	if renewal.Yield != "" {
		server.yields = append(server.yields, renewal.Yield)

		return protocol.TransferDirective{Released: true}, nil
	}

	if renewal.Phase == protocol.TransferPlacing {
		if server.lose {
			return protocol.TransferDirective{}, &Refusal{Code: codeLost, Cause: errors.New("lost")}
		}

		server.placing = true
	}

	size := int64(len(server.content))

	return protocol.TransferDirective{
		Size: &size, PartSize: partLength, Digest: server.digest, Placing: server.placing,
	}, nil
}

func (server *server) Finish(_ context.Context, _ string, result protocol.TransferResult) error {
	server.mutex.Lock()
	defer server.mutex.Unlock()

	server.results = append(server.results, result)
	server.ended = true

	return nil
}

func (server *server) Wanted(context.Context, string, protocol.TransferWanted) ([]int64, error) {
	return nil, errors.New("unexpected")
}

func (server *server) Send(context.Context, string, int64, Part, io.Reader) error {
	return errors.New("unexpected")
}

func (server *server) Fetch(_ context.Context, _ string, _ int64, offset int64) (*Arrival, error) {
	server.mutex.Lock()
	defer server.mutex.Unlock()

	server.fetched = append(server.fetched, offset)
	part := server.content[offset:min(offset+partLength, int64(len(server.content)))]
	digest := sum(part)

	if server.damage[offset] {
		delete(server.damage, offset)

		part = bytes.Clone(part)
		part[0]++
	}

	return &Arrival{ReadCloser: io.NopCloser(bytes.NewReader(part)), Digest: digest}, nil
}

// folder keeps one staged file and the finished one.
type folder struct {
	path string

	// crash stops the process, as far as the runner can tell, when the content has just been put in place.
	crash func()

	// spoil changes what was written before it is read back.
	spoil bool

	full bool
}

func (folder *folder) staged() string { return filepath.Join(folder.path, "staged") }

func (folder *folder) final() string { return filepath.Join(folder.path, "final") }

func (folder *folder) Source(context.Context, protocol.Transfer) (Source, error) {
	return nil, errors.New("unexpected")
}

func (folder *folder) Target(context.Context, protocol.Transfer) (Target, error) {
	file, err := os.OpenFile(folder.staged(), os.O_RDWR, 0o600)

	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrAbsent
	}

	return &staged{File: file, folder: folder}, err
}

func (folder *folder) Begin(_ context.Context, transfer protocol.Transfer, _ int64) (Target, error) {
	if folder.full {
		return nil, ErrSpace
	}

	file, err := os.Create(folder.staged())

	if err != nil {
		return nil, err
	}

	return &staged{File: file, folder: folder}, file.Truncate(*transfer.Size)
}

func (folder *folder) Placed(_ context.Context, _ protocol.Transfer, digest string) (bool, error) {
	content, err := os.ReadFile(folder.final())

	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}

	return sum(content) == digest, err
}

func (folder *folder) Discard(protocol.Transfer) error {
	if err := os.Remove(folder.staged()); !errors.Is(err, os.ErrNotExist) {
		return err
	}

	return nil
}

type staged struct {
	*os.File
	folder *folder
}

func (staged *staged) ReadAt(content []byte, offset int64) (int, error) {
	count, err := staged.File.ReadAt(content, offset)

	if staged.folder.spoil && count > 0 {
		staged.folder.spoil = false
		content[0]++
	}

	return count, err
}

func (staged *staged) Place(ctx context.Context, permit func(ctx context.Context) error) error {
	if err := permit(ctx); err != nil {
		return err
	}

	if err := staged.Close(); err != nil {
		return err
	}

	if err := os.Rename(staged.folder.staged(), staged.folder.final()); err != nil {
		return err
	}

	if staged.folder.crash != nil {
		staged.folder.crash()

		return context.Canceled
	}

	return nil
}

func store() Store {
	return Store{
		Read: func(path string, target any) error {
			content, err := os.ReadFile(path)

			if err != nil {
				return err
			}

			return json.Unmarshal(content, target)
		},
		Write: func(path string, value any) error {
			content, err := json.Marshal(value)

			if err != nil {
				return err
			}

			return os.WriteFile(path, content, 0o600)
		},
	}
}

// run starts a runner and stops it once the condition holds, which the server's lock protects.
func run(t *testing.T, server *server, folder *folder, records string, done func() bool) {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)

	defer cancel()

	if folder.crash != nil {
		folder.crash = cancel
	}

	runner := New(Settings{Directory: records, Store: store(), Plane: server, Active: 1, Logger: slog.New(slog.DiscardHandler)})
	runner.Register("test", folder)

	var working sync.WaitGroup

	working.Go(func() { runner.Run(ctx) })

	for ctx.Err() == nil {
		server.mutex.Lock()
		finished := done()
		server.mutex.Unlock()

		if finished {
			cancel()
			working.Wait()

			return
		}

		time.Sleep(5 * time.Millisecond)
	}

	working.Wait()

	if folder.crash == nil {
		t.Fatal("the runner did not get there in time")
	}
}

func prepare(t *testing.T) (*server, *folder, string) {
	t.Helper()

	content := make([]byte, 5*partLength+7)

	for index := range content {
		content[index] = byte(index * 7)
	}

	return &server{content: content, digest: sum(content)}, &folder{path: t.TempDir()}, t.TempDir()
}

func remains(t *testing.T, folder *folder, records string) int {
	t.Helper()

	entries, err := os.ReadDir(records)
	check(t, err)

	if _, err := os.Stat(folder.staged()); err == nil {
		return len(entries) + 1
	}

	return len(entries)
}

func TestDamageOnTheWayAndOnDiskIsRepaired(t *testing.T) {
	server, folder, records := prepare(t)
	server.damage = map[int64]bool{2 * partLength: true}
	folder.spoil = true

	run(t, server, folder, records, func() bool { return server.ended && remains(t, folder, records) == 0 })

	content, err := os.ReadFile(folder.final())
	check(t, err)

	if !bytes.Equal(content, server.content) || server.results[0].Digest != server.digest {
		t.Fatalf("results = %+v", server.results)
	}

	// Six parts, one again because of the line, and one again because of the disk.
	if len(server.fetched) != 8 {
		t.Fatalf("fetched = %v", server.fetched)
	}
}

func TestRestartFetchesOnlyWhatIsMissing(t *testing.T) {
	server, folder, records := prepare(t)

	// The source has not declared its digest, so the content stays where it is.
	declared := server.digest
	server.digest = ""

	run(t, server, folder, records, func() bool { return len(server.fetched) == 6 && len(progress(t, records)) == 0 })

	record := &record{}
	path := filepath.Join(records, "one-target.json")
	check(t, store().Read(path, record))

	// The state of an unknown format is worth nothing, but the parts that nobody has hashed yet are.
	record.Format = "another"
	record.Pending = map[int64]string{5 * partLength: sum(server.content[5*partLength:])}
	record.Hashed = 5 * partLength
	check(t, store().Write(path, record))

	server.digest, server.offered, server.fetched = declared, false, nil

	run(t, server, folder, records, func() bool { return server.ended })

	slices.Sort(server.fetched)

	if !slices.Equal(server.fetched, []int64{0, 1000, 2000, 3000, 4000}) {
		t.Fatalf("fetched = %v", server.fetched)
	}

	if !server.queries[0].Fresh {
		t.Fatal("the first claim after a start did not say so")
	}
}

// progress returns the parts that are not hashed, or one entry while no record says that everything is.
func progress(t *testing.T, records string) map[int64]string {
	t.Helper()

	record := &record{}

	if store().Read(filepath.Join(records, "one-target.json"), record) != nil || record.Hashed < 5*partLength+7 {
		return map[int64]string{-1: ""}
	}

	return record.Pending
}

func TestInterruptedPlacementIsRecognised(t *testing.T) {
	for name, intact := range map[string]bool{"in place": true, "gone": false} {
		t.Run(name, func(t *testing.T) {
			server, folder, records := prepare(t)
			folder.crash = func() {}

			run(t, server, folder, records, func() bool { return false })

			if len(server.results) != 0 {
				t.Fatalf("results = %+v", server.results)
			}

			if !intact {
				check(t, os.Remove(folder.final()))
			}

			folder.crash, server.offered = nil, false

			run(t, server, folder, records, func() bool { return server.ended })

			want := protocol.TransferResult{Attempt: 2, Digest: server.digest}

			if !intact {
				want = protocol.TransferResult{Attempt: 2, Code: "outcome_unknown"}
			}

			if len(server.results) != 1 || server.results[0] != want || len(server.fetched) != 6 {
				t.Fatalf("results = %+v, fetched = %v", server.results, server.fetched)
			}
		})
	}
}

func TestNothingIsPlacedWithoutTheClaim(t *testing.T) {
	server, folder, records := prepare(t)
	server.lose = true

	lost := func() bool {
		return len(progress(t, records)) == 0 && len(server.queries) > 1 && slices.Contains(server.queries[len(server.queries)-1].Held, "one")
	}

	run(t, server, folder, records, lost)

	if _, err := os.Stat(folder.final()); err == nil {
		t.Fatal("the content was put in place")
	}

	// The transfer ends elsewhere, and the agent deletes what it kept.
	server.ended = true

	run(t, server, folder, records, func() bool { return remains(t, folder, records) == 0 })
}

func TestMissingSpaceGivesTheClaimBack(t *testing.T) {
	server, folder, records := prepare(t)
	folder.full = true

	run(t, server, folder, records, func() bool { return len(server.yields) > 0 })

	if server.yields[0] != protocol.TransferSpace || len(server.results) != 0 {
		t.Fatalf("yields = %v, results = %+v", server.yields, server.results)
	}
}
