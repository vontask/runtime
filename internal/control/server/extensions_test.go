package server_test

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	cryptorand "crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/settings"
	"github.com/vontask/runtime/internal/extension"
)

func extensionTestStart(t *testing.T) *controltest.Control {
	t.Helper()

	return controltest.Start(t, func(configured *settings.Settings) {
		configured.Updates.Version = "1.5.0"
	})
}

func buildExtensionArchive(t *testing.T, manifest *extension.Manifest, files map[string][]byte) []byte {
	t.Helper()

	encoded, err := json.Marshal(manifest)

	if err != nil {
		t.Fatal(err)
	}

	entries := []extension.File{{Path: extension.ManifestPath, Data: encoded}}

	for name, content := range files {
		entries = append(entries, extension.File{Path: name, Data: content})
	}

	archive, err := extension.BuildArchive(entries)

	if err != nil {
		t.Fatalf("build package: %v", err)
	}

	return archive
}

func pluginManifest(id, version string) *extension.Manifest {
	return &extension.Manifest{
		API: extension.APIVersion, ID: id, Name: "Test plugin", Version: version, Kind: extension.KindPlugin,
		Runtime: ">=1.0.0 <2.0.0", Publisher: extension.Publisher{Name: "Acme Pty Ltd"},
		Description: "A plugin for extension tests.",
		Dashboard:   &extension.Dashboard{Entry: "dashboard/index.html"},
		Requests: &extension.Requests{
			Permissions: []string{"instance.read"}, OutboundHosts: []string{"status.example.com"},
			Events: []string{"deployment.*"}, Storage: &extension.StorageLimit{Bytes: 2048},
		},
	}
}

func themeManifest(id, version string, light, dark map[string]string) *extension.Manifest {
	return &extension.Manifest{
		API: extension.APIVersion, ID: id, Name: "Test theme", Version: version, Kind: extension.KindTheme,
		Runtime: ">=1.0.0 <2.0.0", Publisher: extension.Publisher{Name: "Acme Pty Ltd"},
		Description: "A theme for extension tests.",
		Theme: &extension.Theme{
			Tokens: extension.ThemeTokens{Light: light, Dark: dark}, CSS: "theme.css",
		},
	}
}

func extensionUpload(t *testing.T, caller *controltest.Caller, path string, content []byte) controltest.Response {
	t.Helper()

	request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, caller.URL+"/api/v1"+path, bytes.NewReader(content))

	if err != nil {
		t.Fatal(err)
	}

	caller.Authorise(request)
	request.Header.Set("Content-Type", "application/octet-stream")

	response, err := http.DefaultClient.Do(request)

	if err != nil {
		t.Fatal(err)
	}

	defer response.Body.Close()

	body, err := io.ReadAll(response.Body)

	if err != nil {
		t.Fatal(err)
	}

	return controltest.Response{Status: response.StatusCode, Header: response.Header, Body: body}
}

func extensionInspect(t *testing.T, caller *controltest.Caller, content []byte, confirm bool) generated.ExtensionInspection {
	t.Helper()

	query := "/extensions/packages/inspect"

	if confirm {
		query += "?confirmUnsigned=true"
	}

	response := extensionUpload(t, caller, query, content)

	if response.Status != http.StatusOK {
		t.Fatalf("inspect: %d %s", response.Status, response.Body)
	}

	var result generated.ExtensionInspection

	if err := json.Unmarshal(response.Body, &result); err != nil {
		t.Fatal(err)
	}

	return result
}

func extensionInstall(t *testing.T, caller *controltest.Caller, content []byte, digest string, confirm bool) controltest.Response {
	t.Helper()

	query := "/extensions/packages?digest=" + digest
	if confirm {
		query += "&confirmUnsigned=true"
	}

	return extensionUpload(t, caller, query, content)
}

func extensionInstallOK(t *testing.T, caller *controltest.Caller, content []byte, confirm bool) generated.ExtensionPackageVersion {
	t.Helper()

	digest := extension.ArchiveDigest(content)
	response := extensionInstall(t, caller, content, digest, confirm)

	if response.Status != http.StatusCreated {
		t.Fatalf("install: %d %s", response.Status, response.Body)
	}

	var version generated.ExtensionPackageVersion

	if err := json.Unmarshal(response.Body, &version); err != nil {
		t.Fatal(err)
	}

	return version
}

type extensionReply struct {
	Status int
	Header http.Header
	Length int64
}

func extensionFile(t *testing.T, control *controltest.Control, path string, header http.Header) (extensionReply, []byte) {
	t.Helper()

	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, control.URL+path, nil)

	if err != nil {
		t.Fatal(err)
	}

	for name, values := range header {
		for _, value := range values {
			request.Header.Add(name, value)
		}
	}

	response, err := http.DefaultClient.Do(request)

	if err != nil {
		t.Fatal(err)
	}

	defer response.Body.Close()

	body, err := io.ReadAll(response.Body)

	if err != nil {
		t.Fatal(err)
	}

	return extensionReply{Status: response.StatusCode, Header: response.Header, Length: response.ContentLength}, body
}

func extensionCount(t *testing.T, control *controltest.Control, query string, arguments ...any) int {
	t.Helper()

	var count int

	if err := control.Pool.QueryRow(t.Context(), query, arguments...).Scan(&count); err != nil {
		t.Fatal(err)
	}

	return count
}

