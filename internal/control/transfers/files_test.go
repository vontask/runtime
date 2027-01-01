package transfers_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
)

func (f *fixture) open(caller *controltest.Caller, node *node, status int, body object) generated.Transfer {
	f.Helper()

	return controltest.Expect[generated.Transfer](
		f, caller, status, post, f.prefix+"/instances/"+node.instance.String()+"/files/transfers", body,
	)
}

// slow restarts an agent with so little speed that a test can interrupt what it does.
func (node *node) slow(pace int64) {
	node.Helper()
	node.stop()

	node.pace = pace

	node.start("")
}

func (f *fixture) read(
	ctx context.Context, server string, caller *controltest.Caller, id uuid.UUID, header map[string]string,
) (*http.Response, error) {
	address := server + "/api/v1" + f.prefix + "/transfers/" + id.String() + "/content"
	request, err := http.NewRequestWithContext(ctx, get, address, nil)

	if err != nil {
		return nil, err
	}

	caller.Authorise(request)

	for name, value := range header {
		request.Header.Set(name, value)
	}

	return http.DefaultClient.Do(request)
}

// gather downloads as a browser does. It continues with a range whenever the connection breaks or a server is away.
func (f *fixture) gather(server func() string, id uuid.UUID, reached func(count int)) []byte {
	f.Helper()

	var content []byte
	var tag string

	for limit := time.Now().Add(3 * time.Minute); time.Now().Before(limit); time.Sleep(100 * time.Millisecond) {
		header := map[string]string{}

		if len(content) > 0 {
			header = map[string]string{"Range": fmt.Sprintf("bytes=%d-", len(content)), "If-Range": tag}
		}

		response, err := f.read(f.Context(), server(), f.root, id, header)

		if err != nil {
			continue
		}

		if response.StatusCode != http.StatusOK && response.StatusCode != http.StatusPartialContent {
			status, code := answer(response, nil)

			if status < 500 && status != http.StatusTooManyRequests {
				f.Fatalf("after %d bytes the server returned %d %s", len(content), status, code)
			}

			continue
		}

		if len(content) > 0 && response.StatusCode != http.StatusPartialContent {
			f.Fatal("the range was ignored")
		}

		tag = response.Header.Get("ETag")
		buffer := make([]byte, 1<<20)

		for err == nil {
			var count int

			count, err = response.Body.Read(buffer)
			content = append(content, buffer[:count]...)
			reached(len(content))
		}

		_ = response.Body.Close()

		if errors.Is(err, io.EOF) {
			return content
		}
	}

	f.Fatalf("only %d bytes arrived", len(content))

	return nil
}

// supply sends the parts of an upload until the file is in place. Each part is repeated on its own, because the agent
// may lose some while the server lets others wait until the agent asks for them.
func (f *fixture) supply(server func() string, id uuid.UUID, content []byte) {
	f.Helper()

	var working sync.WaitGroup
	var complete atomic.Bool

	const received = "SELECT count(*) FROM transfers WHERE id = $1 AND (received = size OR finished_at IS NOT NULL)"

	limit := time.Now().Add(3 * time.Minute)

	for offset := 0; offset < len(content); offset += partSize {
		part := content[offset:min(offset+partSize, len(content))]

		working.Go(func() {
			for ; !complete.Load() && time.Now().Before(limit); time.Sleep(100 * time.Millisecond) {
				f.write(server(), f.root, id, int64(offset), digest(part), int64(len(part)), bytes.NewReader(part))

				if f.count(received, id) == 1 {
					complete.Store(true)
				}
			}
		})
	}

	working.Wait()

	if !complete.Load() {
		f.Error("the upload did not get through")
	}
}

