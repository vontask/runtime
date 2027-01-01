package transfers_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptrace"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/asset/assettest"
	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/settings"
	"github.com/vontask/runtime/internal/protocol"
)

// staged returns how many files uploads have left in storage.
func (f *fixture) staged() int {
	f.Helper()

	found, err := filepath.Glob(filepath.Join(f.storage, "staging", "*"))
	check(f, err)

	return len(found)
}

// send uploads every part of the content that is missing, as many at once as asked.
func (f *fixture) send(server string, id uuid.UUID, content []byte, from int64, parallel int) {
	f.Helper()

	offsets := make(chan int64, len(content)/partSize+1)

	for offset := from; offset < int64(len(content)); offset += partSize {
		offsets <- offset
	}

	close(offsets)

	var senders sync.WaitGroup

	for range parallel {
		senders.Go(func() {
			for offset := range offsets {
				part := content[offset:min(offset+partSize, int64(len(content)))]
				status, code := f.write(server, f.root, id, offset, digest(part), int64(len(part)), bytes.NewReader(part))

				if status != 200 {
					f.Errorf("the part at %d returned %d %s", offset, status, code)
				}
			}
		})
	}

	senders.Wait()
}

func (f *fixture) complete(server string, id uuid.UUID) (int, string) {
	address := server + "/api/v1" + f.prefix + "/uploads/" + id.String() + "/complete"
	request, err := http.NewRequestWithContext(f.Context(), post, address, nil)

	if err != nil {
		return 0, err.Error()
	}

	f.root.Authorise(request)

	return answer(http.DefaultClient.Do(request))
}

func TestPartsMayArriveTogetherAndTwice(t *testing.T) {
	f := newFixture(t)
	far := f.join()
	content := generate(1, 5*partSize+99)
	id := f.upload(f.root, f.workspace.RootScopeID, "world.zip", digest(content), int64(len(content)))
	first := content[:partSize]

	// A damaged part leaves the transfer as it was.
	damaged := bytes.Clone(first)
	damaged[partSize/2]++

	if status, code := f.write(f.control.URL, f.root, id, 0, digest(first), partSize, bytes.NewReader(damaged)); status != 422 || code != "part_mismatch" {
		t.Fatalf("a damaged part returned %d %s", status, code)
	}

	if found := f.show(id); found.Received != 0 {
		t.Fatalf("received = %d", found.Received)
	}

	// Two servers receive the same parts at the same time, so each part arrives twice and in any order.
	var senders sync.WaitGroup

	senders.Go(func() { f.send(f.control.URL, id, content, 0, 4) })
	senders.Go(func() { f.send(far.URL, id, content, 0, 4) })
	senders.Wait()

	if parts := f.count("SELECT count(*) FROM transfer_parts WHERE transfer_id = $1", id); parts != 6 {
		t.Fatalf("parts = %d", parts)
	}

	statuses := make([]int, 6)

	for index := range statuses {
		senders.Go(func() {
			server := []string{f.control.URL, far.URL}[index%2]
			statuses[index], _ = f.complete(server, id)
		})
	}

	senders.Wait()

	for _, status := range statuses {
		if status != 201 && status != 409 {
			t.Errorf("a completion returned %d", status)
		}
	}

	if status, code := f.complete(far.URL, id); status != 201 {
		t.Fatalf("the repeated completion returned %d %s", status, code)
	}

	if versions := f.count("SELECT count(*) FROM asset_versions"); versions != 1 || f.audited(id, "transfer.completed") != 1 {
		t.Fatalf("versions = %d", versions)
	}
}

