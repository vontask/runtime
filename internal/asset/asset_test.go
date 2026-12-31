package asset_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/asset"
	"github.com/vontask/runtime/internal/asset/assettest"
)

const partSize = 5 << 20

func generate(size int) []byte {
	content := make([]byte, size)
	_, _ = rand.NewChaCha8([32]byte{1}).Read(content)

	return content
}

func check(t *testing.T, err error) {
	t.Helper()

	if err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, store asset.Store, key string, offset int64) []byte {
	t.Helper()

	body, err := store.Open(context.Background(), key, offset)
	check(t, err)

	defer body.Close()

	content, err := io.ReadAll(body)
	check(t, err)

	return content
}

// exercise covers what every store promises, including repeated parts, a lost response, and repeated deletion.
func exercise(t *testing.T, store asset.Store) string {
	ctx := context.Background()
	content := generate(partSize + 1000)
	key := "workspace/ab/abcdef/object"

	if _, err := store.Open(ctx, key, 0); !errors.Is(err, asset.ErrMissing) {
		t.Fatalf("err = %v", err)
	}

	session, err := store.Begin(ctx, key)
	check(t, err)

	first := asset.Part{Key: key, Session: session, Number: 1}
	_, err = store.Write(ctx, first, make([]byte, partSize))
	check(t, err)
	one, err := store.Write(ctx, first, content[:partSize])
	check(t, err)

	second := asset.Part{Key: key, Session: session, Number: 2, Offset: partSize}
	rest := content[partSize:]
	stream := func(digest string) (string, error) {
		// Hiding the other methods makes sure that the store does not read the part twice.
		return store.Stream(ctx, second, int64(len(rest)), digest, struct{ io.Reader }{bytes.NewReader(rest)})
	}

	// A local store leaves this check to its caller.
	if _, remote := store.(*asset.Remote); remote {
		if _, err := stream(strings.Repeat("ab", 32)); err == nil {
			t.Fatal("a part with another digest was accepted")
		}
	}

	_, err = stream("")
	check(t, err)
	sum := sha256.Sum256(rest)
	two, err := stream(hex.EncodeToString(sum[:]))
	check(t, err)

	if _, err := store.Open(ctx, key, 0); !errors.Is(err, asset.ErrMissing) {
		t.Fatal("an unfinished object is visible")
	}

	whole := asset.Whole{Key: key, Session: session, Tags: []string{one, two}, Size: int64(len(content))}
	check(t, store.Finish(ctx, whole))
	check(t, store.Finish(ctx, whole))

	if !bytes.Equal(read(t, store, key, 0), content) || !bytes.Equal(read(t, store, key, partSize-5), content[partSize-5:]) {
		t.Fatal("the stored content differs")
	}

	return key
}

func TestLocalStore(t *testing.T) {
	directory := t.TempDir()
	store, err := asset.NewLocal(directory)
	check(t, err)

	key := exercise(t, store)

	if address, err := store.Locate(context.Background(), key, "x.jar"); err != nil || address != "" {
		t.Fatalf("address = %q, %v", address, err)
	}

	check(t, store.Discard(context.Background(), key))
	check(t, store.Discard(context.Background(), key))

	forget(t, store, func(key string) asset.Part { return asset.Part{Key: key, Number: 1} })

	check(t, filepath.WalkDir(directory, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			t.Errorf("%s was left behind", path)
		}

		return err
	}))
}

func TestLocalStoreSurvivesTornWrites(t *testing.T) {
	directory := t.TempDir()
	store, err := asset.NewLocal(directory)
	check(t, err)

	ctx := context.Background()
	key := "workspace/ab/abcdef/object"
	_, err = store.Write(ctx, asset.Part{Key: key, Number: 1}, []byte("whole"))
	check(t, err)

	if err := store.Finish(ctx, asset.Whole{Key: key, Size: 6}); err == nil {
		t.Fatal("an incomplete object was published")
	}

	// A crash during a later part leaves bytes that were never recorded.
	file, err := os.OpenFile(filepath.Join(directory, "staging", "object"), os.O_APPEND|os.O_WRONLY, 0)
	check(t, err)
	_, err = file.WriteString("torn")
	check(t, err)
	check(t, file.Close())

	check(t, store.Finish(ctx, asset.Whole{Key: key, Size: 5}))

	if content := read(t, store, key, 0); string(content) != "whole" {
		t.Fatalf("content = %q", content)
	}
}

