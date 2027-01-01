# Runtime extension examples

These packages are working examples for the experimental `v0alpha1` extension API. They show the whole contract with
real SDK calls, manifests and tests rather than snippets. Everything here is experimental; interfaces, manifests and
SDK packages may change without notice.

| Package | Kind | What it shows |
| --- | --- | --- |
| `aurora/` | `theme` | Light and dark design tokens, a local stylesheet and a local preview image. |
| `maintenance-notes/` | `plugin` | A Go WebAssembly backend plus every dashboard extension point, using storage, logging, settings, the Runtime API and the dashboard bridge. |
| `operations/` | `plugin` | Events, a schedule, a secret, an outbound fetch, lifecycle hooks and a dashboard status page. |

## Build and pack

From the repository root:

```sh
task examples:build
```

The task:

1. builds the private dashboard SDK (`pnpm -C sdk/dashboard build`);
2. copies `runtime-extension.js` and `runtime-extension.css` into each plugin's `dashboard/` folder;
3. builds each plugin backend with `GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared -o plugin.wasm .`;
4. packs each example directory with `go run ./cmd/runtime extension pack <directory> --file <dist file>`.

The archives land in `examples/extensions/dist/`. Packing is deterministic: the same files produce the same digest.

## Tests

```sh
task examples:test
```

Or directly: `go -C examples/extensions/maintenance-notes/backend test -count=1 ./...`,
`go -C examples/extensions/operations/backend test -count=1 ./...`, and
`go test -count=1 ./internal/command -run 'TestExtensionNew|TestExamplePackages|TestCommittedDashboardSDK'`.

The Go tests use each backend's `newApp(plugin.Options{Host: fake})` with `sdk/plugin.FakeHost`, so they check
handlers, storage, secrets, API requests, outbound requests and schedules without WebAssembly, Docker or a server. The
`examples` package additionally validates that each example directory packs into an archive the Runtime extension
loader accepts.

## Install a package

Build, then, against a running installation, inspect and install an archive as an installation administrator. Activation
is separate: activate the plugin in a workspace at or above the scope where its dashboard parts should appear and approve
every requested permission, host, event, schedule and storage amount. See `runtime extension --help` and
[`+docs/extensions.md`](../../+docs/extensions.md).

These files are examples, not a supported SDK release. Review `+docs/extensions.md` before copying them into your own
package; in particular, never put credentials or secrets in dashboard files.
