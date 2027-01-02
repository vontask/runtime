# Development Workflow

Every development action is a task in `Taskfile.yml`, and continuous integration runs the same tasks.

Continuous integration classifies changed paths in `.github/scripts/classify.mjs`. On a pull request, documentation-only changes run only the `docs` job, code-only changes skip it, and mixed changes run both. On a push to `main`, the base for code, Windows, and documentation verification is the last commit on `main` verified for that category, found within a bounded search of successful main runs, rather than the previous push. A green run on `main` therefore means that every commit up to it was verified, even when an earlier run was cancelled or failed. A skipped category job counts as verified only when the run that skipped it was itself classified from a verified base; a main run created before this rule counts only the categories whose jobs actually succeeded. When no verified commit can be established within the bounded search, the history was rewritten, an API call fails, or the diff is unavailable, every job runs. Superseded runs are cancelled. Documentation-only changes verified on `main` run only the `docs` job and skip the other jobs. `workflow_call` runs every job. A push to `main` that changes code also runs every job, including `docs`, because the documentation contains a reference generated from the code and because a release relies only on a run that skipped nothing. On pull requests, the Windows unit job runs for changes to anything other than documentation or the dashboard frontend. When a push to `main` has the exact commit that already completed every applicable verification job successfully in pull request continuous integration, the verification jobs skip. [Release Management](release-management.md#proof-of-the-tagged-commit) defines when a release relies on a run on `main` instead of running every job itself. There is no separate CI `build` job because the end-to-end and dashboard jobs build the binaries and dashboard.

The integration tests run in parallel jobs named `integration (1/2)` and `integration (2/2)`. The `integration` job succeeds only when both did, so it is the one to require or to look for. [Targeted verification](#targeted-verification) explains how the packages are divided.

## Annotated Contents

- [Prerequisites](#prerequisites) - **Reference:** Required tools and how to run tasks without installing Task.
- [Tasks](#tasks) - **Reference:** What each task does.
- [Development environment](#development-environment) - **Mandatory:** Processes, addresses, data, and cleanup limits.
- [Test suites](#test-suites) - **Mandatory:** Which suite a test belongs to and what it must clean up.
- [Generated code](#generated-code) - **Mandatory:** The contract changes first and output is never edited.
- [Public documentation](#public-documentation) - **Reference:** Local work, adding a page, and publication of `docs/`.

## Prerequisites

Go 1.27, Node 24, pnpm, Git, and Docker with Compose. Windows needs no POSIX shell.

Install [Task](https://taskfile.dev), or run any task through Go:

```sh
go run github.com/go-task/task/v3/cmd/task@v3.55.0 setup
```

Then `task dev` starts everything.

The end-to-end tests and `test:visual` also need the browser that Playwright downloads:

```sh
pnpm -C web exec playwright install --only-shell chromium
```

## Tasks

| Task | Effect |
| --- | --- |
| `setup` | Downloads Go and dashboard dependencies |
| `dev` | Runs the development environment |
| `build` | Builds the dashboard and the three binaries into `bin/` |
| `test` | Runs fast Go, dashboard, and CI classification tests without Docker |
| `test:changed` | Maps working tree changes to affected tests and runs them sequentially |
| `test:integration` | Runs all untagged Go tests, including those that need Docker |
| `test:e2e` | Runs end-to-end tests, including the dashboard in a browser |
| `test:visual` | Builds the dashboard and runs its visual and accessibility tests against fixtures |
| `test:panel` | Runs the panel providers against disposable Pterodactyl and Pelican installations |
| `examples:build`, `examples:test` | Build the example extension archives and run their backend, archive and scaffolding checks |
| `test:all` | Runs `test:integration`, `test:e2e`, and the dashboard unit tests |
| `test:coverage` | Writes `coverage/go.out` and prints a summary |
| `lint` | Runs golangci-lint, ESLint, the TypeScript compiler, and `contract:check` |
| `generate` | Regenerates code from `api/openapi.yaml` |
| `generate:check` | Fails when regeneration changes a file |
| `contract:check` | Fails when the API contract has a breaking change that nobody acknowledged |
| `contract:accept` | Records the API contract as published, after a release |
| `docs:dev` | Runs the public documentation site at `http://localhost:4321/docs/runtime` |
| `docs:build` | Builds the public documentation site into `docs/dist` |
| `docs:check` | Builds the public documentation site and runs its checks |
| `logs` | Prints the last development run's output |
| `reset` | Deletes development containers, volumes, and `.data/` |

Arguments after `--` select packages or tests, for example `task test -- ./internal/patch -run Merge`. For `logs`,
they select `server`, `agent`, `dashboard`, `build`, or `postgres`.

### Targeted verification

Targeted verification is the default. Run tests for the changed package and its direct consumers while iterating. Run full integration, end-to-end, visual, or migration suites only for shared contracts, migrations, `go.mod` or `go.sum`, `api/openapi.yaml`, shared test infrastructure, or before landing and integration.

`task test:changed` derives changed files from the working tree, including staged, unstaged, and untracked files. `-- --base <ref>` also includes commits since the merge base with `<ref>`. It maps Go files to their package and direct consumers, dashboard feature sources to the unit tests that import them plus the full visual suite, a changed visual spec to that spec, end-to-end or live browser tests to the full end-to-end suite, extension example files to the example backend tests and archive checks, and extension scaffolding templates to the command package tests.

Shared files widen the plan. `Taskfile.yml`, CI workflows, and the API contract select the full integration, dashboard unit, visual, and end-to-end checks. Module files, migrations, and shared test infrastructure select full integration and end-to-end. Shared dashboard build and package configuration selects all dashboard unit, visual, and end-to-end checks, the visual browser configuration selects the visual suite, and shared dashboard source selects all dashboard unit and visual checks. The panel suite is selected only for `test/panel` or `internal/agent/realpanel_test.go` changes. Unrecognised paths fall back to all fast Go and dashboard unit checks. Documentation-only changes select nothing. Every selected check prints why it was chosen.

`task test:changed -- --dry-run` prints the plan without running it. `--only go,web` restricts checks to the named kinds (`go`, `web`, `visual`, `e2e`, `panel`, and `examples`). Go test flags after `--` are passed to selected Go commands, for example `task test:changed -- -run TestMergeDocuments`.

`task test:integration` runs every other package first with `TestLargeGroupGraphsResolveQuickly` skipped, then runs that timing-sensitive test alone in `internal/control/server`, so competing package workloads cannot distort its thresholds. Explicit package or test arguments run directly instead.

`task test:integration -- -part 1/2` runs the first of two parts, as continuous integration does. The command lists the packages of the module and gives each one to exactly one part, so a new package needs no entry anywhere. The `weights` table in `cmd/testintegration` holds measured durations, which only balance the parts and start the slowest packages first. Update it when the parts drift apart. To change the number of parts, change the `part` matrix in `ci.yml`. The timing-sensitive test runs alone at the end of the part that has `internal/control/server`.

One verification owner runs heavy checks. Subagents run narrow tests only, and one integration or final session runs the combined integration, end-to-end, and visual suites once. Run suites sequentially, never concurrently across agents or worktrees, because contention has produced false failures. Stop `task dev` before heavy Docker-backed suites and avoid running several suites against one `.data/` directory. Full suites belong to continuous integration and final verification. Every handback lists the exact test commands run and their durations, or states which checks were not run and why; a full suite is not the default proof of a focused change.

| To verify | Command |
| --- | --- |
| Changed files and their checks | `task test:changed -- --dry-run` |
| The affected checks for working tree changes | `task test:changed` |
| A Go package or unit test | `task test -- ./internal/patch -run TestMergeDocuments` |
| One Docker-backed integration package | `task test:integration -- ./internal/asset -run TestRemoteStore` |
| One end-to-end test | `task test:e2e -- ./test/e2e -run TestDashboard` |
| One dashboard unit file | `pnpm -C web exec vitest run tests/unit/loop.test.ts` |
| One visual spec or test | `task test:visual -- accessibility.spec.ts -g "skips to the content"` |
| One visual screen | `task test:visual -- screens.spec.ts -g "loop-changes"` |
| Another visual port and worker count | `VISUAL_PORT=4273 VISUAL_WORKERS=2 task test:visual` |

`VISUAL_PORT` defaults to `4173`, and an unset `VISUAL_WORKERS` leaves Playwright to choose the worker count.

The `web` job of continuous integration runs only the frame isolation spec from the visual suite. To run the whole suite on GitHub, put the label `visual` on the pull request, or start the **Visual** workflow (`.github/workflows/visual.yml`) by hand once it is on `main`. It divides the tests among six runners and keeps every screenshot in the artifact `screenshots`, and the page snapshots of failed tests in `failures-part-<n>`. While the label is set, each push to the pull request runs the suite again. No other workflow waits for it.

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
  client, and keeps its files under `.data/e2e/` while it runs. Up to two top-level tests run together by default, each
  with its own database, host port block, Playwright output, and screenshots. `RUNTIME_TEST_E2E_PARALLEL` overrides the
  concurrency from `1` to `3`.
- A panel test carries the `panel` build tag. `test/panel/` starts pinned versions of a panel and its Wings, and runs
  the agent's tagged tests in a container beside them. It needs an engine whose volumes are under
  `/var/lib/docker/volumes`, and the free ranges `10.251.250.0/24` and `10.251.251.0/24`. `PANEL_RUN` selects tests by
  name. Every provider also passes the shared suite in `internal/agent/contract_test.go`, for the panels against a fake
  one, without Docker.
- `web/tests/visual/` shows the dashboard with fixtures. `web/tests/live/` drives it against the real server, so only
  `test/e2e/` can start it. Its screenshots and Playwright output are written to per-test directories under
  `.data/screenshots/live/` and `.data/playwright-live/`. When a live test fails, its `error-context.md` page snapshots
  are printed in the test output and the `e2e` job keeps `.data/playwright-live/` as an artifact for three days; traces
  are not recorded.
- A test that looks at a running file job holds it with `agent.Settings.Hold` and never relies on how long the disk
  takes. The agent that `test/e2e/` builds holds its jobs while the file that `RUNTIME_TEST_HOLD` names exists. A
  released agent does not contain this.
- Stacks that run together start and stop containers while a browser loads a page. Chromium then ends requests with
  `ERR_NETWORK_CHANGED`, and a page that loses a script stays blank. The fixtures in `web/tests/live/session.ts`
  therefore repeat such a navigation, and only for that error. Take pages from these fixtures or their contexts.
- A test creates its own containers, databases, ports, and directories, and removes them even when it fails. It never
  depends on a running development environment.

- A test moves its database between schema versions with `databasetest.Migrations`, and only while no server uses it.
  Background work reads tables in another order than a migration locks them, so the two can deadlock. Call
  `Control.Stop` first, then serve the result with `controltest.Join` and carry sessions over with `Control.Adopt`. The
  helper fails when another session stays connected.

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

## Public documentation

The public documentation is the Astro Starlight project in `docs/`, built for `/docs/runtime` as
[Public Documentation](public-documentation.md) describes. It has its own dependencies:

```sh
pnpm -C docs install --frozen-lockfile
pnpm -C docs exec playwright install --only-shell chromium
```

`task docs:dev` serves it at `http://localhost:4321/docs/runtime`. `task docs:build` writes `docs/dist`, whose
`index.html` is the page at `/docs/runtime`, together with `404.html` and `csp.json`. `task docs:check` builds the site
and then runs the checks below. Both `task docs:build` and `task docs:check` need Go as well as Node, because the
command-line reference is generated from the command definitions on every build.

### Adding a page

Create a Markdown or MDX file below `docs/src/content/docs/<section>/`. Its frontmatter needs `title`, `description`,
and `status`, where `status` is `available`, `experimental`, or `planned`. The page shows its status as a badge, and the
sidebar shows one too when the status is not `available`. The sidebar is built from the files and their frontmatter, so
a new page appears without editing a navigation list. Use `sidebar.order` to position it within its section, and follow
[Public Documentation](public-documentation.md) for what each kind of page contains. Planned capabilities get a short
page that explains what they are for and links to `ROADMAP.md`; they must not include procedures or examples.

Mark examples so that the checks can read them:

- A fence marked `cli` holds one command. Its command path and every option must exist in the generated command tree.
- A fence marked `api` holds one HTTP request: a method and path under `/api/v1`, optional headers, a blank line, and an
  optional JSON body. The path, operation, query parameters, and body must match `api/openapi.yaml`.
- A fence marked `runtime-config` holds YAML or JSON that must match the `PatchDocument` schema in `api/openapi.yaml`.
- A fence marked with a format and `patch-base`, such as `yaml patch-base`, holds a document. The patches after it
  are applied to it, until a `patch-result` fence in the same format holds the outcome, or a `text patch-error` fence
  holds part of the expected error. The files in `docs/src/sample/` are the example on the landing page, checked in
  the same way.

The command-line reference in `docs/src/content/docs/reference/cli/`, its manifest in `docs/.generated/`, and the pages
`permissions.md` and `error-codes.md` in `docs/src/content/docs/reference/` are generated by `cmd/docgen` during each
build and ignored by Git. Never edit them; a missing explanation belongs in the command definition, where the program's
help output benefits too. The API reference is generated from `api/openapi.yaml` by `starlight-openapi`, grouped by tag.
Configuration schemas, events, metrics, and limits are added as their sources are documented.

### Checks

`task docs:check` fails when the build fails, a page lacks a description or status, a status badge is missing, an
example does not match its schema or command, an internal link or anchor is missing, `csp.json` does not list every
inline script in `docs/dist`, a built page requests a resource from another host, or axe finds an accessibility
violation. The browser checks cover the landing page, an overview, an API page, and a CLI page at 1440 and 360 pixels
wide in both themes, and they fail on horizontal overflow, console errors, failed requests, or a search that cannot find
a page. Links to other sites are not followed during the check.

### Publication

The website repository checks out a commit of Runtime on `main` whose `docs` continuous integration job passed, runs
`pnpm -C docs install --frozen-lockfile` and `pnpm -C docs build`, and places `docs/dist` at `/docs/runtime`. Publication
is owned by the website and needs no credential in this repository. Until the first release the pages describe the
development version, and `docs/src/data/versions.ts` lists the versions that exist; the header switches between them
only when that list has more than one entry.