func TestExtensionPackagesFilesTombstonesAndDependencies(t *testing.T) {
	control := extensionTestStart(t)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")

	// Only installation administrators may manage packages. A workspace token never does.
	refuse(t, control.Anonymous(), "unauthenticated", get, "/extensions/packages", nil)
	token := create[generated.TokenCreated](t, root, prefix+"/tokens", object{"name": "ci"}).Value
	bearer := control.Bearer(token)
	refuse(t, bearer, "forbidden", get, "/extensions/packages", nil)
	refuse(t, bearer, "forbidden", get, "/extensions/state", nil)
	_ = workspace

	content := buildExtensionArchive(t, pluginManifest("acme/status", "1.0.0"), map[string][]byte{
		"dashboard/index.html": []byte("<!doctype html><script src=\"app.js\"></script>"),
		"dashboard/app.js":     []byte("console.log('ok')"),
		"dashboard/file.html": []byte(
			"<!doctype html><script src=\"/extensions/x/attack.js\"></script>",
		),
		"dashboard/file.svg": []byte(
			`<svg xmlns="http://www.w3.org/2000/svg"><script href="/extensions/x/attack.js"/></svg>`,
		),
		"dashboard/file.xml": []byte(`<?xml version="1.0"?><root/>`),
		"dashboard/file.xhtml": []byte(
			`<?xml version="1.0"?><html xmlns="http://www.w3.org/1999/xhtml"><body/></html>`,
		),
	})
	digest := extension.ArchiveDigest(content)

	inspection := extensionInspect(t, root, content, false)

	if inspection.Digest != digest || inspection.Installable || !inspection.RequiresConfirmation ||
		len(inspection.Blockers) == 0 || inspection.Blockers[0].Code != "unsigned_confirmation_required" {
		t.Fatalf("inspection before confirmation: %+v", inspection)
	}

	if inspection.Manifest.ID != "acme/status" || inspection.Requests.StorageBytes != 2048 ||
		len(inspection.Requests.Permissions) != 1 || !inspection.Compatibility.Compatible ||
		inspection.Resolution.Packages == nil {
		t.Fatalf("inspection details: %+v", inspection)
	}

	confirmed := extensionInspect(t, root, content, true)

	if !confirmed.Installable || confirmed.RequiresConfirmation || len(confirmed.Blockers) != 0 {
		t.Fatalf("inspection after confirmation: %+v", confirmed)
	}

	// A different archive digest is refused before installation.
	if response := extensionInstall(t, root, content, strings.Repeat("0", 64), true); response.Status != http.StatusConflict ||
		!strings.Contains(string(response.Body), "digest_mismatch") {
		t.Fatalf("changed digest: %d %s", response.Status, response.Body)
	}

	if response := extensionInstall(t, root, content, digest, false); response.Status != http.StatusConflict {
		t.Fatalf("unconfirmed install: %d %s", response.Status, response.Body)
	}

	version := extensionInstallOK(t, root, content, true)

	if version.State != generated.ExtensionPackageVersionStateInstalled || version.Digest != digest ||
		version.FileCount != 7 || version.Manifest == nil || version.Manifest.ID != "acme/status" {
		t.Fatalf("installed version: %+v", version)
	}

	// Repeating the same archive is idempotent and keeps one version row.
	again := extensionInstallOK(t, root, content, true)

	if again.VersionID != version.VersionID {
		t.Fatalf("repeat install created %s instead of %s", again.VersionID, version.VersionID)
	}

	if count := extensionCount(t, control,
		"SELECT count(*) FROM extension_package_versions WHERE package_id = 'acme/status' AND version = '1.0.0'"); count != 1 {
		t.Fatalf("one version expected, found %d", count)
	}

	if count := extensionCount(t, control,
		"SELECT count(*) FROM extension_package_requests WHERE version_id = $1", version.VersionID); count < 4 {
		t.Fatalf("requests not stored: %d", count)
	}

	// Package files carry their exact headers, media type, conditional request, and no X-Frame-Options.
	filePath := "/extensions/" + digest + "/dashboard/index.html"

	served, body := extensionFile(t, control, filePath, nil)

	if served.Status != http.StatusOK || len(body) == 0 {
		t.Fatalf("package file: %d %q", served.Status, body)
	}

	for name, wanted := range map[string]string{
		"Access-Control-Allow-Origin":  "*",
		"X-Content-Type-Options":       "nosniff",
		"Content-Type":                 "text/html; charset=utf-8",
		"Cross-Origin-Opener-Policy":   "same-origin",
		"Cross-Origin-Resource-Policy": "cross-origin",
		"X-DNS-Prefetch-Control":       "off",
		"Connection-Allowlist":         `("` + control.URL + `/extensions/` + digest + `/*"); redirects=block; webrtc=block`,
	} {
		if got := served.Header.Get(name); got != wanted {
			t.Errorf("%s = %q, want %q", name, got, wanted)
		}
	}

	if !strings.Contains(served.Header.Get("Cache-Control"), "immutable") {
		t.Errorf("cache control %q", served.Header.Get("Cache-Control"))
	}

	if !strings.Contains(string(body), `/extensions/`+digest+`/__runtime_bootstrap.js`) {
		t.Errorf("package HTML lacks the frame bootstrap: %s", body)
	}

	policy := served.Header.Get("Content-Security-Policy")

	for _, fragment := range []string{
		"default-src 'none'", "script-src " + control.URL + "/extensions/" + digest + "/",
		"frame-ancestors " + control.URL, "sandbox allow-scripts", "connect-src 'none'",
	} {
		if !strings.Contains(policy, fragment) {
			t.Errorf("content security policy lacks %q: %s", fragment, policy)
		}
	}

	if got := served.Header.Get("X-Frame-Options"); got != "" {
		t.Errorf("X-Frame-Options on package file = %q", got)
	}

	documentHTML, _ := extensionFile(t, control, "/extensions/"+digest+"/dashboard/file.html",
		http.Header{"Sec-Fetch-Dest": {"document"}})
	objectSVG, _ := extensionFile(t, control, "/extensions/"+digest+"/dashboard/file.svg",
		http.Header{"Sec-Fetch-Dest": {"document"}})
	imageSVG, _ := extensionFile(t, control, "/extensions/"+digest+"/dashboard/file.svg",
		http.Header{"Sec-Fetch-Dest": {"image"}})

	if documentHTML.Status != http.StatusOK || !strings.HasPrefix(documentHTML.Header.Get("Content-Disposition"), "attachment") {
		t.Errorf("direct HTML opening: %d %q", documentHTML.Status, documentHTML.Header.Get("Content-Disposition"))
	}

	if !strings.HasPrefix(objectSVG.Header.Get("Content-Disposition"), "attachment") ||
		objectSVG.Header.Get("Content-Type") != "image/svg+xml" {
		t.Errorf("SVG package file headers: %v", objectSVG.Header)
	}

	if imageSVG.Header.Get("Content-Disposition") != "" {
		t.Errorf("SVG as an image must not be an attachment: %q", imageSVG.Header.Get("Content-Disposition"))
	}

	inlineHTML, _ := extensionFile(t, control, "/extensions/"+digest+"/dashboard/file.html",
		http.Header{"Sec-Fetch-Dest": {"iframe"}})

	if inlineHTML.Header.Get("Content-Disposition") != "" {
		t.Errorf("iframe HTML must stay inline: %q", inlineHTML.Header.Get("Content-Disposition"))
	}

	bootstrap, bootstrapBody := extensionFile(t, control, "/extensions/"+digest+"/__runtime_bootstrap.js", nil)

	if bootstrap.Status != http.StatusOK || !strings.Contains(string(bootstrapBody), "addEventListener") {
		t.Errorf("bootstrap script: %d", bootstrap.Status)
	}

	etag := served.Header.Get("ETag")
	if etag == "" {
		t.Fatal("package file has no ETag")
	}

	notModified, empty := extensionFile(t, control, filePath, http.Header{"If-None-Match": {etag}})

	if notModified.Status != http.StatusNotModified || len(empty) != 0 {
		t.Fatalf("conditional request: %d %q", notModified.Status, empty)
	}

	headRequest, _ := http.NewRequestWithContext(t.Context(), http.MethodHead, control.URL+filePath, nil)
	headResponse, err := http.DefaultClient.Do(headRequest)

	if err != nil {
		t.Fatal(err)
	}

	headBody, _ := io.ReadAll(headResponse.Body)
	_ = headResponse.Body.Close()

	if headResponse.StatusCode != http.StatusOK || len(headBody) != 0 || headResponse.ContentLength <= 0 {
		t.Fatalf("HEAD: %d length %d body %q", headResponse.StatusCode, headResponse.ContentLength, headBody)
	}

	served, _ = extensionFile(t, control, "/extensions/"+strings.Repeat("a", 64)+"/x.js", nil)

	if served.Status != http.StatusNotFound {
		t.Fatalf("unknown digest: %d", served.Status)
	}

	served, _ = extensionFile(t, control, "/extensions/"+digest+"/missing.js", nil)

	if served.Status != http.StatusNotFound {
		t.Fatalf("missing file: %d", served.Status)
	}

	// A second version of the same package is refused when it reuses the version with another archive.
	other := buildExtensionArchive(t, pluginManifest("acme/status", "1.0.0"), map[string][]byte{
		"dashboard/index.html": []byte("<!doctype html>changed"),
	})

	response := extensionInstall(t, root, other, extension.ArchiveDigest(other), true)

	if response.Status != http.StatusConflict || !strings.Contains(string(response.Body), "version_immutable") {
		t.Fatalf("immutable version: %d %s", response.Status, response.Body)
	}

	noise := make([]byte, 1200<<10)

	if _, err := cryptorand.Read(noise); err != nil {
		t.Fatal(err)
	}

	newer := buildExtensionArchive(t, pluginManifest("acme/status", "1.1.0"), map[string][]byte{
		"dashboard/index.html": []byte("<!doctype html>newer"),
		"assets/noise.bin":     noise,
	})
	newerVersion := extensionInstallOK(t, root, newer, true)

	if count := extensionCount(t, control,
		"SELECT count(*) FROM extension_package_chunks WHERE version_id = $1", newerVersion.VersionID); count < 2 {
		t.Fatalf("archive stored in %d chunks, want at least 2", count)
	}

	served, largeBody := extensionFile(t, control, "/extensions/"+newerVersion.Digest+"/assets/noise.bin", nil)

	if served.Status != http.StatusOK || len(largeBody) != len(noise) {
		t.Fatalf("chunked package file: %d bytes=%d", served.Status, len(largeBody))
	}

	dependant := pluginManifest("acme/widget", "1.0.0")
	dependant.Dependencies = map[string]string{"acme/status": "1.0.0"}
	dependantArchive := buildExtensionArchive(t, dependant, map[string][]byte{
		"dashboard/index.html": []byte("<!doctype html>widget"),
	})
	dependantVersion := extensionInstallOK(t, root, dependantArchive, true)

	if count := extensionCount(t, control,
		"SELECT count(*) FROM extension_package_dependencies WHERE version_id = $1 AND dependency_id = 'acme/status'",
		dependantVersion.VersionID); count != 1 {
		t.Fatalf("dependency rows: %d", count)
	}

	// Removal refuses while a dependant needs exactly this version.
	refused := root.Send(t, http.MethodDelete, "/extensions/packages/acme%2Fstatus/versions/1.0.0", nil)

	if refused.Status != http.StatusConflict || !strings.Contains(string(refused.Body), "version_in_use") ||
		!strings.Contains(string(refused.Body), "acme/widget") {
		t.Fatalf("remove with dependant: %d %s", refused.Status, refused.Body)
	}

	// The dependant can be removed, and then the version becomes a tombstone.
	succeed(t, root, http.StatusNoContent, http.MethodDelete, "/extensions/packages/acme%2Fwidget/versions/1.0.0", nil)
	succeed(t, root, http.StatusNoContent, http.MethodDelete, "/extensions/packages/acme%2Fstatus/versions/1.0.0", nil)

	if count := extensionCount(t, control,
		"SELECT count(*) FROM extension_package_chunks WHERE version_id = $1", version.VersionID); count != 0 {
		t.Fatalf("removed archive chunks remain: %d", count)
	}

	packageDetail := read[generated.ExtensionPackage](t, root, "/extensions/packages/acme%2Fstatus")

	if len(packageDetail.Versions) != 2 {
		t.Fatalf("versions after removal: %+v", packageDetail.Versions)
	}

	removedFound := false
	for _, item := range packageDetail.Versions {
		if item.Version == "1.0.0" {
			removedFound = item.State == generated.ExtensionPackageVersionStateRemoved && item.VersionID == version.VersionID
		}
	}

	if !removedFound {
		t.Fatalf("tombstone missing: %+v", packageDetail.Versions)
	}

	served, _ = extensionFile(t, control, filePath, nil)

	if served.Status != http.StatusNotFound {
		t.Fatalf("removed package file: %d", served.Status)
	}

	// The tombstone prevents another archive from claiming the same version.
	if response := extensionInstall(t, root, other, extension.ArchiveDigest(other), true); response.Status != http.StatusConflict {
		t.Fatalf("removed version another archive: %d %s", response.Status, response.Body)
	}

	if response := extensionInstall(t, root, content, digest, true); response.Status != http.StatusConflict {
		t.Fatalf("removed version same archive: %d %s", response.Status, response.Body)
	}

	// The list includes a removed state and paginates.
	listed := read[generated.ExtensionPackagePage](t, root, "/extensions/packages?limit=1")

	if len(listed.Items) != 1 || listed.NextCursor == nil {
		t.Fatalf("first page: %+v", listed)
	}

	secondPage := read[generated.ExtensionPackagePage](t, root, "/extensions/packages?limit=1&cursor="+url.QueryEscape(*listed.NextCursor))

	if len(secondPage.Items) != 1 || secondPage.NextCursor != nil || secondPage.Items[0].ID == listed.Items[0].ID {
		t.Fatalf("second page: %+v", secondPage)
	}

	// Storage survives until removal confirms its deletion.
	if _, err := control.Pool.Exec(t.Context(),
		`INSERT INTO extension_storage (workspace_id, package_id, scope_id, key, value, activation_id)
		VALUES ($1, 'acme/status', $2, 'counter', '\x01', NULL)`,
		workspace.ID, workspace.RootScopeID); err != nil {
		t.Fatal(err)
	}

	succeed(t, root, http.StatusNoContent, http.MethodDelete,
		"/extensions/packages/acme%2Fstatus/versions/1.1.0?deleteStorage=true", nil)

	if count := extensionCount(t, control,
		"SELECT count(*) FROM extension_storage WHERE package_id = 'acme/status'"); count != 0 {
		t.Fatalf("confirmed storage deletion left %d rows", count)
	}

	// Audit actions are installation-level and name the digest.
	for _, action := range []string{"extension.package_inspected", "extension.package.installed", "extension.package.removed"} {
		if count := extensionCount(t, control,
			"SELECT count(*) FROM audits WHERE workspace_id IS NULL AND action = $1", action); count == 0 {
			t.Errorf("missing audit action %s", action)
		}
	}

	if count := extensionCount(t, control,
		"SELECT count(*) FROM audits WHERE action = 'extension.package.installed' AND details->>'digest' = $1", digest); count != 1 {
		t.Errorf("installation audit count with digest = %d", count)
	}
}