// TestDamagedPartLeavesConnectionReusable checks that a refused part does not make the next request on the same
// connection look like a client that has left.
func TestDamagedPartLeavesConnectionReusable(t *testing.T) {
	f := newFixture(t)
	content := generate(1, 64<<10)
	id := f.upload(f.root, f.workspace.RootScopeID, "world.zip", digest(content), int64(len(content)))
	damaged := bytes.Clone(content)
	damaged[len(damaged)/2]++

	client := &http.Client{Transport: &http.Transport{MaxConnsPerHost: 1, MaxIdleConnsPerHost: 1}}

	t.Cleanup(client.CloseIdleConnections)

	address := f.control.URL + "/api/v1" + f.prefix + "/transfers/" + id.String()

	send := func(method string, body io.Reader) (int, string) {
		t.Helper()

		request, err := http.NewRequestWithContext(f.Context(), method, address+"/content?offset=0", body)
		check(t, err)

		if method == put {
			request.ContentLength = int64(len(damaged))
			request.Header.Set("Content-Type", "application/octet-stream")
			request.Header.Set(protocol.HeaderDigest, protocol.FormatDigest(digest(content)))
		}

		f.root.Authorise(request)
		response, err := client.Do(request)
		check(t, err)

		defer response.Body.Close()

		received, err := io.ReadAll(response.Body)
		check(t, err)

		return response.StatusCode, string(received)
	}

	status, body := send(put, bytes.NewReader(damaged))

	if status != 422 || !bytes.Contains([]byte(body), []byte("part_mismatch")) {
		t.Fatalf("a damaged part returned %d %s", status, body)
	}

	// Let any read deadline left by the refused request fire while the connection is watched before it is reused.
	time.Sleep(100 * time.Millisecond)

	reused := false
	trace := &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) { reused = info.Reused }}
	request, err := http.NewRequestWithContext(
		httptrace.WithClientTrace(f.Context(), trace), get, address, nil,
	)
	check(t, err)
	f.root.Authorise(request)

	response, err := client.Do(request)
	check(t, err)

	defer response.Body.Close()

	received, err := io.ReadAll(response.Body)
	check(t, err)

	if !reused {
		t.Fatal("the connection was not reused")
	}

	if response.StatusCode != 200 || !bytes.Contains(received, []byte(id.String())) {
		t.Fatalf("the next request returned %d %s", response.StatusCode, received)
	}
}

func TestUploadContinuesOnAnotherServer(t *testing.T) {
	t.Run("local", func(t *testing.T) { continueUpload(t) })

	t.Run("remote", func(t *testing.T) {
		access := assettest.Start(t, "")

		continueUpload(t, func(configured *settings.Settings) {
			configured.Assets = settings.Assets{Remote: &access, Limit: 1 << 40}
		})
	})
}

func continueUpload(t *testing.T, options ...func(*settings.Settings)) {
	t.Helper()

	f := newFixture(t, options...)
	content := generate(1, 3*partSize)
	id := f.upload(f.root, f.workspace.RootScopeID, "world.zip", digest(content), int64(len(content)))

	f.send(f.control.URL, id, content[:partSize], 0, 1)

	// The connection breaks in the middle of the second part.
	broken := io.MultiReader(bytes.NewReader(content[partSize:partSize+partSize/2]), brokenReader{})
	second := content[partSize : 2*partSize]

	if status, _ := f.write(f.control.URL, f.root, id, partSize, digest(second), partSize, broken); status == 200 {
		t.Fatal("half a part was accepted")
	}

	f.control.Server.Close()

	next := f.join(options...)

	f.send(next.URL, id, content, partSize, 2)

	// The digest of the whole file continued from the saved state, because nobody read the first part again.
	if status, code := f.complete(next.URL, id); status != 201 {
		t.Fatalf("the completion returned %d %s", status, code)
	}
}

type brokenReader struct{}

