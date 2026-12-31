package command_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/protocol"
)

const partLength = 1000

// depot is a server with one transfer, whose parts are small.
type depot struct {
	*fake

	content []byte
	stored  map[int64][]byte
	begun   []map[string]any
	ended   bool
	code    string

	// growing hides the size until somebody asks for bytes after the end.
	growing bool

	// broken decides what becomes of a request for a part. A status of zero lets it pass.
	broken func(offset int64) reply

	// parts counts the requests for each part.
	parts map[int64]int
}

func digestOf(content []byte) string {
	sum := sha256.Sum256(content)

	return hex.EncodeToString(sum[:])
}

func newDepot(test *testing.T, content []byte) *depot {
	server := &depot{
		content: content, stored: map[int64][]byte{}, parts: map[int64]int{}, broken: func(int64) reply { return reply{} },
	}

	server.fake = newFake(test, server.answer)

	return server
}

func (server *depot) describe() map[string]any {
	received := 0

	for _, part := range server.stored {
		received += len(part)
	}

	transfer := map[string]any{
		"id": firstID, "purpose": "upload", "state": "running", "route": "relay", "rate": 0, "received": received,
		"source": map[string]any{"kind": "client"}, "target": map[string]any{"kind": "client"}, "partSize": partLength,
		"author":    map[string]any{"kind": "user", "id": firstID, "name": "Ada"},
		"createdAt": "2026-12-31T00:00:00Z", "expiresAt": "2026-12-31T00:00:00Z",
	}

	if !server.growing {
		transfer["size"] = len(server.content)
		transfer["digest"] = digestOf(server.content)
	}

	if server.ended {
		transfer["state"] = "succeeded"
	}

	if server.code != "" {
		transfer["state"], transfer["code"] = "failed", server.code
	}

	return transfer
}

func (server *depot) answer(received call) reply {
	switch received.route.Operation.OperationID {
	case "beginFileTransfer":
		var body map[string]any

		_ = json.Unmarshal([]byte(received.body), &body)

		server.begun = append(server.begun, body)

		return reply{status: http.StatusCreated, body: server.describe()}
	case "getTransfer":
		return reply{body: server.describe()}
	case "listTransferParts":
		spans := []any{}

		for offset := int64(0); offset < int64(len(server.content)); offset += partLength {
			if part, held := server.stored[offset]; held {
				spans = append(spans, map[string]any{"offset": offset, "size": len(part)})
			}
		}

		return reply{body: map[string]any{"partSize": partLength, "size": len(server.content), "received": spans}}
	case "writeTransfer":
		query, _ := url.ParseQuery(received.query)
		offset, _ := strconv.ParseInt(query.Get("offset"), 10, 64)
		server.parts[offset]++

		if answer := server.broken(offset); answer.status != 0 {
			return answer
		}

		if received.header.Get("Content-Digest") != protocol.FormatDigest(digestOf([]byte(received.body))) {
			return refusal(http.StatusUnprocessableEntity, "part_mismatch", "Send the part again.")
		}

		server.stored[offset] = []byte(received.body)
		whole := []byte{}

		for offset := int64(0); offset < int64(len(server.content)); offset += partLength {
			whole = append(whole, server.stored[offset]...)
		}

		server.ended = string(whole) == string(server.content)

		return reply{body: server.describe()}
	case "readTransfer":
		return server.serve(received)
	case "completeTransfer":
		var body struct{ Digest string }

		_ = json.Unmarshal([]byte(received.body), &body)

		if body.Digest != digestOf(server.content) {
			server.code = "digest_mismatch"

			return refusal(http.StatusUnprocessableEntity, "digest_mismatch", "Start again.")
		}

		server.ended, server.growing = true, false

		return reply{body: server.describe()}
	default:
		return automatic(received)
	}
}

func (server *depot) serve(received call) reply {
	var start, end int64

	_, _ = fmt.Sscanf(received.header.Get("Range"), "bytes=%d-%d", &start, &end)

	server.parts[start]++

	if answer := server.broken(start); answer.status != 0 {
		return answer
	}

	size := int64(len(server.content))

	if start >= size {
		server.growing = false
		answer := refusal(http.StatusRequestedRangeNotSatisfiable, "range_invalid", "The content ends earlier.")
		answer.headers = map[string]string{"Content-Range": fmt.Sprintf("bytes */%d", size)}

		return answer
	}

	end = min(end+1, size)
	total := strconv.FormatInt(size, 10)

	if server.growing && end < size {
		total = "*"
	}

	part := server.content[start:end]

	return reply{status: http.StatusPartialContent, raw: string(part), headers: map[string]string{
		"Content-Range":  fmt.Sprintf("bytes %d-%d/%s", start, end-1, total),
		"Content-Digest": protocol.FormatDigest(digestOf(part)),
	}}
}

func filling(size int) []byte {
	content := make([]byte, size)

	for index := range content {
		content[index] = byte(index * 31 >> 3)
	}

	return content
}

