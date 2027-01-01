package files

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/outbound"
)

func permissive() *outbound.Client {
	return outbound.NewClient(func(netip.Addr) bool { return true })
}

func loopbackOnly() *outbound.Client {
	return outbound.NewClient(func(address netip.Addr) bool { return address.IsLoopback() })
}

func fetchInto(t *testing.T, tree *Tree, source, destination, digest string, limit int64, replace bool) error {
	t.Helper()
	staged, err := tree.Fetch(t.Context(), source, destination, digest, limit)
	if err != nil {
		return err
	}
	defer staged.Discard()
	return staged.Commit(replace, nil)
}

func sourceServer(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var requests atomic.Int32
	archive := zipBytes(t, "inside.txt", "zipped content")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		requests.Add(1)
		switch request.URL.Path {
		case "/file.bin":
			_, _ = io.WriteString(w, "remote content")
		case "/folder/name.txt":
			_, _ = io.WriteString(w, "named content")
		case "/other/other.txt":
			_, _ = io.WriteString(w, "other content")
		case "/encoded/a b.txt":
			_, _ = io.WriteString(w, "spaced content")
		case "/redirect":
			http.Redirect(w, request, "/file.bin", http.StatusFound)
		case "/to-private":
			http.Redirect(w, request, "http://10.0.0.1/private", http.StatusFound)
		case "/to-file":
			http.Redirect(w, request, "file:///etc/passwd", http.StatusFound)
		case "/to-credentials":
			http.Redirect(w, request, "http://user:pass@example.com/", http.StatusFound)
		case "/loop":
			http.Redirect(w, request, "/loop", http.StatusFound)
		case "/missing":
			http.NotFound(w, request)
		case "/archive.zip":
			_, _ = w.Write(archive)
		case "/slow":
			w.Header().Set("Content-Length", "1000000")
			w.WriteHeader(http.StatusOK)
			flusher := w.(http.Flusher)
			for index := 0; index < 1000; index++ {
				if _, err := io.WriteString(w, strings.Repeat("x", 1024)); err != nil {
					return
				}
				flusher.Flush()
				select {
				case <-request.Context().Done():
					return
				case <-time.After(20 * time.Millisecond):
				}
			}
		case "/big":
			_, _ = io.WriteString(w, "0123456789")
		case "/chunked":
			flusher := w.(http.Flusher)
			for index := 0; index < 10; index++ {
				_, _ = io.WriteString(w, "ab")
				flusher.Flush()
			}
		default:
			http.NotFound(w, request)
		}
	}))
	t.Cleanup(server.Close)
	return server, &requests
}

