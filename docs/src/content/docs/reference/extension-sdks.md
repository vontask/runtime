---
title: Extension SDKs
description: Writing plugin backends and dashboard parts, with host calls, extension points, limits, and the permission model.
status: experimental
sidebar:
    order: 50
---

The extension API, its backend ABI, the Go backend SDK `sdk/plugin`, and the TypeScript dashboard SDK `sdk/dashboard`
are experimental. All use the API version `v0alpha1`, which carries no compatibility guarantee. Interfaces, types, and
behaviour may change in any release, and the dashboard SDK is private to the Runtime repository and is not published.
Every interface and SDK is marked experimental in the API contract, the documentation, and the dashboard.

A plugin can have two parts that are useful separately. A **backend** is one WebAssembly module that runs inside the
server process under strict isolation. A **dashboard** part is static files that the dashboard loads in sandboxed
frames. A plugin may have either or both, and the parts reach Runtime only through the host calls and the message
bridge described here.

## Backend execution and ABI

A backend is a WebAssembly module compiled as a WASI preview 1 reactor. For Go:

```sh
GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared -o plugin.wasm .
```

Guests receive no preopened directory, arguments, environment variables, or sockets. They have no file system, network,
process, or clock authority beyond what the host passes in. Standard output and error become bounded log lines. Each
call runs in a fresh instance, or one cleanly reset after its previous context ends, and the call is stopped when its
context ends. A trap never reaches the server.

The ABI is small enough for any language that targets WASI. The guest exports `_initialize`,
`vontask_alloc(size u32) u32`, and `vontask_handle(ptr u32, len u32) u64`. It imports `call(ptr u32, len u32) u64` from
the host module `vontask_v0alpha1`. Both calls pass a UTF-8 JSON document in guest memory and return `ptr<<32 | len`
pointing at a UTF-8 JSON response. Compilation and memory limits apply before and during execution.

Into the guest, a request is `{"type": "http" | "event" | "schedule" | "lifecycle", "context": {...}, "payload": {...}}`.
The context holds the plugin identifier and version, activation and workspace identifiers, invocation identifier,
non-secret settings as text, and for an HTTP call the caller's principal identifier and display name. It never holds a
session, token, or cookie. The guest answers with `{"result": ...}` or `{"error": {"code", "message"}}`.

Host calls are `{"method", "params"}`:

| Method | Purpose |
| --- | --- |
| `log.write` | Write a bounded log line for the activation. |
| `storage.get`, `storage.put`, `storage.delete`, `storage.list` | Read and change storage private to one activation, within its approved byte limit. |
| `secrets.get` | Read one named secret setting that a person entered for this activation, and no other secret. |
| `api.request` | Call an operation of Runtime's public API under the plugin principal and permission intersection rules. |
| `http.fetch` | Fetch an approved host through Runtime's guarded outbound client. |

## Go backend SDK

Import `github.com/vontask/runtime/sdk/plugin`. A guest registers handlers and calls `plugin.RunApp` from an `init`
function. Outside a WASI guest `RunApp` does nothing, so native tests share the same code.

```go
var app = plugin.NewApp(plugin.Options{})

func init() {
    plugin.RunApp(app)

    app.HandleHTTP("GET", "/status/{name}", func(c *plugin.Context, request plugin.HTTPRequest) (plugin.HTTPResponse, error) {
        return plugin.HTTPResponse{Status: 200, Body: []byte(request.Params["name"])}, nil
    })

    app.OnEvent("deployment.finished", func(c *plugin.Context, event plugin.Event) error {
        return c.Log().Info("deployment finished")
    })
}

func main() {}
```

`NewApp` accepts `Options{Host: ...}`. The host is optional in a guest and required only for native tests or custom
harnesses; without one, host calls outside a guest return `unavailable`.

The registration methods are:

- `HandleHTTP(method, pattern, handler)` registers an HTTP handler. A `{name}` segment captures that path segment in
  `request.Params`; `*` or an empty method matches every method. A path with no matching route answers 404, and a
  matching path with another method answers 405 with an `Allow` header. Handler order is significant; the first
  matching route wins.