// TestExtensionPackageFilesUseConfiguredPublicOrigin covers a TLS proxy forwarding plain HTTP: the injected script
// address is root-relative, while the policy and allowlist use the configured public origin, never the request host.
func TestExtensionPackageFilesUseConfiguredPublicOrigin(t *testing.T) {
	public, err := url.Parse("https://runtime.example")

	if err != nil {
		t.Fatal(err)
	}

	control := extensionTestStart(t)
	root := control.Setup(t)
	proxied := controltest.Join(t, control, func(configured *settings.Settings) {
		configured.Origin = public
	})
	original := "<!doctype html><p>proxy frame</p>"
	content := buildExtensionArchive(t, pluginManifest("acme/proxy", "1.0.0"), map[string][]byte{
		"dashboard/index.html": []byte(original),
	})
	version := extensionInstallOK(t, root, content, true)
	address := "/extensions/" + version.Digest + "/dashboard/index.html"
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, proxied.URL+address, nil)

	if err != nil {
		t.Fatal(err)
	}

	request.Host = "forged.example"
	response, err := http.DefaultClient.Do(request)

	if err != nil {
		t.Fatal(err)
	}

	defer response.Body.Close()

	body, err := io.ReadAll(response.Body)

	if err != nil {
		t.Fatal(err)
	}

	expected := "<!doctype html>" + `<script src="/extensions/` + version.Digest +
		`/__runtime_bootstrap.js"></script><p>proxy frame</p>`

	if response.StatusCode != http.StatusOK || string(body) != expected {
		t.Fatalf("proxied frame %s: %d %q, want %q", address, response.StatusCode, body, expected)
	}

	if strings.Contains(string(body), proxied.URL) || strings.Contains(string(body), "forged.example") ||
		strings.Contains(string(body), "http://") {
		t.Errorf("injected address leaked the plain HTTP or request host: %s", body)
	}

	base := "https://runtime.example/extensions/" + version.Digest + "/"
	policy := response.Header.Get("Content-Security-Policy")

	if !strings.Contains(policy, "script-src "+base) || !strings.Contains(policy, "frame-ancestors https://runtime.example") {
		t.Errorf("policy does not use the configured public origin: %q", policy)
	}

	if allowlist := response.Header.Get("Connection-Allowlist"); !strings.Contains(allowlist, `("`+base+`*")`) {
		t.Errorf("allowlist does not use the configured public origin: %q", allowlist)
	}
}

