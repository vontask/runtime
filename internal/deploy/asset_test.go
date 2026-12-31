package deploy

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/release"
)

func generate(size int) []byte {
	content := make([]byte, size)
	_, _ = rand.NewChaCha8([32]byte{1}).Read(content)

	return content
}

// flaky delivers at most limit bytes per connection and records where each one started.
type flaky struct {
	content []byte
	limit   int
	offsets []int64
	err     error
}

func (server *flaky) retrieve(_ context.Context, _ string, offset int64) (io.ReadCloser, error) {
	server.offsets = append(server.offsets, offset)
	if server.err != nil {
		return nil, server.err
	}
	rest := server.content[offset:]
	if len(rest) > server.limit {
		return io.NopCloser(io.MultiReader(bytes.NewReader(rest[:server.limit]), failing{})), nil
	}

	return io.NopCloser(bytes.NewReader(rest)), nil
}

type failing struct{}

func (failing) Read([]byte) (int, error) { return 0, errors.New("connection reset") }

func openCache(t *testing.T, directory string, limit int64, server *flaky) *Cache {
	t.Helper()
	cache, err := NewCache(directory, limit, source{}.fetch)
	check(t, err)
	cache.Extend(server.retrieve)

	return cache
}

func TestAssetDownloadResumesWithinAndAcrossRuns(t *testing.T) {
	content := generate(5 << 20)
	digest := release.HashContent(content)
	directory := t.TempDir()
	ctx := context.Background()

	stuck := &flaky{content: content, limit: 1000}
	if _, err := openCache(t, directory, 1<<30, stuck).OpenAsset(ctx, digest, int64(len(content))); err == nil {
		t.Fatal("a server that never makes progress was accepted")
	}
	if len(stuck.offsets) != barren {
		t.Fatalf("connections = %d", len(stuck.offsets))
	}

	server := &flaky{content: content, limit: 2 << 20}
	object, err := openCache(t, directory, 1<<30, server).OpenAsset(ctx, digest, int64(len(content)))
	check(t, err)
	received, err := io.ReadAll(object)
	check(t, err)
	check(t, object.Close())
	if !bytes.Equal(received, content) {
		t.Fatal("the assembled asset differs")
	}
	if want := []int64{5000, 5000 + 2<<20, 5000 + 4<<20}; !slices.Equal(server.offsets, want) {
		t.Fatalf("offsets = %v, want %v", server.offsets, want)
	}
	if names := snapshot(t, directory); len(names) != 1 {
		t.Fatalf("files = %d", len(names))
	}
}

func TestAssetWithDamagedPartStartsAgainOnce(t *testing.T) {
	content := generate(1 << 20)
	digest := release.HashContent(content)
	for name, part := range map[string][]byte{"torn": make([]byte, 100), "oversized": make([]byte, 2<<20)} {
		directory := t.TempDir()
		check(t, os.WriteFile(filepath.Join(directory, digest+partialSuffix), part, 0o600))
		server := &flaky{content: content, limit: 1 << 30}
		object, err := openCache(t, directory, 1<<30, server).OpenAsset(context.Background(), digest, 1<<20)
		check(t, err)
		check(t, object.Close())
		if last := server.offsets[len(server.offsets)-1]; last != 0 {
			t.Fatalf("%s: offsets = %v", name, server.offsets)
		}
	}
}

func TestAssetWithWrongContentIsRefusedAndRemoved(t *testing.T) {
	directory := t.TempDir()
	server := &flaky{content: generate(1000), limit: 1 << 30}
	cache := openCache(t, directory, 1<<30, server)
	if _, err := cache.OpenAsset(context.Background(), release.HashContent([]byte("other")), 1000); !errors.Is(err, ErrMismatch) {
		t.Fatalf("err = %v", err)
	}
	if len(server.offsets) != 1 || len(snapshot(t, directory)) != 0 {
		t.Fatalf("connections = %d, files = %d", len(server.offsets), len(snapshot(t, directory)))
	}
}

func TestPartialDownloadsAreBounded(t *testing.T) {
	directory := t.TempDir()
	write := func(letter string, size int, age time.Duration) string {
		name := filepath.Join(directory, strings.Repeat(letter, 64)+partialSuffix)
		check(t, os.WriteFile(name, make([]byte, size), 0o600))
		check(t, os.Chtimes(name, time.Time{}, time.Now().Add(-age)))

		return name
	}
	newest := write("a", 60, time.Hour)
	older := write("b", 60, 2*time.Hour)
	ancient := write("c", 1, 8*24*time.Hour)
	openCache(t, directory, 100, &flaky{})
	for name, kept := range map[string]bool{newest: true, older: false, ancient: false} {
		if _, err := os.Stat(name); (err == nil) != kept {
			t.Errorf("%s: kept = %v", filepath.Base(name)[:1], err == nil)
		}
	}
}

func TestAssetDownloadProtectsObjectsInUse(t *testing.T) {
	first, second := generate(800), generate(900)
	server := &flaky{content: first, limit: 1 << 30}
	cache := openCache(t, t.TempDir(), 1000, server)
	ctx := context.Background()
	held, err := cache.OpenAsset(ctx, release.HashContent(first), 800)
	check(t, err)
	server.content = second
	other, err := cache.OpenAsset(ctx, release.HashContent(second), 900)
	check(t, err)
	if received, err := io.ReadAll(held); err != nil || !bytes.Equal(received, first) {
		t.Fatalf("the object in use was lost: %v", err)
	}
	check(t, held.Close())
	check(t, other.Close())
	if stored := snapshot(t, cache.directory); len(stored) != 1 || cache.total != 900 {
		t.Fatalf("files = %d, total = %d", len(stored), cache.total)
	}
}

func TestReleaseThatDoesNotFitIsRefusedBeforeWork(t *testing.T) {
	w := newWorld(t)
	content := generate(1 << 20)
	digest := release.HashContent(content)
	server := &flaky{content: content, limit: 1 << 30}
	w.cache = openCache(t, t.TempDir(), 1<<30, server)
	manifest := release.Manifest{
		Format:   release.FormatAssets,
		Files:    []release.File{{Path: "plugin.jar", Digest: digest, Size: 1 << 20, Asset: true}},
		Workload: release.Workload{Image: "app"},
	}
	engine := w.open(nil)
	defer engine.Close()
	free := int64(spare + 3<<20 - 1)
	engine.settings.Free = func(string) (int64, error) { return free, nil }
	if _, err := engine.Prepare(context.Background(), Package{Manifest: manifest}); !errors.Is(err, ErrSpace) {
		t.Fatalf("err = %v", err)
	}
	if len(server.offsets) != 0 {
		t.Fatal("a download started")
	}
	free++
	tree, err := engine.Prepare(context.Background(), Package{Manifest: manifest})
	check(t, err)
	_, err = engine.Promote(tree, "one")
	check(t, err)

	// The live file and the cached object are already there, so only a new tree needs space.
	free = spare + 1<<20
	manifest.Workload.Image = "next"
	_, err = engine.Prepare(context.Background(), Package{Manifest: manifest})
	check(t, err)

	engine.settings.Free = nil
	manifest.Workload.Image = "system"
	_, err = engine.Prepare(context.Background(), Package{Manifest: manifest})
	check(t, err)
}