- `OnEvent(eventType, handler)` registers a handler for one exact event type. Register every type the manifest requests,
  including each member of a prefix such as `deployment.*`; a missing handler answers `not_found`.
- `OnSchedule(name, handler)` registers a handler for one named schedule from the manifest. The payload carries the
  schedule id and name.
- `OnLifecycle(event, handler)`, with `OnActivate` and `OnDeactivate`, registers handlers for activation changes. A
  missing lifecycle handler is accepted and does nothing.

A handler returns `plugin.HTTPResponse{Status, Headers, Body}` for HTTP calls or an error for events, schedules, and
lifecycle calls. Return `*plugin.Error` with one of the stable codes `invalid_request`, `not_found`,
`permission_denied`, `limit_exceeded`, `unavailable`, `internal`, or `conflict` when the caller needs a code. A panic
in a handler is recovered and returned as an internal error. `c.Invocation` exposes the invocation context and
`c.Context` carries cancellation and the call deadline to host calls.

The typed clients are:

- `c.Log()` has `Debug`, `Info`, `Warn`, and `Error`, each writing one bounded line for the activation.
- `c.Storage()` has `Get`, `Put`, `Delete`, `List`, `ListPage`, `PutIfAbsent`, and `CompareAndSwap`. Values are bytes,
  keys are ordered lexicographically, and `ListPage` returns the next cursor when more keys remain. `PutIfAbsent` and
  `CompareAndSwap` report `false` without an error when the condition is not met.
- `c.Secrets().Get(name)` reads one secret setting for this activation; `found` is false when it is not set.
- `c.HTTP().Fetch(plugin.FetchRequest{...})` performs an outbound request and returns status, headers, and body bytes.
- `c.API().Request(plugin.APIRequest{...})` calls a public API path and returns status, headers, and body bytes.

For native tests, `plugin.NewFakeHost()` implements logging, storage, secrets, and configurable API and fetch handlers
in memory. Pass it as `Options.Host`, call `app.HandleRequest(context.Background(), plugin.Request{...})`, and assert
on the returned `plugin.Response` and on the fake's recorded state. Handlers also receive an HTTP-shaped request when
the host calls a backend through `client.backend(method, ...)` or `runtime plugin call --method`.

## Host call rules

The server, never the guest or the browser, enforces permissions, policy, and limits.

- **Logging** writes at most the invocation's log byte allowance, and each line is truncated or bounded. Exceeding a
  limit is recorded and turns the invocation into a limit failure.
- **Storage** is private to the plugin package and scope, keyed by package, scope, and key so it survives activation
  removal unless deletion is requested. Keys are at most 512 bytes. A list call returns at most 200 keys per page; a
  single value is at most 1 MiB, and the activation's total is bounded by the approved storage amount. Storage calls
  require an approved storage request.
- **Secrets** returns only a secret setting of this activation that a person stored. It never reads a secret from the
  vault, another activation, or an environment variable.
- **`api.request`** accepts a path beginning `/api/v1/` without control characters, backslashes, `..`, or `//`. It calls
  the matching operation of Runtime's public API through the same handlers as any client, with the plugin principal
  attached. It may send `accept`, `content-type`, `idempotency-key`, `if-match`, and `if-none-match` headers. Nested
  plugin API calls are refused, so a call made by a plugin cannot trigger a second plugin dispatch. Operations the
  contract refuses to generic clients, including secrets, signing in, streams, files, and non-JSON content, answer
  `not_callable`. A response is bounded to the response byte limit.
- **`http.fetch`** accepts only `https` URLs whose host is on the activation's approved list. It uses Runtime's guarded
  outbound client, which refuses internal and reserved addresses on every resolution and redirect, under the fetch
  timeout. Allowed methods are the standard HTTP methods; a refused method, host, or URL returns a coded error.
- **Host calls** are limited per invocation, and every call carries a request and response size limit. A call made
  after its context has ended is cancelled.

## Dashboard SDK and extension points

