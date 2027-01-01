package command_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBrandingCommandsCarryTheImagesAndSettings(t *testing.T) {
	var saved string

	digest := strings.Repeat("a", 64)

	stub := newFake(t, func(received call) reply {
		switch {
		case received.method == http.MethodGet && received.path == "/branding":
			return reply{body: map[string]any{
				"revision": 2, "applicationName": "Acme Cloud", "shortName": "Acme", "accentLight": "#0055cc",
			}}
		case received.method == http.MethodPut && received.path == "/branding":
			saved = received.body

			return reply{body: map[string]any{
				"revision": 3, "applicationName": "Acme Platform", "accentLight": "#0055cc",
			}}
		case received.method == http.MethodPut && received.path == "/branding/images/mark":
			return reply{body: map[string]any{
				"revision": 4,
				"mark": map[string]any{
					"digest": digest, "contentType": "image/png", "width": 32, "height": 32,
					"url": "/api/v1/branding/image/" + digest,
				},
			}}
		case received.method == http.MethodDelete && received.path == "/branding/images/mark":
			return reply{body: map[string]any{"revision": 5}}
		case received.method == http.MethodPost && received.path == "/branding/reset":
			return reply{body: map[string]any{"revision": 6}}
		case received.method == http.MethodGet && received.path == "/branding/image/"+digest:
			return reply{raw: "image-bytes", headers: map[string]string{"Content-Type": "image/png"}}
		default:
			return refusal(http.StatusNotFound, "not_found", "Missing fixture.")
		}
	})

	run := stub.session(t)

	result := run.exec("branding", "get", "-o", "json")

	if result.code != 0 || !strings.Contains(result.output, `"applicationName": "Acme Cloud"`) {
		t.Fatalf("get: %d %s %s", result.code, result.output, result.errors)
	}

	run.input = "\x89PNG\r\n\x1a\nimage"

	upload := filepath.Join(t.TempDir(), "mark.png")

	if err := os.WriteFile(upload, []byte(run.input), 0o600); err != nil {
		t.Fatal(err)
	}

	result = run.exec("branding", "upload", "mark", upload)

	if result.code != 0 || !strings.Contains(result.output, digest[:12]) {
		t.Fatalf("upload: %d %s %s", result.code, result.output, result.errors)
	}

	var uploaded call

	for _, recorded := range stub.recorded() {
		if recorded.path == "/branding/images/mark" && recorded.method == http.MethodPut {
			uploaded = recorded
		}
	}

	if uploaded.body != run.input || uploaded.header.Get("Content-Type") != "application/octet-stream" {
		t.Fatalf("upload request: %q %v", uploaded.body, uploaded.header)
	}

	result = run.exec("branding", "set", "--application-name", "Acme Platform", "--short-name", "")

	if result.code != 0 {
		t.Fatalf("set: %d %s", result.code, result.errors)
	}

	var body map[string]any

	if err := json.Unmarshal([]byte(saved), &body); err != nil {
		t.Fatal(err)
	}

	if body["applicationName"] != "Acme Platform" || body["accentLight"] != "#0055cc" || body["shortName"] != nil ||
		body["revision"] != float64(2) {
		t.Fatalf("set body: %s", saved)
	}

	result = run.exec("branding", "remove", "mark")

	if result.code != 0 {
		t.Fatalf("remove: %d %s", result.code, result.errors)
	}

	result = run.exec("branding", "reset")

	if result.code != 0 || !strings.Contains(result.output, "6") {
		t.Fatalf("reset: %d %s %s", result.code, result.output, result.errors)
	}

	download := filepath.Join(t.TempDir(), "mark.png")

	result = run.exec("branding", "download", digest, "--file", download)

	content, err := os.ReadFile(download)

	if result.code != 0 || err != nil || string(content) != "image-bytes" {
		t.Fatalf("download: %d %q %v %s", result.code, content, err, result.errors)
	}

	for _, arguments := range [][]string{
		{"branding", "upload", "banner", upload}, {"branding", "remove", "banner"},
	} {
		if result := run.exec(arguments...); result.code != 2 {
			t.Fatalf("%v: %d %s", arguments, result.code, result.errors)
		}
	}
}
