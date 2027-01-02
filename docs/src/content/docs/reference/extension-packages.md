---
title: Extension packages
description: The package archive, manifest, signing, scaffolding, and worked examples for extension authors.
status: experimental
sidebar:
    order: 40
---

Extension packages are experimental. Every interface, package format, and SDK uses the API version `v0alpha1`, which
carries no compatibility guarantee, and a package may stop working after a Runtime update. A server whose extension
API version differs from an installed plugin's manifest still starts and degrades that plugin's activations with an
`api_incompatible` reason instead of failing, and a later server with the supported API lifts that degradation by
itself. Published packages and their files are not secret: anyone can read them, so never put a credential in a
package.

A package is one ZIP archive with the extension `.vrpkg` and a `manifest.json` at its root. Its `kind` is `theme` or
`plugin`. A theme supplies design tokens, optional CSS, and local assets. A plugin may supply a WebAssembly backend, a
dashboard of static files, or both. The same archive can be installed on any platform and is stored in the
installation's database, so a server needs no writable directory.

## Archive rules

A package is accepted only when all of these hold:

- The archive is at most 32 MiB compressed, 96 MiB expanded, and holds at most 2,000 files.
- Every entry is a regular file with a relative path using `/`. Paths contain no `..`, empty, or absolute segments, no
  links, duplicate entries, case collisions, or names reserved on Windows. The root path `__runtime_bootstrap.js` is
  reserved for Runtime's frame bootstrap and is served by the server instead of an archive file.
- `manifest.json` is at the root. Bounded JSON parsing rejects excessive nesting or value counts, so a small archive
  cannot exhaust the server through malformed JSON.
- The manifest is valid for the declared `kind`. A theme has a `theme` object and no backend, dashboard, settings, or
  requests. A plugin has neither `theme` nor theme-only fields.

A version is identified by `publisher/name` and semantic version, and its content digest is the SHA-256 digest of the
archive. The digest appears during inspection and in the audit log. A version is immutable: another archive with the
same identity and version but a different digest is refused. A removed version stays recorded as a tombstone and cannot
return.

Packing is deterministic: the same files produce the same archive and the same digest. The command line can inspect,
verify, and pack a package:

```cli
runtime extension pack src/my-plugin --file my-plugin-1.0.0.vrpkg
```

```cli
runtime extension inspect my-plugin-1.0.0.vrpkg
```

```cli
runtime extension verify my-plugin-1.0.0.vrpkg
```

`pack` reads the manifest from the directory, refuses links and non-regular files, and writes
`<publisher>-<name>-<version>.vrpkg` unless `--file` names another path. `inspect` shows the manifest, files,
signature, digest, and size. `verify` checks the archive without a server; add `--key <public-key-file>` to verify
against a trusted key and `--require-signature` to refuse an unsigned archive.

## Manifest

The complete manifest for a plugin with one backend, dashboard parts, requests, and settings looks like this:

```json
{
  "api": "v0alpha1",
  "id": "acme/server-status",
  "name": "Server status",
  "version": "1.2.0",
  "kind": "plugin",
  "runtime": ">=0.1.0 <0.2.0",
  "publisher": {"name": "Acme Pty Ltd", "url": "https://example.com"},
  "description": "Shows instance health on workspace and instance pages.",
  "license": "MIT",
  "dependencies": {"acme/ui-kit": "^1.0.0"},
  "backend": "backend/plugin.wasm",
  "dashboard": {
    "extensionPoints": [
      {"id": "overview", "type": "workspace.overview.widget", "title": "Server status", "entry": "dashboard/overview.html", "icon": "activity"},
      {"id": "servers", "type": "workspace.page", "title": "Servers", "entry": "dashboard/servers.html", "navigation": "Servers"},
      {"id": "instance", "type": "instance.page.panel", "title": "Server status", "entry": "dashboard/instance.html"}
    ]
  },
  "requests": {
    "permissions": ["instance.read", "instance.control"],
    "outboundHosts": ["status.example.com"],
    "events": ["deployment.finished"],
    "schedules": [{"name": "refresh", "cron": "*/5 * * * *", "timeZone": "UTC"}],
    "storage": {"bytes": 1048576},
    "memoryBytes": 134217728,
    "deadlineSeconds": 30
  },
  "settings": {
    "apiToken": {"type": "string", "label": "API token", "description": "Token for the status API.",
                 "secret": true, "required": true},
    "refreshSeconds": {"type": "integer", "label": "Refresh interval", "description": "Seconds between refreshes.",
                       "default": 30, "minimum": 5, "maximum": 300}
  }
}
```