Dashboard parts are static HTML, JavaScript, CSS, images, and fonts inside the package. The dashboard loads each part
in `<iframe sandbox="allow-scripts">` without `allow-same-origin`. The frame therefore has an opaque origin and cannot
read or change the dashboard's session, cookies, storage, or DOM, and the dashboard's own policy keeps `frame-src 'self'`
so the frame cannot navigate itself to another origin. Its navigation is also limited to paths inside the dashboard.
The frame receives only validated bridge messages and one server endpoint for its activation. Package responses carry
a content security policy with `sandbox allow-scripts`, `nosniff`, `Connection-Allowlist` for the package path with
`webrtc=block` and `redirects=block` on Chromium 152 and later, `X-DNS-Prefetch-Control: off`,
`Cross-Origin-Opener-Policy: same-origin` and `Cross-Origin-Resource-Policy: cross-origin`. The server injects a
reserved `__runtime_bootstrap.js` script before plugin code in HTML documents; it removes WebRTC constructors, announces
the document and answers the dashboard's challenge. Package HTML files do not include it themselves. Direct HTML,
SVG, XML and XHTML openings are sent as attachments or run only in an opaque sandbox, so they cannot run scripts in
the dashboard's origin or reach its session and API.

Because the frame is sandboxed with `allow-scripts` alone, the browser blocks native form submission. Do not use a
`<form>` submit button or submit handler in a dashboard part. Use a `type="button"` control and handle its click event,
or the equivalent keyboard activation, then send the action through the bridge with `client.backend`, `client.api`, or
`client.request`.

The built dashboard SDK is one ES module, `dist/runtime-extension.js`, with an optional stylesheet
`dist/runtime-extension.css`. Copy both into the plugin's dashboard folder beside the part's HTML and module script, as
the examples and scaffold do:

```html
<!doctype html>
<html>
    <head>
        <meta charset="utf-8">
        <link rel="stylesheet" href="./runtime-extension.css">
    </head>
    <body>
        <main id="app"></main>
        <script type="module" src="./part.js"></script>
    </body>
</html>
```

```js
import {applyDefaultStyles, connect, ExtensionError} from "./runtime-extension.js";

const client = await connect();
applyDefaultStyles();
```

`connect(options?)` resolves after the server-injected bootstrap completes the handshake and the dashboard transfers
a `MessageChannel` port and sends the context and initial theme. The SDK does not post its own `ready`; the dashboard
accepts only a proof from the current document after its first load. `options.timeoutMs` defaults to 5,000 ms and
`options.autoResize` defaults to true. `applyDefaultStyles()` adds the optional stylesheet that styles plain HTML
elements with the theme tokens in both modes; calling it is optional. The returned client offers:

| Member | Purpose |
| --- | --- |
| `context` | The visible context: `workspaceId`, `scope` (`kind`, `id`, `name`), optional `instance`, `activationId`, `packageId`, `version`, approved `permissions`, and `locale`. |
| `theme`, `onTheme(listener)` | The current `mode` (`light` or `dark`), design `tokens`, and `revision`; a listener receives later changes. Returns a disposer. Tokens may be missing when the dashboard is older than the SDK, so give each a fallback in CSS. Tokens that the SDK does not know are left out. |
| `resize(height?)` | Reports a height, or the measured content height when omitted, clamped to 120 to 4,000 pixels. With automatic resizing, later content changes may report a new height. |
| `navigate(path)` | Asks the dashboard to navigate inside itself. Unsafe paths throw `invalid_navigation`. |
| `toast(level, message)` | Shows an `info`, `success`, `warning`, or `error` message of at most 500 printable characters. The dashboard prefixes the package identifier. |
| `api(operationId, options?)` | Calls a public API operation through the activation request endpoint, with optional `parameters`, `body`, `idempotencyKey`, `signal`, and `timeoutMs`. |
| `backend(method, options?)` | Calls the plugin's own backend through the activation request endpoint, with optional `params`, `idempotencyKey`, `signal`, and `timeoutMs`. |
| `request(input, options?)`, `close()`, `connected` | Send either request shape directly, close the port and reject pending requests with `closed`, and report whether the bridge is open. |

