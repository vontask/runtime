# __TITLE__ plugin

A scaffolded Runtime plugin with a Go WebAssembly backend and a dashboard part.

Build the backend and pack the package from the package root:

```sh
cd backend
GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared -o plugin.wasm .
cd ..
runtime extension pack . --file __PACKAGE_NAME__.vrpkg
```

The backend answers `GET /health` and logs lifecycle changes. The dashboard part shows the workspace scope and calls
its own backend through the bridge. Add permissions, outbound hosts, events and schedules to `manifest.json` only when
the plugin needs them; each request must be approved at activation.