func TestUploadSurvivesEveryInterruption(t *testing.T) {
	f := newFixture(t)
	node := f.place("node", f.control.URL, 0, 0)
	content := generate(1, 6*partSize+17)
	body := object{
		"direction": "upload", "path": "world.dat", "size": len(content), "digest": digest(content),
	}

	node.slow(12 << 20)

	begun := f.open(f.root, node, 201, body)

	var mutex sync.Mutex

	address := f.control.URL
	server := func() string {
		mutex.Lock()
		defer mutex.Unlock()

		return address
	}

	var sending sync.WaitGroup

	sending.Go(func() { f.supply(server, begun.ID, content) })

	received := int64(0)
	advance := func(reason string) {
		t.Helper()
		t.Logf("waiting for progress %s, with %d of %d bytes", reason, received, len(content))
		f.await("progress "+reason, 2*time.Minute, func() bool { return f.show(begun.ID).Received > received })
		received = f.show(begun.ID).Received
	}

	advance("at the beginning")
	node.line.sever()
	advance("after the connection broke")
	node.stop()
	node.start("")
	advance("after the agent restarted")

	// Choosing the same file again finds the same upload.
	if again := f.open(f.root, node, 200, body); again.ID != begun.ID {
		t.Fatalf("a second upload was begun: %s", again.ID)
	}

	next := f.join()

	node.line.lead(next.URL)
	node.line.sever()
	mutex.Lock()

	address = next.URL

	mutex.Unlock()
	f.control.Server.Close()
	sending.Wait()
	f.reach(begun.ID, "succeeded", 2*time.Minute)
	f.verify(node, "world.dat", content)
	f.vacant(node)

	for _, action := range []string{"file.change_requested", "file.uploaded"} {
		if count := f.recorded(node, begun.ID, action); count != 1 {
			t.Errorf("%s was audited %d times", action, count)
		}
	}
}

// recorded returns how many records about a file name a transfer.
func (f *fixture) recorded(node *node, id uuid.UUID, action string) int {
	f.Helper()

	return f.count(
		"SELECT count(*) FROM audits WHERE resource_id = $1 AND action = $2 AND details->>'transferId' = $3",
		node.instance.String(), action, id.String(),
	)
}

func TestDownloadSurvivesEveryInterruption(t *testing.T) {
	f := newFixture(t)
	node := f.place("node", f.control.URL, 0, 0)
	content := generate(2, 6*partSize+17)

	check(t, os.WriteFile(node.path("world.dat"), content, 0o600))
	node.slow(20 << 20)

	begun := f.open(f.root, node, 201, object{"direction": "download", "path": "world.dat"})
	front := connect(t, f.control.URL, 0, 0)
	step := 0

	found := f.gather(func() string { return front.URL }, begun.ID, func(count int) {
		switch {
		case step == 0 && count > partSize/2:
			step++
			front.sever()
		case step == 1 && count > 2*partSize:
			step++
			node.stop()
			node.start("")
		case step == 2 && count > 4*partSize:
			step++

			next := f.join()

			front.lead(next.URL)
			node.line.lead(next.URL)
			node.line.sever()
			front.sever()
			f.control.Server.Close()
		}
	})

	if step != 3 || !bytes.Equal(found, content) {
		t.Fatalf("%d interruptions, %d bytes", step, len(found))
	}

	// Nobody completes it, as when a browser saves the file, so it ends once the client has been silent for a while.
	ended := f.reach(begun.ID, "succeeded", 3*time.Minute)

	if ended.Digest == nil || *ended.Digest != digest(content) {
		t.Errorf("transfer = %+v", ended)
	}

	if count := f.recorded(node, begun.ID, "file.downloaded"); count != 1 {
		t.Errorf("the download was audited %d times", count)
	}

	f.vacant(node)
}