A backend method carries the HTTP method and path, such as `"GET /health"` or `"POST /notes"`. A bare path such as
`"/notes"` is treated as GET, a bare HTTP method uses the root path, and a plain name is treated as a POST to that path.
A query may be written in the method string, as in `"GET /notes?severity=warn"`. `params` is never interpreted as
controls: it is sent whole as the JSON request body, or URL-encoded as the query string for GET and DELETE. `headers`
cannot be set by a backend call. Public API operations keep explicit `parameters` and `body`. The backend returns its
HTTP response, whose body is a base64 string in JSON; decode it before parsing JSON.

Every SDK failure is an `ExtensionError` with a stable `code`, such as `handshake_timeout`, `invalid_message`,
`invalid_request`, `invalid_navigation`, `invalid_resize`, `invalid_toast`, `not_connected`, `closed`, `cancelled`,
`timeout`, `connection_lost`, `host_error`, `request_failed`, or a server code such as `rate_limited` or
`extension_degraded`. Client-side validation protects the bridge, but the server remains the authority.

The bridge accepts JSON messages only, discards messages above 64 KiB, and allows each frame at most 60 messages per
second and 30 requests per minute. `navigate` paths must begin with `/`, stay inside the dashboard, and be at most
2,048 characters; paths to `/api`, `/extensions`, protocol-relative addresses, backslashes, and control characters are
refused. A frame that does not report ready within five seconds is closed and replaced by an error card linking to the
plugin's management page, without blocking the surrounding dashboard.

### Extension points

The `v0alpha1` extension points are:

| Manifest `type` | Where the frame appears |
| --- | --- |
| `workspace.page` | A workspace page with a navigation entry. The point may carry a `navigation` label and an `icon`. |
| `workspace.overview.widget` | A widget on the workspace overview. |
| `group.page.panel` | A panel on a group page. |
| `application.page.panel` | A panel on an application page. |
| `instance.page.panel` | A panel on an instance page. |

An activation applies at its scope and every descendant scope through the scope lineage. A more specific activation of
the same plugin, including a disabled or pending one, shadows an ancestor activation of that plugin for that place. The
context sent to a frame names the surface it was placed on, and a frame on an instance page also receives the
instance's id and name.

## Permissions and identity

A manifest requests Runtime permissions, outbound hosts, event types, schedules, and storage. Nothing is granted
implicitly. The requests appear on the activation and a person approves each one for the activation's scope, needing
`scope.manage` there and holding every Runtime permission they approve. A plugin cannot approve its own request, and
an update that asks for more stays on the old version until a person approves the addition.

A plugin acts as its own principal. The audit log records the plugin as the actor. When a person triggers a call, the
effective permission set is the intersection of the plugin's approved permissions and the person's own permissions at
the same scope and environment, and the audit record names both. Events, schedules, and lifecycle calls have no person,
so only the plugin's approved permissions apply. This prevents a plugin from borrowing a person's authority or becoming
a confused deputy.

Permissions that disclose secret values cannot be requested, and some operations are refused for plugins even if an
approval row exists: revealing or declassifying secrets, revealing datastore values, managing access or tokens,
reviewing proposals, and overriding governance. Installation administration is never available to a plugin; a plugin
principal never carries the administrator flag. Every change passes the same governance gate as any other origin, and
governance approvals always belong to people. Operations the contract marks as refused for generic clients, such as
secrets, signing in, streams, files, and non-JSON content, are refused with `not_callable`.

## Limits

Limits are part of the contract and are enforced by the server. A manifest may request less than an installation allows
and never more, and an installation may lower a default through its server settings. A refused limit names the field
and bound before installation or activation.

