# Extensions

Extensions are packages that add a theme or a plugin to one installation of Runtime. The extension API version is
`v0alpha1`. It carries no compatibility guarantee, and every extension interface, package and SDK is experimental.

## Annotated Contents

- [Vocabulary and boundaries](#vocabulary-and-boundaries) - **Mandatory:** Packages, themes, plugins, branding, and the trust boundaries between them.
- [Rejected alternatives](#rejected-alternatives) - **Reference:** Why backends run as WebAssembly, dashboard parts run in sandboxed frames, and packages live in PostgreSQL.
- [Package format](#package-format) - **Mandatory:** The archive, its manifest, identity, signatures, and dependency rules.
- [Example packages and scaffolding](#example-packages-and-scaffolding) - **Reference:** Working examples, their build and tests, and `runtime extension new`.
- [Backend sandbox](#backend-sandbox) - **Mandatory:** The WebAssembly runtime, ABI, host calls, limits, and circuit behaviour.
- [Plugin principals and permissions](#plugin-principals-and-permissions) - **Mandatory:** How a plugin acts, how its authority intersects with a person's, and how both are audited.
- [Dashboard isolation and bridge](#dashboard-isolation-and-bridge) - **Mandatory:** Sandboxed frames, headers, messages, extension points, and failure cards.
- [Themes and safe mode](#themes-and-safe-mode) - **Mandatory:** Theme content, CSS rules, preview, custom styles, and every safe mode entry point.
- [Data model and coordination](#data-model-and-coordination) - **Mandatory:** PostgreSQL tables, durable storage, and how several servers claim work.
- [Package and activation lifecycle](#package-and-activation-lifecycle) - **Mandatory:** States, updates, rollback, degradation, and removal.
- [Public interface](#public-interface) - **Reference:** Endpoints, permissions, audit actions, and scopes.
- [Limits and recovery](#limits-and-recovery) - **Mandatory:** Numeric bounds and what happens when an extension fails.
- [Excluded from v0alpha1](#excluded-from-v0alpha1) - **Reference:** What this contract deliberately leaves out.

## Vocabulary and boundaries

A **package** is one ZIP archive with a `manifest.json` at its root and the extension `.vrpkg`. Its `kind` is `theme` or
`plugin`. A plugin may have a **backend**, a WebAssembly module, a **dashboard** part of static files, or both. A
package is **installed** for the installation by an installation administrator, a principal whose
`access.Principal.Administrator` is true. An installed plugin is **activated** in a workspace by someone who may manage
that workspace, at its root or a chosen scope beneath it. **Branding** is installation-wide identity, owns no package,
and its endpoints are described only as `/branding` here.

The trust boundaries are:

- **Installed packages are untrusted content.** Their files are served without authentication from
  `/extensions/<digest>/<path>` and are not secret. Only a backend module executes, and only inside the sandbox.
- **Backends run in wazero inside the server process set.** The server remains one static binary on a read-only root
  file system. A module receives no file system, network, environment, process or clock authority beyond host calls.
- **Dashboard parts run in an opaque origin.** They cannot read the dashboard session, cookies, storage or DOM. Only
  validated bridge messages and one endpoint for that activation connect them to Runtime.
- **Plugins are principals with narrower authority than people.** Installation administration is never available to a
  plugin, and an operation for a person requires both the plugin's approval and the person's own permission.
- **Extensions are optional.** With no theme and no plugin installed, or with extensions disabled, Runtime behaves
  exactly as before, including with several servers and a read-only root file system.

## Rejected alternatives

- **Native child processes or Grafana-style external plugins.** They would share the server's user, network,
  environment and master key file, and need a build for every platform. Containers need an engine the server
  deliberately does not have. In-process PHP-style extensions have no boundary. External HTTP services already have
  webhooks and the API.
- **Plugins loaded into the dashboard page.** Grafana loads plugins into its own page by default. Runtime controls
  production machines, so it accepts less styling freedom for an opaque origin and an explicit message bridge.
- **Files on disk or an object store for packages.** A writable directory would break the read-only root and be
  invisible to other servers. PostgreSQL keeps packages with the schema that understands them in every backup.
- **One package format per kind or platform.** One archive, manifest and WebAssembly module for every platform keep
  installation, signing and dependency resolution identical for themes and plugins.

## Package format

An archive is a ZIP file of at most 32 MiB compressed, 96 MiB expanded and 2,000 files. Paths are relative, use `/`, and
contain no `..`, empty, `.` or absolute segments, links, duplicate entries, case collisions or reserved Windows names.
Identity is `publisher/name` in lowercase ASCII, a semantic version, and content digest equal to the SHA-256 of the
archive. A version is immutable: another archive with the same identity and version but another digest is refused.
The digest is shown before installation and recorded in the audit log. Manifest and signature JSON are parsed with
bounded nesting depth and value count, so a small archive cannot exhaust the server through pathological JSON.

A complete plugin manifest is:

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
    "entry": "dashboard/index.html",
    "extensionPoints": [
      {"id": "overview", "type": "workspace.overview.widget", "title": "Server status", "entry": "dashboard/overview.html", "icon": "activity"},
      {"id": "servers", "type": "workspace.page", "title": "Servers", "entry": "dashboard/servers.html", "navigation": "Servers"},
      {"id": "instance", "type": "instance.page.panel", "title": "Server status", "entry": "dashboard/instance.html"}
    ]
  },
  "requests": {
    "permissions": ["instance.read", "instance.control"],
    "outboundHosts": ["status.example.com"],
    "events": ["deployment.*"],
    "schedules": [{"name": "refresh", "cron": "*/5 * * * *", "timeZone": "UTC"}],
    "storage": {"bytes": 1048576},
    "memoryBytes": 134217728,
    "deadlineSeconds": 30
  },
  "settings": {
    "apiToken": {"type": "string", "label": "API token", "description": "Token for the status API.",
                 "secret": true, "required": true},
    "refreshSeconds": {"type": "integer", "label": "Refresh interval", "description": "Seconds between refreshes.",
                       "default": 30, "minimum": 5, "maximum": 300}}
}
```

| Field | Kind | Rule |
| --- | --- | --- |
| `api` | Both | Required. Exactly `v0alpha1`. |
| `id` | Both | Required. `publisher/name`, each part lowercase ASCII letters, digits and single hyphens, at most 64 characters each. |
| `name`, `description`, `license` | Both | Required `name` and `description`, optional `license`. Plain text of at most 120, 2,000 and 64 characters. |
| `version` | Both | Required semantic version without build metadata. |
| `kind` | Both | Required. `theme` or `plugin`. |
| `runtime` | Both | Required semantic version range checked against the server version. |
| `publisher` | Both | Required `name`; optional `url` and `email`. |
| `dependencies` | Both | Optional object from package ID to version range. |
| `backend` | Plugin | Optional path to one `.wasm` file. Without it the plugin has no backend. |
| `dashboard` | Plugin | Optional `entry` and `extensionPoints`. Each point has a unique `id`, one supported `type`, a `title`, an `entry` path inside the archive, and an optional `icon` from the fixed list in `api/extension-manifest.schema.json`. A `workspace.page` point may carry a `navigation` label. |
| `requests.permissions` | Plugin | Existing Runtime permission names. Empty or absent requests nothing. |
| `requests.outboundHosts` | Plugin | Host names without scheme, port, path or wildcard. At most 32. |
| `requests.events` | Plugin | Event types or prefixes such as `deployment.*`, at most 64. |
| `requests.schedules` | Plugin | Named five-field cron expressions with an IANA time zone, at most 16. |
| `requests.storage` | Plugin | Optional `bytes`, at most the storage limit. |
| `requests.memoryBytes`, `requests.deadlineSeconds` | Plugin | Optional backend memory in bytes (default 64 MiB, at most 256 MiB) and call deadline in seconds (default 10, at most 60). Only allowed with a `backend`. |
| `settings` | Plugin | Object of at most 64 named typed settings: `string`, `integer`, `boolean` or `number`, with optional `label`, `description`, `required`, `default`, `minimum`, `maximum`, `enum` and `secret`. Secret settings hold values and are never returned. |
| `theme` | Theme | Required object with `tokens.light` and `tokens.dark` maps of CSS custom properties to values, optional `css` path, optional `preview` image path, and optional images and fonts under `assets/`. A theme has no backend, dashboard section, settings or requests. |

Signed packages carry `signature.json` at the archive root with an Ed25519 signature over the sorted list of every path
and its SHA-256 digest. Administrators trust publisher keys by publisher name. An unsigned package, or one signed by an
untrusted key, needs explicit confirmation for each installation unless the installation requires signatures, in which
case it is refused. Dependency resolution picks the highest version that satisfies every range and explains conflicts
with their paths. Removal or update that would break a dependant is refused with the list of dependants.

## Example packages and scaffolding

`examples/extensions/` holds three working packages that use only the public SDKs and permissions:

| Package | Kind | Contract exercised |
| --- | --- | --- |
| `aurora` | theme | Light and dark tokens, a local stylesheet and a local SVG preview. |
| `maintenance-notes` | plugin | A Go WebAssembly backend and all five dashboard extension points. The backend uses storage, logging, settings, the person's principal and an `instance.read` API request; the dashboard uses backend calls, navigation and theme tokens. |
| `operations` | plugin | Lifecycle hooks, exact event subscriptions, a cron schedule, a secret setting and a guarded outbound fetch with a bearer token, plus a dashboard page for status and acknowledgement. |

`node examples/extensions/scripts/build.mjs`, also exposed as `task examples:build`, rebuilds the dashboard SDK, copies
the built `runtime-extension.js` and `runtime-extension.css` into each plugin's dashboard folder, builds each backend
with `GOOS=wasip1 GOARCH=wasm go build -trimpath -buildmode=c-shared`, and packs every example into
`examples/extensions/dist/` with the ordinary `runtime extension pack` command. Build output and compiled modules are
not committed. The backend tests in each example use `plugin.FakeHost` and run with the ordinary Go test command; Go
tests in `internal/command` pack copies of every example, inspect and open the resulting archives, and check that the
committed SDK copies match the built SDK.

`runtime extension new <publisher/name> --kind theme|backend|dashboard|plugin` creates a package from an embedded
template in the named directory, or in a directory named after the package's name part when `--dir` is absent. `theme`
produces tokens and a stylesheet, `backend` a Go module and a backend with a `/health` route, `dashboard` a plugin with a
workspace page and no backend, and `plugin` both together. The command refuses a directory that already exists and is
not empty, and validates the identifier and kind before writing. The embedded dashboard files are the same built SDK
assets. When a Runtime repository root is found above the target or the working directory, a generated backend module
records it in a `replace` directive so it builds against that checkout; otherwise its `go.mod` names the module without
a replacement.

## Backend sandbox

Guests are WASI preview 1 reactors built for example with `GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared`.
WASI receives no preopened directory, arguments, environment or sockets; standard output and error become bounded log
lines. A call runs in a fresh instance or one cleanly reset after its context ends, is stopped when that context ends,
and a trap never reaches the server. Guest exports are `_initialize`, `vontask_alloc(size u32) u32` and
`vontask_handle(ptr u32, len u32) u64`; host module `vontask_v0alpha1` exports `call(ptr u32, len u32) u64`. Both
return `ptr<<32 | len` of a UTF-8 JSON response.

Into the guest the payload is `{"type": "http" | "event" | "schedule" | "lifecycle", "context": {...}, "payload": {...}}`.
The context holds the plugin ID, version, activation ID, workspace ID, invocation ID, non-secret settings and, for
`http`, the caller's principal ID and display name. It never holds a session, token or cookie. The guest answers with
`{"result": ...}` or `{"error": {"code", "message"}}`.

Host calls are `{"method", "params"}`:

| Method | Purpose |
| --- | --- |
| `log.write` | Writes a bounded log line for the activation. |
| `storage.get`, `storage.put`, `storage.delete`, `storage.list` | Access storage private to one activation, within its byte limit. |
| `secrets.get` | Reads a named secret setting that a person entered for this activation, and no other secret. |
| `api.request` | Calls an operation of Runtime's public API under the principal and intersection rules below. |
| `http.fetch` | Fetches an approved host through the guarded `internal/outbound` client, which refuses internal and reserved addresses on every resolution and redirect. |

A module is refused before compilation when its source exceeds 16 MiB or its declared shape exceeds the bounds in
[Limits and recovery](#limits-and-recovery). Each table's maximum is lowered to 65,536 entries, so `table.grow` cannot
reserve host memory outside the guest memory budget. Compilation runs with more than one wazero worker so that it
observes cancellation, under a 10-second compile deadline. At most two modules compile at once for a server, calls
that arrive together for the same digest share one compilation, and a refused or timed-out compilation counts as a
backend failure. The guest memory limits of all running calls together,
including 512 KiB for each module with a table, may not exceed 1 GiB by default and 4 GiB at most; a further call waits
in the global queue and is refused with `busy` when the queue is full or when one call needs more than the whole budget.

Limits are in [Limits and recovery](#limits-and-recovery). Compiled modules are cached in memory with a bound, keyed by
module digest and memory limit, and charged by an estimate of their retained heap. Each call runs in a fresh instance.
Repeated failures open a circuit: the activation becomes `degraded` with a reason and refuses calls until the cool-down
expires or a person chooses retry.

## Plugin principals and permissions

The manifest requests permissions. Nothing is granted implicitly. Activation shows every requested Runtime permission,
outbound host, event type, schedule and storage amount, and a person approves each. The approver needs `scope.manage` at
the activation scope and must hold every Runtime permission they approve, as `access.Held` reports it there. An update
that requests more stays on the old version with a pending request until somebody approves the addition.

Representation extends the existing access model:

- Add `access.KindPlugin = "plugin"` to `internal/control/access/principal.go` and the `ActorKind` enumeration in
  `api/openapi.yaml`, with migration 00248 widening the `audits.actor_kind` check.
- Extend `access.Principal` with `Activation uuid.UUID`, `Caller *Principal` and `Version string`, built by
  `access.NewPluginPrincipal(activation, packageID, version, workspace, caller)`. For a plugin principal, `Kind` is
  `KindPlugin`, `ID` is the activation UUID, `Name` is the package ID, `Workspace` is the activation workspace,
  `Owner` and `OwnerName` name the person behind `Caller`, and `Caller` is the exact triggering principal. `Caller` is
  nil for background work from events, schedules and the lifecycle. A plugin never has `Administrator` set. A
  `KindPlugin` without a usable activation, workspace and matching ID fails closed everywhere.
- Extend `access.Held`, `Require`, `RequireEither`, `Anywhere`, `Reachable` and `Enter`. For `KindPlugin`, approved
  permissions for the activation at the request's scope come from `extension_approvals` where `state` is `approved`.
  For a person-triggered call the effective set is the intersection of that set with what `Caller` holds at the same
  scope and environment. With nil `Caller`, the plugin's approved set alone applies. Other principals behave as before.
- Add `access.Subject(ctx)`, returning `Current(ctx).Caller.ID` for a plugin and `Current(ctx).ID` otherwise, and
  `access.Allowed(ctx, permission)`, returning `Roles(permission)` for every principal. Replace direct
  `Current(ctx).ID` and `Roles(permission)` arguments at call sites of `Clause`, `InstanceClause`, `SharedClause`,
  `Visible` and `Nameable` with these values, and add `access.PluginClause` for the approval condition, so list filters
  and direct checks agree. Handlers use the context-aware `access.ScopedClause`, `ScopedInstanceClause`,
  `ScopedSharedClause`, `ScopedVisible` and `ScopedNameable`, which compose the person condition with `PluginClause` or
  use the approval alone for background work. Custom read conditions that check grants directly must also include
  `PluginClause` for a plugin; `ReadableTemplate`, `readableEntry` and `readableProposal` do so.
- An `api.request` host call or dashboard request executes the public API operation through the same server handlers
  with the plugin principal attached, never by calling a store directly. Operations that the contract or
  `internal/explorer` refuses for generic clients (`x-secret`, `x-manual`, non-JSON or stream content) are refused with
  `not_callable`. Permissions that disclose secret values and installation administration cannot be requested: refuse
  manifest requests for `secret.reveal`, `secret.declassify` and `datastore.reveal`, and never map a plugin to
  `Principal.Administrator` or an installation-level endpoint. Access checks also refuse `secret.reveal`,
  `secret.declassify`, `datastore.reveal`, `access.manage`, `token.manage`, `proposal.review` and
  `governance.override` for plugins even if an approval row exists. Every change passes the same `governance.Gate` as
  any other origin; governance approvals belong to people and are never granted by a plugin.
- `audit.Write` records the plugin as actor: `actor_kind` is `plugin`, `actor_id` is the activation UUID, and
  `actor_name` is the package ID. When a person triggered the call, `owner_id` and `owner_name` name that person, so both
  appear on one record. Details add `activationId`, `packageId` and, when present, `callerKind` and `callerName`. A
  background call has no owner. The package version in details keeps a change traceable across updates. Resources,
  drafts, proposals and decisions record the calling principal as their author when a person or token triggered the
  call, and the plugin activation for background work, so quotas, ownership and authorship checks use that identity.
  Audit records still name the plugin itself.

## Dashboard isolation and bridge

Dashboard parts load in `<iframe sandbox="allow-scripts">` without `allow-same-origin`, so each has an opaque origin and
cannot reach the session, cookies, storage or DOM of the dashboard. Package files are served without authentication at
`/extensions/<digest>/<path>` only for installed, non-removed versions while extensions are enabled, with
`Access-Control-Allow-Origin: *`, `X-Content-Type-Options: nosniff`, `Content-Security-Policy`,
`Connection-Allowlist`, `X-DNS-Prefetch-Control: off`, `Cross-Origin-Opener-Policy: same-origin`,
`Cross-Origin-Resource-Policy: cross-origin`, immutable caching, and this policy:

```text
default-src 'none'; script-src https://<origin>/extensions/<digest>/;
style-src https://<origin>/extensions/<digest>/ 'unsafe-inline';
img-src https://<origin>/extensions/<digest>/ data:;
font-src https://<origin>/extensions/<digest>/ data:;
connect-src 'none'; form-action 'none'; base-uri 'none';
frame-ancestors https://<origin>; sandbox allow-scripts
```

The connection allowlist permits only the package's own files and leaves `redirects=block` and `webrtc=block` in
place:

```text
Connection-Allowlist: ("https://<origin>/extensions/<digest>/*"); redirects=block; webrtc=block
```

Chromium 152 and later enforce `Connection-Allowlist`. Tested in Chrome for Testing 161, it stops a hostile frame from
opening `RTCPeerConnection` to a local STUN listener, and from resolving explicit `dns-prefetch` and `preconnect` hints,
`rel=prefetch`, or speculation-rule prefetches outside the package. `webrtc 'block'` in CSP is not implemented by any
browser at the time of writing and did not stop STUN traffic in that test; `Permissions-Policy` camera and microphone
declarations did not stop it either. `X-DNS-Prefetch-Control: off` does not stop explicit `dns-prefetch` or
`preconnect` links in Chromium, so it is included only for browsers that honour it for hyperlink prefetch; it is not
the DNS guarantee. Plain anchor links did not cause a DNS resolution in the Chromium 161 positive control, so no claim
is made about implicit anchor prefetch beyond the allowlist applying to DNS connections.

Network isolation is therefore guaranteed per browser, and the difference is a documented limit of the supported
security model:

- In Chromium 152 and later, the browser enforces the allowlist, so a frame has no outgoing channel except the bridge
  among those tested above.
- Firefox and Safari do not implement `Connection-Allowlist` and offer no equivalent. WebRTC does not pass through the
  fetch directives of CSP, and resource hints are not ordinary requests either. Runtime applies the measures that remain
  there: the bootstrap removes the constructors from the main realm, the frame restrictions of CSP apply, and the DNS
  header is sent. A hostile frame can circumvent them, for example through the constructors of another realm or an
  explicit `dns-prefetch` link. Neither browser was tested, so nothing beyond this is claimed for them.

What a frame can disclose is bounded in every browser by what the bridge and the plugin's own backend give it. Runtime
never passes it the session, cookies, or secret settings, and requests from the page stay within both the approved
permissions and those of the person viewing it. Refusing to
load frames in Firefox and Safari was not chosen, because it would withdraw dashboard parts from everyone using them in
order to contain packages that an administrator installed and approved. The public security page states the limit, its
cause, and the precaution for sensitive data. Update it together with this section when a measure changes.

The handler removes the server's global `X-Frame-Options: DENY` for these responses because `frame-ancestors` replaces
it. `contentPolicy` in `internal/control/server/dashboard.go` keeps `frame-src 'self'`, which also stops navigation to
another origin. The dashboard mounts the frame with `sandbox="allow-scripts"`, `referrerpolicy="no-referrer"` and a
`title`, with no `allow` features. Because the sandbox allows scripts only and its policy sets `form-action 'none'`,
the browser blocks native form submission in a frame; parts handle a click on a `type="button"` control, or the
equivalent keyboard activation, and send the request through the bridge. A frame that misses the 5-second ready
deadline is closed and replaced by an error card linking to the plugin management page; the surrounding page keeps its
flow in the loading, error and degraded states and is never blocked.

For HTML package documents, the server injects `<script src="/extensions/<digest>/__runtime_bootstrap.js"></script>`
before plugin code and serves that reserved path from a built-in script. The bootstrap announces a random per-document
start identifier, answers the dashboard's challenge with a proof tied to that document, and removes
`RTCPeerConnection`, `webkitRTCPeerConnection`, `mozRTCPeerConnection` and `RTCDataChannel` from the frame's main realm
before plugin scripts run. The SDK waits for the `connect` message instead of posting `ready`. The dashboard sends a challenge only after the frame's
first `load` event, accepts `ready` only when its challenge and proof match the current start identifier, and refuses
the handshake on a second `start` or `load` event at any time. A document that navigates itself before its first load,
between load and the handshake, or after the handshake therefore never receives a port, or loses the port it had, and
cannot pass the handshake to the replacement document. The handshake uses one `MessageChannel`: the dashboard accepts
only messages whose `event.source` is that frame's `contentWindow`, without relying on `event.origin`, which is `null`
for an opaque origin, transfers one port in a `connect` message targeted with `*`, and then sends `context` and
`theme` over the port. Every later window message from the frame is ignored, including another `ready` from a page the
frame navigated itself to inside the package; the frame has only one port for its lifetime. A frame that navigates to
another document loses its port, so the dashboard treats the navigation as a lost connection and aborts its pending
requests. A navigation to another origin is refused by the dashboard's `frame-src 'self'`, which leaves the frame on
Chromium's local error page without a request to that origin.

Package files that a browser can render as a document are also defended directly. HTML, SVG, XML and XHTML responses
carry `Content-Security-Policy: ... sandbox allow-scripts`, `X-Content-Type-Options: nosniff`,
`Cross-Origin-Opener-Policy: same-origin` and the other package headers, so a document opened on its own has an opaque
origin and cannot read the dashboard's cookies, storage or DOM or reach its API. `.xhtml` is served as
`application/xhtml+xml`. When a request asks for a top-level document, object, embed or frame
(`Sec-Fetch-Dest: document`, `object`, `embed` or `frame`), the server sends `Content-Disposition: attachment`, so the
browser downloads it instead of rendering it. HTML stays inline for an iframe navigation (`Sec-Fetch-Dest: iframe`),
which dashboard frames use, and SVG, XML and XHTML render normally as images and styles when requested as
subresources. Browsers that omit `Sec-Fetch-Dest` still receive the sandboxing policy and an opaque origin. Tested in
Chromium 161 with hostile files while signed in, direct openings downloaded without running scripts or requesting the
API, embedded objects did not load, and when the attachment was omitted the scripts ran in an opaque origin with
`SecurityError` on cookies, local storage, session storage and parent access and a blocked fetch.

Every bridge message is `{"v": 1, "id": "<uuid>", "type": "<name>", ...}`. Host to frame messages are `connect`;
`context` with `workspaceId`, `scope` (`kind`, `id`, `name`), optional `instance` (`id`, `name`), `activationId`,
`packageId`, `version`, `permissions` and `locale`; `theme` with `mode`, `tokens` and `revision`, also sent as
`theme.changed` when the theme or mode changes; `theme.tokens` with `tokens` and `revision`; `response` with
`requestId`, `ok` and `result` or `error` (`code`, `message`); and `error` with `code`, `message` and optional
`retryable`. Frame to host messages are `ready`; `resize` with `height` from 120 to 4,000 pixels; `navigate` with a path
beginning `/` that stays inside the dashboard; `toast` with `level` (`info`, `success`, `warning`, `error`) and bounded
`message`; and `request` with `requestId`, either `operationId` with `parameters` and `body` or backend `method` and
`params`, and an optional `idempotencyKey`. For a backend call, `method` names the HTTP method and path, such as `POST
/notes`, and `params` is passed whole as the JSON body, or URL-encoded as the query for GET and DELETE; backend
parameters are never interpreted as controls. Explicit `parameters` and `body` remain for public API operations.
Navigation is normalised through repeated percent-decoding and URL resolution, and refused when it is protocol-relative,
contains a backslash or control character, resolves to `/api` or `/extensions` in any letter case or after any
encoded traversal, or exceeds 2,048 characters. The dashboard prefixes every toast with `Plugin <packageId>: ` so it
cannot pass for Runtime's own message. Messages are validated against known types and fields, discarded above 64 KiB,
and each frame may send at most 60 messages per second and 30 requests per minute. The server enforces permissions,
policy and limits; the browser is never the control. A `request` goes to
`POST /workspaces/{workspaceId}/extensions/activations/{activationId}/requests`, with the optional `idempotencyKey`
sent as the `Idempotency-Key` header, which invokes the backend or dispatches the named public API operation under the
intersection rule. The activation scope bounds every call and every pending request is aborted when the frame closes or
loses its port.

`web/src/features/extensions/frame` holds the frame component, the bridge and the theme-token reader. The stable design
tokens sent to a frame are defined once in `sdk/dashboard/src/protocol.ts` and derived from `web/src/styles/index.css`.

Packages keep the SDK they were built with, and its first versions discard a whole theme that holds a token they do not
know. Therefore `theme` and `theme.changed` carry only the tokens in `FIRST_TOKEN_NAMES`, a list that must never grow. A
new token belongs in `LATER_TOKEN_NAMES`. The dashboard sends those in `theme.tokens`, immediately before the theme with
the same `revision`. Earlier versions ignore that message, and the current one joins both before it calls a listener. The
SDK leaves out unknown tokens in either message. `sdk/dashboard/tests/fixtures/earlier-sdk.js` is an unchanged build of an
earlier version, and the unit tests of the bridge connect it to the dashboard. Never rebuild that file.

`sdk/dashboard` is the experimental, private TypeScript SDK, version `0.0.0` and dependent on nothing at runtime. It
builds to one ES module, which Chromium loads and runs from an opaque origin under the package headers above because
`Access-Control-Allow-Origin: *` permits the module fetch; no classic script build is needed. Its optional stylesheet
styles plain HTML elements with the theme tokens in both modes.

The v0alpha1 extension points are `workspace.page` with a navigation entry, `workspace.overview.widget`, and
`group.page.panel`, `application.page.panel` and `instance.page.panel`. An activation applies at its scope and every
descendant scope through the existing scope lineage; a more specific activation of the same plugin shadows an ancestor.

Workspace plugin management lives at `/<workspace>/extensions`. It lists every activation in the workspace with its
state, scope and any degradation reason, and links to one page per activation at `/<workspace>/extensions/<activationId>`.
Someone who may manage the workspace root also sees the installed, compatible plugins from
`GET /workspaces/{workspaceId}/extensions/available` and can request activation at any scope they may manage. The
activation page shows the requests grouped by decision state with plain explanations, settings and recent logs. Secret
settings are write-only: the dashboard shows only whether a value is stored, never the value, and saving a new value
replaces it. Owners with `scope.manage` at the activation scope see the controls for approval decisions, updates,
rollback, retry, deactivation, reactivation and removal, including the explicit confirmation before stored data is
deleted. Settings and approvals read-only states remain visible to people with `config.read`. Plugins are marked as
experimental wherever they appear.

Placement reads `GET /workspaces/{workspaceId}/extensions/activations?scopeId=...` for workspace, group and application
pages and `?instanceId=...` for instance pages, and places only activations whose state is `active`. A workspace page adds
its navigation entry to the shell and renders at `/<workspace>/plugin-pages/<activationId>/<pointId>`. Widgets
follow the overview content and panels follow group, application and instance page content. With no placements a page
renders exactly as before, with no empty section and no blocking query. In safe mode or while extensions are switched
off, no placement query or frame is loaded. Each placed frame receives the existing error card with a link to its
activation page if it fails, so the surrounding page and its own content keep working.

## Themes and safe mode

A theme package holds design tokens for light and dark, optional CSS, and local images and fonts. CSS is parsed with a
real tokeniser at installation and refused when it contains `@import` or a URL that is neither a file of the package
nor an allowed `data:` image or font. `var()` and `env()` are refused inside functions that accept URL strings, so a
substituted fallback cannot bypass URL validation. References are rewritten to the package path; the policy above is
the second barrier and is never widened to remote origins. One theme is active for the installation, chosen by an
installation administrator. A preview applies only in the previewing person's browser and expires after 30 minutes or on sign-out
unless they activate it. Editing custom CSS in the dashboard creates an immutable version of the generated package
`local/custom-theme` from the previous styles and tokens, and any installed theme can be exported as a `.vrpkg`. The
dashboard reads the public `GET /api/v1/extensions/theme/active` response and applies the theme without server-side
page templates. The active theme and every listed theme carry `cssUrl`, the immutable `/extensions/<digest>/<path>`
address of the theme's validated stylesheet, which the dashboard loads as a link after the product stylesheet; theme
tokens are applied in a root style sheet so a configured branding accent, which is inline on the root, still wins.

`POST /extensions/themes/validate` runs the same CSS checks as creation on unsaved editor CSS and returns the rewritten
CSS for a preview or line-numbered problems. It changes nothing. Because a non-GET operation must name an audit action,
it records `theme.validation_requested` with only the validity, problem count and input size, never the stylesheet
text; a preview that keeps failing validation is still only an administrator reading their own draft.

Safe mode works through every entry point without depending on a theme to render recovery controls:

- **Dashboard.** `?safe-mode=1` works on any dashboard address, including sign-in. Before applying a theme or loading a
  frame, the dashboard checks the parameter, loads no extension stylesheet or frame, and offers the extension
  management screens with its own CSS. A theme cannot style this state because its styles are never loaded.
- **CLI.** `runtime extensions disable`, `enable` and `status` call the administration endpoint as an administrator. The
  command group is also available as `runtime extension`, which carries the offline package commands as well.
- **Server command.** `runtime-server extensions disable`, `enable` and `status` read `RUNTIME_DATABASE_URL` and update
  `extension_settings.enabled` directly in PostgreSQL, with an installation-level audit record using the system
  principal. This works with no server reachable.
- **Environment.** `RUNTIME_EXTENSIONS=off` makes a server process behave as disabled without writing the database.

While disabled, no theme or frame is served, package files return `not_found`, plugin calls, deliveries and schedules
make no progress, and existing rows remain for later. The API, sign-in, dashboard and recovery controls continue to
work, and installation administrators can manage packages and re-enable extensions.

## Data model and coordination

Archives are stored as bounded chunks in PostgreSQL, in 1 MiB rows. Files of the archive are extracted on demand or
served from a bounded reader, and no writable server directory is used. Migrations follow the repository numbering.

| Migration | Tables and columns |
| --- | --- |
| 00235 | `extension_packages(id, publisher, name, kind, created_at)` with the text ID `publisher/name`, and `extension_package_versions(id, package_id, version, digest, manifest, size_bytes, expanded_bytes, file_count, signature, publisher_key_id, state, author_kind, author_id, author_name, created_at)`. |
| 00236 | `extension_package_chunks(version_id, position, content)`, `extension_package_files(version_id, path, digest, size_bytes, media_type)`, `extension_package_dependencies(version_id, dependency_id, version_range)` and `extension_package_requests(version_id, kind, value)`. |
| 00237 | `extension_publisher_keys(id, publisher, public_key, fingerprint, label, created_at, author_kind, author_id, author_name, revoked_at)`. |
| 00238 | `extension_theme_versions(version_id, tokens_light, tokens_dark, css, source_css, asset_count)`, holding validated tokens and rewritten CSS for a theme version. |
| 00239 | `extension_settings(singleton, enabled, signatures_required, active_theme_version_id, revision, changed_at, author_kind, author_id, author_name)` with one row. |
| 00240 | `extension_activations(id, workspace_id, scope_id, package_id, version_id, previous_version_id, pending_version_id, state, settings, failure_count, circuit_until, degraded_reason, created_by_kind, created_by_id, created_by_name, created_at, updated_at)` and `extension_activation_versions(workspace_id, activation_id, version_id, approved_at, retired_at)`, unique for package and scope. |
| 00241 | `extension_approvals(id, workspace_id, activation_id, kind, value, state, requested_version_id, requested_at, decided_by_kind, decided_by_id, decided_by_name, decided_at, reason)` with `kind` in `permission`, `outbound_host`, `event`, `schedule` or `storage`, `state` in `pending`, `approved`, `rejected` or `withdrawn`, and one row per activation, kind and value. |
| 00242 | `extension_storage(workspace_id, package_id, scope_id, key, value, size_bytes, activation_id, updated_at)` keyed by package, scope and key so storage survives removal without deletion. The sum is counted against the activation limit. |
| 00243 | `extension_activation_settings(id, workspace_id, activation_id, key, value, secret, ciphertext, nonce, wrapped_key, key_nonce, key_id, updated_at)` with a unique activation and key; non-secret values are JSON. |
| 00244 | `extension_event_deliveries(id, workspace_id, activation_id, event_transaction, event_id, type, resource_id, scope_id, environment_id, state, attempts, next_at, lease_id, leased_until, last_error, created_at)`. |
| 00245 | `extension_schedules(id, workspace_id, activation_id, name, cron, time_zone, missed, overlap, enabled, next_run_at, created_at, updated_at)`. |
| 00246 | `extension_schedule_occurrences(id, workspace_id, schedule_id, scheduled_for, state, attempts, lease_id, leased_until, started_at, finished_at, error_code)`. |
| 00247 | `extension_logs(id, workspace_id, activation_id, invocation_id, at, level, message)` bounded per line and pruned after 7 days with events. |
| 00248-00249 | 00248 alters `audits.actor_kind` to include `plugin`, relaxes the owner rule for plugin records and adds query indexes for approvals and activations. 00249 adds claim indexes for deliveries and schedule occurrences, log pruning and cascade constraints for removed activations. |

Secret activation settings use `secrets.Vault.Seal` and `Unseal` with a `secrets.Shelf` named `extensionSettings`, table
`extension_activation_settings`, kind `extension:`, identity `workspace_id, activation_id, id`, present
`ciphertext IS NOT NULL`. Register `vault.Holding` with the key ring in `server.New` so master key rotation rewrites
their data keys. Plugin storage is private to its package and activation scope, survives updates and deactivation, and
is deleted only when removal confirms deletion.

Every server does background work through the database, never process memory. Event delivery follows the webhook
courier: `events` rows below `database.Settled` become deliveries for enabled activations with an approved subscription,
unique by activation and event ID, and are claimed with `FOR UPDATE SKIP LOCKED` plus `lease_id` and `leased_until`.
An expired lease is claimable again; a failed delivery retries with capped backoff and ends as `failed` at its attempt
limit. Schedules reuse `schedule.ParseCron`, `LoadZone`, `EvaluateDue` and `NextRun`. The scheduler claims due
occurrences by `(schedule_id, scheduled_for)` with `FOR UPDATE SKIP LOCKED`, creates the unique occurrence before any
call and advances `next_run_at` in the same transaction. Unique keys prevent duplicate execution across servers; a
crash after a call only leaves an occurrence to its retry rule.

## Package and activation lifecycle

A package identity holds immutable versions. Installing creates a version in `installed`; updates install another
version. Removal marks a version `removed` only when no activation, dependency, active theme or other user references
it, and otherwise lists the dependants and activations that refuse it. The row remains as a tombstone so the version can
never return with another digest, while its archive is deleted. Installation, removal, publisher key changes, and
theme activation and deactivation share an installation-wide transaction lock, so signatures, dependency and use
checks cannot race a concurrent mutation. Because an installation and a publisher key change hold that lock until
commit, whichever commits first wins: an installation or package update that commits after the revocation of its
signing key is refused with `package_blocked` and the `unsigned_confirmation_required` or `signature_required`
blocker, while an installation that commits first completes before the revocation. Versions already installed with a
key that is later revoked keep working, including activation updates between installed versions and rollback to a
previously approved version, because those operations do not check the signature again. Explicit confirmation still
installs a package signed by a revoked key as unsigned, as [Package format](#package-format) describes.
`deleteStorage` deletes storage whose activation has already been removed; storage of a remaining activation stays.
Audit records are never deleted. An activation moves through these states:

| State | Meaning | Allowed transitions |
| --- | --- | --- |
| `pending_approval` | A first activation waits for approval of its requested permissions, hosts, events, schedules and storage. Nothing runs. | Approve all to `active`; reject, cancel or remove deletes the activation. |
| `active` | The approved version runs, its dashboard parts load and approved schedules and events are delivered. | Degrade to `degraded`; begin an update with extra requests to `update_pending`; deactivate to `disabled`; remove deletes the row. |
| `update_pending` | A newer version waits for approval while the old version remains `active` and serves. `pending_version_id` names it. | Approve to `active` with the new version; reject or cancel to `active` on the old version. |
| `degraded` | Repeated failures opened the circuit or the backend cannot start. UI shows the error card; calls are refused with `extension_degraded`. | Cool-down expiry or retry to `active`; deactivate to `disabled`; remove deletes the row. |
| `disabled` | Deactivated by a person. Nothing runs; storage and settings remain. | Reactivate to `active` or `pending_approval`; update to `update_pending`; remove deletes the row. |

Activation stores the running version and history in `extension_activation_versions`. An update whose requests are
already approved switches versions in one transaction and keeps the previous version as the rollback target. Rollback
switches back to a previously approved version without new approval and records the exchange; it is refused when the
target is removed or no longer compatible with the server or dependencies. Starting or replacing the running version
calls the backend `activate` lifecycle handler, and disabling calls `deactivate`; a failed handler is logged and never
fails the change. Removal needs `deleteStorage=true` to discard storage; otherwise storage stays for a future activation
of the same package and scope. Reactivation reuses
approved rows and checks them against the current version.

A version is compatible only when its manifest `api` is the extension API version that the server supports and its
`runtime` range matches the server version. A pre-release server counts as the release it leads to, so
`0.1.0-alpha.1` satisfies `>=0.1.0 <0.2.0`. A range that names a pre-release itself, such as `>=0.1.0-alpha.2`, is
compared exactly. Dependency ranges always follow plain semantic version rules. A server starts even when an installed version names another extension
API version: on start it marks each active or update-pending activation of that version `degraded` with a reason
beginning `api_incompatible`, serves the dashboard and management screens normally, and refuses requests, event
deliveries and schedule occurrences for that activation with `extension_degraded`. Those refusals on an incompatible
server are local and do not change the shared activation state again. Creating an activation, updating to that
version, or rolling back to it is refused with `api_incompatible`, and the available-plugin list marks it incompatible.

A server that supports the API lifts exactly an `api_incompatible` degradation by itself, both on start and when it
next runs the activation: a degraded activation becomes `active`, or `update_pending` when it has a pending version,
and its failure count, circuit and reason are cleared. It never lifts a degradation for a circuit breaker or any
other reason, and never changes a `disabled` activation that a person deactivated. With servers of different API
versions running against one database during a rolling update, an incompatible server starting can mark an
activation `api_incompatible`; a compatible server restores it, and later refusals from the incompatible server stay
local and do not overwrite that active state. No reactivation or package change is needed.

## Public interface

All paths below are under `/api/v1`, except package files at `/extensions/<digest>/<path>`. Every non-GET operation
names an `x-audit` action in `api/openapi.yaml`; `extensions` endpoints are marked experimental, while branding is
installation identity and is described in [branding.md](branding.md). A
missing audit action stops the server at startup, as `internal/control/server/contract.go` requires. Installation
administration requires `access.Principal.Administrator`; its audit records have no workspace.

| Method and path | Permission | Audit action | Scope |
| --- | --- | --- | --- |
| `GET /extensions/packages` | Administrator | none | installation |
| `POST /extensions/packages/inspect` | Administrator | `extension.package_inspected` | installation |
| `POST /extensions/packages` | Administrator | `extension.package.installed` | installation |
| `GET /extensions/packages/{packageId}` | Administrator | none | installation |
| `DELETE /extensions/packages/{packageId}/versions/{version}` | Administrator | `extension.package.removed` | installation |
| `GET /extensions/publisher-keys` | Administrator | none | installation |
| `POST /extensions/publisher-keys` | Administrator | `extension.publisher_key.added` | installation |
| `DELETE /extensions/publisher-keys/{keyId}` | Administrator | `extension.publisher_key.removed` | installation |
| `GET /extensions/themes` | Administrator | none | installation |
| `POST /extensions/themes/{versionId}/activate` | Administrator | `theme.activated` | installation |
| `DELETE /extensions/themes/active` | Administrator | `theme.deactivated` | installation |
| `POST /extensions/themes/custom` | Administrator | `theme.customised` | installation |
| `POST /extensions/themes/validate` | Administrator | `theme.validation_requested` | installation |
| `GET /extensions/themes/{versionId}/export` | Administrator | none | installation |
| `GET /extensions/theme/active` | public | none | installation |
| `GET /extensions/state` | Administrator | none | installation |
| `PUT /extensions/state` | Administrator | `extension.state.updated` | installation |
| `GET /extensions/{digest}/{path}` | public, without session | none | installed version |

In paths whose parameter is a package identity, the slash between publisher and name is percent-encoded as `%2F`.
`GET /extensions/state` reports the stored `enabled` setting, `effectiveEnabled`, and `environmentDisabled`, so a server
started with `RUNTIME_EXTENSIONS=off` shows why it behaves as disabled without changing the database. The public active
theme answer is cached and revalidated with an entity tag while a theme is active; it returns `204 No Content` while
extensions are disabled or no theme is active. Package files are served only while extensions are enabled.

Workspace extension paths use the activation scope, which is the workspace root or a chosen scope inside it. Reads need
`config.read` at that scope; management needs `scope.manage` at that scope; approving also requires the approver to
hold every requested Runtime permission there. Each activation response carries the running version's `digest`, which
addresses its files, and `approvedPermissions`, the permissions approved for the running version rather than the
manifest's requested list. The activation list also carries `extensionsEnabled` for every workspace member so plugin
frames are not loaded while extensions are switched off.

| Method and path | Permission | Audit action | Scope |
| --- | --- | --- | --- |
| `GET /workspaces/{workspaceId}/extensions/activations` | `config.read` | none | visible scopes |
| `POST /workspaces/{workspaceId}/extensions/activations` | `scope.manage` | `extension.activation.requested` | chosen scope |
| `GET /workspaces/{workspaceId}/extensions/activations/{activationId}` | `config.read` | none | activation scope |
| `PATCH /workspaces/{workspaceId}/extensions/activations/{activationId}` | `scope.manage` | `extension.activation.updated` | activation scope |
| `DELETE /workspaces/{workspaceId}/extensions/activations/{activationId}` | `scope.manage` | `extension.activation.removed` | activation scope |
| `POST /workspaces/{workspaceId}/extensions/activations/{activationId}/update` | `scope.manage` | `extension.activation.update_requested` | activation scope |
| `POST /workspaces/{workspaceId}/extensions/activations/{activationId}/rollback` | `scope.manage` | `extension.activation.rolled_back` | activation scope |
| `POST /workspaces/{workspaceId}/extensions/activations/{activationId}/retry` | `scope.manage` | `extension.activation.retried` | activation scope |
| `GET /workspaces/{workspaceId}/extensions/activations/{activationId}/approvals` | `config.read` | none | activation scope |
| `POST /workspaces/{workspaceId}/extensions/activations/{activationId}/approvals/{approvalId}` | `scope.manage` and own `Held` | `extension.approval.decided` | activation scope |
| `GET /workspaces/{workspaceId}/extensions/activations/{activationId}/settings` | `config.read` | none | activation scope |
| `PUT /workspaces/{workspaceId}/extensions/activations/{activationId}/settings` | `scope.manage` | `extension.settings.updated` | activation scope |
| `POST /workspaces/{workspaceId}/extensions/activations/{activationId}/requests` | `access.Enter` and intersection | dispatched action, or `extension.requested` for backend | activation scope |
| `GET /workspaces/{workspaceId}/extensions/activations/{activationId}/logs` | `config.read` | none | activation scope |

Reading activation settings omits secret values and returns only whether each is set. Writing a secret setting
requires a `KindUser` principal with a browser session and is marked `x-secret`, so generic clients refuse it. Package
inspection and installation accept `confirmUnsigned` or the trusted signer, and installation repeats the inspected
digest; the server refuses a changed digest or archive above 32 MiB, and `middleware.go` raises the body limit only for
those two upload paths. Dispatch details name the operation or backend method and its outcome without secret values.
Approved outbound hosts, events, schedules and storage are checked against the same approval rows before use.

## Limits and recovery

| Limit | Default | Maximum |
| --- | --- | --- |
| Package archive compressed, expanded, files | 32 MiB, 96 MiB, 2,000 | fixed |
| Backend memory per instance, call deadline | 64 MiB, 10 s | 256 MiB, 60 s |
| Backend memory of all running calls together | 1 GiB | 4 GiB |
| Backend module size, compilation deadline | 16 MiB, 10 s | fixed, 60 s |
| Backend module shape | 16,384 types, 512 imports, 32,768 functions, 16,384 globals, 1,024 exports, one table of 65,536 entries, 4,096 element segments and 262,144 data segments | fixed |
| Concurrent calls and queued calls per activation | 4 and 16 | 16 and 64 |
| Concurrent calls and queued calls across all activations | 64 and 256 | 256 and 1,024 |
| Request, response and log line | 1 MiB, 1 MiB, 4 KiB | 1 MiB, 1 MiB, 8 KiB |
| Log output per invocation | 64 KiB | 1 MiB |
| Host calls per invocation, event delivery attempts | 64, 8 | fixed |
| Activation storage | 1 MiB | 16 MiB |
| Settings keys and value size | 64 keys, 64 KiB | fixed |
| Outbound hosts, schedules, event subscriptions | 32, 16, 64 | fixed |
| Compiled module cache | 256 MiB | 1 GiB |
| Bridge message size and rate, requests per frame | 64 KiB, 60/s, 30/min | fixed |

Compiled modules are charged twice their source size plus 4 KiB. A measured 5.6 MiB Go guest retained 9.5 MiB of Go
heap after compilation (1.7 times its source), while a 140-byte hand-written module retained about 2.7 KiB, so the
default cache holds roughly twenty realistic Go guests.

Limits live in validated manifest fields, where a package may request less and never more, and in server settings,
where an installation may lower a default. A refused limit names the field and bound before installation or
activation. A backend trap, deadline, out-of-memory stop, failed host call or repeated delivery failure increments
failure counts; five failures within a minute open the activation circuit for one minute, with exponential cool-down up
to one hour. The activation becomes `degraded`, the failure records a stable code and bounded message, and requests
receive `extension_degraded` with retry guidance. A state-changing request is never retried automatically without an
`Idempotency-Key`. Themes and dashboard parts that fail validation are refused at installation; a theme that fails
parsing or a frame that misses its ready deadline never prevents the dashboard, sign-in or management screens from
working. Recovery uses preview, rollback, retry, reactivation or safe mode through the dashboard, CLI or server command.

## Excluded from v0alpha1

- Installing or activating packages from a public marketplace, automatic updates, and update channels.
- JavaScript or TypeScript backends, native modules and server-side code outside WebAssembly; file system, network
  listeners, sockets, environment variables and process spawning beyond host calls and `http.fetch`.
- Dashboard parts sharing the dashboard origin, cookies, storage or DOM, and extension points outside the listed
  workspace, group, application and instance locations.
- Plugins creating secrets, tokens, accounts, access grants or installation settings, approving their own permissions,
  or calling operations refused to generic clients.
- Remote stylesheets, fonts, images or scripts in themes, and theme changes to safe mode.
- Cross-workspace activations, shared storage between activations, and plugin access to another workspace's events.
- Compatibility promises for `v0alpha1`, published dashboard SDK packages, and migration between API versions.