func (brokenReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestWrongDigestEndsTheUpload(t *testing.T) {
	f := newFixture(t)
	content := generate(1, 1000)
	id := f.upload(f.root, f.workspace.RootScopeID, "world.zip", digest([]byte("other")), 1000)

	f.send(f.control.URL, id, content, 0, 1)

	if status, code := f.complete(f.control.URL, id); status != 422 || code != "digest_mismatch" {
		t.Fatalf("the completion returned %d %s", status, code)
	}

	if found := f.show(id); found.State != "failed" || *found.Code != "digest_mismatch" {
		t.Fatalf("transfer = %+v", found)
	}

	check(t, f.core.Clean(t.Context()))
}

func TestTransfersCanBeCancelledUntilTheyArePlaced(t *testing.T) {
	f := newFixture(t)
	content := generate(1, 2*partSize)

	for _, state := range []string{"waiting", "running", "paused", "verifying", "placing"} {
		id := f.upload(f.root, f.workspace.RootScopeID, state+".zip", digest(content), int64(len(content)))
		path := f.prefix + "/transfers/" + id.String()

		if state != "waiting" {
			f.send(f.control.URL, id, content[:partSize], 0, 1)
		}

		if state == "paused" {
			paused := controltest.Expect[generated.Transfer](t, f.root, 200, post, path+"/pause", nil)

			if paused.State != "paused" || paused.Received != partSize {
				t.Fatalf("transfer = %+v", paused)
			}

			part := content[partSize:]

			if status, code := f.write(f.control.URL, f.root, id, partSize, digest(part), partSize, bytes.NewReader(part)); status != 409 || code != "transfer_paused" {
				t.Fatalf("a part for a paused transfer returned %d %s", status, code)
			}

			controltest.Expect[generated.Transfer](t, f.root, 200, post, path+"/resume", nil)
			f.send(f.control.URL, id, content, partSize, 1)
			controltest.Expect[generated.Transfer](t, f.root, 200, post, path+"/pause", nil)
		}

		// Only an agent stays in these states long enough for somebody to act.
		if state == "verifying" || state == "placing" {
			f.execute("UPDATE transfers SET state = $2 WHERE id = $1", id, state)
		}

		if found := f.show(id); string(found.State) != state {
			t.Fatalf("state = %s, want %s", found.State, state)
		}

		if state == "placing" {
			controltest.Refuse(t, f.root, "transfer_placing", remove, path, nil)

			continue
		}

		f.expect(f.root, 204, remove, "/transfers/"+id.String(), nil)
		controltest.Refuse(t, f.root, "transfer_ended", remove, path, nil)

		if found := f.show(id); found.State != "cancelled" || f.audited(id, "transfer.cancelled") != 1 {
			t.Fatalf("transfer = %+v", found)
		}
	}

	check(t, f.core.Clean(t.Context()))
}

func TestLostPermissionStopsAnUpload(t *testing.T) {
	f := newFixture(t)
	scope := f.scope("plugins")
	member, grant := f.member("worker", "developer", scope)
	outsider, _ := f.member("outsider", "viewer", f.scope("other"))
	content := generate(1, 2*partSize)
	id := f.upload(member, scope, "world.zip", digest(content), int64(len(content)))
	path := f.prefix + "/transfers/" + id.String()
	send := func(offset int64) (int, string) {
		part := content[offset : offset+partSize]

		return f.write(f.control.URL, member, id, offset, digest(part), partSize, bytes.NewReader(part))
	}

	for _, method := range []string{get, remove} {
		controltest.Refuse(t, outsider, "not_found", method, path, nil)
	}

	if status, code := f.write(f.control.URL, f.root, id, 0, digest(content[:partSize]), partSize, bytes.NewReader(content[:partSize])); status != 404 {
		t.Fatalf("somebody else's part returned %d %s", status, code)
	}

	if status, code := send(0); status != 200 {
		t.Fatalf("the part returned %d %s", status, code)
	}

	f.expect(f.root, 204, remove, "/grants/"+grant.String(), nil)

	if status, _ := send(partSize); status != 403 && status != 404 {
		t.Fatalf("a part without permission returned %d", status)
	}

	if found := f.show(id); found.State != "cancelled" || *found.Code != "forbidden" || found.Received != partSize {
		t.Fatalf("transfer = %+v", found)
	}
}

func TestExpiryLeavesNothingBehind(t *testing.T) {
	f := newFixture(t)
	content := generate(1, 2*partSize)
	expired := f.upload(f.root, f.workspace.RootScopeID, "old.zip", digest(content), int64(len(content)))
	kept := f.upload(f.root, f.workspace.RootScopeID, "new.zip", digest(content), int64(len(content)))

	f.send(f.control.URL, expired, content[:partSize], 0, 1)
	f.send(f.control.URL, kept, content[:partSize], 0, 1)
	f.execute("UPDATE transfers SET expires_at = now() WHERE id = $1", expired)

	if staged := f.staged(); staged != 2 {
		t.Fatalf("staged = %d", staged)
	}

	check(t, f.core.Clean(t.Context()))

	if found := f.show(expired); found.State != "expired" || f.staged() != 1 {
		t.Fatalf("state = %s, staged = %d", found.State, f.staged())
	}

	part := content[partSize:]

	if status, code := f.write(f.control.URL, f.root, expired, partSize, digest(part), partSize, bytes.NewReader(part)); status != 409 || code != "transfer_ended" {
		t.Fatalf("a part after expiry returned %d %s", status, code)
	}

	f.send(f.control.URL, kept, content, partSize, 1)

	if status, _ := f.complete(f.control.URL, kept); status != 201 || f.staged() != 0 {
		t.Fatalf("status = %d, staged = %d", status, f.staged())
	}

	// A finished record is forgotten after a while.
	f.execute("UPDATE transfers SET finished_at = now() - interval '31 days'")
	check(t, f.core.Clean(t.Context()))

	if left := f.count("SELECT count(*) FROM transfers"); left != 0 {
		t.Fatalf("records = %d", left)
	}
}

func TestOperatorLimitsApply(t *testing.T) {
	const speed = 8 << 20

	f := newFixture(t, func(configured *settings.Settings) {
		configured.Transfers.Size = 2 * partSize
		configured.Transfers.Workspace = 1
		configured.Transfers.Rate = speed
	})
	content := generate(1, partSize)
	body := object{"scopeId": f.workspace.RootScopeID, "name": "big.zip", "digest": digest(content), "size": 2*partSize + 1}
	refused := controltest.Refuse(t, f.root, "asset_too_large", post, f.prefix+"/uploads", body)

	if refused.Details == nil || (*refused.Details)["setting"] != "RUNTIME_TRANSFER_LIMIT_BYTES" {
		t.Fatalf("details = %+v", refused.Details)
	}

	id := f.upload(f.root, f.workspace.RootScopeID, "small.zip", digest(content), partSize)

	body["size"] = partSize

	controltest.Refuse(t, f.root, "upload_limit", post, f.prefix+"/uploads", body)

	began := time.Now()

	f.send(f.control.URL, id, content, 0, 1)

	// A quarter of a second may pass at once.
	if took := time.Since(began); took < 1500*time.Millisecond {
		t.Fatalf("%d bytes took %s at %d bytes a second", partSize, took, speed)
	}
}

// TestMemoryStaysBounded sends parts that are far larger than what may be held of them.
func TestMemoryStaysBounded(t *testing.T) {
	f := newFixture(t)

	const size, parts = 16 * partSize, 16

	stream := func(offset int64, count int64) io.Reader {
		return io.LimitReader(rand.NewChaCha8([32]byte{byte(offset / partSize)}), count)
	}
	whole := sha256.New()
	sums := make([]string, parts)

	for index := range sums {
		single := sha256.New()
		_, err := io.Copy(io.MultiWriter(whole, single), stream(int64(index)*partSize, partSize))
		check(t, err)
		sums[index] = hex.EncodeToString(single.Sum(nil))
	}

	id := f.upload(f.root, f.workspace.RootScopeID, "world.zip", hex.EncodeToString(whole.Sum(nil)), size)

	runtime.GC()

	var before runtime.MemStats
	var highest atomic.Uint64

	runtime.ReadMemStats(&before)

	done := make(chan struct{})

	var watching sync.WaitGroup

	watching.Go(func() {
		for {
			select {
			case <-done:
				return
			case <-time.After(20 * time.Millisecond):
			}

			var now runtime.MemStats

			runtime.ReadMemStats(&now)
			highest.Store(max(highest.Load(), now.HeapInuse))
		}
	})

	var senders sync.WaitGroup

	places := make(chan struct{}, 4)

	for index := range parts {
		places <- struct{}{}

		senders.Go(func() {
			defer func() { <-places }()

			offset := int64(index) * partSize

			if status, code := f.write(f.control.URL, f.root, id, offset, sums[index], partSize, stream(offset, partSize)); status != 200 {
				t.Errorf("the part at %d returned %d %s", offset, status, code)
			}
		})
	}

	senders.Wait()
	close(done)
	watching.Wait()

	growth := int64(highest.Load()) - int64(before.HeapInuse)

	t.Logf("sending %d MiB used up to %d MiB more memory", size>>20, growth>>20)

	// Four parts of 16 MiB would already need 64 MiB if anybody held them.
	if growth > 48<<20 {
		t.Fatalf("the heap grew by %d bytes", growth)
	}

	if status, code := f.complete(f.control.URL, id); status != 201 {
		t.Fatalf("the completion returned %d %s", status, code)
	}
}