The fields are:

| Field | Applies to | Rule |
| --- | --- | --- |
| `api` | Both | Required. Exactly `v0alpha1`. |
| `id` | Both | Required. `publisher/name`, each part lowercase ASCII letters, digits, and single hyphens, at most 64 characters each. |
| `name`, `description`, `license` | Both | `name` and `description` are required plain text of at most 120 and 2,000 characters; `license` is optional, at most 64. |
| `version` | Both | Required semantic version without build metadata. |
| `kind` | Both | Required. `theme` or `plugin`. |
| `runtime` | Both | Required semantic version range checked against the server version. A pre-release server such as `0.1.0-alpha.1` counts as `0.1.0`, unless the range itself names a pre-release. |
| `publisher` | Both | Required `name`; optional `url` and `email`. |
| `dependencies` | Both | Optional map from package identity to a semantic version range. At most 100. |
| `backend` | Plugin | Optional path to one `.wasm` file inside the archive. Without it the plugin has no backend. |
| `dashboard.entry` | Plugin | Optional default entry path. |
| `dashboard.extensionPoints` | Plugin | Optional list, at most 100. Each point has a unique `id` matching `[a-z0-9][a-z0-9_-]*`, a supported `type`, a `title`, an `entry` path inside the archive, an optional `icon` from the fixed set in `api/extension-manifest.schema.json`, and, only for a `workspace.page`, an optional `navigation` label. |
| `requests.permissions` | Plugin | Existing Runtime permission names, at most 200. Empty or absent requests nothing. Permissions that reveal secret values cannot be requested. |
| `requests.outboundHosts` | Plugin | Host names without scheme, port, path, or wildcard, at most 32. |
| `requests.events` | Plugin | Event types or prefixes such as `deployment.*`, at most 64. |
| `requests.schedules` | Plugin | Named five-field cron expressions with an IANA time zone, at most 16. |
| `requests.storage` | Plugin | Optional `bytes`, at most 16 MiB. Absent means the activation requests the default 1 MiB. |
| `requests.memoryBytes`, `requests.deadlineSeconds` | Plugin | Optional backend memory in bytes (default 64 MiB, at most 256 MiB) and per-call deadline in seconds (default 10, at most 60). Allowed only with a backend. |
| `settings` | Plugin | Optional object of at most 64 named typed settings: `string`, `integer`, `boolean`, or `number`. Each may have `label`, `description`, `required`, `default`, `minimum`, `maximum`, `enum`, and `secret`. Labels are at most 120 characters and descriptions at most 1,000. |
| `theme` | Theme | Required object. `tokens.light` and `tokens.dark` are required maps of CSS custom properties such as `--ground` to values, each map at most 2,000 tokens with names beginning `--`. Optional `css` path to a stylesheet and `preview` path to a preview image. Images and fonts live under `assets/`. |

A theme package's manifest is shorter:

```json
{
  "api": "v0alpha1",
  "id": "acme/aurora",
  "name": "Aurora",
  "version": "1.0.0",
  "kind": "theme",
  "runtime": ">=0.1.0 <0.2.0",
  "publisher": {"name": "Acme Pty Ltd"},
  "description": "A calm teal and amber theme with light and dark colours.",
  "license": "MIT",
  "theme": {
    "tokens": {
      "light": {"--azure": "#0f766e", "--ground": "#f7f7f5", "--ink": "#171717"},
      "dark": {"--azure": "#2dd4bf", "--ground": "#141413", "--ink": "#f2f2f0"}
    },
    "css": "theme.css",
    "preview": "assets/preview.svg"
  }
}
```

The stylesheet is parsed with a CSS tokeniser when the package is installed. `@import` is refused, and every URL must
resolve to a local file of the package or an allowed `data:` image or font URL. `var()` and `env()` are refused inside
functions that accept URL strings, so a substituted fallback cannot bypass the rule. Accepted references are rewritten
to the package's own path. The content security policy on package files is a second barrier and never allows remote
origins. A theme can change colours and styles but cannot run scripts or fetch remote resources.