func TestExtensionPublisherKeysSignaturesAndState(t *testing.T) {
	control := extensionTestStart(t)
	root := control.Setup(t)

	public, private, err := extension.GenerateKeyPair()

	if err != nil {
		t.Fatal(err)
	}

	raw := buildExtensionArchive(t, pluginManifest("acme/signed", "1.0.0"), map[string][]byte{
		"dashboard/index.html": []byte("<!doctype html>signed"),
	})
	signed, err := extension.SignArchive(raw, private)

	if err != nil {
		t.Fatal(err)
	}

	unsignedInspection := extensionInspect(t, root, signed, false)

	if !unsignedInspection.Signature.Signed || unsignedInspection.Signature.Trusted ||
		!unsignedInspection.RequiresConfirmation {
		t.Fatalf("untrusted signature: %+v", unsignedInspection.Signature)
	}

	pem, err := extension.EncodePublicKey(public)

	if err != nil {
		t.Fatal(err)
	}

	key := create[generated.ExtensionPublisherKey](t, root, "/extensions/publisher-keys", object{
		"publisher": "acme", "publicKey": string(pem), "label": "Release key",
	})

	if key.Publisher != "acme" || key.Fingerprint != extension.KeyID(public) || key.Revoked {
		t.Fatalf("publisher key: %+v", key)
	}

	if response := root.Send(t, http.MethodPost, "/extensions/publisher-keys", object{
		"publisher": "acme", "publicKey": string(pem),
	}); response.Status != http.StatusConflict {
		t.Fatalf("duplicate key: %d %s", response.Status, response.Body)
	}

	trusted := extensionInspect(t, root, signed, false)

	if !trusted.Signature.Trusted || trusted.Signature.PublisherKeyID == nil ||
		*trusted.Signature.PublisherKeyID != key.ID || !trusted.Installable || trusted.RequiresConfirmation {
		t.Fatalf("trusted signature: %+v", trusted)
	}

	installed := extensionInstallOK(t, root, signed, false)

	if installed.Signature.Trusted != true || installed.Signature.KeyID == nil ||
		*installed.Signature.KeyID != extension.KeyID(public) {
		t.Fatalf("installed signature info: %+v", installed.Signature)
	}

	listed := read[generated.ExtensionPublisherKeyPage](t, root, "/extensions/publisher-keys")

	if len(listed.Items) != 1 || listed.Items[0].ID != key.ID {
		t.Fatalf("publisher key list: %+v", listed)
	}

	succeed(t, root, http.StatusNoContent, http.MethodDelete, "/extensions/publisher-keys/"+key.ID.String(), nil)

	otherSignedRaw := buildExtensionArchive(t, pluginManifest("acme/signed-other", "1.0.0"), map[string][]byte{
		"dashboard/index.html": []byte("<!doctype html>signed-other"),
	})
	otherSigned, err := extension.SignArchive(otherSignedRaw, private)

	if err != nil {
		t.Fatal(err)
	}

	afterRevoke := extensionInspect(t, root, otherSigned, false)

	if afterRevoke.Signature.Trusted || !afterRevoke.RequiresConfirmation {
		t.Fatalf("revoked key still trusted: %+v", afterRevoke.Signature)
	}

	for _, action := range []string{"extension.publisher_key.added", "extension.publisher_key.removed"} {
		if count := extensionCount(t, control,
			"SELECT count(*) FROM audits WHERE workspace_id IS NULL AND action = $1", action); count == 0 {
			t.Errorf("missing audit action %s", action)
		}
	}

	// Requiring signatures refuses an unsigned package even when confirmation is offered.
	state := read[generated.ExtensionState](t, root, "/extensions/state")

	if !state.Enabled || !state.EffectiveEnabled || state.Revision != 0 {
		t.Fatalf("initial state: %+v", state)
	}

	updated := putExtensionState(t, root, object{
		"revision": state.Revision, "signaturesRequired": true,
	}, http.StatusOK)

	if !updated.SignaturesRequired || updated.Revision != state.Revision+1 {
		t.Fatalf("updated state: %+v", updated)
	}

	stale := root.Send(t, http.MethodPut, "/extensions/state", object{
		"revision": state.Revision, "enabled": false,
	})

	if stale.Status != http.StatusConflict || !strings.Contains(string(stale.Body), "extension_state_changed") {
		t.Fatalf("stale state update: %d %s", stale.Status, stale.Body)
	}

	unsigned := buildExtensionArchive(t, pluginManifest("acme/unsigned", "1.0.0"), map[string][]byte{
		"dashboard/index.html": []byte("<!doctype html>unsigned"),
	})
	inspection := extensionInspect(t, root, unsigned, true)

	if inspection.Installable || len(inspection.Blockers) != 1 || inspection.Blockers[0].Code != "signature_required" {
		t.Fatalf("signature-required inspection: %+v", inspection.Blockers)
	}

	if response := extensionInstall(
		t, root, unsigned, extension.ArchiveDigest(unsigned), true,
	); response.Status != http.StatusConflict {
		t.Fatalf("unsigned install with signatures required: %d %s", response.Status, response.Body)
	}

	// Development builds accept a runtime range with a visible warning.
	development := controltest.Start(t)
	developmentRoot := development.Setup(t)
	devInspection := extensionInspect(t, developmentRoot, buildExtensionArchive(t, pluginManifest("acme/dev", "1.0.0"), map[string][]byte{
		"dashboard/index.html": []byte("<!doctype html>dev"),
	}), true)

	if !devInspection.Compatibility.Development || !devInspection.Compatibility.Compatible ||
		len(devInspection.Compatibility.Warnings) == 0 || !devInspection.Installable {
		t.Fatalf("development compatibility: %+v", devInspection.Compatibility)
	}

	// An incompatible server version refuses the runtime range.
	old := controltest.Start(t, func(configured *settings.Settings) {
		configured.Updates.Version = "0.5.0"
	})
	oldRoot := old.Setup(t)
	oldInspection := extensionInspect(t, oldRoot, buildExtensionArchive(t, pluginManifest("acme/old", "1.0.0"), map[string][]byte{
		"dashboard/index.html": []byte("<!doctype html>old"),
	}), true)

	if oldInspection.Compatibility.Compatible || oldInspection.Installable ||
		len(oldInspection.Blockers) == 0 || oldInspection.Blockers[0].Code != "runtime_incompatible" {
		t.Fatalf("old server compatibility: %+v", oldInspection)
	}
}

func putExtensionState(t *testing.T, caller *controltest.Caller, body any, status int) generated.ExtensionState {
	t.Helper()

	response := caller.Send(t, http.MethodPut, "/extensions/state", body)

	if response.Status != status {
		t.Fatalf("PUT /extensions/state: %d %s", response.Status, response.Body)
	}

	var state generated.ExtensionState

	if err := json.Unmarshal(response.Body, &state); err != nil {
		t.Fatal(err)
	}

	return state
}

