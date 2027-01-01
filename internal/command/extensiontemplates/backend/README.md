# __TITLE__ backend

A scaffolded Runtime plugin backend using the experimental Go SDK.

Build the WebAssembly module from the `backend` directory:

```sh
cd backend
GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared -o plugin.wasm .
cd ..
```

Then pack the package from the package root:

```sh
runtime extension pack . --file __PACKAGE_NAME__.vrpkg
```

The backend answers `GET /health` and logs lifecycle changes. Extend `newApp` in `backend/main.go` with HTTP,
event, schedule and lifecycle handlers.
