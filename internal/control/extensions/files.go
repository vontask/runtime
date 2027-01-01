package extensions

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/extension"
)

var packageMediaTypes = map[string]string{
	".css":   "text/css; charset=utf-8",
	".gif":   "image/gif",
	".htm":   "text/html; charset=utf-8",
	".html":  "text/html; charset=utf-8",
	".xhtml": "application/xhtml+xml",
	".ico":   "image/x-icon",
	".jpeg":  "image/jpeg",
	".jpg":   "image/jpeg",
	".js":    "text/javascript; charset=utf-8",
	".json":  "application/json",
	".mjs":   "text/javascript; charset=utf-8",
	".otf":   "font/otf",
	".png":   "image/png",
	".svg":   "image/svg+xml",
	".ttf":   "font/ttf",
	".txt":   "text/plain; charset=utf-8",
	".wasm":  "application/wasm",
	".webp":  "image/webp",
	".woff":  "font/woff",
	".woff2": "font/woff2",
	".xml":   "application/xml",
}

func mediaTypeFor(filePath string) string {
	if mediaType, found := packageMediaTypes[strings.ToLower(path.Ext(filePath))]; found {
		return mediaType
	}

	return "application/octet-stream"
}

func integerHeader(value int) string {
	return strconv.Itoa(value)
}

const (
	frameBootstrapPath = "__runtime_bootstrap.js"
	frameBootstrapETag = `"runtime-frame-bootstrap-1"`
)

// frameBootstrapScript sends a per-document start notice before plugin code runs, answers the dashboard's
// challenge with a proof tied to that document, and removes WebRTC constructors from the frame's main realm.
const frameBootstrapScript = `(function () {
    "use strict";

    if (Object.prototype.hasOwnProperty.call(window, "__runtimeExtensionBootstrap")) {
        return;
    }

    Object.defineProperty(window, "__runtimeExtensionBootstrap", {value: true, configurable: false});

    var parentWindow = window.parent;
    var post = parentWindow.postMessage.bind(parentWindow);
    var randomUUID = crypto.randomUUID.bind(crypto);
    var encoder = new TextEncoder();
    var startId = randomUUID();
    var pendingChallenge = null;
    var connectRequested = false;

    function answer() {
        if (pendingChallenge === null) {
            return;
        }

        var challenge = pendingChallenge;
        pendingChallenge = null;
        post({v: 1, id: randomUUID(), type: "ready", challenge: challenge, proof: proof(challenge)}, "*");
    }

    function proof(challenge) {
        var data = encoder.encode(startId + ":" + challenge);
        var first = 0xcbf29ce484222325n;
        var second = 0x84222325cbf29ce4n;
        var prime = 0x100000001b3n;

        for (var index = 0; index < data.length; index++) {
            var byte = BigInt(data[index]);
            first = BigInt.asUintN(64, (first ^ byte) * prime);
            second = BigInt.asUintN(64, (second ^ BigInt((data[index] + 0x9e) & 0xff)) * prime);
        }

        return first.toString(16).padStart(16, "0") + second.toString(16).padStart(16, "0");
    }

    window.addEventListener("message", function (event) {
        if (event.source !== parentWindow) {
            return;
        }

        var data = event.data;

        if (data === null || typeof data !== "object" || data.v !== 1 || data.type !== "challenge"
            || typeof data.challenge !== "string" || data.challenge.length === 0 || data.challenge.length > 200) {
            return;
        }

        pendingChallenge = data.challenge;

        if (connectRequested) {
            answer();
        }
    });

    window.addEventListener("runtime-extension-connect", function () {
        connectRequested = true;
        answer();
    });

    var names = ["RTCPeerConnection", "webkitRTCPeerConnection", "mozRTCPeerConnection", "RTCDataChannel"];

    for (var index = 0; index < names.length; index++) {
        try {
            Object.defineProperty(window, names[index], {value: undefined, configurable: false, writable: false});
        } catch {}
    }

    post({v: 1, id: randomUUID(), type: "start", startId: startId}, "*");
})();`

func bootstrapURL(origin, digest string) string {
	return strings.TrimSuffix(origin, "/") + "/extensions/" + digest + "/" + frameBootstrapPath
}

func contentSecurity(origin, digest string) string {
	base := strings.TrimSuffix(origin, "/") + "/extensions/" + digest + "/"

	return "default-src 'none'; script-src " + base + "; style-src " + base + " 'unsafe-inline'; img-src " + base +
		" data:; font-src " + base + " data:; connect-src 'none'; form-action 'none'; base-uri 'none'; frame-ancestors " +
		strings.TrimSuffix(origin, "/") + "; sandbox allow-scripts"
}

// connectionAllowlist permits only the package's own files. WebRTC and redirects remain blocked by the defaults and
// still work as defence in depth for browsers that do not implement the header.
func connectionAllowlist(origin, digest string) string {
	base := strings.TrimSuffix(origin, "/") + "/extensions/" + digest + "/*"

	return `("` + base + `"); redirects=block; webrtc=block`
}

func packageHeaders(header http.Header, origin, digest string) {
	header.Del("X-Frame-Options")
	header.Set("Access-Control-Allow-Origin", "*")
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Content-Security-Policy", contentSecurity(origin, digest))
	header.Set("Connection-Allowlist", connectionAllowlist(origin, digest))
	header.Set("Cross-Origin-Opener-Policy", "same-origin")
	header.Set("Cross-Origin-Resource-Policy", "cross-origin")
	header.Set("X-DNS-Prefetch-Control", "off")
}