func TestExtensionHostileAndOversizedArchives(t *testing.T) {
	control := extensionTestStart(t)
	root := control.Setup(t)

	// A ZIP with a traversal path is refused and nothing is stored.
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	entry, err := writer.Create("../escape.txt")

	if err != nil {
		t.Fatal(err)
	}

	_, _ = entry.Write([]byte("no"))

	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	response := extensionUpload(t, root, "/extensions/packages/inspect", buffer.Bytes())

	if response.Status != http.StatusUnprocessableEntity || !strings.Contains(string(response.Body), "invalid_package") {
		t.Fatalf("hostile archive: %d %s", response.Status, response.Body)
	}

	badManifest := []byte(`{"api":"v0alpha1","id":"acme/bad","name":"Bad","version":"1.0.0","kind":"theme","runtime":">=1.0.0","publisher":{"name":"Acme"},"description":"Bad","unknown":true}`)

	var badBuffer bytes.Buffer
	badWriter := zip.NewWriter(&badBuffer)
	manifestEntry, _ := badWriter.Create("manifest.json")
	_, _ = manifestEntry.Write(badManifest)
	_ = badWriter.Close()

	response = extensionUpload(t, root, "/extensions/packages/inspect", badBuffer.Bytes())

	if response.Status != http.StatusUnprocessableEntity || !strings.Contains(string(response.Body), "invalid_package") {
		t.Fatalf("unknown manifest field: %d %s", response.Status, response.Body)
	}

	if count := extensionCount(t, control, "SELECT count(*) FROM extension_packages"); count != 0 {
		t.Fatalf("hostile archives stored %d packages", count)
	}

	// An archive above 32 MiB is refused by the server before it is opened.
	large := make([]byte, extension.MaxArchiveBytes+1)
	response = extensionUpload(t, root, "/extensions/packages/inspect", large)

	if response.Status != http.StatusRequestEntityTooLarge || !strings.Contains(string(response.Body), "body_too_large") {
		t.Fatalf("oversized archive: %d %s", response.Status, response.Body)
	}

	// The upload limit is raised only for the two package paths.
	response = root.Send(t, http.MethodPost, "/workspaces", map[string]any{
		"slug": "x", "name": strings.Repeat("a", 5<<20),
	})

	if response.Status != http.StatusRequestEntityTooLarge && response.Status != http.StatusBadRequest {
		t.Fatalf("ordinary endpoint accepted a large body: %d", response.Status)
	}
}

func TestExtensionConcurrentInstallAcrossServers(t *testing.T) {
	control := extensionTestStart(t)
	root := control.Setup(t)
	origin := root.Origin
	replica := controltest.Join(t, control, func(configured *settings.Settings) {
		configured.Updates.Version = "1.5.0"
		parsed, _ := url.Parse(origin)
		configured.Origin = parsed
	})
	twin := *root
	twin.URL = replica.URL

	content := buildExtensionArchive(t, pluginManifest("acme/concurrent", "1.0.0"), map[string][]byte{
		"dashboard/index.html": []byte("<!doctype html>concurrent"),
	})
	digest := extension.ArchiveDigest(content)

	var wait sync.WaitGroup
	results := make([]controltest.Response, 2)

	for index, caller := range []*controltest.Caller{root, &twin} {
		wait.Add(1)

		go func() {
			defer wait.Done()

			results[index] = extensionInstall(t, caller, content, digest, true)
		}()
	}

	wait.Wait()

	var firstID string

	for index, response := range results {
		if response.Status != http.StatusCreated {
			t.Fatalf("server %d: %d %s", index, response.Status, response.Body)
		}

		var version generated.ExtensionPackageVersion

		if err := json.Unmarshal(response.Body, &version); err != nil {
			t.Fatal(err)
		}

		if firstID == "" {
			firstID = version.VersionID.String()
		} else if version.VersionID.String() != firstID {
			t.Fatalf("servers installed different versions: %s and %s", firstID, version.VersionID)
		}
	}

	if count := extensionCount(t, control,
		"SELECT count(*) FROM extension_package_versions WHERE package_id = 'acme/concurrent'"); count != 1 {
		t.Fatalf("concurrent install stored %d versions", count)
	}

	if count := extensionCount(t, control,
		"SELECT count(*) FROM audits WHERE action = 'extension.package.installed' AND details->>'packageId' = 'acme/concurrent'"); count != 1 {
		t.Fatalf("concurrent install audited %d times", count)
	}

	// Both servers can serve package files, and a server with extensions switched off refuses them without touching
	// the database setting.
	disabled := controltest.Join(t, control, func(configured *settings.Settings) {
		configured.ExtensionsDisabled = true
	})
	served, _ := extensionFile(t, control, "/extensions/"+digest+"/dashboard/index.html", nil)

	if served.Status != http.StatusOK {
		t.Fatalf("enabled server file: %d", served.Status)
	}

	served, _ = extensionFile(t, disabled, "/extensions/"+digest+"/dashboard/index.html", nil)

	if served.Status != http.StatusNotFound {
		t.Fatalf("disabled server file: %d", served.Status)
	}

	state := read[generated.ExtensionState](t, root, "/extensions/state")

	if !state.Enabled || !state.EffectiveEnabled || state.EnvironmentDisabled {
		t.Fatalf("state on normal server: %+v", state)
	}
}

func TestExtensionRemovalSerialisesWithDependentInstall(t *testing.T) {
	control := extensionTestStart(t)
	root := control.Setup(t)

	baseContent := buildExtensionArchive(t, pluginManifest("acme/base", "1.0.0"), map[string][]byte{
		"dashboard/index.html": []byte("<!doctype html>base"),
	})
	extensionInstallOK(t, root, baseContent, true)

	dependent := pluginManifest("acme/consumer", "1.0.0")
	dependent.Dependencies = map[string]string{"acme/base": "^1.0.0"}
	consumerContent := buildExtensionArchive(t, dependent, map[string][]byte{
		"dashboard/index.html": []byte("<!doctype html>consumer"),
	})

	const blockKey = 424242
	const setup = `
		CREATE OR REPLACE FUNCTION test_block_extension_dependency() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF NEW.dependency_id = 'acme/base' THEN
				PERFORM pg_advisory_xact_lock(424242);
			END IF;
			RETURN NEW;
		END $$;
		CREATE TRIGGER test_block_extension_dependency BEFORE INSERT ON extension_package_dependencies
		FOR EACH ROW EXECUTE FUNCTION test_block_extension_dependency();`

	if _, err := control.Pool.Exec(t.Context(), setup); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		_, _ = control.Pool.Exec(t.Context(),
			"DROP TRIGGER IF EXISTS test_block_extension_dependency ON extension_package_dependencies")
		_, _ = control.Pool.Exec(t.Context(), "DROP FUNCTION IF EXISTS test_block_extension_dependency()")
	})

	holder, err := control.Pool.Acquire(t.Context())

	if err != nil {
		t.Fatal(err)
	}

	if _, err := holder.Exec(t.Context(), "SELECT pg_advisory_lock($1)", blockKey); err != nil {
		holder.Release()
		t.Fatal(err)
	}

	released := false
	release := func() {
		if !released {
			_, _ = holder.Exec(t.Context(), "SELECT pg_advisory_unlock($1)", blockKey)
			holder.Release()
			released = true
		}
	}

	defer release()

	installResult := make(chan controltest.Response, 1)
	digest := extension.ArchiveDigest(consumerContent)

	go func() {
		installResult <- extensionInstall(t, root, consumerContent, digest, true)
	}()

	deadline := time.Now().Add(10 * time.Second)

	for {
		var waiting int

		if err := control.Pool.QueryRow(t.Context(),
			"SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND NOT granted").Scan(&waiting); err != nil {
			t.Fatal(err)
		}

		if waiting > 0 {
			break
		}

		if time.Now().After(deadline) {
			t.Fatal("install did not reach the dependency insert")
		}

		time.Sleep(20 * time.Millisecond)
	}

	removeResult := make(chan controltest.Response, 1)

	go func() {
		removeResult <- root.Send(t, http.MethodDelete, "/extensions/packages/acme%2Fbase/versions/1.0.0", nil)
	}()

	var removed *controltest.Response

	select {
	case response := <-removeResult:
		removed = &response
	case <-time.After(500 * time.Millisecond):
	}

	release()

	installed := <-installResult

	if installed.Status != http.StatusCreated {
		t.Fatalf("install: %d %s", installed.Status, installed.Body)
	}

	if removed == nil {
		response := <-removeResult
		removed = &response
	}

	if removed.Status != http.StatusConflict {
		t.Fatalf("remove of a dependency during installation: %d %s", removed.Status, removed.Body)
	}

	if count := extensionCount(t, control,
		`SELECT count(*) FROM extension_package_versions v
		 JOIN extension_package_dependencies d ON d.version_id = v.id
		 WHERE d.dependency_id = 'acme/base' AND v.package_id = 'acme/consumer' AND v.state = 'installed'`); count != 1 {
		t.Fatalf("dependent installation count = %d", count)
	}
}

