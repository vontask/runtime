package sessions_test

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"hash"
	"io"
	"net/http"
	"os"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol/channel/channeltest"
)

const (
	// largeFlag also moves a multi-gigabyte file, which needs about 3 GiB in the temporary directory.
	largeFlag = "RUNTIME_TEST_LARGE_FILES"

	// largeSize does not fit in 32 bits.
	largeSize = 5<<30/2 + 12345

	// largeMemory is what one transfer may add to the heap of two servers and an agent.
	largeMemory = 192 << 20
)

// source produces content that differs in every block, and hashes it.
type source struct {
	left  int64
	block uint64
	hash  hash.Hash
}

func (s *source) Read(target []byte) (int, error) {
	if s.left == 0 {
		return 0, io.EOF
	}
	count := int(min(int64(len(target)), s.left))
	for index := 0; index+8 <= count; index += 4096 {
		s.block++
		binary.LittleEndian.PutUint64(target[index:], s.block)
	}
	s.left -= int64(count)
	s.hash.Write(target[:count])
	return count, nil
}

// watchHeap returns a function that ends the observation and tells how much the heap had grown at most.
func watchHeap() func() uint64 {
	read := func() uint64 {
		var stats runtime.MemStats
		runtime.ReadMemStats(&stats)
		return stats.HeapInuse
	}
	runtime.GC()
	before, largest := read(), uint64(0)
	done := make(chan struct{})
	var watching sync.WaitGroup
	watching.Go(func() {
		for {
			select {
			case <-done:
				return
			case <-time.After(50 * time.Millisecond):
				largest = max(largest, read())
			}
		}
	})
	return func() uint64 {
		close(done)
		watching.Wait()
		return max(largest, before) - before
	}
}

func TestLargeFileAcrossServers(t *testing.T) {
	if os.Getenv(largeFlag) == "" {
		t.Skip("set " + largeFlag + "=1 to move a multi-gigabyte file")
	}
	e := span(t, channeltest.Route{Delay: 50 * time.Millisecond}, advertise)
	e.connected()

	request := func(method string, body io.Reader) *http.Response {
		request, err := http.NewRequestWithContext(t.Context(), method, e.root.URL+"/api/v1"+e.instance+"/files/content?path=large.bin", body)
		if err != nil {
			t.Fatal(err)
		}
		e.root.Authorise(request)
		request.Header.Set("Content-Type", "application/octet-stream")
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != http.StatusOK {
			content, _ := io.ReadAll(response.Body)
			t.Fatalf("%s: %d %s", method, response.StatusCode, content)
		}
		return response
	}
	check := func(name string, began time.Time, growth uint64) {
		elapsed := time.Since(began)
		t.Logf("%s: %d bytes in %s, %.1f MB/s, heap +%d MiB", name, int64(largeSize), elapsed, largeSize/elapsed.Seconds()/1e6, growth>>20)
		if growth > largeMemory {
			t.Errorf("%s: the heap grew by %d bytes", name, growth)
		}
	}

	content := &source{left: largeSize, hash: sha256.New()}
	stop := watchHeap()
	began := time.Now()
	response := request(put, content)
	var change generated.FileChange
	err := json.NewDecoder(response.Body).Decode(&change)
	_ = response.Body.Close()
	check("upload", began, stop())
	digest := hex.EncodeToString(content.hash.Sum(nil))
	if err != nil || change.Digest == nil || *change.Digest != digest || change.Entry == nil || change.Entry.Size != largeSize {
		t.Fatalf("change: %+v, %v", change, err)
	}

	received := sha256.New()
	stop = watchHeap()
	began = time.Now()
	response = request(get, nil)
	count, err := io.Copy(received, response.Body)
	_ = response.Body.Close()
	check("download", began, stop())
	if err != nil || count != largeSize || hex.EncodeToString(received.Sum(nil)) != digest {
		t.Errorf("%d bytes arrived, %v", count, err)
	}
}