func TestDownloadAnswersRanges(t *testing.T) {
	f := newFixture(t)
	node := f.place("node", f.control.URL, 0, 0)
	content := generate(3, 2*partSize+100)

	check(t, os.WriteFile(node.path("world.dat"), content, 0o600))

	begun := f.open(f.root, node, 201, object{"direction": "download", "path": "world.dat"})
	size := len(content)

	for asked, want := range map[string]struct{ start, end, status int }{
		"":                        {0, size, 200},
		"bytes=0-9":               {0, 10, 206},
		"bytes=16777210-16777230": {16777210, 16777231, 206},
		"bytes=-7":                {size - 7, size, 206},
		"bytes=33554432-":         {2 * partSize, size, 206},
		"bytes=16777216-33554431": {partSize, 2 * partSize, 206},
		"bytes=1-2,5-6":           {0, size, 200},
		"bytes=99999999-":         {0, 0, 416},
	} {
		response, err := f.read(t.Context(), f.control.URL, f.root, begun.ID, map[string]string{"Range": asked})
		check(t, err)

		body, err := io.ReadAll(response.Body)
		check(t, errors.Join(err, response.Body.Close()))

		if response.StatusCode != want.status {
			t.Errorf("%q returned %d: %.200s", asked, response.StatusCode, body)

			continue
		}

		if want.status == 416 {
			if limits := response.Header.Get("Content-Range"); limits != fmt.Sprintf("bytes */%d", size) {
				t.Errorf("%q named %q", asked, limits)
			}

			continue
		}

		if !bytes.Equal(body, content[want.start:want.end]) || response.Header.Get("ETag") == "" {
			t.Errorf("%q returned %d other bytes", asked, len(body))
		}

		whole := want.status == 206 && want.start%partSize == 0 && (want.end-want.start == partSize || want.start == 2*partSize)

		if sum := response.Header.Get(protocol.HeaderDigest); (sum != "") != whole ||
			(whole && sum != protocol.FormatDigest(digest(body))) {
			t.Errorf("%q has the digest %q", asked, sum)
		}
	}

	// A condition that no longer holds leads to all of the content.
	response, err := f.read(t.Context(), f.control.URL, f.root, begun.ID, map[string]string{
		"Range": "bytes=5-", "If-Range": `"another"`,
	})
	check(t, err)
	_, err = io.Copy(io.Discard, response.Body)
	check(t, errors.Join(err, response.Body.Close()))

	if response.StatusCode != 200 {
		t.Errorf("the outdated condition returned %d", response.StatusCode)
	}

	// The client says what it received, and the source has the last word.
	f.expect(f.root, 200, post, "/transfers/"+begun.ID.String()+"/complete", object{"digest": digest(content)})
	f.reach(begun.ID, "succeeded", time.Second)

	wrong := f.open(f.root, node, 201, object{"direction": "download", "path": "world.dat"})
	f.gather(func() string { return f.control.URL }, wrong.ID, func(int) {})
	f.expect(f.root, 422, post, "/transfers/"+wrong.ID.String()+"/complete", object{"digest": digest(nil)})
	f.reach(wrong.ID, "failed", time.Second)
	f.vacant(node)
}

func TestWrongDigestsAreRefused(t *testing.T) {
	f := newFixture(t)
	node := f.place("node", f.control.URL, 0, 0)
	content := generate(4, partSize+5)
	body := object{"direction": "upload", "path": "world.dat", "size": len(content), "digest": digest(nil)}
	begun := f.open(f.root, node, 201, body)
	last := content[partSize:]

	status, code := f.write(f.control.URL, f.root, begun.ID, partSize, digest(content), 5, bytes.NewReader(last))

	if status != 422 || code != "part_mismatch" {
		t.Errorf("a damaged part returned %d %s", status, code)
	}

	f.supply(func() string { return f.control.URL }, begun.ID, content)

	if found := f.reach(begun.ID, "failed", time.Minute); found.Code == nil || *found.Code != "digest_mismatch" {
		t.Errorf("transfer = %+v", found)
	}

	if _, err := os.Stat(node.path("world.dat")); err == nil {
		t.Error("content with another digest was put in place")
	}

	f.vacant(node)
}

func TestLostPermissionStopsFileTransfers(t *testing.T) {
	f := newFixture(t)
	node := f.place("node", f.control.URL, 0, 0)
	content := generate(5, 8*partSize)

	check(t, os.WriteFile(node.path("world.dat"), content, 0o600))
	node.slow(8 << 20)

	worker, grant := f.member("worker", "operator", f.workspace.RootScopeID)
	up := f.open(worker, node, 201, object{
		"direction": "upload", "path": "copy.dat", "size": len(content), "digest": digest(content),
	})
	down := f.open(worker, node, 201, object{"direction": "download", "path": "world.dat"})

	response, err := f.read(t.Context(), f.control.URL, worker, down.ID, nil)
	check(t, err)

	defer response.Body.Close()

	_, err = io.ReadFull(response.Body, make([]byte, 1<<20))
	check(t, err)
	f.expect(f.root, 204, remove, "/grants/"+grant.String(), nil)

	if count, err := io.Copy(io.Discard, response.Body); err == nil {
		t.Errorf("%d more bytes were sent as if nothing had happened", count)
	}

	part := content[:partSize]

	if status, _ := f.write(
		f.control.URL, worker, up.ID, 0, digest(part), partSize, bytes.NewReader(part),
	); status == 200 {
		t.Error("a part was accepted without permission")
	}

	for _, id := range []uuid.UUID{up.ID, down.ID} {
		if found := f.reach(id, "cancelled", 40*time.Second); found.Code == nil || *found.Code != "forbidden" {
			t.Errorf("transfer = %+v", found)
		}
	}

	f.vacant(node)
}