## Dependencies

Dependencies name other packages and the semantic version range each must satisfy. Resolution picks the highest
installed version that satisfies every range and explains a conflict with the paths that caused it. Installing a
package never downloads or installs its dependencies automatically. A workspace activation also requires its
dependency to be installed and running at a compatible version that applies at the same scope. An update, rollback,
deactivation, or removal that would leave a dependant unsatisfied is refused with the list of dependants.

## Signing

A signed package carries `signature.json` at its root alongside `manifest.json`. It records the algorithm `ed25519`, a
base64 signature, the base64 public key, and the key identifier derived from that key. The signature covers the sorted
list of every other package file, written as `"<sha256 digest>  <path>\n"` in path order; `signature.json` itself is not
covered.

Generate a key pair, sign the archive, and verify it locally:

```cli
runtime extension keygen --private-key acme.key --public-key acme.pub
```

```cli
runtime extension sign my-plugin-1.0.0.vrpkg --key acme.key
```

```cli
runtime extension verify my-plugin-1.0.0.vrpkg --key acme.pub --require-signature
```

`keygen` writes the private key as a PKCS #8 PEM file with restricted permissions and never prints it. `sign` writes a
deterministic signed archive and replaces any signature already in the input. The public key is PKIX PEM or raw base64
Ed25519. An installation administrator trusts the public key for your publisher under [Plugins and
packages](/docs/runtime/security/plugins#publisher-keys-and-unsigned-packages); an installation can also require
signatures for every package. Signing proves which key produced the archive; it does not make the package's code
trusted.

## Scaffolding

The command line can create a package directory from an embedded template. Give it a valid package identity and choose
one of four templates with `--kind`, which defaults to `plugin`:

```cli
runtime extension new acme/server-status --kind plugin
```

| Kind | What it creates |
| --- | --- |
| `theme` | A theme manifest with light and dark tokens and a small `theme.css`. |
| `backend` | A plugin manifest and a Go backend using `sdk/plugin`, answering `GET /health` and logging lifecycle calls. |
| `dashboard` | A plugin manifest with a `workspace.page` extension point and a dashboard that shows its scope and calls a backend. |
| `plugin` | A full plugin with the Go backend and the dashboard part together, plus copies of the built dashboard SDK. |

The directory is named after the package name unless `-d` or `--dir` names another path, must be new or empty, and
receives a README with build and pack commands. When the command runs inside the Runtime repository, the generated Go
module uses a relative `replace` directive for `github.com/vontask/runtime`. Otherwise the module requires Runtime from
its module path, and you should point it at the version you build against.

Build a backend for the WebAssembly target, then pack the directory:

```sh
cd backend
GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared -o plugin.wasm .
cd ..
runtime extension pack . --file server-status.vrpkg
```

The manifest names `backend/plugin.wasm` as the backend entry. Ship the built `.wasm` inside the package; the server
does not compile Go source.

## Worked examples

The repository's `examples/extensions` directory contains three complete packages that the repository builds and tests.
They use the SDKs directly and show the whole contract rather than isolated snippets. They are examples, not a
supported SDK release.

| Package | Kind | What it demonstrates |
| --- | --- | --- |
| `aurora` | Theme | Light and dark design tokens, a local stylesheet, and a local SVG preview. |
| `maintenance-notes` | Plugin | A Go WebAssembly backend and every dashboard extension point, using storage, logging, settings, Runtime API calls, and the dashboard bridge. |
| `operations` | Plugin | Events, a schedule, a secret setting, an approved outbound fetch, lifecycle handlers, and a dashboard status page. |

### Maintenance notes, end to end

`maintenance-notes/manifest.json` declares `backend/plugin.wasm`, one workspace page, one workspace overview widget,
and panels for group, application, and instance pages. It requests only `instance.read`, 256 KiB of storage, 64 MiB of
backend memory, and a 15-second call deadline. It declares two non-secret settings: `authorName` with a default and
`defaultSeverity` restricted to `info`, `warn`, or `critical`.

The backend is an ordinary Go package that imports `github.com/vontask/runtime/sdk/plugin`. Because a Go
`-buildmode=c-shared` reactor initialises packages without calling `main`, the application is registered in `init`:

```go
func main() {}

func init() {
    plugin.RunApp(newApp(plugin.Options{}))
}

func newApp(options plugin.Options) *plugin.App {
    app := plugin.NewApp(options)
    app.OnActivate(handleLifecycle)
    app.OnDeactivate(handleLifecycle)
    app.HandleHTTP("GET", "/health", handleHealth)
    app.HandleHTTP("GET", "/instances", handleInstances)
    app.HandleHTTP("GET", "/notes", handleListNotes)
    app.HandleHTTP("POST", "/notes", handleCreateNote)
    app.HandleHTTP("DELETE", "/notes/{id}", handleDeleteNote)

    return app
}
```

Each handler receives a `*plugin.Context` that embeds the invocation context and carries the invocation metadata in
`c.Invocation`: the plugin and workspace identifiers, the activation, settings, and, for a person-triggered HTTP call,
the caller's id and display name. Handlers use the typed clients. `c.Storage()` keeps notes under keys beginning
`notes/`; `c.API().Request` reads the workspace's instance list from `/api/v1/workspaces/{id}/instances` under the
requested `instance.read` permission; `c.Log()` writes bounded log lines. A handler returns a `plugin.HTTPResponse`
with a status, headers, and body, or a `*plugin.Error` with a stable code such as `limit_exceeded`.

The same application runs in native Go tests without WebAssembly. Pass `plugin.NewFakeHost()` as `Options.Host`, call
`app.HandleRequest` with a `plugin.Request`, and assert on the response, recorded logs, storage values, secrets, and
configured API or fetch handlers.

The dashboard parts are static files. Each HTML page loads `./runtime-extension.js`, the built dashboard SDK, as an ES
module. The workspace page imports `connect` and `applyDefaultStyles`, connects, applies the theme, and calls its own
backend through `client.backend`:

```js
import {applyDefaultStyles, connect, ExtensionError} from "./runtime-extension.js";

const client = await connect();
applyDefaultStyles();

const result = await client.backend("GET /notes");
// The backend HTTP response has status, headers, and a base64-encoded body.
```

A backend call returns the backend's HTTP response as data, so the example decodes the base64 `body` before parsing
JSON. The overview widget calls `client.backend("GET /summary")` and uses `client.navigate("/instances")` to move
inside the dashboard. Each panel reads its scope from `client.context`, which carries the workspace, the scope's kind
and identifier, and the instance when the frame is placed on an instance page.

The repository's example task builds the dashboard SDK, copies its two built files into each plugin's dashboard
folder, compiles each backend for `wasip1/wasm` with `-buildmode=c-shared`, and packs each example into
`examples/extensions/dist/`. From the repository root that is `task examples:build`.

### Operations watch

`operations` declares one workspace page, the approved outbound host `status.example.com`, seven explicit event types,
one schedule named `health-check` with `*/15 * * * *` in UTC, 128 KiB of storage, and a required secret setting
`apiToken`. Its backend registers `OnActivate`, `OnDeactivate`, one `OnEvent` handler for each type it asked for, and
`OnSchedule("health-check", ...)`.

Events and schedules are invoked by Runtime without a person, so only the plugin's approved permissions apply. The
backend reads its token through `c.Secrets().Get("apiToken")` and never sees it in the invocation context. It fetches
the status endpoint with `c.HTTP().Fetch(plugin.FetchRequest{...})`, which checks that the host is approved and goes
through Runtime's guarded outbound client. The schedule handler records a check in storage and logs the outcome; the
`GET /config` handler reports whether the token is set but never returns its value. The dashboard page reads
`GET /status` and `GET /config` through `client.backend`, applies the theme with `client.onTheme`, and decodes
responses in the same way as `maintenance-notes`.

### Aurora

`aurora` is a theme package with no code. Its manifest supplies light and dark values for the dashboard's design
tokens, a `theme.css` stylesheet, and an SVG preview image. The theme is installed like any plugin package and
activated under [Themes](/docs/runtime/security/themes).

## Related pages

- [Plugins and packages](/docs/runtime/security/plugins) explains how an administrator installs and trusts these
  packages and how a workspace activates them.
- [Extension SDKs](/docs/runtime/reference/extension-sdks) covers the backend and dashboard APIs, host calls, limits,
  and permissions.
