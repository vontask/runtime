package agent

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/client"
)

// testImages remembers the images that this package pulled, so cleanup can remove them after all tests.
var testImages struct {
	mutex  sync.Mutex
	pulled map[string]bool
}

// acquireTestImage makes an image available for a test, pulling it at most once and remembering it for final cleanup.
func acquireTestImage(ctx context.Context, engine *client.Client, image string, prune bool) error {
	testImages.mutex.Lock()
	defer testImages.mutex.Unlock()

	if _, err := engine.ImageInspect(ctx, image); err == nil {
		return nil
	} else if !errdefs.IsNotFound(err) {
		return err
	}

	response, err := engine.ImagePull(ctx, image, client.ImagePullOptions{})
	if err != nil {
		return err
	}

	if err := response.Wait(ctx); err != nil {
		return err
	}

	if testImages.pulled == nil {
		testImages.pulled = map[string]bool{}
	}

	testImages.pulled[image] = testImages.pulled[image] || prune

	return nil
}

// ensureTestImage fails the test when the shared image cannot be made available.
func ensureTestImage(t testing.TB, ctx context.Context, engine *client.Client, image string) {
	t.Helper()

	if err := acquireTestImage(ctx, engine, image, true); err != nil {
		t.Fatalf("image %s: %v", image, err)
	}
}

// cleanupTestImages removes the images that the package pulled, leaving images that were already present alone.
func cleanupTestImages() {
	testImages.mutex.Lock()

	pulled := testImages.pulled

	testImages.pulled = nil

	testImages.mutex.Unlock()

	if len(pulled) == 0 {
		return
	}

	docker, err := NewDocker(testRanges, "")

	if err != nil {
		return
	}

	defer docker.Close()

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)

	defer cancel()

	for image, prune := range pulled {
		_, _ = docker.engine.ImageRemove(ctx, image, client.ImageRemoveOptions{PruneChildren: prune})
	}
}
