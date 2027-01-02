# System Architecture

Vontask Runtime manages the lifecycle of applications on infrastructure that already exists. A central control plane
owns intent and history. A background service called an agent runs beside the applications on each managed machine. It
carries out that intent and reports what it observes.

## Annotated Contents

- [Processes](#processes) - **Mandatory:** What the server, agent, CLI, and dashboard each own.
- [Trust boundaries](#trust-boundaries) - **Mandatory:** Where identity is proved and what each side may see.
- [Package map](#package-map) - **Mandatory:** Domain ownership and import direction in the Go module.
- [Operation coordination](#operation-coordination) - **Mandatory:** The one path that may change an instance.
- [Failure behaviour](#failure-behaviour) - **Mandatory:** What continues when a component is unavailable.
- [Infrastructure boundary](#infrastructure-boundary) - **Mandatory:** What Runtime reports instead of provisioning.

## Processes

| Process | Owns | Never does |
| --- | --- | --- |
| `runtime-server` | Definitions, revisions, releases, permissions, secrets, operations, audit | Opens a connection to an agent |
| `runtime-agent` | Instance filesystems, local release trees, provider calls, observed state | Decides what should be deployed |
| `runtime` (CLI) | Human and machine-readable access to the public API | Reads the database or talks to agents |
| Dashboard | Interactive access to the public API | Uses endpoints missing from the OpenAPI document |

The server is a modular monolith over PostgreSQL. Its background loops may run in several replicas: every loop claims
work through the database and none depends on process memory for correctness.

## Trust boundaries

- **Users.** Sessions and API tokens identify a principal, as `account-access.md` defines. The server authorises every
  request against the workspace, scope, and environment it affects. Hiding a control in the dashboard is only a
  convenience.
- **Extensions.** Installed package files are public and untrusted. A plugin backend runs as WebAssembly in wazero
  without file system, network, environment or process authority beyond approved host calls. A plugin principal is
  intersected with the calling person's permissions, so it never gains authority that either lacks. Dashboard parts
  run in sandboxed frames with an opaque origin and reach Runtime only through one validated message bridge and one
  request endpoint. Package archives live in PostgreSQL, and extensions, themes and safe mode are optional as
  `extensions.md` defines.
- **Workspaces.** Every workspace-owned row carries its workspace ID. A lookup that crosses a workspace returns the
  same `not_found` error as a missing row.
- **Agents.** An agent exchanges a single-use enrolment token for its own credential and belongs to one workspace. It
  can read only content referenced by operations, transfers, and instances assigned to it. Two agents may connect to
  each other only for a transfer that the control plane assigned to both, as `file-transfers.md` defines.
- **Applications.** An application process receives the secrets its configuration references. Anyone who may deploy code
  to that application can therefore obtain them. Runtime does not claim otherwise.
- **Providers.** Provider access stays on the agent. The control plane holds no container engine or panel credentials.

Tokens, credentials, and sessions are stored as SHA-256 digests. Secret values are encrypted with AES-256-GCM
using a per-version data key wrapped by the installation's master key, and the workspace, secret, and version IDs are
authenticated as associated data. The database names the master key in use, and `key-rotation.md` defines how it changes
while servers run.

## Package map

```text
api/                 OpenAPI document, the source of the public contract
cmd/                 runtime, runtime-agent, runtime-server, and runtime-updater entry points
internal/release     manifest format shared by server and agent
internal/protocol    agent wire format, and the channel that carries sessions
internal/ledger      audit chain, signatures, and export format, no I/O beyond streams
internal/asset       storage of large files on a filesystem or in S3-compatible storage
internal/recovery    encrypted backups of the control plane: format, database copy, retention, and destinations
internal/patch       semantic patches, no I/O
internal/resolve     inheritance, provenance, and substitution, no I/O
internal/capture     live changes in terms of their template, without secrets, no I/O
internal/sensitive   recognition of credentials, and templates that hold references instead, no I/O
internal/discovery   rules, limits, and kinds of files that no release owns, no I/O
internal/extension   package manifest, archive, signature, version ranges, dependency resolution, CSS validation, no I/O beyond readers
  host               wazero runtime, ABI and limits, with no PostgreSQL or HTTP handler knowledge
internal/deploy      crash-safe release promotion on a filesystem
internal/update      release manifest, its verification, and the files shared with an updater
internal/updater     journalled replacement of one component, and the drivers for containers and programs
internal/agent       agent process and its providers
  transfer           transfers on an agent, with their journal and the ends that each purpose supplies
internal/telemetry   Prometheus registry and listener shared by server and agent
internal/control     control-plane domains and their PostgreSQL stores. storage alone holds storage credentials
  discovery          files that agents found, and their import into drafts
  loop               live changes from agents, their reconciliation with configuration, and people's decisions
  transfers          transfer records, claims, parts, and the relay
  replica            signed requests from one control-plane server to another
  branding           installation identity store and endpoints
  recoveries         schedule, leases, and records of backups of the control plane, and their restoration
  extensions         package store, installation, themes, activations, approvals, dispatch, events, schedules
internal/client      generated public API client of the CLI and the MCP server
internal/contract    comparison of the API contract with the last published one, no I/O
internal/explorer    search, description, and checked requests for any operation of the embedded contract, no I/O
sdk/                 public Go client with generated types, imports nothing from internal
  plugin             experimental Go SDK for extension backends, importing nothing from internal
  dashboard          experimental TypeScript SDK for dashboard parts, not published
examples/extensions  example theme and plugins built and tested by the repository
web/                 dashboard
  src/features/branding, src/features/extensions  branding and extension screens, theme application, frames
```

`patch`, `resolve`, `release`, `protocol`, `capture`, and `deploy` never import `control` or `agent`. `agent` never
imports `control`. Loop and deployment share `resolve` and `release`, so they cannot disagree about effective
configuration. `internal/extension` performs no I/O beyond readers, `internal/extension/host` knows nothing of
PostgreSQL or HTTP handlers, and both extension SDKs import nothing from `internal`.

## Operation coordination

Deployments, lifecycle commands, scaling, and Loop all change an instance through operations, and an instance has at
most one leased operation at any time. This is the rule that stops independent workflows from interleaving writes to one
filesystem. A person's console command or file change goes through a session instead, as `instance-sessions.md` defines.
A file change holds the same lock on the agent while it is put in place. Long file changes are
[file jobs](instance-sessions.md#file-jobs), which the control plane records and the agent carries out without an
operation, because one would keep the instance from being deployed for as long as the data takes.

`queued` → `leased` → `succeeded`, `failed`, or `cancelled`. An expired lease returns the operation to `queued` with a
higher attempt number until its attempts run out. Every agent write names the attempt it holds. A stale attempt is
rejected, so an agent that lost its lease cannot complete work another attempt now owns. Operations must be safe to
repeat because a lease can expire after the work succeeded and before the result arrived.

A request that creates an operation, release, or deployment accepts an `Idempotency-Key`. Repeating the key returns the
original result.

Creating a revision or a deployment passes the policy gate in `change-governance.md`, whatever its origin.

## Failure behaviour

- **Control plane unavailable.** Applications keep running. The agent finishes work that has begun to
  change an instance, retains the result on disk, and delivers it after reconnecting. It begins no new work. See
  `disconnected-operation.md`.
- **Agent unavailable.** Its instances become `unknown` after the report deadline. They are never assumed stopped, and
  their capacity stays reserved, because the applications may still be running.
- **Agent restarted.** It recovers an interrupted promotion from the journal before claiming work.
- **Incompatible versions.** Agents send an integer protocol version. The server refuses an unsupported version with
  `protocol_unsupported` and leaves its instances running.
- **One failing instance, agent, or workspace** never blocks operations belonging to another.

## Infrastructure boundary

Runtime places instances on enrolled agents. When no eligible agent has room, the instance stays `pending` and
`GET /capacity` reports the unsatisfied demand. An external provisioner reads that report, creates a machine, and enrols
an agent. Runtime never buys or creates machines.

The report states what a machine must offer: the provider and its capabilities, labels, memory, CPU, and fixed host
ports of one instance, with the number of instances and how long the oldest has waited. Its `cause` says whether a
machine would help:

| Cause | Meaning |
| --- | --- |
| `no_agents`, `no_match` | No agent has the provider, capabilities, and labels |
| `no_room` | Suitable agents are full, or a fixed port is taken on them |
| `agents_unavailable` | Suitable agents are cordoned or do not report. Repairing them may be enough |
| `placing` | An agent has room, and the reconciler is about to use it |

Every agent is listed with its health, total, reserved, and available resources, held ports, measured use, and number of
instances. Placement counts reservations, never measured use, because an idle application may need its memory again. A
machine whose agent holds no instances can be removed after it is cordoned.

Within enrolled machines Runtime owns provisioning, placement, execution, and lifecycle. `native-execution.md` describes
how that grows into complete operational management without a second model of applications.