func TestFileTransfersStayInside(t *testing.T) {
	f := newFixture(t)
	node := f.place("node", f.control.URL, 0, 0)
	outside := t.TempDir()

	check(t, os.WriteFile(filepath.Join(outside, "secret"), []byte("OUTSIDE"), 0o600))

	for _, path := range []string{"../secret", "/etc/passwd", "a/../../b"} {
		f.expect(f.root, 422, post, "/instances/"+node.instance.String()+"/files/transfers",
			object{"direction": "download", "path": path})
	}

	err := os.Symlink(outside, node.path("link"))

	if err != nil && runtime.GOOS == "windows" {
		// Windows lets everyone create junctions, but not symbolic links.
		target := filepath.FromSlash(outside)

		err = exec.CommandContext(t.Context(), "cmd", "/c", "mklink", "/J", node.path("link"), target).Run()
	}

	check(t, err)

	for _, body := range []object{
		{"direction": "download", "path": "link/secret"},
		{"direction": "download", "path": "link/secret", "snapshot": true},
		{"direction": "download", "path": "link", "archive": true},
		{"direction": "upload", "path": "link/new", "size": 3, "digest": digest([]byte("new"))},
	} {
		begun := f.open(f.root, node, 201, body)

		// The agent looks at the destination once there is something to receive.
		if body["direction"] == "upload" {
			_, _ = f.write(f.control.URL, f.root, begun.ID, 0, digest([]byte("new")), 3, strings.NewReader("new"))
		}

		f.reach(begun.ID, "failed", time.Minute)
	}

	entries, err := os.ReadDir(outside)
	check(t, err)

	if len(entries) != 1 {
		t.Errorf("something was written outside: %v", entries)
	}

	f.vacant(node)
}

func TestChangingFilesNeedASnapshot(t *testing.T) {
	f := newFixture(t)
	node := f.place("node", f.control.URL, 0, 0)
	content := generate(6, 6*partSize)

	check(t, os.WriteFile(node.path("server.log"), content, 0o600))
	node.slow(16 << 20)

	grow := func() {
		file, err := os.OpenFile(node.path("server.log"), os.O_APPEND|os.O_WRONLY, 0)
		check(t, err)
		_, err = file.WriteString("another line\n")
		check(t, errors.Join(err, file.Close()))
	}

	plain := f.open(f.root, node, 201, object{"direction": "download", "path": "server.log"})
	response, err := f.read(t.Context(), f.control.URL, f.root, plain.ID, nil)
	check(t, err)
	_, err = io.ReadFull(response.Body, make([]byte, 1<<20))
	check(t, err)
	grow()

	if _, err := io.Copy(io.Discard, response.Body); err == nil {
		t.Error("a mixture of two versions was delivered whole")
	}

	_ = response.Body.Close()

	if found := f.reach(plain.ID, "failed", time.Minute); found.Code == nil || *found.Code != "source_changed" {
		t.Errorf("transfer = %+v", found)
	}

	current, err := os.ReadFile(node.path("server.log"))
	check(t, err)

	kept := f.open(f.root, node, 201, object{"direction": "download", "path": "server.log", "snapshot": true})

	f.await("the copy", time.Minute, func() bool { return f.show(kept.ID).PartSize != nil })

	changed := false

	found := f.gather(func() string { return f.control.URL }, kept.ID, func(count int) {
		if !changed {
			changed = true
			grow()
			node.stop()
			node.start("")
		}
	})

	if !bytes.Equal(found, current) {
		t.Errorf("the copy has %d bytes instead of %d", len(found), len(current))
	}

	f.expect(f.root, 200, post, "/transfers/"+kept.ID.String()+"/complete", object{"digest": digest(current)})
	f.vacant(node)
}

