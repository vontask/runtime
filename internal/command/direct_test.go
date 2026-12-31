package command_test

import (
	"bytes"
	"crypto/md5"
	"encoding/base64"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

const directPart = 30

// bucket is an API and a store that receive one file in parts of directPart bytes.
type bucket struct {
	test *testing.T

	content []byte

	path string

	store *httptest.Server

	mutex sync.Mutex

	parts map[int][]byte

	// refuse answers a request to storage in its place.
	refuse func(offset int, attempt int) int

	attempts map[int]int

	relayed []int

	addressed []int

	polls int

	verification string
}

func newBucket(test *testing.T) *bucket {
	stub := &bucket{
		test: test, content: bytes.Repeat([]byte("0123456789"), 20), parts: map[int][]byte{}, attempts: map[int]int{},
		refuse: func(int, int) int { return 0 }, path: filepath.Join(test.TempDir(), "world.zip"), verification: "confirmed",
	}

	if err := os.WriteFile(stub.path, stub.content, 0o600); err != nil {
		test.Fatal(err)
	}

	stub.store = httptest.NewServer(http.HandlerFunc(stub.receive))

	test.Cleanup(stub.store.Close)

	return stub
}

func sum(content []byte) string {
	digest := md5.Sum(content)

	return base64.StdEncoding.EncodeToString(digest[:])
}

func (stub *bucket) part(offset int) []byte {
	return stub.content[offset:min(offset+directPart, len(stub.content))]
}

func (stub *bucket) receive(writer http.ResponseWriter, request *http.Request) {
	content, _ := io.ReadAll(request.Body)
	offset, _ := strconv.Atoi(request.URL.Query().Get("offset"))

	stub.mutex.Lock()

	defer stub.mutex.Unlock()

	if request.Header.Get("Authorization") != "" || request.Header.Get("Cookie") != "" {
		stub.test.Error("the credential reached storage")
	}

	if request.Method != http.MethodPut || request.Header.Get("Content-MD5") != sum(content) {
		stub.test.Errorf("%s with digest %q", request.Method, request.Header.Get("Content-MD5"))
	}

	stub.attempts[offset]++

	if status := stub.refuse(offset, stub.attempts[offset]); status != 0 {
		writer.WriteHeader(status)
		_, _ = io.WriteString(writer, "signature=private")

		return
	}

	stub.parts[offset] = content
}

func (stub *bucket) received() int {
	offset := 0

	for stub.parts[offset] != nil {
		offset += len(stub.parts[offset])
	}

	return offset
}

func (stub *bucket) serve(received call) reply {
	stub.mutex.Lock()

	defer stub.mutex.Unlock()

	upload := map[string]any{
		"id": firstID, "scopeId": firstID, "name": "world.zip", "digest": fingerprint(stub.content),
		"size": len(stub.content), "partSize": directPart, "received": stub.received(), "direct": true,
		"createdAt": "2026-12-31T00:00:00Z", "expiresAt": "2026-12-31T00:00:00Z",
	}

	uploaded := version(stub.content)
	uploaded["verification"] = "confirmed"

	switch {
	case strings.HasSuffix(received.path, "/uploads"):
		return reply{status: 201, body: upload}
	case strings.HasSuffix(received.path, "/addresses"):
		var body struct {
			Parts []struct {
				Offset int
				Digest string
			}
		}

		if err := json.Unmarshal([]byte(received.body), &body); err != nil {
			stub.test.Error(err)
		}

		items, held := []any{}, []int{}

		for _, part := range body.Parts {
			stub.addressed = append(stub.addressed, part.Offset)

			if stub.parts[part.Offset] != nil {
				held = append(held, part.Offset)

				continue
			}

			items = append(items, map[string]any{
				"offset": part.Offset, "size": len(stub.part(part.Offset)),
				"url":     stub.store.URL + "/bucket?signature=private&offset=" + strconv.Itoa(part.Offset),
				"headers": map[string]string{"Content-MD5": part.Digest},
			})
		}

		return reply{body: map[string]any{"items": items, "held": held, "expiresAt": "2026-12-31T00:00:00Z"}}
	case strings.HasSuffix(received.path, "/parts"):
		spans := []any{}

		for _, offset := range slices.Sorted(maps.Keys(stub.parts)) {
			spans = append(spans, map[string]any{"offset": offset, "size": len(stub.parts[offset])})
		}

		return reply{body: map[string]any{"received": spans}}
	case strings.HasSuffix(received.path, "/content"):
		query, _ := url.ParseQuery(received.query)
		offset, _ := strconv.Atoi(query.Get("offset"))

		if offset != stub.received() {
			return refusal(409, "upload_offset", "Continue elsewhere.")
		}

		stub.relayed = append(stub.relayed, offset)
		stub.parts[offset] = []byte(received.body)
		upload["received"] = stub.received()

		return reply{body: upload}
	case strings.HasSuffix(received.path, "/complete"):
		if stub.received() != len(stub.content) {
			return refusal(409, "upload_offset", "Continue elsewhere.")
		}

		uploaded["verification"], uploaded["available"] = "declared", false

		return reply{status: 201, body: uploaded}
	case strings.HasSuffix(received.path, "/versions"):
		uploaded["verification"] = stub.verification

		if stub.verification == "failed" {
			uploaded["failure"], uploaded["available"] = "digest_mismatch", false
		}

		return reply{body: map[string]any{"items": []any{uploaded}}}
	case strings.HasSuffix(received.path, "/transfers/"+firstID):
		stub.polls++

		transfer := map[string]any{
			"id": firstID, "purpose": "asset", "state": "verifying", "route": "storage", "size": len(stub.content),
			"received": len(stub.content), "verified": 10, "rate": 0, "source": map[string]any{"kind": "client"},
			"target": map[string]any{"kind": "storage"}, "author": map[string]any{"kind": "user", "name": "Ada"},
			"createdAt": "2026-12-31T00:00:00Z", "expiresAt": "2026-12-31T00:00:00Z",
		}

		if stub.polls > 2 {
			transfer["finishedAt"] = "2026-12-31T00:00:00Z"
		}

		return reply{body: transfer}
	default:
		return reply{body: upload}
	}
}

func (stub *bucket) upload(flags ...string) outcome {
	run := newFake(stub.test, stub.serve).session(stub.test)
	result := run.exec(append([]string{"asset", "upload", stub.path, "--scope", firstID, "--verbose"}, flags...)...)

	if strings.Contains(result.output+result.errors, "private") {
		stub.test.Errorf("an address was shown: %s%s", result.output, result.errors)
	}

	if stub.received() != len(stub.content) {
		stub.test.Fatalf("%d bytes arrived: %s", stub.received(), result.errors)
	}

	for offset, part := range stub.parts {
		if !bytes.Equal(part, stub.part(offset)) {
			stub.test.Errorf("the part at %d is wrong", offset)
		}
	}

	return result
}

func TestDirectUploadSendsOnlyWhatStorageLacks(test *testing.T) {
	stub := newBucket(test)

	stub.parts[0], stub.parts[60] = stub.part(0), stub.part(60)

	// The first address for one part has expired.
	stub.refuse = func(offset int, attempt int) int {
		if offset == 90 && attempt == 1 {
			return http.StatusForbidden
		}

		return 0
	}

	result := stub.upload("-o", "json")

	if result.code != 0 || !strings.Contains(result.output, `"confirmed"`) || stub.polls != 3 {
		test.Fatalf("exit %d after %d polls: %s%s", result.code, stub.polls, result.output, result.errors)
	}

	if slices.Contains(stub.addressed, 0) || slices.Contains(stub.addressed, 60) || len(stub.relayed) > 0 {
		test.Fatalf("addressed %v, relayed %v", stub.addressed, stub.relayed)
	}

	if stub.attempts[90] != 2 {
		test.Fatalf("attempts = %v", stub.attempts)
	}
}

func TestDirectUploadFallsBackToTheServer(test *testing.T) {
	for name, prepare := range map[string]func(*bucket){
		"unreachable": func(stub *bucket) { stub.store.Close() },
		"refusing":    func(stub *bucket) { stub.refuse = func(int, int) int { return http.StatusForbidden } },
	} {
		test.Run(name, func(test *testing.T) {
			stub := newBucket(test)

			prepare(stub)

			result := stub.upload("--no-wait", "-o", "json")

			if result.code != 0 || !strings.Contains(result.output, `"declared"`) || stub.polls != 0 {
				test.Fatalf("exit %d after %d polls: %s%s", result.code, stub.polls, result.output, result.errors)
			}

			if len(stub.relayed) != 7 || !strings.Contains(result.errors, "through the server") {
				test.Fatalf("relayed %v: %s", stub.relayed, result.errors)
			}
		})
	}
}

func TestUploadReportsFailedVerification(test *testing.T) {
	stub := newBucket(test)

	stub.verification = "failed"

	result := stub.upload()

	if result.code != 7 || !strings.Contains(result.errors, "digest_mismatch") {
		test.Fatalf("exit %d: %s%s", result.code, result.output, result.errors)
	}
}