func extensionNotifyListener(t *testing.T, control *controltest.Control, channels ...string) *pgx.Conn {
	t.Helper()

	acquired, err := control.Pool.Acquire(t.Context())

	if err != nil {
		t.Fatal(err)
	}

	raw := acquired.Hijack()

	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		_ = raw.Close(cleanup)
	})

	for _, channel := range channels {
		if _, err := raw.Exec(t.Context(), "LISTEN "+channel); err != nil {
			t.Fatal(err)
		}
	}

	return raw
}

func extensionAwaitNotification(t *testing.T, listener *pgx.Conn, channel string, timeout time.Duration) bool {
	t.Helper()

	limited, cancel := context.WithTimeout(t.Context(), timeout)
	defer cancel()

	for {
		notification, err := listener.WaitForNotification(limited)

		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) || limited.Err() != nil {
				return false
			}

			t.Fatalf("wait for %s: %v", channel, err)
		}

		if notification.Channel == channel {
			return true
		}
	}
}

func extensionAwaitAdvisoryWaiter(t *testing.T, control *controltest.Control, timeout time.Duration) bool {
	t.Helper()

	limited, cancel := context.WithTimeout(t.Context(), timeout)
	defer cancel()

	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()

	for {
		var waiting int

		err := control.Pool.QueryRow(limited,
			"SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND NOT granted").Scan(&waiting)

		if err != nil {
			if limited.Err() != nil {
				return false
			}

			t.Fatal(err)
		}

		if waiting > 0 {
			return true
		}

		select {
		case <-limited.Done():
			return false
		case <-ticker.C:
		}
	}
}

func extensionAwaitResponse(
	t *testing.T, results <-chan controltest.Response, subject string,
) controltest.Response {
	t.Helper()

	select {
	case response := <-results:
		return response
	case <-time.After(30 * time.Second):
		t.Fatalf("timed out waiting for %s", subject)

		return controltest.Response{}
	}
}

func extensionSessionLock(t *testing.T, control *controltest.Control, key int64) func() {
	t.Helper()

	holder, err := control.Pool.Acquire(t.Context())

	if err != nil {
		t.Fatal(err)
	}

	if _, err := holder.Exec(t.Context(), "SELECT pg_advisory_lock($1)", key); err != nil {
		holder.Release()
		t.Fatal(err)
	}

	released := false
	release := func() {
		if released {
			return
		}

		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		_, _ = holder.Exec(cleanup, "SELECT pg_advisory_unlock($1)", key)
		holder.Release()
		released = true
	}

	t.Cleanup(release)

	return release
}

func extensionTrustedKey(
	t *testing.T, caller *controltest.Caller, publisher string, public ed25519.PublicKey,
) generated.ExtensionPublisherKey {
	t.Helper()

	encoded, err := extension.EncodePublicKey(public)

	if err != nil {
		t.Fatal(err)
	}

	return create[generated.ExtensionPublisherKey](t, caller, "/extensions/publisher-keys", object{
		"publisher": publisher, "publicKey": string(encoded), "label": "Release key",
	})
}

func extensionSignedArchive(
	t *testing.T, manifest *extension.Manifest, files map[string][]byte, private ed25519.PrivateKey,
) []byte {
	t.Helper()

	raw := buildExtensionArchive(t, manifest, files)
	signed, err := extension.SignArchive(raw, private)

	if err != nil {
		t.Fatal(err)
	}

	return signed
}

func TestExtensionPublisherKeyRevocationWaitsForInstallation(t *testing.T) {
	control := extensionTestStart(t)
	root := control.Setup(t)
	origin, _ := url.Parse(root.Origin)
	replica := controltest.Join(t, control, func(configured *settings.Settings) {
		configured.Updates.Version = "1.5.0"
		configured.Origin = origin
	})
	twin := *root
	twin.URL = replica.URL

	const lockKey = 424301

	const setup = `
		CREATE OR REPLACE FUNCTION test_hold_extension_install() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF NEW.package_id = 'acme/revoked-install' THEN
				PERFORM pg_advisory_xact_lock(424301);
			END IF;
			RETURN NEW;
		END $$;
		CREATE TRIGGER test_hold_extension_install BEFORE INSERT ON extension_package_versions
		FOR EACH ROW EXECUTE FUNCTION test_hold_extension_install();
		CREATE OR REPLACE FUNCTION test_notify_extension_revoke() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			PERFORM pg_notify('extension_key_revoked', NEW.id::text);
			RETURN NEW;
		END $$;
		CREATE TRIGGER test_notify_extension_revoke AFTER UPDATE ON extension_publisher_keys
		FOR EACH ROW WHEN (OLD.revoked_at IS NULL AND NEW.revoked_at IS NOT NULL)
		EXECUTE FUNCTION test_notify_extension_revoke();`

	if _, err := control.Pool.Exec(t.Context(), setup); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		_, _ = control.Pool.Exec(cleanup, `
			DROP TRIGGER IF EXISTS test_hold_extension_install ON extension_package_versions;
			DROP TRIGGER IF EXISTS test_notify_extension_revoke ON extension_publisher_keys;
			DROP FUNCTION IF EXISTS test_hold_extension_install();
			DROP FUNCTION IF EXISTS test_notify_extension_revoke();`)
	})

	listener := extensionNotifyListener(t, control, "extension_key_revoked")
	release := extensionSessionLock(t, control, lockKey)
	public, private, err := extension.GenerateKeyPair()

	if err != nil {
		t.Fatal(err)
	}

	key := extensionTrustedKey(t, root, "acme", public)
	signed := extensionSignedArchive(t, pluginManifest("acme/revoked-install", "1.0.0"), map[string][]byte{
		"dashboard/index.html": []byte("<!doctype html>revoked-install"),
	}, private)
	digest := extension.ArchiveDigest(signed)
	installResult := make(chan controltest.Response, 1)

	go func() {
		installResult <- extensionInstall(t, root, signed, digest, false)
	}()

	if !extensionAwaitAdvisoryWaiter(t, control, 10*time.Second) {
		t.Fatal("the installation did not reach the signature check")
	}

	revokeResult := make(chan controltest.Response, 1)

	go func() {
		revokeResult <- twin.Send(t, http.MethodDelete, "/extensions/publisher-keys/"+key.ID.String(), nil)
	}()

	revokedEarly := extensionAwaitNotification(t, listener, "extension_key_revoked", 2*time.Second)

	release()
	installed := extensionAwaitResponse(t, installResult, "installation")
	revoked := extensionAwaitResponse(t, revokeResult, "key revocation")

	if revokedEarly {
		t.Fatal("revocation committed while an installation held the package lock")
	}

	if installed.Status != http.StatusCreated {
		t.Fatalf("installation that committed first: %d %s", installed.Status, installed.Body)
	}

	if revoked.Status != http.StatusNoContent {
		t.Fatalf("revocation that waited for the installation: %d %s", revoked.Status, revoked.Body)
	}

	if count := extensionCount(t, control,
		`SELECT count(*) FROM extension_package_versions v
		 JOIN extension_publisher_keys k ON k.id = v.publisher_key_id
		 WHERE v.package_id = 'acme/revoked-install' AND k.id = $1 AND k.revoked_at IS NOT NULL`, key.ID); count != 1 {
		t.Fatalf("installed version recorded with key = %d, want 1", count)
	}
}

