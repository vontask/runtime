// Package extension implements the v0alpha1 package format for themes and plugins without network, database, or
// writable-file access.
//
// # Manifest
//
// A package archive contains manifest.json at its root. The schema is published at
// api/extension-manifest.schema.json. DecodeManifest refuses unknown fields, duplicate keys, type mismatches, and
// semantic problems, reporting every problem with its RFC 6901 JSON Pointer. A complete plugin manifest is:
//
//	{
//	  "api": "v0alpha1",
//	  "id": "acme/server-status",
//	  "name": "Server status",
//	  "version": "1.2.0",
//	  "kind": "plugin",
//	  "runtime": ">=0.1.0 <0.2.0",
//	  "publisher": {"name": "Acme Pty Ltd", "url": "https://example.com", "email": "packages@example.com"},
//	  "description": "Shows instance health on workspace and instance pages.",
//	  "license": "MIT",
//	  "dependencies": {"acme/ui-kit": "^1.0.0"},
//	  "backend": "backend/plugin.wasm",
//	  "dashboard": {
//	    "entry": "dashboard/index.html",
//	    "extensionPoints": [
//	      {"id": "overview", "type": "workspace.overview.widget", "title": "Server status",
//	       "entry": "dashboard/overview.html", "icon": "activity"},
//	      {"id": "servers", "type": "workspace.page", "title": "Servers", "entry": "dashboard/servers.html",
//	       "navigation": "Servers"},
//	      {"id": "instance", "type": "instance.page.panel", "title": "Server status",
//	       "entry": "dashboard/instance.html", "icon": "instance"}
//	    ]
//	  },
//	  "requests": {
//	    "permissions": ["instance.read", "instance.control"],
//	    "outboundHosts": ["status.example.com"],
//	    "events": ["deployment.*"],
//	    "schedules": [{"name": "refresh", "cron": "*/5 * * * *", "timeZone": "UTC"}],
//	    "storage": {"bytes": 1048576},
//	    "memoryBytes": 134217728,
//	    "deadlineSeconds": 30
//	  },
//	  "settings": {
//	    "apiToken": {"type": "string", "label": "API token", "description": "Token for the status API.",
//	                 "secret": true, "required": true},
//	    "refreshSeconds": {"type": "integer", "label": "Refresh interval", "default": 30, "minimum": 5, "maximum": 300}
//	  }
//	}
//
// The top-level fields are api (exactly v0alpha1), id (publisher/name, each part up to 64 lowercase ASCII letters,
// digits, and single hyphens), name (up to 120 characters), version (strict semantic version without build metadata),
// kind (theme or plugin), runtime (semantic version range), publisher (required name; optional url and email),
// description (up to 2,000 characters), license (optional, up to 64 characters), dependencies (package ID to range),
// backend (plugin only, optional path to a .wasm file), dashboard (plugin only, optional entry and extensionPoints),
// requests (plugin only, optional), settings (plugin only, optional object of up to 64 settings), and theme (theme only,
// required).
//
// A plugin needs a backend, a dashboard, or both. Dashboard extension point types are workspace.page,
// workspace.overview.widget, group.page.panel, application.page.panel, and instance.page.panel. Each point has a unique
// id, type, title, entry path, optional icon from IconNames(), and optional navigation label allowed only on
// workspace.page. Requests contain permissions (Runtime permission names; secret.reveal, secret.declassify, and
// datastore.reveal are refused), outboundHosts (bare host names without scheme, port, path, or wildcard; at most 32),
// events (at most 64), schedules (named five-field cron expressions with an IANA time zone; at most 16), storage
// (optional bytes, at most 16 MiB), and, when a backend is present, memoryBytes (at most 256 MiB) and deadlineSeconds
// (at most 60). Settings have a type of string, integer, number, or boolean, with optional label, description, required,
// default, minimum, maximum, enum (string settings only), and secret.
//
// A theme manifest has a theme object with tokens.light and tokens.dark maps of CSS custom properties such as
// --color-background to values, optional css path, and optional preview image path. A theme cannot have a backend,
// dashboard, requests, or settings.
//
// # Archives
//
// Archives are ZIP files with the extension .vrpkg. ReadArchive, OpenArchive, BuildArchive, and WriteArchive enforce at
// most 32 MiB compressed, 96 MiB expanded, and 2,000 files. Paths are relative slash paths of ASCII letters, digits,
// underscores, hyphens, and dots, with no empty, dot, dot-dot, or absolute segments, no links or directories, no
// duplicates or case collisions, and no reserved Windows names. BuildArchive sorts entries, fixes timestamps, modes,
// and compression settings, and validates the manifest, referenced files, theme CSS, and any signature, so the same
// files always produce the same digest on every platform. ArchiveDigest is the SHA-256 of the archive bytes.
//
// # Signatures
//
// An optional signature.json holds:
//
//	{"algorithm":"ed25519","keyId":"<hex SHA-256 of the public key>","publicKey":"<base64 raw key>","signature":"<base64>"}
//
// The Ed25519 signature covers SigningPayload: every package file except signature.json in path order, one line per
// file of the form "<sha256 hex>  <path>\n". SignFiles signs a file list, VerifySignature checks a signature against
// a file list, SignArchive replaces any signature and returns a deterministic signed archive, and VerifyTrusted checks
// that a package was signed by a given public key. KeyID derives the key identifier from the raw public key.
// EncodePrivateKey and ParsePrivateKey use PKCS #8 PEM (with base64 raw seeds also accepted); EncodePublicKey and
// ParsePublicKey use PKIX PEM (with base64 raw keys also accepted).
//
// # Versions and dependencies
//
// Version is a strict semantic version and Range accepts ^, ~, comparisons, exact versions, and || alternatives.
// Resolve picks the highest versions satisfying every requirement, reports deterministic results in package ID order,
// explains missing packages, version conflicts, and cycles with their requiring packages and ranges, and bounds input
// size and backtracking steps.
//
// # Stylesheets
//
// ValidateCSS tokenises stylesheets with the CSS Syntax tokeniser, refuses @import, malformed tokens, unbalanced
// brackets, and URLs that are neither a package file nor an allowed image or font data: URL, and rewrites
// package-relative references to the supplied package path prefix. It handles CSS escapes, comments, unquoted and
// quoted url(), image-set()/-webkit-image-set(), src(), and image() strings, and returns the source line of every
// problem.
package extension