func TestFolderArrivesAsAnArchive(t *testing.T) {
	f := newFixture(t)
	node := f.place("node", f.control.URL, 0, 0)
	want := map[string][]byte{
		"world/region/a.bin": generate(7, 3*partSize), "world/region/b.bin": generate(8, 2*partSize+3),
		"world/level.dat": []byte("level"),
	}

	for name, content := range want {
		check(t, os.MkdirAll(filepath.Dir(node.path(name)), 0o755))
		check(t, os.WriteFile(node.path(name), content, 0o600))
	}

	node.slow(16 << 20)

	begun := f.open(f.root, node, 201, object{"direction": "download", "path": "world", "archive": true})

	// The size is unknown, so a client that wants to be able to continue asks for one part after the other.
	var content []byte

	restarted := false

	for limit := time.Now().Add(3 * time.Minute); time.Now().Before(limit); {
		response, err := f.read(t.Context(), f.control.URL, f.root, begun.ID, map[string]string{
			"Range": fmt.Sprintf("bytes=%d-%d", len(content), len(content)+partSize-1),
		})
		check(t, err)

		if response.StatusCode == http.StatusRequestedRangeNotSatisfiable {
			_ = response.Body.Close()

			break
		}

		if response.StatusCode != http.StatusPartialContent {
			status, code := answer(response, nil)

			if status < 500 {
				t.Fatalf("after %d bytes the server returned %d %s", len(content), status, code)
			}

			time.Sleep(100 * time.Millisecond)

			continue
		}

		part, err := io.ReadAll(response.Body)
		_ = response.Body.Close()

		if err != nil {
			continue
		}

		if response.Header.Get(protocol.HeaderDigest) != protocol.FormatDigest(digest(part)) {
			t.Fatal("a part has no valid digest")
		}

		content = append(content, part...)

		if !restarted && len(content) >= 2*partSize {
			restarted = true
			node.stop()
			node.start("")
		}

		if strings.HasSuffix(response.Header.Get("Content-Range"), fmt.Sprintf("/%d", len(content))) {
			break
		}
	}

	f.expect(f.root, 200, post, "/transfers/"+begun.ID.String()+"/complete", object{"digest": digest(content)})
	f.vacant(node)

	compressed, err := gzip.NewReader(bytes.NewReader(content))
	check(t, err)

	archive := tar.NewReader(compressed)
	found := 0

	for {
		header, err := archive.Next()

		if errors.Is(err, io.EOF) {
			break
		}

		check(t, err)

		if header.Typeflag == tar.TypeDir {
			continue
		}

		body, err := io.ReadAll(archive)
		check(t, err)

		if !bytes.Equal(body, want[header.Name]) {
			t.Errorf("%s differs", header.Name)
		}

		found++
	}

	if found != len(want) || !restarted {
		t.Errorf("%d files, restarted %v", found, restarted)
	}
}

func TestTransfersCanBeFiltered(t *testing.T) {
	f := newFixture(t)
	node := f.place("node", f.control.URL, 0, 0)
	other := f.place("other", f.control.URL, 0, 0)
	body := object{"direction": "upload", "path": "a", "size": 3, "digest": digest([]byte("abc"))}
	first, second := f.open(f.root, node, 201, body), f.open(f.root, other, 201, body)

	f.expect(f.root, 200, post, "/transfers/"+second.ID.String()+"/pause", nil)

	for query, want := range map[string][]uuid.UUID{
		"":                                       {second.ID, first.ID},
		"?state=paused":                          {second.ID},
		"?state=paused&state=waiting":            {second.ID, first.ID},
		"?state=failed":                          {},
		"?instanceId=" + node.instance.String():  {first.ID},
		"?instanceId=" + other.instance.String(): {second.ID},
	} {
		page := controltest.Expect[generated.TransferPage](t, f.root, 200, get, f.prefix+"/transfers"+query, nil)
		found := []uuid.UUID{}

		for _, item := range page.Items {
			found = append(found, item.ID)
		}

		if fmt.Sprint(found) != fmt.Sprint(want) {
			t.Errorf("%q lists %v instead of %v", query, found, want)
		}
	}
}

