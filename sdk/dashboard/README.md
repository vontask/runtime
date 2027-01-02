# Runtime dashboard extension SDK (experimental)

This package is the experimental TypeScript SDK for Runtime dashboard parts, protocol `v0alpha1`. It is private to the
Runtime repository, is not published, and carries no compatibility guarantee. Version `0.0.0` marks it as pre-release.

A dashboard part runs inside `<iframe sandbox="allow-scripts">` with an opaque origin, so it cannot read or change the
dashboard directly. Runtime injects its bootstrap script before plugin code; the bootstrap announces the document and
answers the dashboard's challenge, and the SDK then completes the message-port handshake, receives the activation
context and the dashboard's theme tokens, keeps the frame's height in step with its content, and carries validated
requests to the plugin's own backend or to a Runtime API operation. Package files are not secret; never put
credentials or secrets in a dashboard part.

## Install into a package

Copy `dist/runtime-extension.js` and, optionally, `dist/runtime-extension.css` into the dashboard files of the package.
The files are served from `/extensions/<digest>/<path>` with a policy that permits scripts, styles, images and fonts
from that path only, a `Connection-Allowlist` for that path that blocks WebRTC and outside DNS or speculative
connections in Chromium 152 and later, and the other package hardening headers. The built SDK is one ES module file and
uses no runtime dependency.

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

```ts
import {applyDefaultStyles, connect, ExtensionError} from "./runtime-extension.js";

const client = await connect();
applyDefaultStyles(); // Optional: Runtime's look for plain HTML elements in both themes.

document.querySelector("#app")!.textContent = `Hello from ${client.context.packageId}`;

client.onTheme(theme => {
    document.documentElement.dataset.theme = theme.mode;
});

try {
    const instances = await client.api("instance.list", {
        parameters: {limit: 20},
        idempotencyKey: "status-card-1",
        signal: controller.signal,
    });
    // Render instances.
} catch (error) {
    if (error instanceof ExtensionError && error.code === "cancelled") {
        return;
    }

    client.toast("error", "The instance list could not be loaded.");
}
```

## API

`connect(options?)` resolves once the dashboard has transferred the bridge port and sent the context and initial theme.
`options.timeoutMs` defaults to 5,000 ms and `options.autoResize` defaults to `true`.

The returned `ExtensionClient` offers:

| Member | Purpose |
| --- | --- |
| `context` | Workspace, scope, optional instance, activation, package, version, approved permissions and locale. |
| `theme` | Current `mode` (`light` or `dark`), `tokens` and `revision`. |
| `onTheme(listener)` | Receives later theme changes. Returns a disposer. |
| `resize(height?)` | Reports a height, or the measured content height when omitted, clamped to 120–4,000 pixels. |
| `navigate(path)` | Asks the dashboard to navigate inside itself. Unsafe paths throw `invalid_navigation`. |
| `toast(level, message)` | Shows `info`, `success`, `warning` or `error`. The dashboard prefixes the plugin's package ID. |
| `api(operationId, options?)` | Calls a public API operation through the activation request endpoint. Supports `parameters`, `body`, `idempotencyKey`, `signal` and `timeoutMs`. |
| `backend(method, options?)` | Calls the plugin's own backend at the HTTP method and path named by `method`, sending `params` whole. Supports `idempotencyKey`, `signal` and `timeoutMs`. |
| `request(input, options?)` | Sends either request shape directly. |
| `close()` | Closes the port, stops observing content size and rejects pending requests with `closed`. |
| `connected` | Whether the bridge is still open. |

A backend method names the HTTP method and path, such as `"POST /notes"` or `"GET /health"`; a bare path is treated
as GET, and a plain name as a POST to that path. `params` is never interpreted as request controls: it is sent whole as
the JSON body, or URL-encoded as the query for GET and DELETE. Public API operations keep explicit `parameters` and
`body`.

Every failure is an `ExtensionError` with a stable `code`, such as `handshake_timeout`, `invalid_navigation`,
`closed`, `cancelled`, `timeout`, `rate_limited` or the server's own error code. The server enforces permissions,
policy and limits; client-side validation only protects the bridge. With the default `autoResize: true`, a later
content change may report a new height after an explicit `resize(height)` call; pass `autoResize: false` to keep a fixed
height.

The dashboard sends the design tokens listed in `THEME_TOKEN_NAMES` in `src/protocol.ts`. `applyDefaultStyles()` adds
`runtime-extension.css`, which styles plain HTML elements with those tokens in both themes. It is optional.

A dashboard may be older or newer than the SDK a plugin was built with. Use a fallback for every token, such as
`var(--field, var(--raised))`, because an older dashboard does not send the tokens that were added later. The SDK leaves
out tokens it does not know.

## Protocol source and verification

`src/protocol.ts` is the single source of the protocol types, validation, limits, token list and navigation
normalisation. The dashboard imports the same module, so both sides validate one definition; the dashboard's unit
tests and this package's tests exercise it separately.

Build with `pnpm build` (emits `dist/runtime-extension.js` and `dist/runtime-extension.css`), typecheck with
`pnpm typecheck`, lint with `pnpm lint`, and run the protocol tests with `pnpm test`.

## Opaque-origin notes

The browser test in `web/tests/visual/extension-frame.spec.ts` serves the built ES module from a sandboxed frame with
the package response headers. Chromium loads and runs the module script because package responses allow any origin
with `Access-Control-Allow-Origin: *`, so no classic script build is needed for `v0alpha1`. The test also shows that
the frame cannot reach the parent DOM, cookies or storage, cannot fetch, cannot load remote images, cannot navigate the
top window and cannot navigate itself to another origin under the dashboard's `frame-src 'self'` policy.
