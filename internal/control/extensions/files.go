package extensions

import (
	"context"
	"errors"
	"fmt"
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

func contentSecurity(origin, digest string) string {
	base := strings.TrimSuffix(origin, "/") + "/extensions/" + digest + "/"

	return "default-src 'none'; script-src " + base + "; style-src " + base + " 'unsafe-inline'; img-src " + base +
		" data:; font-src " + base + " data:; connect-src 'none'; form-action 'none'; base-uri 'none'; frame-ancestors " +
		strings.TrimSuffix(origin, "/") + "; sandbox allow-scripts"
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

	header.Del("X-Frame-Options")
	header.Set("Access-Control-Allow-Origin", "*")
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Cache-Control", "public, max-age=31536000, immutable")
	header.Set("Content-Security-Policy", contentSecurity(handler.options.Origin, digest))
	header.Set("ETag", etag)
	header.Set("Content-Type", mediaType)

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