// startStores runs every S3-compatible server that the compatibility table claims, each with an empty bucket.
func startStores(t *testing.T) map[string]asset.Access {
	t.Helper()

	garage := assettest.StartGarage(t)

	garage.Bucket(t, "assets")

	access := garage.Key(t, "assets", "read", "write")
	access.Prefix = "runtime"

	return map[string]asset.Access{"Versity Gateway": assettest.Start(t, ""), "Garage": access}
}

func TestRemoteStore(t *testing.T) {
	for name, access := range startStores(t) {
		t.Run(name, func(t *testing.T) {
			testRemote(t, access)
		})
	}
}

func testRemote(t *testing.T, access asset.Access) {
	store := asset.NewRemote(access)
	ctx := context.Background()
	key := exercise(t, store)

	address, err := store.Locate(ctx, key, "plugin.jar")
	check(t, err)

	if strings.Contains(address, access.Secret) {
		t.Fatal("the address contains the secret key")
	}

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	check(t, err)
	request.Header.Set("Range", "bytes=5242880-")
	response, err := http.DefaultClient.Do(request)
	check(t, err)

	defer response.Body.Close()

	content, err := io.ReadAll(response.Body)
	check(t, err)

	if response.StatusCode != http.StatusPartialContent || len(content) != 1000 {
		t.Fatalf("status = %d, length = %d", response.StatusCode, len(content))
	}

	// Some stores name the file only in a complete answer, which is where a browser takes the name from.
	complete, err := http.Get(address)
	check(t, err)
	_ = complete.Body.Close()

	if value := complete.Header.Get("Content-Disposition"); !strings.Contains(value, "plugin.jar") {
		t.Fatalf("disposition = %q", value)
	}

	for _, changed := range []string{
		strings.Replace(address, "abcdef", "abcdee", 1), address[:strings.Index(address, "?")],
	} {
		refused, err := http.Get(changed)
		check(t, err)
		_ = refused.Body.Close()

		if refused.StatusCode < http.StatusBadRequest || refused.StatusCode >= http.StatusInternalServerError {
			t.Errorf("an address that was not signed returned %d", refused.StatusCode)
		}
	}

	check(t, store.Discard(ctx, key))
	check(t, store.Discard(ctx, key))

	if _, err := store.Open(ctx, key, 0); !errors.Is(err, asset.ErrMissing) {
		t.Fatalf("err = %v", err)
	}

	// Discarding an unfinished upload must invalidate its session, or its parts would be stored for ever.
	session, err := store.Begin(ctx, key)
	check(t, err)
	part := asset.Part{Key: key, Session: session, Number: 1}
	_, err = store.Write(ctx, part, []byte("part"))
	check(t, err)
	check(t, store.Discard(ctx, key))

	if _, err := store.Write(ctx, part, []byte("part")); err == nil {
		t.Fatal("the discarded upload still accepts parts")
	}

	forget(t, store, func(key string) asset.Part {
		session, err := store.Begin(ctx, key)
		check(t, err)

		return asset.Part{Key: key, Session: session, Number: 1}
	})
}

// forget checks that a sweep ends only old uploads that nobody owns.
func forget(t *testing.T, store asset.Store, begin func(key string) asset.Part) {
	t.Helper()

	ctx := context.Background()
	folder := uuid.NewString() + "/ab/" + strings.Repeat("ab", 32) + "/"
	name := uuid.NewString()
	kept, lost := begin(folder+name), begin(folder+uuid.NewString())

	for _, part := range []asset.Part{kept, lost} {
		_, err := store.Write(ctx, part, []byte("part"))
		check(t, err)
	}

	owned := func(_ context.Context, found string) (bool, error) { return found == name, nil }

	if count, err := store.Sweep(ctx, "", time.Now().Add(-time.Hour), owned); err != nil || count != 0 {
		t.Fatalf("a sweep ended %d recent uploads: %v", count, err)
	}

	if count, err := store.Sweep(ctx, "", time.Now().Add(time.Hour), owned); err != nil || count != 1 {
		t.Fatalf("a sweep ended %d uploads: %v", count, err)
	}

	tag, err := store.Write(ctx, kept, []byte("part"))
	check(t, err)
	check(t, store.Finish(ctx, asset.Whole{Key: kept.Key, Session: kept.Session, Tags: []string{tag}, Size: 4}))
	check(t, store.Discard(ctx, kept.Key))

	if lost.Session != "" {
		if _, err := store.Write(ctx, lost, []byte("part")); err == nil {
			t.Fatal("the upload that was ended still accepts parts")
		}
	}
}
