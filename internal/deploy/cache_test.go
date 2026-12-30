package deploy

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/vontask/runtime/internal/release"
)

func TestCacheCollapsesConcurrentDownloads(t *testing.T) {
	content := []byte("shared")
	gate := make(chan struct{})
	var downloads atomic.Int32
	cache, err := NewCache(t.TempDir(), 1<<20, func(context.Context, string) (io.ReadCloser, error) {
		downloads.Add(1)
		<-gate

		return io.NopCloser(bytes.NewReader(content)), nil
	})
	check(t, err)

	var group sync.WaitGroup
	for range 20 {
		group.Go(func() {
			object, err := cache.Open(context.Background(), release.HashContent(content), int64(len(content)))
			if err != nil {
				t.Error(err)

				return
			}
			_ = object.Close()
		})
	}
	close(gate)
	group.Wait()
	if downloads.Load() != 1 {
		t.Fatalf("downloads = %d", downloads.Load())
	}
}

func TestCacheSurvivesCancelledLeader(t *testing.T) {
	content := []byte("shared")
	digest := release.HashContent(content)
	started := make(chan struct{}, 2)
	var calls atomic.Int32
	cache, err := NewCache(t.TempDir(), 1<<20, func(ctx context.Context, _ string) (io.ReadCloser, error) {
		if calls.Add(1) == 1 {
			started <- struct{}{}
			<-ctx.Done()

			return nil, ctx.Err()
		}

		return io.NopCloser(bytes.NewReader(content)), nil
	})
	check(t, err)
	leader, cancel := context.WithCancel(context.Background())
	var group sync.WaitGroup
	group.Go(func() {
		if _, err := cache.Open(leader, digest, 6); err == nil {
			t.Error("the cancelled leader succeeded")
		}
	})
	<-started
	group.Go(func() {
		object, err := cache.Open(context.Background(), digest, 6)
		if err != nil {
			t.Error(err)

			return
		}
		_ = object.Close()
	})
	cancel()
	group.Wait()
}

func TestCacheEvictsLeastRecentlyUsed(t *testing.T) {
	directory := t.TempDir()
	objects := source{}
	var digests []string
	for _, text := range []string{"aaaa", "bbbb", "cccc", ""} {
		digest := release.HashContent([]byte(text))
		objects[digest] = []byte(text)
		digests = append(digests, digest)
	}
	check(t, os.WriteFile(filepath.Join(directory, "download-1.part"), []byte("torn"), 0o600))
	cache, err := NewCache(directory, 8, objects.fetch)
	check(t, err)
	ctx := context.Background()
	held, err := cache.Open(ctx, digests[0], 4)
	check(t, err)
	for _, digest := range digests[1:3] {
		object, err := cache.Open(ctx, digest, 4)
		check(t, err)
		check(t, object.Close())
	}
	stored := snapshot(t, directory)
	if len(stored) != 2 || stored[digests[0]] == "" || stored[digests[2]] == "" {
		t.Fatalf("stored = %v", stored)
	}
	check(t, held.Close())

	reopened, err := NewCache(directory, 4, objects.fetch)
	check(t, err)
	if len(snapshot(t, directory)) != 1 {
		t.Fatal("the limit was not applied to existing objects")
	}

	// An empty object that vanished must be downloaded again rather than looked up for ever.
	object, err := reopened.Open(ctx, digests[3], 0)
	check(t, err)
	check(t, object.Close())
	check(t, os.Remove(filepath.Join(directory, digests[3])))
	object, err = reopened.Open(ctx, digests[3], 0)
	check(t, err)
	check(t, object.Close())
}

func TestCorruptCachedObjectIsDownloadedAgain(t *testing.T) {
	w := newWorld(t)
	source := w.pack(map[string]string{"a": "expected", "b": "${password}"})
	for _, file := range source.Manifest.Files {
		object, err := w.cache.Open(context.Background(), file.Digest, file.Size)
		check(t, err)
		check(t, object.Close())
		check(t, os.WriteFile(w.cache.locate(file.Digest), bytes.Repeat([]byte("x"), int(file.Size)), 0o600))
	}
	engine := w.open(nil)
	defer engine.Close()
	tree, err := engine.Prepare(context.Background(), source)
	check(t, err)
	_, err = engine.Promote(tree, "one")
	check(t, err)
	expect(t, w.live(), map[string]string{"a": "expected", "b": "hunter2"})
}