const (
	// largeFlag also moves a very large file, which needs 17 GiB in the temporary directory.
	largeFlag = "RUNTIME_TEST_LARGE_FILES"

	// largeSize is above the 16 GiB that a file session once allowed at most.
	largeSize = 17<<30 + 12345

	// largeMemory is what one transfer may add to the heap of a server, an agent, and this client.
	largeMemory = 192 << 20
)

// pattern is content of any size that differs in every block.
type pattern struct{ size int64 }

// ReadAt returns the same bytes at an offset however the content is divided.
func (pattern pattern) ReadAt(target []byte, offset int64) (int, error) {
	const block = 512

	count := int(min(int64(len(target)), pattern.size-offset))
	number := make([]byte, 8)

	clear(target[:count])

	for start := offset - offset%block; start < offset+int64(count); start += block {
		binary.LittleEndian.PutUint64(number, uint64(start)+1)

		if start < offset {
			copy(target[:count], number[min(offset-start, 8):])
		} else {
			copy(target[start-offset:count], number)
		}
	}

	if count < len(target) {
		return count, io.EOF
	}

	return count, nil
}

func TestLargeFileTravelsInParts(t *testing.T) {
	if os.Getenv(largeFlag) == "" {
		t.Skip("set " + largeFlag + "=1 to move a very large file")
	}

	f := newFixture(t)
	node := f.place("node", f.control.URL, 0, 0)

	file := pattern{largeSize}
	whole := sha256.New()
	_, err := io.Copy(whole, io.NewSectionReader(file, 0, largeSize))
	check(t, err)

	sum := hex.EncodeToString(whole.Sum(nil))
	watch := func() func() uint64 {
		runtime.GC()

		var before runtime.MemStats

		runtime.ReadMemStats(&before)

		done, result := make(chan struct{}), make(chan uint64)

		go func() {
			highest := before.HeapInuse

			for {
				select {
				case <-done:
					result <- highest - before.HeapInuse

					return
				case <-time.After(50 * time.Millisecond):
				}

				var now runtime.MemStats

				runtime.ReadMemStats(&now)
				highest = max(highest, now.HeapInuse)
			}
		}()

		return func() uint64 {
			close(done)

			return <-result
		}
	}

	begun := f.open(f.root, node, 201, object{
		"direction": "upload", "path": "large.bin", "size": int64(largeSize), "digest": sum,
	})
	stop := watch()
	began := time.Now()
	places := make(chan struct{}, 4)

	var sending sync.WaitGroup

	for offset := int64(0); offset < largeSize; offset += *begun.PartSize {
		places <- struct{}{}

		sending.Go(func() {
			defer func() { <-places }()

			size := min(*begun.PartSize, largeSize-offset)
			single := sha256.New()
			_, _ = io.Copy(single, io.NewSectionReader(file, offset, size))
			part := hex.EncodeToString(single.Sum(nil))

			for range 5 {
				if status, _ := f.write(
					f.control.URL, f.root, begun.ID, offset, part, size, io.NewSectionReader(file, offset, size),
				); status == 200 {
					return
				}
			}

			t.Errorf("the part at %d was refused", offset)
		})
	}

	sending.Wait()
	f.reach(begun.ID, "succeeded", 5*time.Minute)

	if growth := stop(); growth > largeMemory {
		t.Errorf("upload: the heap grew by %d bytes", growth)
	}

	t.Logf("upload: %.1f MB/s", largeSize/time.Since(began).Seconds()/1e6)

	down := f.open(f.root, node, 201, object{"direction": "download", "path": "large.bin"})
	stop, began = watch(), time.Now()
	response, err := f.read(t.Context(), f.control.URL, f.root, down.ID, nil)
	check(t, err)

	defer response.Body.Close()

	received := sha256.New()
	count, err := io.Copy(received, response.Body)
	check(t, err)

	if growth := stop(); growth > largeMemory {
		t.Errorf("download: the heap grew by %d bytes", growth)
	}

	t.Logf("download: %.1f MB/s", largeSize/time.Since(began).Seconds()/1e6)

	if count != largeSize || hex.EncodeToString(received.Sum(nil)) != sum {
		t.Errorf("%d bytes arrived", count)
	}
}
