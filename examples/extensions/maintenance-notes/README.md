# Maintenance notes example plugin

A small plugin that shows how a backend and dashboard parts fit together:

- **Backend** (`backend/main.go`): a WebAssembly plugin using `sdk/plugin`. It stores notes in activation storage under
  `notes/`, logs lifecycle changes, reads non-secret settings, names the person who created a note when Runtime supplies a
  principal, and reads instance names through `api.request` using the requested `instance.read` permission.
- **Dashboard**: a workspace page, a workspace overview widget, and panels for group, application and instance pages.
  Every part uses the dashboard SDK bridge: `backend(method)` for its own backend, `navigate` from the overview widget,
  the dashboard theme tokens with `applyDefaultStyles`, and automatic frame sizing.
- **Storage keys**: `notes/<id>` holds one JSON note. Notes created on an instance page are scoped to that instance so a
  panel on another instance does not show them.

The manifest requests only `instance.read`, 256 KiB of storage, 64 MiB of backend memory and a 15-second call deadline.
It declares two non-secret settings: a fallback author and a default severity.

## Build and pack

From the repository root:

```sh
task examples:build
```

The task rebuilds `sdk/dashboard`, copies the built SDK into the dashboard folder, builds each backend for
`GOOS=wasip1 GOARCH=wasm` with `-buildmode=c-shared`, and packs deterministic archives into `examples/extensions/dist/`.
To build just this plugin:

```sh
cd examples/extensions/maintenance-notes/backend
GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared -o plugin.wasm .
cd ../..
go run ../../../cmd/runtime extension pack examples/extensions/maintenance-notes --file examples/extensions/dist/maintenance-notes.vrpkg
```

## Tests

The backend tests run natively with `plugin.FakeHost` and exercise logging, storage, settings, the API client and HTTP
validation:

```sh
go -C examples/extensions/maintenance-notes/backend test -count=1 ./...
```

## Try it in a development installation

1. Build the packages with `task examples:build`.
2. Inspect the saved archive with `runtime extension inspect examples/extensions/dist/maintenance-notes.vrpkg`.
3. Install it as an installation administrator with `runtime extension install`, activate it in a workspace, and approve
   the requested permission and storage. The dashboard then loads the parts at their extension points.

The parts are static package files and are not secret. Never put a token or another credential in them.
