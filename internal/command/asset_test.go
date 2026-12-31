package command_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestAssetCommandsMatchContract(test *testing.T) {
	stub := newFake(test, automatic)
	run := stub.session(test)
	id := firstID

	for _, arguments := range [][]string{
		{"asset", "list", "--scope", id, "--archived"}, {"asset", "get", id}, {"asset", "versions", id},
		{"asset", "archive", id}, {"upload", "list"}, {"upload", "get", id}, {"upload", "cancel", id},
		{"draft", "set", "asset", id, id, "plugins/a.jar", "--asset", id, "--asset-version", "2", "--executable"},
		{"draft", "set", "asset", id, id, "plugins/a.jar", "--asset", "sample", "--env", id},
		{"retention", "get"}, {"retention", "preview", "--release-count", "5"},
		{"retention", "set", "--release-count", "5", "--revision-days", "0", "--grace-days", "3"},
	} {
		for _, format := range []string{"table", "json", "yaml", "name"} {
			if result := run.exec(append(arguments, "-o", format)...); result.code != 0 {
				test.Errorf("%v (%s) exited %d: %s", arguments, format, result.code, result.errors)
			}
		}
	}

	for _, arguments := range [][]string{
		{"asset", "upload", "missing.jar", "--scope", id}, {"asset", "upload", "missing.jar"},
		{"draft", "set", "asset", id, id, "plugins/a.jar"},
	} {
		if result := run.exec(arguments...); result.code != 2 {
			test.Errorf("%v exited %d: %s", arguments, result.code, result.errors)
		}
	}
}

func fingerprint(content []byte) string {
	sum := sha256.Sum256(content)

	return hex.EncodeToString(sum[:])
}

func version(content []byte) map[string]any {
	return map[string]any{
		"assetId": firstID, "version": 1, "digest": fingerprint(content), "size": len(content), "available": true,
		"verification": "confirmed",
		"author":       map[string]any{"kind": "user", "name": "Ada"}, "createdAt": "2026-12-31T00:00:00Z",
	}
}

func TestAssetUploadFollowsTheServer(test *testing.T) {
	content := bytes.Repeat([]byte("0123456789"), 10)
	path := filepath.Join(test.TempDir(), "plugin.jar")

	if err := os.WriteFile(path, content, 0o600); err != nil {
		test.Fatal(err)
	}

	var stored []byte

	// The upload was started before, so the server already has some of it.
	stored = append(stored, content[:30]...)
	completions, lost := 0, false

	upload := func() map[string]any {
		return map[string]any{
			"id": firstID, "scopeId": firstID, "name": "plugin.jar", "digest": fingerprint(content), "size": len(content),
			"partSize": 30, "received": len(stored), "direct": false, "createdAt": "2026-12-31T00:00:00Z",
			"expiresAt": "2026-12-31T00:00:00Z",
		}
	}

	stub := newFake(test, func(received call) reply {
		switch {
		case strings.HasSuffix(received.path, "/uploads"):
			if !strings.Contains(received.body, fingerprint(content)) {
				test.Errorf("the digest was not declared: %s", received.body)
			}

			return reply{status: 201, body: upload()}
		case strings.HasSuffix(received.path, "/content"):
			query, _ := url.ParseQuery(received.query)
			offset, _ := strconv.Atoi(query.Get("offset"))

			if offset != len(stored) {
				test.Errorf("a part started at %d instead of %d", offset, len(stored))
			}

			stored = append(stored, received.body...)

			// The part arrived but its response did not.
			if !lost {
				lost = true

				return refusal(409, "upload_offset", "Continue elsewhere.")
			}

			return reply{body: upload()}
		case strings.HasSuffix(received.path, "/complete"):
			if completions++; completions == 1 {
				return refusal(500, "internal", "The response was lost.")
			}

			return reply{status: 201, body: version(content)}
		default:
			return reply{body: upload()}
		}
	})

	result := stub.session(test).exec("asset", "upload", path, "--scope", firstID, "-o", "name")

	if result.code != 0 || result.output != "1\n" || !bytes.Equal(stored, content) || completions != 2 {
		test.Fatalf("exit %d, output %q, %d bytes: %s", result.code, result.output, len(stored), result.errors)
	}
}