func TestExtensionPublisherKeyRevocationRefusesLaterInstallAndUpdate(t *testing.T) {
	control := extensionTestStart(t)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")
	_ = workspace
	public, private, err := extension.GenerateKeyPair()

	if err != nil {
		t.Fatal(err)
	}

	key := extensionTrustedKey(t, root, "acme", public)
	files := map[string][]byte{"dashboard/index.html": []byte("<!doctype html>revoked-update")}
	first := extensionSignedArchive(t, pluginManifest("acme/revoked-update", "1.0.0"), files, private)
	second := extensionSignedArchive(t, pluginManifest("acme/revoked-update", "1.1.0"), files, private)
	extensionInstallOK(t, root, first, false)
	extensionInstallOK(t, root, second, false)

	activation := createActivation(t, root, prefix, "acme/revoked-update", "1.0.0")
	activation = approvePendingApprovals(t, root, prefix, activation.ID)
	activationPath := prefix + "/extensions/activations/" + activation.ID.String()
	succeed(t, root, http.StatusOK, http.MethodPost, activationPath+"/update", object{
		"revision": activation.Revision, "version": "1.1.0",
	})
	activation = read[generated.ExtensionActivation](t, root, activationPath)

	if activation.Version != "1.1.0" {
		t.Fatalf("activation version before revocation = %s", activation.Version)
	}

	succeed(t, root, http.StatusNoContent, http.MethodDelete, "/extensions/publisher-keys/"+key.ID.String(), nil)

	thirdManifest := pluginManifest("acme/revoked-update", "1.2.0")
	third := extensionSignedArchive(t, thirdManifest, files, private)
	inspection := extensionInspect(t, root, third, false)

	if inspection.Signature.Trusted || !inspection.RequiresConfirmation {
		t.Fatalf("inspection after revocation: %+v", inspection)
	}

	refused := extensionInstall(t, root, third, extension.ArchiveDigest(third), false)

	if refused.Status != http.StatusConflict ||
		!strings.Contains(string(refused.Body), `"code":"package_blocked"`) ||
		!strings.Contains(string(refused.Body), `"code":"unsigned_confirmation_required"`) {
		t.Fatalf("package update after revocation: %d %s", refused.Status, refused.Body)
	}

	// Versions installed while the key was trusted keep working for updates and rollback after its revocation.
	succeed(t, root, http.StatusOK, http.MethodPost, activationPath+"/rollback", object{
		"revision": activation.Revision,
	})
	activation = read[generated.ExtensionActivation](t, root, activationPath)

	if activation.Version != "1.0.0" {
		t.Fatalf("rollback after revocation = %s", activation.Version)
	}

	succeed(t, root, http.StatusOK, http.MethodPost, activationPath+"/update", object{
		"revision": activation.Revision, "version": "1.1.0",
	})
	activation = read[generated.ExtensionActivation](t, root, activationPath)

	if activation.Version != "1.1.0" {
		t.Fatalf("update of installed versions after revocation = %s", activation.Version)
	}

	confirmed := extensionInstallOK(t, root, third, true)

	if confirmed.Signature.Trusted {
		t.Fatalf("confirmed unsigned install retained revoked trust: %+v", confirmed.Signature)
	}

	if count := extensionCount(t, control,
		"SELECT count(*) FROM extension_package_versions WHERE package_id = 'acme/revoked-update' AND version = '1.2.0' AND publisher_key_id IS NULL"); count != 1 {
		t.Fatalf("confirmed unsigned version count = %d", count)
	}
}

func TestExtensionCompatibleServerLiftsOnlyIncompatibleDegradation(t *testing.T) {
	control := extensionTestStart(t)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")
	_ = workspace

	for _, id := range []string{"acme/lift-api", "acme/lift-circuit", "acme/lift-disabled"} {
		installActivationPlugin(t, root, pluginManifest(id, "1.0.0"))
		activation := createActivation(t, root, prefix, id, "1.0.0")
		approvePendingApprovals(t, root, prefix, activation.ID)
	}

	if _, err := control.Pool.Exec(t.Context(), `
		UPDATE extension_activations
		SET state = 'degraded', degraded_reason = 'api_incompatible: the plugin requires extension API v0alpha2',
			failure_count = 2
		WHERE package_id = 'acme/lift-api';
		UPDATE extension_activations
		SET state = 'degraded', degraded_reason = 'backend_failed: trap', failure_count = 5,
			circuit_until = now() + interval '1 hour'
		WHERE package_id = 'acme/lift-circuit';
		UPDATE extension_activations
		SET state = 'disabled', degraded_reason = NULL
		WHERE package_id = 'acme/lift-disabled'`); err != nil {
		t.Fatal(err)
	}

	origin, _ := url.Parse(root.Origin)
	controltest.Join(t, control, func(configured *settings.Settings) {
		configured.Updates.Version = "1.5.0"
		configured.Origin = origin
	})

	deadline, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()

	for {
		var state string

		if err := control.Pool.QueryRow(t.Context(),
			"SELECT state FROM extension_activations WHERE package_id = 'acme/lift-api'").Scan(&state); err != nil {
			t.Fatal(err)
		}

		if state == "active" {
			break
		}

		select {
		case <-deadline.Done():
			t.Fatal("the compatible server did not lift the api_incompatible degradation")
		case <-ticker.C:
		}
	}

	checkState := func(packageID, wanted string) {
		t.Helper()

		var state string
		var reason *string
		var failures int
		var circuit *time.Time

		if err := control.Pool.QueryRow(t.Context(), `
			SELECT state, degraded_reason, failure_count, circuit_until
			FROM extension_activations WHERE package_id = $1`, packageID).
			Scan(&state, &reason, &failures, &circuit); err != nil {
			t.Fatal(err)
		}

		if state != wanted {
			t.Fatalf("%s state = %s, want %s (reason %v)", packageID, state, wanted, reason)
		}

		if packageID == "acme/lift-api" && (reason != nil || failures != 0 || circuit != nil) {
			t.Fatalf("lifted activation retains failure state: reason %v, failures %d, circuit %v",
				reason, failures, circuit)
		}

		if packageID == "acme/lift-circuit" && (reason == nil || *reason != "backend_failed: trap" ||
			failures != 5 || circuit == nil) {
			t.Fatalf("circuit degradation changed: reason %v, failures %d, circuit %v", reason, failures, circuit)
		}
	}

	checkState("acme/lift-api", "active")
	checkState("acme/lift-circuit", "degraded")
	checkState("acme/lift-disabled", "disabled")
}