func zipBytes(t *testing.T, name, content string) []byte {
	t.Helper()
	var buffer bytes.Buffer
	archive := zip.NewWriter(&buffer)
	member, err := archive.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(member, content); err != nil {
		t.Fatal(err)
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func TestFetchWritesFilesAndFolders(t *testing.T) {
	server, _ := sourceServer(t)
	tree, location := open(t, Options{Fetcher: permissive()})

	if err := tree.Create("downloads"); err != nil {
		t.Fatal(err)
	}
	if err := fetchInto(t, tree, server.URL+"/file.bin", "data.bin", "", 0, false); err != nil {
		t.Fatal(err)
	}
	if get(t, location, "data.bin") != "remote content" {
		t.Error("the fetched content is wrong")
	}
	entry, err := tree.Entry("data.bin")
	if err != nil || entry.Size != int64(len("remote content")) || entry.Kind != "file" {
		t.Errorf("entry = %+v, %v", entry, err)
	}
	sum := sha256.Sum256([]byte("remote content"))
	if entry, err = tree.Entry("data.bin"); err != nil || entry.Size != int64(len("remote content")) {
		t.Fatalf("entry = %+v, %v", entry, err)
	}
	want := hex.EncodeToString(sum[:])

	staged, err := tree.Fetch(t.Context(), server.URL+"/file.bin", "digest.bin", want, 0)
	if err != nil {
		t.Fatal(err)
	}
	if staged.Digest != want {
		t.Errorf("digest = %q", staged.Digest)
	}
	if err := staged.Commit(false, nil); err != nil {
		t.Fatal(err)
	}
	staged.Discard()

	if err := fetchInto(t, tree, server.URL+"/folder/name.txt", "downloads/", "", 0, false); err != nil {
		t.Fatal(err)
	}
	if get(t, location, "downloads/name.txt") != "named content" {
		t.Error("trailing slash did not place the file in the folder")
	}
	if err := fetchInto(t, tree, server.URL+"/other/other.txt", "downloads", "", 0, false); err != nil {
		t.Fatal(err)
	}
	if get(t, location, "downloads/other.txt") != "other content" {
		t.Error("existing folder did not take the address name")
	}
	if err := fetchInto(t, tree, server.URL+"/encoded/a%20b.txt", "", "", 0, false); err != nil {
		t.Fatal(err)
	}
	if get(t, location, "a b.txt") != "spaced content" {
		t.Error("encoded name was not decoded")
	}

	// An archive is stored as it arrived and is never extracted.
	if err := fetchInto(t, tree, server.URL+"/archive.zip", "saved.zip", "", 0, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(location, "inside.txt")); err == nil {
		t.Error("the archive was extracted")
	}
	if get(t, location, "saved.zip") != string(zipBytes(t, "inside.txt", "zipped content")) {
		t.Error("the archive bytes changed")
	}
	leftovers(t, location)
}

func TestFetchChecksCollisionsManagedAndPaths(t *testing.T) {
	server, requests := sourceServer(t)
	tree, location := open(t, Options{
		Fetcher: permissive(),
		Claims:  owning(map[string]bool{"managed.bin": false, "secret.bin": true}),
	})
	put(t, location, "existing.bin", "old")

	want(t, CodeExists, fetchInto(t, tree, server.URL+"/file.bin", "existing.bin", "", 0, false))
	if get(t, location, "existing.bin") != "old" {
		t.Error("replace was not requested and the file changed")
	}
	if err := fetchInto(t, tree, server.URL+"/file.bin", "existing.bin", "", 0, true); err != nil {
		t.Fatal(err)
	}
	if get(t, location, "existing.bin") != "remote content" {
		t.Error("replace did not put the fetched file in place")
	}

	before := requests.Load()
	want(t, CodeManaged, fetchInto(t, tree, server.URL+"/file.bin", "managed.bin", "", 0, false))
	want(t, CodeManaged, fetchInto(t, tree, server.URL+"/file.bin", "secret.bin", "", 0, false))
	if requests.Load() != before {
		t.Error("a managed destination was refused only after contacting the source")
	}
	tree.options.Managed = true
	if err := fetchInto(t, tree, server.URL+"/file.bin", "secret.bin", "", 0, false); err != nil {
		t.Errorf("managed fetch: %v", err)
	}

	for path, code := range map[string]string{
		"../escape.bin":    CodePath,
		"/absolute.bin":    CodePath,
		"missing/folder/x": CodeMissing,
	} {
		want(t, code, fetchInto(t, tree, server.URL+"/file.bin", path, "", 0, false))
	}
	want(t, CodePath, fetchInto(t, tree, server.URL+"/folder/", "", "", 0, false))
	want(t, CodePath, fetchInto(t, tree, server.URL+"/%2e%2e", "", "", 0, false))
	want(t, CodePath, fetchInto(t, tree, server.URL+"/a%2Fb.txt", "", "", 0, false))
	want(t, CodeMissing, fetchInto(t, tree, server.URL+"/file.bin", "absent/", "", 0, false))

	if runtime.GOOS != "windows" {
		put(t, location, "target.bin", "target")
		link(t, filepath.Join(location, "target.bin"), filepath.Join(location, "linked.bin"))
		want(t, CodeLink, fetchInto(t, tree, server.URL+"/file.bin", "linked.bin", "", 0, true))
		if get(t, location, "target.bin") != "target" {
			t.Error("a link destination was followed")
		}
	}
	leftovers(t, location)
}

func TestFetchRefusesHostileAddresses(t *testing.T) {
	server, requests := sourceServer(t)
	strict, _ := open(t, Options{})

	cases := map[string]string{
		server.URL + "/file.bin":                  outbound.CodeForbidden,
		"http://10.0.0.1/file":                    outbound.CodeForbidden,
		"http://169.254.169.254/latest/meta-data": outbound.CodeForbidden,
		"http://100.64.0.1/file":                  outbound.CodeForbidden,
		"http://224.0.0.1/file":                   outbound.CodeForbidden,
		"http://0.0.0.0/file":                     outbound.CodeForbidden,
		"http://[::1]/file":                       outbound.CodeForbidden,
		"http://[::ffff:127.0.0.1]/file":          outbound.CodeForbidden,
		"http://[fe80::1]/file":                   outbound.CodeForbidden,
		"http://[fc00::1]/file":                   outbound.CodeForbidden,
		"file:///etc/passwd":                      outbound.CodeScheme,
		"data:text/plain,hello":                   outbound.CodeScheme,
		"ftp://example.com/file":                  outbound.CodeScheme,
		"http://user:pass@example.com/file":       outbound.CodeCredentials,
		"http://example.com:0/file":               outbound.CodeInvalid,
		"not a url":                               outbound.CodeInvalid,
	}
	for source, code := range cases {
		if err := fetchInto(t, strict, source, "target.bin", "", 0, false); err == nil {
			t.Errorf("%q was fetched", source)
		} else {
			want(t, code, err)
		}
	}
	if requests.Load() != 0 {
		t.Errorf("hostile addresses reached the server %d times", requests.Load())
	}

	client, clientLocation := open(t, Options{Fetcher: loopbackOnly()})
	if err := fetchInto(t, client, server.URL+"/redirect", "redirected.bin", "", 0, false); err != nil {
		t.Errorf("allowed redirect: %v", err)
	}
	if get(t, clientLocation, "redirected.bin") != "remote content" {
		t.Error("the redirect did not fetch the target")
	}
	for path, code := range map[string]string{
		"/to-private": outbound.CodeForbidden, "/to-file": outbound.CodeScheme,
		"/to-credentials": outbound.CodeCredentials, "/loop": outbound.CodeRedirect,
	} {
		err := fetchInto(t, client, server.URL+path, "bad.bin", "", 0, false)
		want(t, code, err)
	}
	want(t, outbound.CodeFailed, fetchInto(t, client, server.URL+"/missing", "missing.bin", "", 0, false))
}

func TestFetchBoundsDigestCancellationAndCleanup(t *testing.T) {
	server, _ := sourceServer(t)
	tree, location := open(t, Options{Fetcher: permissive()})

	want(t, CodeSize, fetchInto(t, tree, server.URL+"/big", "big.bin", "", 5, false))
	want(t, CodeSize, fetchInto(t, tree, server.URL+"/chunked", "big.bin", "", 5, false))
	if _, err := os.Stat(filepath.Join(location, "big.bin")); err == nil {
		t.Error("an oversized file was placed")
	}
	want(t, CodeChanged, fetchInto(t, tree, server.URL+"/file.bin", "digest.bin", strings.Repeat("0", 64), 0, false))

	put(t, location, "keep.bin", "keep")
	ctx, cancel := context.WithCancel(t.Context())
	staged := make(chan error, 1)
	go func() {
		_, err := tree.Fetch(ctx, server.URL+"/slow", "keep.bin", "", 0)
		staged <- err
	}()
	time.Sleep(120 * time.Millisecond)
	cancel()
	select {
	case err := <-staged:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("cancelled fetch: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the cancelled fetch did not stop")
	}
	if get(t, location, "keep.bin") != "keep" {
		t.Error("a cancelled fetch changed the destination")
	}
	leftovers(t, location)

	timed, stop := context.WithTimeout(t.Context(), 150*time.Millisecond)
	defer stop()
	_, err := tree.Fetch(timed, server.URL+"/slow", "slow.bin", "", 0)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("timed out fetch: %v", err)
	}
	if _, err := os.Stat(filepath.Join(location, "slow.bin")); err == nil {
		t.Error("a timed out fetch left a file")
	}
	leftovers(t, location)
}