func TestAssetDownloadVerifiesAndKeepsTheCredential(test *testing.T) {
	content := []byte("plugin content")
	served := content
	storage := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Header.Get("Authorization") != "" {
			test.Error("the credential reached storage")
		}

		_, _ = writer.Write(served)
	}))

	defer storage.Close()

	direct := true
	stub := newFake(test, func(received call) reply {
		if strings.HasSuffix(received.path, "/content") {
			if direct {
				return reply{status: 307, headers: map[string]string{"Location": storage.URL + "/x?signature=private"}}
			}

			return reply{raw: string(served)}
		}

		return reply{body: map[string]any{
			"id": firstID, "scopeId": firstID, "name": "plugin.jar", "createdAt": "2026-12-31T00:00:00Z",
			"updatedAt": "2026-12-31T00:00:00Z", "latest": version(content),
		}}
	})
	run := stub.session(test)
	target := filepath.Join(test.TempDir(), "saved.jar")

	if result := run.exec("asset", "download", firstID, "-f", target); result.code != 0 {
		test.Fatalf("exit %d: %s", result.code, result.errors)
	}

	if saved, _ := os.ReadFile(target); !bytes.Equal(saved, content) {
		test.Fatalf("saved %q", saved)
	}

	if result := run.exec("asset", "download", firstID, "-f", target); result.code != 2 {
		test.Fatalf("an existing file was replaced: exit %d", result.code)
	}

	direct = false

	if result := run.exec("asset", "download", firstID, "-f", "-"); result.code != 0 || result.output != string(content) {
		test.Fatalf("exit %d, output %q: %s", result.code, result.output, result.errors)
	}

	served = []byte("tampered")
	other := filepath.Join(filepath.Dir(target), "other.jar")

	if result := run.exec("asset", "download", firstID, "-f", other); result.code == 0 {
		test.Fatal("content with the wrong digest was accepted")
	}

	if entries, _ := os.ReadDir(filepath.Dir(target)); len(entries) != 1 {
		test.Fatalf("%d files remain", len(entries))
	}

	storage.Close()

	direct = true
	result := run.exec("asset", "download", firstID, "-f", other, "--verbose")

	if result.code == 0 || strings.Contains(result.errors, "signature") {
		test.Fatalf("exit %d: %s", result.code, result.errors)
	}
}

func TestTransfersAreControlled(test *testing.T) {
	size := 100
	state := "running"
	transfer := func() map[string]any {
		return map[string]any{
			"id": firstID, "purpose": "copy", "state": state, "route": "relay", "size": size, "received": 40, "rate": 7,
			"source": map[string]any{"kind": "instance", "instanceId": firstID, "path": "world.dat"},
			"target": map[string]any{"kind": "instance", "instanceId": firstID, "volume": "data", "path": "copy.dat"},
			"author": map[string]any{"kind": "user", "name": "Ada"}, "createdAt": "2026-12-31T00:00:00Z",
			"expiresAt": "2026-12-31T00:00:00Z",
		}
	}

	var calls []string

	stub := newFake(test, func(received call) reply {
		calls = append(calls, received.method+" "+received.path[strings.Index(received.path, "/transfers"):])

		switch {
		case strings.HasSuffix(received.path, "/transfers"):
			if !strings.Contains(received.query, "finished=true") {
				test.Errorf("query = %s", received.query)
			}

			return reply{body: map[string]any{"items": []any{transfer()}}}
		case received.method == http.MethodDelete:
			return reply{status: 204}
		case strings.HasSuffix(received.path, "/pause"):
			state = "paused"
		case strings.HasSuffix(received.path, "/resume"):
			state = "running"
		}

		return reply{body: transfer()}
	})
	run := stub.session(test)

	if result := run.exec("transfer", "list", "--finished"); result.code != 0 || !strings.Contains(result.output, firstID+":data:copy.dat") {
		test.Fatalf("exit %d: %s%s", result.code, result.output, result.errors)
	}

	for _, action := range []string{"get", "pause", "resume", "cancel"} {
		result := run.exec("transfer", action, firstID)
		want := map[string]string{"get": "running", "pause": "paused", "resume": "running"}[action]

		if result.code != 0 || !strings.Contains(result.output, want) {
			test.Fatalf("%s exited %d: %s%s", action, result.code, result.output, result.errors)
		}
	}

	path := "/transfers/" + firstID
	expected := []string{"GET /transfers", "GET " + path, "POST " + path + "/pause", "POST " + path + "/resume", "DELETE " + path}

	if !slices.Equal(calls, expected) {
		test.Fatalf("calls = %v", calls)
	}
}