| Limit | Default | Maximum |
| --- | --- | --- |
| Package archive compressed, expanded, files | 32 MiB, 96 MiB, 2,000 | fixed |
| Backend memory per instance, call deadline | 64 MiB, 10 s | 256 MiB, 60 s |
| Backend memory of all running calls in one server | 1 GiB | 4 GiB |
| Backend module size, compilation deadline | 16 MiB, 10 s | fixed, 60 s |
| Backend module shape | 16,384 types, 512 imports, 32,768 functions, 16,384 globals, 1,024 exports, one table of 65,536 entries, 4,096 element segments, 262,144 data segments | fixed |
| Concurrent calls and queued calls per activation | 4 and 16 | 16 and 64 |
| Concurrent calls and queued calls across all activations | 64 and 256 | 256 and 1,024 |
| Request, response, and log line | 1 MiB, 1 MiB, 4 KiB | 1 MiB, 1 MiB, 8 KiB |
| Log output per invocation | 64 KiB | 1 MiB |
| Host calls per invocation | 64 | fixed |
| Event delivery attempts, schedule occurrence attempts | 8 | fixed |
| Activation storage | 1 MiB | 16 MiB |
| Stored value size, storage key length, list page | 1 MiB, 512 bytes, 200 keys | fixed |
| Settings keys and value size | 64 keys, 64 KiB | fixed |
| Permissions, outbound hosts, schedules, event subscriptions | 200, 32, 16, 64 | fixed |
| Dashboard extension points, theme tokens per mode, dependencies | 100, 2,000, 100 | fixed |
| Compiled module cache | 256 MiB | 1 GiB |
| Bridge message size, message rate, requests per frame | 64 KiB, 60 per second, 30 per minute | fixed |
| Frame height, ready deadline | 120 to 4,000 pixels, 5 s | fixed |

At most two modules compile at once for a server. Calls that arrive together for the same digest share one
compilation, and a refused or timed-out compilation counts as a backend failure. Guest memory limits of all running
calls together include 512 KiB for each module with a table. A further call waits in the global queue and is refused
with `busy` when the queue is full or when one call needs more than the whole budget.

Repeated failures open a circuit. Five failures within one minute mark the activation `degraded` with a stable reason
and refuse calls with `extension_degraded` until a cool-down expires or a person retries. Each further opening doubles
the cool-down, up to one hour. A backend trap, deadline, out-of-memory stop, failed host call, or repeated delivery
failure counts as a failure. Compiled modules are cached in memory with a bound, keyed by module digest and memory
limit, and charged by an estimate of retained heap.

## What the sandbox prevents, and what it does not

The backend sandbox prevents a module from reading files, environment variables, or the network except through the
host calls it was granted. It prevents access to another activation's storage or secrets, and the plugin principal
prevents installation administration, secret disclosure, and borrowing a person's full authority for a person-triggered
call. The dashboard sandbox prevents a frame from reading or changing the dashboard's session, cookies, storage, or
DOM, and the content security policy prevents remote scripts, styles, images, fonts, and connections. A theme cannot
run scripts or load remote resources, and safe mode never loads an extension's styles or frames.

Outgoing traffic that a content security policy does not govern is restricted as far as each browser allows. In
Chromium 152 and later, the package's `Connection-Allowlist` also blocks WebRTC and explicit DNS or speculative
connections outside the package. Firefox and Safari implement neither that header nor another control over these
channels, so the protection there consists of removing the WebRTC constructors from the frame's main realm and sending
the DNS prefetch header. A frame written to circumvent those measures can still reach another host through WebRTC or a
DNS hint. This is a documented limit of the supported security model, described with its practical consequences under
[network isolation by browser](/docs/runtime/security/plugins/#network-isolation-by-browser). A dashboard part must not
rely on WebRTC or on connections outside its package in any browser.

The sandbox does not judge what a plugin does with the authority it is granted. A plugin approved to read instances or
to call approved hosts can use that data within those permissions, and a dashboard part approved to show a page can
present whatever that page chooses to display. Treat every package as untrusted code from its author. Package files
are served without authentication at `/extensions/<digest>/<path>` and are not secret: anyone who knows the digest can
read them. Never include credentials in dashboard files, theme assets, comments, or any other package file, and put
sensitive values only in secret settings. Signing proves the archive's origin and integrity; it does not audit the
package's behaviour. The `v0alpha1` interface carries no compatibility guarantee, and a package may stop working after
a Runtime update.

## Related pages

- [Extension packages](/docs/runtime/reference/extension-packages) covers the archive format, manifest, signing,
  scaffolding, and worked examples.
- [Plugins and packages](/docs/runtime/security/plugins) and [Themes](/docs/runtime/security/themes) describe
  installation, approval, updates, rollback, removal, and recovery for operators.