func TestUploadSendsOnlyWhatIsMissing(test *testing.T) {
	content := filling(7*partLength + 11)
	source := filepath.Join(test.TempDir(), "source.bin")

	if err := os.WriteFile(source, content, 0o600); err != nil {
		test.Fatal(err)
	}

	server := newDepot(test, content)
	server.stored[0], server.stored[2000] = content[:1000], content[2000:3000]

	failures := 0

	server.broken = func(offset int64) reply {
		if offset != 3000 || failures == 2 {
			return reply{}
		}

		failures++

		return refusal(http.StatusConflict, "transfer_busy", "Try again.")
	}

	result := server.session(test).exec("file", "upload", firstID, source, "a/b.bin", "--replace")

	if result.code != 0 || !server.ended || !strings.Contains(result.output, "succeeded") {
		test.Fatalf("upload: %d %s", result.code, result.errors)
	}

	if server.parts[0] != 0 || server.parts[2000] != 0 || server.parts[3000] != 3 || server.parts[7000] != 1 {
		test.Errorf("parts = %v", server.parts)
	}

	begun := server.begun[0]

	if begun["digest"] != digestOf(content) || begun["replace"] != true || begun["direction"] != "upload" {
		test.Errorf("begun = %v", begun)
	}

	server.code, server.stored = "forbidden", map[int64][]byte{}
	server.broken = func(int64) reply { return refusal(http.StatusConflict, "transfer_ended", "It has ended.") }

	if result := server.session(test).exec("file", "upload", firstID, source, "a/b.bin"); result.code != 7 {
		test.Errorf("a failed transfer: %d %s", result.code, result.errors)
	}
}

func TestDownloadContinuesInANewRun(test *testing.T) {
	content := filling(9*partLength + 5)
	target := filepath.Join(test.TempDir(), "target.bin")
	server := newDepot(test, content)
	ctx, cancel := context.WithCancel(context.Background())

	server.broken = func(offset int64) reply {
		if offset < 5000 {
			return reply{}
		}

		// Parts are requested together and arrive in any order, so the run ends only after some were served.
		if len(server.parts) > 5 {
			cancel()
		}

		return refusal(http.StatusServiceUnavailable, "transfer_waiting", "Try again.")
	}

	run := server.session(test)
	result := run.within(ctx, "file", "download", firstID, "a/b.bin", "-f", target)

	if result.code != 130 || !strings.Contains(result.errors, "runtime transfer cancel") {
		test.Fatalf("interrupted: %d %s", result.code, result.errors)
	}

	if _, err := os.Stat(target); err == nil {
		test.Fatal("an incomplete file has its final name")
	}

	server.broken = func(int64) reply { return reply{} }
	first := len(server.parts)
	server.parts = map[int64]int{}

	if result := run.exec("file", "download", firstID, "a/b.bin", "-f", target); result.code != 0 {
		test.Fatalf("continued: %d %s", result.code, result.errors)
	}

	if saved, _ := os.ReadFile(target); string(saved) != string(content) {
		test.Errorf("saved %d bytes", len(saved))
	}

	if len(server.begun) != 1 || len(server.parts) >= 10 || first < 5 {
		test.Errorf("begun %d times, first %d parts, then %v", len(server.begun), first, server.parts)
	}

	if left, _ := os.ReadDir(filepath.Dir(target)); len(left) != 1 {
		test.Errorf("left behind: %v", left)
	}

	if result := run.exec("file", "download", firstID, "a/b.bin", "-f", target); result.code != 2 {
		test.Errorf("an existing file was replaced: %d", result.code)
	}
}

func TestGrowingArchivesEndWhereTheyEnd(test *testing.T) {
	for name, size := range map[string]int{"short end": 5*partLength + 5, "even end": 5 * partLength} {
		test.Run(name, func(test *testing.T) {
			content := filling(size)
			target := filepath.Join(test.TempDir(), "world.tar.gz")
			server := newDepot(test, content)
			server.growing = true

			result := server.session(test).exec("file", "download", firstID, "world", "--archive", "-f", target)

			if saved, _ := os.ReadFile(target); result.code != 0 || string(saved) != string(content) {
				test.Errorf("file: %d %s, %d bytes", result.code, result.errors, len(saved))
			}

			server.growing, server.ended = true, false

			result = server.session(test).exec("file", "download", firstID, "world", "--archive", "-f", "-")

			if result.code != 0 || result.output != string(content) {
				test.Errorf("stream: %d %s, %d bytes", result.code, result.errors, len(result.output))
			}
		})
	}
}

func TestDamagedDownloadsAreNotKept(test *testing.T) {
	content := filling(3 * partLength)
	target := filepath.Join(test.TempDir(), "target.bin")
	server := newDepot(test, content)
	damaged := false

	// A part that is damaged on its way is fetched again.
	server.broken = func(offset int64) reply {
		if offset != 1000 || damaged {
			return reply{}
		}

		damaged = true

		return reply{status: http.StatusPartialContent, raw: strings.Repeat("x", partLength), headers: map[string]string{
			"Content-Range": "bytes 1000-1999/3000", "Content-Digest": protocol.FormatDigest(digestOf(content[1000:2000])),
		}}
	}

	if result := server.session(test).exec("file", "download", firstID, "b.bin", "-f", target); result.code != 0 {
		test.Fatalf("repaired: %d %s", result.code, result.errors)
	}

	if server.parts[1000] != 2 {
		test.Errorf("parts = %v", server.parts)
	}

	// Parts that are intact but do not form the content of the source are worth nothing.
	other := newDepot(test, content)
	wrong := filling(4 * partLength)[partLength:]

	other.broken = func(offset int64) reply {
		part := wrong[offset : offset+partLength]

		return reply{status: http.StatusPartialContent, raw: string(part), headers: map[string]string{
			"Content-Range":  fmt.Sprintf("bytes %d-%d/3000", offset, offset+partLength-1),
			"Content-Digest": protocol.FormatDigest(digestOf(part)),
		}}
	}

	target = filepath.Join(test.TempDir(), "target.bin")
	result := other.session(test).exec("file", "download", firstID, "b.bin", "-f", target)

	if result.code == 0 || !strings.Contains(result.errors, "Start again") {
		test.Errorf("wrong content: %d %s", result.code, result.errors)
	}

	if left, _ := os.ReadDir(filepath.Dir(target)); len(left) != 0 {
		test.Errorf("left behind: %v", left)
	}
}