func TestExtensionThemesActivationExportAndCustom(t *testing.T) {
	control := extensionTestStart(t)
	root := control.Setup(t)

	light := map[string]string{"--color-background": "#ffffff"}
	dark := map[string]string{"--color-background": "#000000"}
	themeArchive := buildExtensionArchive(t, themeManifest("acme/aurora", "1.0.0", light, dark), map[string][]byte{
		"theme.css":         []byte("body { background: url(assets/bg.png); }\n"),
		"assets/bg.png":     []byte("png-bytes"),
		"assets/font.woff2": []byte("font-bytes"),
	})

	themeVersion := extensionInstallOK(t, root, themeArchive, true)

	if themeVersion.Kind != "theme" {
		t.Fatalf("theme version kind: %s", themeVersion.Kind)
	}

	if count := extensionCount(t, control,
		"SELECT asset_count FROM extension_theme_versions WHERE version_id = $1", themeVersion.VersionID); count != 2 {
		t.Fatalf("theme asset count = %d", count)
	}

	themes := read[generated.ExtensionThemePage](t, root, "/extensions/themes")

	if len(themes.Items) != 1 || themes.Items[0].Active || themes.Items[0].PackageID != "acme/aurora" {
		t.Fatalf("theme list: %+v", themes)
	}

	if themes.Items[0].CSS == nil || !strings.Contains(*themes.Items[0].CSS,
		"/extensions/"+themeVersion.Digest+"/assets/bg.png") {
		t.Fatalf("rewritten css: %v", themes.Items[0].CSS)
	}

	// No theme is active initially.
	served, _ := extensionFile(t, control, "/api/v1/extensions/theme/active", nil)

	if served.Status != http.StatusNoContent {
		t.Fatalf("active theme before activation: %d", served.Status)
	}

	succeed(t, root, http.StatusOK, http.MethodPost,
		"/extensions/themes/"+themeVersion.VersionID.String()+"/activate", object{"revision": 0})

	stale := root.Send(t, http.MethodPost, "/extensions/themes/"+themeVersion.VersionID.String()+"/activate",
		object{"revision": 0})

	if stale.Status != http.StatusConflict || !strings.Contains(string(stale.Body), "extension_state_changed") {
		t.Fatalf("stale activation: %d %s", stale.Status, stale.Body)
	}

	state := read[generated.ExtensionState](t, root, "/extensions/state")

	if state.ActiveThemeVersionID == nil || *state.ActiveThemeVersionID != themeVersion.VersionID || state.Revision != 1 {
		t.Fatalf("state after activation: %+v", state)
	}

	// The public active theme endpoint is cheap, cacheable with an ETag, and gives rewritten CSS.
	served, body := extensionFile(t, control, "/api/v1/extensions/theme/active", nil)

	if served.Status != http.StatusOK {
		t.Fatalf("active theme: %d %s", served.Status, body)
	}

	etag := served.Header.Get("ETag")

	if etag == "" || served.Header.Get("Cache-Control") == "" {
		t.Errorf("active theme cache headers: %v", served.Header)
	}

	var active generated.ExtensionActiveTheme

	if err := json.Unmarshal(body, &active); err != nil {
		t.Fatal(err)
	}

	if active.VersionID != themeVersion.VersionID || active.Light["--color-background"] != "#ffffff" ||
		active.Dark["--color-background"] != "#000000" || active.CSS == nil ||
		!strings.Contains(*active.CSS, "/extensions/"+themeVersion.Digest+"/assets/bg.png") || active.Revision != 1 {
		t.Fatalf("active theme body: %+v", active)
	}

	notModified, empty := extensionFile(t, control, "/api/v1/extensions/theme/active", http.Header{"If-None-Match": {etag}})

	if notModified.Status != http.StatusNotModified || len(empty) != 0 {
		t.Fatalf("active theme revalidation: %d %q", notModified.Status, empty)
	}

	// The active theme version cannot be removed.
	refused := root.Send(t, http.MethodDelete,
		"/extensions/packages/acme%2Faurora/versions/1.0.0", nil)

	if refused.Status != http.StatusConflict || !strings.Contains(string(refused.Body), "active_theme") {
		t.Fatalf("remove active theme: %d %s", refused.Status, refused.Body)
	}

	// Export returns the exact archive.
	exported := root.Send(t, http.MethodGet, "/extensions/themes/"+themeVersion.VersionID.String()+"/export", nil)

	if exported.Status != http.StatusOK || exported.Header.Get("Content-Type") != "application/octet-stream" ||
		!strings.Contains(exported.Header.Get("Content-Disposition"), "acme-aurora-1.0.0.vrpkg") ||
		extension.ArchiveDigest(exported.Body) != themeVersion.Digest {
		t.Fatalf("export: %d headers %v digest %s", exported.Status, exported.Header, extension.ArchiveDigest(exported.Body))
	}

	// Disabling extensions hides the active theme and package files while keeping the setting.
	succeed(t, root, http.StatusOK, http.MethodPut, "/extensions/state",
		object{"revision": state.Revision, "enabled": false})

	served, _ = extensionFile(t, control, "/api/v1/extensions/theme/active", nil)

	if served.Status != http.StatusNoContent {
		t.Fatalf("active theme while disabled: %d", served.Status)
	}

	served, _ = extensionFile(t, control, "/extensions/"+themeVersion.Digest+"/theme.css", nil)

	if served.Status != http.StatusNotFound {
		t.Fatalf("theme file while disabled: %d", served.Status)
	}

	state = read[generated.ExtensionState](t, root, "/extensions/state")

	if state.Enabled || state.EffectiveEnabled || state.ActiveThemeVersionID == nil {
		t.Fatalf("disabled state: %+v", state)
	}

	succeed(t, root, http.StatusOK, http.MethodPut, "/extensions/state",
		object{"revision": state.Revision, "enabled": true})

	state = read[generated.ExtensionState](t, root, "/extensions/state")

	// Deactivation checks the revision and clears the theme.
	if response := root.Send(t, http.MethodDelete, "/extensions/themes/active?revision=0", nil); response.Status != http.StatusConflict {
		t.Fatalf("stale deactivation: %d %s", response.Status, response.Body)
	}

	succeed(t, root, http.StatusOK, http.MethodDelete,
		"/extensions/themes/active?revision="+strconv.FormatInt(state.Revision, 10), nil)

	served, _ = extensionFile(t, control, "/api/v1/extensions/theme/active", nil)

	if served.Status != http.StatusNoContent {
		t.Fatalf("active theme after deactivation: %d", served.Status)
	}

	// Custom CSS with a remote URL is refused with the source line.
	badCSS := `body { background: url("https://example.com/a.png"); }`
	response := root.Send(t, http.MethodPost, "/extensions/themes/custom", object{"css": badCSS})

	if response.Status != http.StatusUnprocessableEntity || !strings.Contains(string(response.Body), "theme_invalid") {
		t.Fatalf("unsafe custom css: %d %s", response.Status, response.Body)
	}

	var failure struct {
		Error struct {
			Details struct {
				Problems []extension.CSSProblem `json:"problems"`
			} `json:"details"`
		} `json:"error"`
	}

	if err := json.Unmarshal(response.Body, &failure); err != nil {
		t.Fatal(err)
	}

	if len(failure.Error.Details.Problems) == 0 || failure.Error.Details.Problems[0].Line != 1 {
		t.Fatalf("css problem line: %+v", failure.Error.Details.Problems)
	}

	custom := create[generated.ExtensionTheme](t, root, "/extensions/themes/custom", object{
		"light": map[string]string{"--color-accent": "#ff0000"},
		"dark":  map[string]string{"--color-accent": "#00ff00"},
		"css":   "body { color: var(--color-accent); }",
	})

	if custom.PackageID != "local/custom-theme" || custom.Version != "1.0.0" || !custom.Custom || custom.CSS == nil {
		t.Fatalf("custom theme: %+v", custom)
	}

	nextCustom := create[generated.ExtensionTheme](t, root, "/extensions/themes/custom", object{
		"css": "body { color: var(--color-accent); background: #111; }",
	})

	if nextCustom.Version != "1.0.1" || nextCustom.Light["--color-accent"] != "#ff0000" ||
		nextCustom.Dark["--color-accent"] != "#00ff00" {
		t.Fatalf("next custom theme did not inherit tokens: %+v", nextCustom)
	}

	// Custom themes export as valid archives.
	exportedCustom := root.Send(t, http.MethodGet, "/extensions/themes/"+custom.VersionID.String()+"/export", nil)

	if exportedCustom.Status != http.StatusOK {
		t.Fatalf("export custom: %d %s", exportedCustom.Status, exportedCustom.Body)
	}

	if _, err := extension.OpenArchive(exportedCustom.Body); err != nil {
		t.Fatalf("custom export is not a package: %v", err)
	}

	// Removing the deactivated packaged theme leaves a tombstone and cannot be exported again.
	succeed(t, root, http.StatusNoContent, http.MethodDelete,
		"/extensions/packages/acme%2Faurora/versions/1.0.0", nil)

	if response := root.Send(t, http.MethodGet, "/extensions/themes/"+themeVersion.VersionID.String()+"/export", nil); response.Status != http.StatusNotFound {
		t.Fatalf("export removed theme: %d %s", response.Status, response.Body)
	}

	for _, action := range []string{"theme.activated", "theme.deactivated", "theme.customised", "extension.state.updated"} {
		if count := extensionCount(t, control,
			"SELECT count(*) FROM audits WHERE workspace_id IS NULL AND action = $1", action); count == 0 {
			t.Errorf("missing audit action %s", action)
		}
	}
}
