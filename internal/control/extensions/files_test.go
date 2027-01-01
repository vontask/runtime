package extensions

import (
	"strings"
	"testing"
)

func TestFrameBootstrapInjectionFollowsDoctype(t *testing.T) {
	origin := "https://runtime.example"
	digest := strings.Repeat("a", 64)
	injected := string(injectBootstrap(
		[]byte("\xef\xbb\xbf  <!DOCTYPE html><html><body><script src=\"app.js\"></script></body></html>"),
		origin,
		digest,
	))
	wanted := `<!DOCTYPE html><script src="https://runtime.example/extensions/` + digest +
		`/__runtime_bootstrap.js"></script>`

	if !strings.Contains(injected, wanted) {
		t.Fatalf("bootstrap not injected after doctype: %s", injected)
	}

	if !strings.HasPrefix(injected, "\xef\xbb\xbf  <!DOCTYPE html>") {
		t.Fatalf("doctype or BOM moved: %q", injected)
	}

	withoutDoctype := string(injectBootstrap([]byte("<html><body>plain</body></html>"), origin, digest))

	if !strings.HasPrefix(withoutDoctype, `<script src="https://runtime.example/extensions/`+digest+
		`/__runtime_bootstrap.js"></script><html>`) {
		t.Fatalf("bootstrap not first in document without doctype: %s", withoutDoctype)
	}
}

func TestPackageHeadersAllowOnlyPackageAndBlockWebRTC(t *testing.T) {
	origin := "https://runtime.example"
	digest := strings.Repeat("b", 64)
	allowlist := connectionAllowlist(origin, digest)

	for _, fragment := range []string{
		`("https://runtime.example/extensions/` + digest + `/*")`,
		"redirects=block",
		"webrtc=block",
	} {
		if !strings.Contains(allowlist, fragment) {
			t.Errorf("connection allowlist lacks %q: %s", fragment, allowlist)
		}
	}

	if !strings.Contains(contentSecurity(origin, digest), "sandbox allow-scripts") {
		t.Errorf("package policy lacks sandbox: %s", contentSecurity(origin, digest))
	}
}

func TestRenderablePackageFilesAttachForDirectOpening(t *testing.T) {
	cases := []struct {
		name        string
		mediaType   string
		destination string
		attached    bool
	}{
		{"html frame", "text/html; charset=utf-8", "iframe", false},
		{"html document", "text/html; charset=utf-8", "document", true},
		{"html object", "text/html; charset=utf-8", "object", true},
		{"html embed", "text/html; charset=utf-8", "embed", true},
		{"svg direct", "image/svg+xml", "document", true},
		{"svg object", "image/svg+xml", "object", true},
		{"svg image", "image/svg+xml", "image", false},
		{"svg style", "image/svg+xml", "style", false},
		{"xml direct", "application/xml", "document", true},
		{"xhtml direct", "application/xhtml+xml", "document", true},
		{"css", "text/css; charset=utf-8", "document", false},
		{"javascript", "text/javascript; charset=utf-8", "document", false},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := attachmentFor(testCase.mediaType, testCase.destination); got != testCase.attached {
				t.Fatalf("attachmentFor(%q, %q) = %v, want %v", testCase.mediaType, testCase.destination, got, testCase.attached)
			}
		})
	}
}
