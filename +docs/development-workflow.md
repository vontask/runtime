# Development Workflow

Every development action is a task in `Taskfile.yml`, and continuous integration runs the same tasks.

## Annotated Contents

- [Prerequisites](#prerequisites) - **Reference:** Required tools and how to run tasks without installing Task.
- [Tasks](#tasks) - **Reference:** What each task does.
- [Development environment](#development-environment) - **Mandatory:** Processes, addresses, data, and cleanup limits.
- [Test suites](#test-suites) - **Mandatory:** Which suite a test belongs to and what it must clean up.
- [Generated code](#generated-code) - **Mandatory:** The contract changes first and output is never edited.

## Prerequisites

Go 1.27, Node 24, pnpm, Git, and Docker with Compose. Windows needs no POSIX shell.

Install [Task](https://taskfile.dev), or run any task through Go:

```sh
go run github.com/go-task/task/v3/cmd/task@v3.55.0 setup
```

Then `task dev` starts everything.

The end-to-end tests also need the browser that Playwright downloads:

```sh
pnpm -C web exec playwright install --only-shell chromium
```

## Tasks

| Task | Effect |
| --- | --- |
| `setup` | Downloads Go and dashboard dependencies |
| `dev` | Runs the development environment |
| `build` | Builds the dashboard and the three binaries into `bin/` |
| `test` | Runs fast Go and dashboard tests without Docker |
| `test:integration` | Runs all untagged Go tests, including those that need Docker |
| `test:e2e` | Runs end-to-end tests, including the dashboard in a browser |
| `test:panel` | Runs the panel providers against disposable Pterodactyl and Pelican installations |
| `test:all` | Runs every suite except `test:panel` |
| `test:coverage` | Writes `coverage/go.out` and prints a summary |
| `lint` | Runs golangci-lint, ESLint, the TypeScript compiler, and `contract:check` |
| `generate` | Regenerates code from `api/openapi.yaml` |
| `generate:check` | Fails when regeneration changes a file |
| `contract:check` | Fails when the API contract has a breaking change that nobody acknowledged |
| `contract:accept` | Records the API contract as published, after a release |
| `logs` | Prints the last development run's output |
| `reset` | Deletes development containers, volumes, and `.data/` |

Arguments after `--` select packages or tests, for example `task test -- ./internal/patch -run Merge`. For `logs`,
they select `server`, `agent`, `dashboard`, `build`, or `postgres`.

## Development environment

`task dev` runs PostgreSQL in Compose, and the server, dashboard, and one agent as host processes. Output is prefixed
with the process name. Ctrl+C stops the processes and the database but keeps its data. The environment also stops when
any process exits.

| Service | Address |
| --- | --- |
| Dashboard | `http://127.0.0.1:5173` |
| Server | `127.0.0.1:8080` |
| PostgreSQL | `127.0.0.1:55432`, changed with `RUNTIME_DEV_POSTGRES_PORT` |

Open the dashboard at exactly the address shown. It is the server's public URL, so requests from `localhost` are
rejected.

No environment variables are required. The master key, setup token, and administrator password are generated into the
ignored `.data/` directory. Through the public API, the task creates a development administrator, workspace, and agent
when they are missing, and prints the sign-in details. These credentials are for this loopback environment only.

`task reset` removes this checkout's Compose project, the containers that mount files beneath its `.data/`, and the
directory itself. Stop `task dev` first. It never removes other containers.

### Antivirus detections

Antivirus software sometimes mistakes a locally built Go program for malware. The Go project describes this as
[a known problem](https://go.dev/doc/faq#virus). Treat each detection as real until it is explained:

1. Read the detection name and the file path in Windows Security.
2. Confirm that the file came from this checkout and that the source is unchanged or reviewed.
3. Submit the file to [Microsoft](https://www.microsoft.com/wdsi/filesubmission) as a suspected false positive.

Never turn protection off, and never exclude a shared location such as the temporary directory or the Go build cache.
The person who owns the machine decides whether to allow a file. Tooling and agents must not do it for them. To keep
working meanwhile, use the container images.

## Test suites

- A test that needs Docker or takes more than a few seconds skips itself under `testing.Short()`.
- An end-to-end test carries the `e2e` build tag and lives under `test/e2e/`. It runs the built server, agent, and
  client, and keeps its files under `.data/e2e/` while it runs.
- A panel test carries the `panel` build tag. `test/panel/` starts pinned versions of a panel and its Wings, and runs
  the agent's tagged tests in a container beside them. It needs an engine whose volumes are under
  `/var/lib/docker/volumes`, and the free ranges `10.251.250.0/24` and `10.251.251.0/24`. `PANEL_RUN` selects tests by
  name. Every provider also passes the shared suite in `internal/agent/contract_test.go`, for the panels against a fake
  one, without Docker.
- `web/tests/visual/` shows the dashboard with fixtures. `web/tests/live/` drives it against the real server, so only
  `test/e2e/` can start it. Its screenshots are written to `.data/screenshots/live/`.
- A test creates its own containers, databases, ports, and directories, and removes them even when it fails. It never
  depends on a running development environment.

- File access is only fully tested on Linux, where a test can replace files with links and pipes while they are opened.
  On other systems, compile the tests and run them in a container that has a writable `/tmp`:

  ```sh
  CGO_ENABLED=0 GOOS=linux go test -c -o .data/files.test ./internal/agent/files
  docker run --rm -v "$PWD/.data/files.test:/files.test:ro" busybox:1.37.0 /files.test
  ```

- Tests of S3-compatible storage start a [Versity Gateway](https://github.com/versity/versitygw) container. Setting
  `RUNTIME_TEST_LARGE_ASSETS=1` for `internal/control/assets` also deploys an asset of 2.5 GiB, which needs about 15 GiB
  below `.data/` for a few minutes.
- Session channels are tested through a relay that adds latency and limits the rate. It delays what TCP has delivered,
  so it does not show the effects of packet loss or of TCP's own windows. `go test -run '^$' -bench .` with
  `./internal/protocol/channel` measures throughput and console latency at several round-trip times. Setting
  `RUNTIME_TEST_LARGE_FILES=1` for `internal/control/sessions` also moves a file of 2.5 GiB through two servers, which
  needs about 3 GiB in the temporary directory. For `internal/control/transfers` it uploads a file of 17 GiB to an
  instance and measures the memory of the server and the agent.
- Storage profiles are tested against Versity Gateway and [Garage](https://garagehq.deuxfleurs.fr/), two maintained and
  independent implementations. Both run in containers that a test creates and removes.
- Tests against Cloudflare R2 and Amazon S3 run only when their credentials are given. Each run works below a new
  prefix `runtime-tests/<ID>/`, where it also deletes everything afterwards, including unfinished uploads. A request for
  anything else is refused before it is sent, and no test reads or changes a setting of the bucket. The bucket can
  therefore hold other data. A run that is killed leaves its prefix behind, whose name the test prints. In a bucket with
  versioning, deleted objects remain as earlier versions until a lifecycle rule removes them.

  | Service | For writing | For the read-only tests of imported backups |
  | --- | --- | --- |
  | Cloudflare R2 | A token with "Object Read & Write" for the test bucket | One with "Object Read only" for the same bucket |
  | Amazon S3 | The first row of the [permissions of a key](file-transfers.md#permissions-of-a-key) | The second row |

  The read-only tests also prove that writing and deleting are refused.

  These variables name the bucket and the keys, where `<SERVICE>` is `R2` or `S3`. A test whose variables are missing
  skips itself and says which ones it needs.

  | Variable | Value |
  | --- | --- |
  | `RUNTIME_TEST_<SERVICE>_BUCKET` | The bucket |
  | `RUNTIME_TEST_<SERVICE>_ENDPOINT` | `https://<account>.r2.cloudflarestorage.com` for R2. Empty for Amazon S3 |
  | `RUNTIME_TEST_<SERVICE>_REGION` | `auto` for R2, or the bucket's region. The default is `us-east-1` |
  | `RUNTIME_TEST_<SERVICE>_ACCESS_KEY_ID`, `RUNTIME_TEST_<SERVICE>_SECRET_ACCESS_KEY` | The key for writing |
  | `RUNTIME_TEST_<SERVICE>_READ_ACCESS_KEY_ID`, `RUNTIME_TEST_<SERVICE>_READ_SECRET_ACCESS_KEY` | The read-only key |

  Run them with `go test -run TestHostedStores -v ./internal/asset`.

## Generated code

Change `api/openapi.yaml` first, then run `task generate` and commit the output. The Go generator is pinned in the
separate `tools/` module so that its dependencies stay out of the product module.

`api-compatibility.md` defines which changes to the contract break clients and how one is acknowledged.