func injectBootstrap(content []byte, origin, digest string) []byte {
	tag := []byte(`<script src="` + bootstrapURL(origin, digest) + `"></script>`)
	offset := 0

	if bytes.HasPrefix(content, []byte{0xef, 0xbb, 0xbf}) {
		offset = 3
	}

	position := offset

	for position < len(content) &&
		(content[position] == ' ' || content[position] == '\t' ||
			content[position] == '\r' || content[position] == '\n') {
		position++
	}

	const doctype = "<!doctype"

	if position+len(doctype) <= len(content) &&
		strings.EqualFold(string(content[position:position+len(doctype)]), doctype) {
		if boundary := bytes.IndexByte(content[position:], '>'); boundary >= 0 {
			offset = position + boundary + 1
		}
	}

	result := make([]byte, 0, len(content)+len(tag))
	result = append(result, content[:offset]...)
	result = append(result, tag...)
	result = append(result, content[offset:]...)

	return result
}

func documentType(mediaType string) bool {
	lower := strings.ToLower(strings.TrimSpace(strings.Split(mediaType, ";")[0]))

	switch lower {
	case "text/html", "application/xhtml+xml", "application/xml", "text/xml", "image/svg+xml":
		return true
	default:
		return false
	}
}

func attachmentFor(mediaType, destination string) bool {
	if !documentType(mediaType) {
		return false
	}

	switch strings.ToLower(destination) {
	case "document", "object", "embed", "frame":
		return true
	default:
		return false
	}
}

func etagMatches(header, etag string) bool {
	for _, candidate := range strings.Split(header, ",") {
		candidate = strings.TrimSpace(candidate)

		if candidate == "*" {
			return true
		}

		candidate = strings.TrimPrefix(candidate, "W/")

		if candidate == etag {
			return true
		}
	}

	return false
}

func validDigest(digest string) bool {
	if len(digest) != 64 {
		return false
	}

	for _, symbol := range digest {
		if (symbol < '0' || symbol > '9') && (symbol < 'a' || symbol > 'f') {
			return false
		}
	}

	return true
}

func (handler *Handler) archiveFor(ctx context.Context, source database.Source, versionID uuid.UUID, digest string) (*extension.Archive, error) {
	if cached, found := handler.cache.fetch(digest); found {
		return cached, nil
	}

	content, err := loadArchiveBytes(ctx, source, versionID)

	if err != nil {
		return nil, err
	}

	archive, err := extension.OpenArchive(content)

	if err != nil {
		return nil, fmt.Errorf("open stored archive: %w", err)
	}

	if archive.Digest != digest {
		return nil, fmt.Errorf("stored archive digest %s does not match %s", archive.Digest, digest)
	}

	handler.cache.store(digest, archive)

	return archive, nil
}

// ServePackageFile serves a file of an installed package version without authentication. It is registered outside the
// API prefix and outside the contract middleware.
func (handler *Handler) ServePackageFile(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	digest := r.PathValue("digest")
	filePath := r.PathValue("path")
	missingFile := fault.Missing("package file")

	if handler.options.Disabled || !validDigest(digest) || extension.ValidatePackagePath(filePath) != nil {
		httpapi.Fail(w, r, missingFile)

		return
	}

	const lookup = `
		SELECT v.id, s.enabled
		FROM extension_package_versions v CROSS JOIN extension_settings s
		WHERE v.digest = $1 AND v.state = 'installed' AND s.singleton
		LIMIT 1`

	var versionID uuid.UUID
	var enabled bool

	err := handler.pool.QueryRow(ctx, lookup, digest).Scan(&versionID, &enabled)

	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !enabled) {
		httpapi.Fail(w, r, missingFile)

		return
	}

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if filePath == frameBootstrapPath {
		header := w.Header()

		packageHeaders(header, handler.options.Origin, digest)
		header.Set("Cache-Control", "no-cache")
		header.Set("Content-Type", "text/javascript; charset=utf-8")
		header.Set("ETag", frameBootstrapETag)

		if etagMatches(r.Header.Get("If-None-Match"), frameBootstrapETag) {
			w.WriteHeader(http.StatusNotModified)

			return
		}

		header.Set("Content-Length", integerHeader(len(frameBootstrapScript)))

		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusOK)

			return
		}

		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(frameBootstrapScript))

		return
	}

	const fileQuery = "SELECT digest, media_type FROM extension_package_files WHERE version_id = $1 AND path = $2"

	var fileDigest string
	var mediaType string

	err = handler.pool.QueryRow(ctx, fileQuery, versionID, filePath).Scan(&fileDigest, &mediaType)

	if errors.Is(err, pgx.ErrNoRows) {
		httpapi.Fail(w, r, missingFile)

		return
	}

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	archive, err := handler.archiveFor(ctx, handler.pool, versionID, digest)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	content, found := archive.File(filePath)

	if !found {
		httpapi.Fail(w, r, missingFile)

		return
	}

	header := w.Header()
	etag := `"` + fileDigest + `"`

	if documentType(mediaType) && strings.HasPrefix(strings.ToLower(strings.TrimSpace(mediaType)), "text/html") {
		content = injectBootstrap(content, handler.options.Origin, digest)
	}

	packageHeaders(header, handler.options.Origin, digest)
	header.Set("Cache-Control", "public, max-age=31536000, immutable")
	header.Set("ETag", etag)
	header.Set("Content-Type", mediaType)

	if attachmentFor(mediaType, r.Header.Get("Sec-Fetch-Dest")) {
		disposition := mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(filePath)})

		if disposition == "" {
			disposition = "attachment"
		}

		header.Set("Content-Disposition", disposition)
	}

	if etagMatches(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)

		return
	}

	header.Set("Content-Length", integerHeader(len(content)))

	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)

		return
	}

	w.WriteHeader(http.StatusOK)

	// The response is immutable, so a write error only means the client left.
	_, _ = w.Write(content)
}
