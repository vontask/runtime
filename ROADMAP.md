# Roadmap

What Vontask Runtime does today, what comes next, and how each milestone is judged complete. Runtime is pre-release
software. This roadmap contains no release dates.

Runtime manages fleets. Every capability is designed for a workspace, a group, and a single instance alike, so
that nobody has to repeat the same action for each of a thousand instances.
[fleet-management.md](+docs/fleet-management.md) defines what this requires.

## Reading the status

| Mark | Status | Meaning |
| --- | --- | --- |
| `[x]` | Verified | Works, and an executed automated test or observed end-to-end run proves it |
| `[ ]` | **Implemented** | Works, but the verification named beside it is still missing |
| `[ ]` | **Partial** | Some behaviour works. The entry says what is missing |
| `[ ]` | *(no label)* | Planned |

Interfaces, scaffolding, placeholder endpoints, and code that only compiles count as planned. A milestone is complete
when every deliverable is verified and every completion criterion holds.

## Maintaining this file

- Update the affected entries in the same change that completes the functionality.
- Name what is missing when marking something partial. Return an entry to partial if a regression removes behaviour.
- The lead of a parallel session reconciles entries against executed tests before handing back.
- Describe capabilities. Commits and routine tasks belong in Git history.
- To choose the next work, take the earliest milestone in [Next workstreams](#next-workstreams) whose dependencies are
  met, read the guides linked from [AGENTS.md](AGENTS.md), and confirm the status here against the code.

## Order and dependencies

Milestones are ordered by what later work relies on. Work may overlap where the dependencies allow it.

| Milestone | Depends on |
| --- | --- |
| 1. [Foundation and tooling](#1-foundation-and-tooling) | None |
| 2. [Permissions and workspace isolation](#2-permissions-and-workspace-isolation) | 1 |
| 3. [Core application management](#3-core-application-management) | 1, 2 |
| 4. [Versioned storage and inheritance](#4-versioned-storage-and-inheritance) | 2, 3 |
| 5. [Patches, variables, and secrets](#5-patches-variables-and-secrets) | 4 |
| 6. [Agents and deployment integrity](#6-agents-and-deployment-integrity) | 3, 4 |
| 7. [Dashboard, CLI, and MCP](#7-dashboard-cli-and-mcp) | 3 to 6 |
| 8. [Change governance and auditing](#8-change-governance-and-auditing) | 2, 4, 6 |
| 9. [Asset management](#9-asset-management) | 4, 6 |
| 10. [Providers and provisioning](#10-providers-and-provisioning) | 6 |
| 11. [Rolling deployments and hooks](#11-rolling-deployments-and-hooks) | 6, 10 |
| 12. [Telemetry and external automation](#12-telemetry-and-external-automation) | 6, 10 |
| 13. [Loop and discovery](#13-loop-and-discovery) | 5, 6, 8, 9 |
| 14. [Oceanias migration and dogfooding](#14-oceanias-migration-and-dogfooding) | 9 to 13 |
| 15. [Release readiness](#15-release-readiness) | Gates listed per stage |
| 16. [Managed cloud readiness](#16-managed-cloud-readiness) | 15 |
| 17. [Native execution and operations](#17-native-execution-and-operations) | Listed per phase |
| 18. [Documentation and developer experience](#18-documentation-and-developer-experience) | Each page follows its capability |
| 19. [Branding, themes, and extensions](#19-branding-themes-and-extensions) | 2, 3, 7, 8 |

## 1. Foundation and tooling

- [x] Architecture guides, domain vocabulary, and decision log
- [x] Regression catalogue drawn from the reference implementation
- [ ] One command starts the complete development environment on Windows, macOS, and Linux. **Implemented:** not yet
  verified on macOS or Linux
- [x] Separate fast, integration, and end-to-end suites with isolated, cleaned-up resources
- [x] Continuous integration for Go, web, generated code, and container builds
- [x] Distinguishable development build versions
- [x] Tag-driven draft pre-releases with checksums, SBOM, and provenance
- [ ] Deterministic simulation of agents, clocks, providers, and injected failures

**Complete when** a new contributor can go from a clean checkout to a deployed test application using only documented
tasks, and CI runs every suite on `main`.

## 2. Permissions and workspace isolation

- [x] First administrator setup, password sign-in, and revocable sessions
- [x] API tokens with scoped grants, shown once and revocable
- [x] Roles granted at any scope, optionally limited to an environment
- [x] Impact-based authorisation for shared configuration
- [x] Workspace isolation enforced by queries and by database constraints
- [x] Custom roles and separate control of mandatory configuration
- [ ] **Partial:** Separate permissions for secret metadata, use, management, disclosure, and declassification.
  Conversion, intake exceptions, and detection rules still need to enforce declassification
- [x] Warnings on roles and grants that can let people run code with application credentials
- [x] Single sign-on through OpenID Connect
- [x] Second factor for password accounts, and recovery of a lost password or factor
- [x] Import of bcrypt password hashes from another system, converted at the first sign-in
- [x] API tokens limited to chosen network addresses
- [x] Rate limits for authentication and expensive requests
- [x] Dashboard screens for identity providers, account resets, group mappings, audit delivery, and master key state
- [x] Grants on single instances, and on what [groups](#groups) include
- [x] An overview of all people, tokens, roles, and grants in a workspace, with effective permissions
- [x] Inspection from both directions, what somebody can reach and who can reach something, with the reasons
- [x] Adding, changing, and removing grants for many people and targets at once, with a preview

**Complete when** tests exercise every public endpoint as another workspace's member, an out-of-scope member, and a
revoked principal, and none of them can read or change protected data.

## 3. Core application management

- [x] Workspaces and user-defined environments with stable identity
- [x] Hierarchical groups and applications that can be renamed and moved safely
- [x] Targets holding replicas, provider, placement, and active release
- [x] Instances with separate desired and observed state
- [x] Archival, restoration, and deletion of applications and groups, with retained history
- [ ] Configurable promotion paths between environments, including branches

**Complete when** a workspace with hundreds of applications can be created, reorganised, and operated without losing
history or changing permissions unexpectedly.

## 4. Versioned storage and inheritance

- [x] Drafts with atomic publication and entry-level conflict detection
- [x] Immutable revisions with history and diffs
- [x] Revert to an earlier revision, or undo one, as a new revision
- [x] Layered resolution across scopes and environments with recorded provenance
- [x] Selectors, exclusions, and mandatory entries
- [x] Impact preview of every affected application before publication
- [x] Reproducible releases with a content digest
- [x] Retention that preserves everything a release or rollback can reach
- [ ] Collection of ordinary file content that no kept release or revision reaches, which needs history that can outlive
  its content
- [x] One-way mirror of published configuration to a private Git repository, with references in place of secrets and
  assets, visible lag, and no forced push
- [x] Recovery of a workspace's configuration from its Git mirror into a draft, with a list of what has to be supplied
- [ ] Optional changes from Git as drafts that cannot bypass validation, permissions, or revisions

**Complete when** any past release can be rebuilt to the same digest and concurrent publishers never lose a change.

## 5. Patches, variables, and secrets

- [x] Semantic patches for YAML, JSON, TOML, and properties
- [x] Comment and order preservation as documented for each format
- [x] Patch derivation from an edited document
- [x] Three-way reconciliation with explicit conflicts
- [x] Layered variables with explicit template files
- [x] Encrypted secrets with immutable versions and audited reveal
- [x] Secret rotation that identifies affected applications and creates their releases
- [x] Master key rotation without downtime
- [ ] **Partial:** Shared detection of credentials, with inherited rules, mappings, and exceptions. The
  control plane applies them to everything people enter, but agents do not use the detector yet
- [x] Credentials caught in files, patches, variables, and imports before they are stored, and in uploads before they
  can be published
- [x] Conversion of variables into secrets and back, one at a time and in bulk
- [ ] External secret stores

**Complete when** property and fuzz tests hold for every format, and a scan of logs, errors, events, audit records, and
API responses from the full test suite finds no secret values.

## 6. Agents and deployment integrity

- [x] Single-use enrolment and outbound-only agent communication
- [x] Durable operations with leases, fencing, bounded attempts, and idempotency
- [x] Verified staging, journalled promotion, and managed-file ownership
- [x] Recovery from a crash at any promotion step
- [x] Rollback to the last known good release after failed readiness
- [x] Applications continue while the control plane is unavailable
- [x] Disconnected agents, stale state, and protocol mismatch reported distinctly
- [x] Events when an agent stops reporting and when it returns, announced once by several servers. **Verified:**
  `internal/control/fleet/presence_test.go`
- [x] A workload without the image that its provider needs is reported in the preview and refused at deployment.
  **Verified:** `internal/control/configuration/complete_test.go`
- [x] A release and its deployment created in one transaction, so that a refusal leaves neither behind. **Verified:**
  `internal/control/fleet/together_test.go`
- [x] Operations authorised for one agent, instance, attempt, and release digest, with replay refused
- [x] Reissued operations proven free of duplicate destructive effects
- [x] Retired instance data and rendered secrets erased on a defined schedule
- [x] Recovery from a damaged operation record without an administrator editing the machine
- [x] Promotion interrupted after the stop resumes without briefly restarting the old release
- [x] Lost evidence counted once when the agent restarts before acknowledgement
- [x] Placement generations that stop an earlier agent from running or writing an instance
- [x] Per-instance values and allocated ports resolved on the agent, outside the release digest
- [x] Filesystem permissions, container identities, and isolation between instances on one machine
- [x] Enrolment that can be repeated safely after a lost response
- [x] Agent credentials protected with each platform's own facilities
- [ ] **Implemented:** Signed agent updates with an independent recovery path, as
  [runtime-updates.md](+docs/runtime-updates.md) defines. Tests with their own signatures replace a real agent in its
  container while an application keeps running, interrupt the updater at every stage, and refuse altered releases. Not
  yet run with a release that GitHub attested, because none has been published

**Complete when** injected failures at every promotion step and control-plane, agent, and network interruptions during
each operation end in a complete release with unmanaged files unchanged.

## 7. Dashboard, CLI, and MCP

- [x] Product design system and application shell for the full information architecture
- [x] Application, environment, instance, and agent management
- [x] Configuration workspace with origin, overrides, drafts, impact, and history
- [x] Deployment and operation progress with live updates
- [x] Members, grants, tokens, and audit activity
- [x] CLI with structured output, stable exit codes, and non-interactive authentication
- [x] CLI parity with every public API operation
- [x] MCP server using the caller's own Runtime permissions
- [x] Any operation of the API found, described, and called through MCP and the CLI, checked against the contract first.
  Secrets, signing in, streams, and files are refused by marks in the contract, and a test fails for a new endpoint
  that seems to return a secret without one. **Verified:** contract, CLI, and MCP session tests cover each refusal,
  escaping, read-only mode, missing permissions, required approval, and shortened results
- [x] Bulk holds, bulk releases, and runs of change hooks through MCP, with a preview that names what a hold would skip.
  **Verified:** an MCP session test holds and releases real instances and reads the result of each
- [ ] Accessibility audit against WCAG 2.2 AA. **Partial:** automated and keyboard checks pass, but no screen reader
  has been run

**Complete when** an operator can perform every implemented workflow in the dashboard and an automation can perform it
with the CLI, without either using an undocumented endpoint.

## 8. Change governance and auditing

- [x] Append-only audit records with outcome, correlation, and honest attribution
- [x] Denied and failed actions recorded, with governed changes refused when auditing is unavailable
- [x] Hash-chained audit sealing, signed checkpoints, and verification
- [x] Filtered audit history, export, and an auditor role
- [x] Configurable audit retention with a verifiable remainder
- [x] A broken audit chain restarted under review, with the break kept visible
- [x] Audit sealing that continues after a database restore or master key change
- [x] Durable agent evidence journal with deduplication, gap detection, and bounded exhaustion
- [x] Signed policy bundles retained by agents, with freshness limits
- [x] Expired leases and withdrawn approvals prevent new work after a disconnection, and work that an agent finished
  meanwhile is shown with its evidence instead of being taken for a success
- [x] Optional escalation, quarantine, or shutdown after prolonged noncompliance. Quarantine needs the Docker provider
- [x] Audit delivery to HTTPS endpoints, and to a file or standard output for log collectors
- [x] Audit delivery to S3-compatible buckets, to Splunk HTTP Event Collectors, and as ECS documents. Verified against an
      S3-compatible test server and a simulated collector, not against Amazon S3 or Splunk
- [x] Inherited, versioned policies with mandatory floors
- [x] Change proposals with diffs, impact, reasons, and ticket references
- [x] Reviewer requirements, separation of duties, and automatic approval invalidation
- [x] Separate deployment approval
- [x] Approval for policy, grant, and audit-setting changes
- [x] Approval for creating, changing, and deleting delegated quotas under administration policies. **Verified:**
  governance and web unit tests, and the proposal and request screens
- [x] Audited emergency override
- [x] External approvals through the API, events, and webhooks
- [x] Policies, proposals, approvals, and audit history in the CLI
- [x] Policies, proposals, approvals, and audit history in the dashboard
- [x] Policies, proposals, approvals, and audit history in the MCP server
- [x] Monitoring overview, instance usage history, and bounded live usage sampling in the MCP server

**Complete when** tests prove that no origin can bypass policy, authors cannot approve their own changes through any
credential, stale approvals never publish, concurrent proposals cannot combine into an unreviewed result, tampering is
detected, an outage never permits a new governed action or loses evidence silently, and a workspace without policies
needs no additional steps.

## 9. Asset management

- [x] Content-addressed assets on the local filesystem
- [x] S3-compatible storage with direct, scoped agent transfers
- [x] Resumable uploads and cleanup of incomplete ones
- [x] Versioned asset references in releases
- [x] Integrity verification and bounded agent caches
- [x] Reachability-based garbage collection with a grace period
- [x] Live files of an instance uploaded as assets at the server's request, resumable and searched for secrets first

**Complete when** a multi-gigabyte release deploys without passing through the control plane, and collection under
concurrent publication never removes a reachable object.

## 10. Providers and provisioning

- [x] Provider contract with declared capabilities
- [x] Docker instances created, replaced, and removed by Runtime
- [x] File-only provider for externally managed applications
- [x] Placement by labels and reserved resources
- [x] Desired replica counts reconciled automatically
- [x] Unsatisfied demand with a reason for each ineligible agent
- [x] Orphan detection and safe adoption
- [x] Private registry authentication with encrypted credentials
- [x] Readiness probes addressed through the provider, including when the agent runs in a container
- [x] Contract support for external panels: a data directory supplied by the provider, waiting for installation, an
  exclusive hold during promotion, and refusal of workload settings the provider cannot apply
- [x] Pterodactyl 2.x
- [ ] Docker Compose
- [ ] Kubernetes through its own controllers
- [x] Pelican 1.x

**Complete when** Pterodactyl and Docker pass the same provider contract suite, repeated provisioning never duplicates
an instance, and unsupported capabilities are refused before work begins.

## 11. Rolling deployments and hooks

- [x] Rollouts limited by a target's maximum unavailable instances
- [x] Readiness gates and a stop on failure
- [x] Rolling restarts
- [x] Lifecycle commands for several instances at once
- [x] Failure thresholds and automatic rollout rollback
- [x] Lifecycle hooks for drain, validation, and traffic restoration
- [x] Agent command, provider console, and HTTP hook adapters
- [x] Hook permissions, timeouts, cancellation, and recorded results

**Complete when** a multi-instance application that supports draining can be updated without refusing work, and a
release that never becomes ready stops within its configured limits.

## 12. Telemetry and external automation

- [x] Documented OpenAPI contract with structured errors and pagination, which every server returns
- [x] Resumable event stream
- [x] Capacity, reservations, pending demand, constraints, and machine health for external provisioners
- [x] Signed webhooks with event identity, retry, delivery history, and secret rotation
- [ ] Email notices for events a person chooses
- [x] Prometheus metrics for the control plane and agents
- [x] CPU, memory, disk, and network use per instance and machine, explicitly unknown where a provider cannot measure it
- [x] Custom application metrics with unit, source, time, and freshness, summarised over applications, groups, and workspaces
- [x] API compatibility policy, and a check that names breaking changes since the last published contract
- [x] Go SDK with structured errors, page iteration, idempotency keys, and repetition of safe requests
- [ ] **Partial:** TypeScript SDK. Types can be generated from the contract of a server, but there is no package
- [ ] Reference external provisioner

**Complete when** the reference provisioner can detect unmet demand, enrol a machine, and see the pending instance
placed using only public interfaces.

## 13. Loop and discovery

- [ ] **Partial:** Direct, proposal, observe, authoritative, and disabled policies with separate drift actions. All of
  them work and can be managed through the API, CLI, and dashboard. Every mode except `disabled`, and every drift action
  except `escalate`, has run with real agents
- [x] Baselines and change detection on the agent, with restoration that backs up the live file first
- [x] Inbound application of published configuration without a restart
- [x] Change hooks that reload parts of a running application when matching files are replaced: skipped, automatic, or
  deferred, run by hand, and shown in the API, CLI, dashboard, and MCP server. **Verified:** with real agents,
  automatic, deferred, and named hooks, the return of the previous files after a failed hook, and one change, bulk run,
  and repetition over instances on two agents, with one held and one failing; the dashboard against a real server
  (`test/e2e/change_test.go`, `test/e2e/change_fleet_test.go`, `test/e2e/change_dashboard_test.go`,
  `internal/control/server/bulk_hooks_test.go`). The MCP server was tested against a simulated agent
- [x] Live edits returned as scoped patches with provenance
- [ ] **Partial:** Protected substitutions restored before publication. References are restored from recorded positions,
  and secrets are withheld. The control plane examines what it receives once more. No test of both covers every format
- [x] Ownership when several instances edit one resource. Equal edits count once, and different ones are a conflict until
  a person chooses
- [ ] **Partial:** Conflict, churn, oscillation, and destructive-change protection. All of it works in the control plane
  and suspends live application as well. Conflicts and large losses are tested with running agents, and the others are not
- [ ] **Partial:** Observable decisions and deferred changes. The API, CLI, MCP server, events, and metrics show them and
  people can decide. The dashboard lists changes, explains them by key, takes decisions for one or many, and ends
  suspensions
- [x] Discovery of unmanaged files with metadata, limits, and sensitive-file detection
- [x] Reviewed adoption of discovered files, from the search of an agent to a release that owns them. A binary is requested
  for asset storage first, and files with credentials are refused
- [x] Automatic adoption of new files where policy asks for it, from a running agent to a deployment. New files with
  credentials always wait for a person
- [x] Changed and discovered binaries in asset storage. Agents upload the files that their policy bundle asks for, for a
  changed binary as well as for the import or adoption of a discovered one. A version under a new file name is proposed
  as one replacement. An end-to-end test covers a changed binary, and integration tests cover the other cases
- [ ] **Partial:** Adoption of detected credentials as secrets, with references left in the configuration. Policies with
  `credentials: adopt` do it for structured and dedicated files, from a running agent to the published revision.
  Discovered files with credentials cannot be adopted yet
- [x] Decisions about a single withheld credential in the API, CLI, and dashboard: store it as a secret, refer to an
  existing secret, rotate the secret in use, or declare that it is no credential. MCP offers the first two. Run with a
  real agent

**Complete when** every Loop and discovery entry in the regression catalogue is covered by a deterministic test or
recorded as intentionally different, and simulated concurrent edits converge without publishing a secret.

## 14. Oceanias migration and dogfooding

- [ ] Import of shared scopes, selectors, environment variants, and variables
- [ ] **Partial:** Import of DVC pointers and their content from the repository and its storage, verified against the old
  digest and stored under SHA-256. The content is imported through the API and CLI, including files that DVC 2 and
  DVC 3 wrote. No `asset` entries are drafted at the destinations of the pointers yet
- [ ] Assets in Cloudflare R2 and backups in Amazon S3, as separate storage profiles
- [ ] Comparison of imported releases with the reference deployment
- [ ] Incremental operation beside the reference implementation
- [ ] Runtime deploys Vontask services and Oceanias Discord bots
- [ ] Runtime deploys Oceanias game servers through Pterodactyl
- [ ] **Partial:** Runtime updates its own components with an independent recovery path. The server and agents are
  updated by channel, pin, policy, and maintenance window, from the dashboard, API, and CLI. The real server was replaced
  on PostgreSQL, as a program and through its updater in `deploy/compose.yaml`. Its version and database returned after
  a failed migration and after a version that never became healthy. Missing are a run with a published release, and
  updates of the updater and CLI themselves, which are done by hand

**Complete when** the selected production workloads have run on Runtime through deployment, rollback, machine failure,
and Loop use, and the reference implementation is no longer needed for them.

## 15. Release readiness

**Alpha**

- [ ] Milestones 2 to 8 complete for the Docker and file providers
- [x] Encrypted backups of the control plane to a directory and an S3-compatible bucket, on a schedule or by hand, with
  incremental assets, verification, retention, warnings, and reports of other tools, as
  [control-recovery.md](+docs/control-recovery.md) defines. **Verified:** executed tests with PostgreSQL and the
  S3-compatible fake back up twice, destroy the original, and restore it through `runtime-server recovery` alone, after
  which a secret decrypts, a plugin backend runs, and the assets match. They also cover damaged and missing objects, a
  wrong key, interruption, failures beside retention, and overdue warnings
  (`internal/control/server/recovery_test.go`, `internal/recovery/recovery_test.go`)
- [ ] Control-plane backups tested against Amazon S3 and Cloudflare R2, and with a database of several gigabytes
- [ ] **Implemented:** [Self-hosted installation, backup, and recovery](+docs/installation.md) documents Compose
  installation, agent enrolment, control-plane and instance backups, restore order, and upgrade limits. Not yet
  exercised end to end on a clean host
- [ ] Migration tested from every published pre-release

**Beta**

- [ ] Milestones 9 to 13 complete
- [ ] **Partial:** Compatibility range between servers and agents enforced and tested. The range is enforced, and an
  agent outside of it can still be updated. It contains one protocol so far, so no two different ones have been tested
- [ ] Security review with consequential findings resolved
- [ ] Signed Windows binaries, checked against Microsoft Defender before publication
- [ ] Load and soak results published with their workload

**Stable**

- [ ] Milestone 14 complete
- [ ] API and persisted-state compatibility commitments
- [ ] Recovery from control-plane loss rehearsed from documentation

**Complete when** each stage's list is verified for the exact build being published.

## 16. Managed cloud readiness

- [ ] Several control-plane replicas with safe rolling upgrades
- [ ] Per-workspace limits, fairness, and usage records
- [ ] Workspace export, import, and permanent deletion
- [ ] Managed key storage and workspace key separation
- [ ] Customer-provided asset storage
- [ ] Tenant-aware operations, support access, and audit

**Complete when** a workspace can move between self-hosted and managed installations of the same version without losing
history, and one workspace's load cannot stop another's operations.

## 17. Native execution and operations

Runtime becomes able to replace Pterodactyl v2 and Pelican completely, for any kind of application and without a
separate game server subsystem. [Native Execution](+docs/native-execution.md) holds the rules and the contracts that
must change first. Work starts once the panel providers and lifecycle hooks are complete. The phases are ordered, except
that the live console, file management, and the core of large-file transfers are built alongside phase B. This milestone
belongs to no release stage yet.

### Phase A: Comparative audit and contracts

Depends on milestones 6 and 10. Finish it before designing the later phases.

- [x] Audit of current source and documentation for Pterodactyl v2 Panel and Wings, and Pelican Panel and Wings
- [x] Capability matrix: implemented, partial, planned, required, or excluded with a reason, and linked to this roadmap
- [x] Review of reusable MIT-licensed code, particularly Wings, with licence notices and a decision for each part
- [ ] Every constraint in the native execution guide settled in the guide that owns it
- [ ] A choice for each capability on which the two panels differ, taking the stronger design or combining both, with
  the reason recorded in the capability matrix

**Complete when** every capability of the four codebases, at recorded commits, has a classification and evidence, and
each one marked required has an entry below.

### Phase B: Native execution parity

Depends on phase A and milestones 5, 9, 10, and 11.

- [x] Instances provisioned, inspected, and removed with images, private registries, and image cleanup
- [x] Enforced CPU, memory, disk, and process limits, separate from placement reservations
- [ ] Input and output weight verified on a kernel that applies it. Other kernels refuse it already
- [ ] Disk limits enforced exactly by filesystem quotas, where a machine has them. Today they are counted
- [x] Automatic port allocation, with allocated values available to the application
- [ ] Private networks and address configuration
- [x] Persistent volumes with size limits, retention, and cleanup on request
- [x] File access to volumes through sessions, and volumes that a replacement instance can take over
- [ ] Directories a machine's administrator shares with chosen instances
- [x] Crash policy with a restart limit, and a record of each crash with recent output
- [x] Dashboard screens for limits, volumes, crash policies and history, image registries, and data kept after removal
- [x] Installation and upgrade procedures in their own container, safe to repeat
- [ ] Isolation suited to tenants who do not trust each other
- [x] Versioned templates for images, startup, typed variables, resources, ports, storage, health, and hooks
- [ ] Private networks in templates
- [x] Template operating behaviour: stop commands, readiness signals, and data paths
- [ ] Steps in a template that save data before a backup
- [x] Pterodactyl and Pelican Egg import, with a report of what could not be converted
- [x] Templates for a Minecraft Paper server and a Discord bot, verified with stand-ins for their downloads
- [x] Dashboard screens for templates, Egg import, procedures, and taking over a volume
- [x] Restoring an archived template, and a description and note when an Egg is imported. **Verified:** the template
  test archives and restores a template, checks its versions remain, and imports Eggs with description and note
  overrides
- [x] Pinning an existing application to a template in the dashboard, changing its version, removing the pin, and
  previewing the effect in a draft. **Verified:** `web/tests/visual/screens.spec.ts` covers the pin dialog and removal
  action, `web/tests/unit/template.test.ts` covers unpinning without dropping the layer, and
  `internal/control/templates/templates_test.go::TestApplicationsPinTemplateVersions` covers the draft changes and
  resolution
- [x] A procedure's command, user, and CPU limit in template definitions, release manifests, the dashboard, and its
  own container. **Verified:** `internal/resolve/procedure_test.go::TestProcedureFieldsReachTheManifest`,
  `internal/release/procedure_test.go`, `internal/control/templates/templates_test.go::TestTemplateProceduresKeepCommandUserAndCPU`,
  `internal/agent/docker_procedures_test.go::TestDockerProcedureHonoursCommandUserAndCPU`,
  `internal/egg/egg_test.go::TestInstallationSettingsAreMappedOrReported`, and `web/tests/unit/procedure.test.ts`
- [x] Operations that name the source of a taken-over volume, and mark which of their output comes from a procedure
- [ ] **Partial:** Egg configuration changes in formats with semantic patches convert to settings, including TOML and
  bounded wildcard file paths such as `*.yml` and `config/*.properties`. Verified by
  `internal/egg/egg_test.go::TestSemanticFormatsWildcardTargetsAndUnsupportedFiles`,
  `internal/release/glob_test.go`, `internal/resolve/setting_test.go::TestSettingsAcceptBoundedWildcards` and
  `::TestWildcardSettingsDoNotTouchManagedFilesOrVolumes`,
  `internal/deploy/pattern_test.go::TestAdjustAppliesWildcardSettingsDeterministically` and
  `::TestAdjustRefusesTraversalAndSymlinkedDirectories`, and
  `internal/control/templates/templates_test.go::TestImportReportsWildcardTargetsAndUnsupportedFormats`. Changes in
  formats without semantic patches, including the `file` parser, plain text, scripts, and files with unknown or
  missing parsers, remain unsupported and are reported with the reason; wildcard mapping keys and list positions
  remain unsupported too
- [ ] Placement constraints, affinity, and dynamic scaling
- [x] Instance cloning, and migration between machines with one writer at all times, using the
  [transfer core](#large-file-transfers). Real two-agent integration tests run the control plane, agent operation
  executor, tree transfer, and HTTP relay: a relocation copies while the source runs, confirms a quiescing stop,
  carries files changed, added, and removed after the initial pass in an incremental final pass without resending
  unchanged content, switches once, starts the destination, never starts the source again, and restores the source
  after a failed stop, cancellation during settling, or a final-pass timeout; a clone copies without stopping the
  source. Tree transfers use the relay rather than storage or direct routes.
- [x] Import of a directory that already lies on an instance's machine, such as another panel's server directory, into its
  files or a volume. The machine's administrator lists the permitted roots. Copy passes run while the source is in use,
  and a confirmed final pass carries changes and deletions, verifies the whole tree, and only then unblocks the
  instance. **Verified:** `internal/agent/importing_test.go` with a real Docker container, injected interruptions, and,
  on Linux as root, the mapping of owners; `internal/tree/mirror_test.go` and `mirror_linux_test.go` for links, special
  files, and a source that changes; `internal/control/fleet/intake_test.go`; and
  `internal/control/relocation/import_test.go` through the control plane and a real agent. Dashboard screens and imports
  of many instances in one action remain open.
- [x] Replacement of a panel's server on the same machine while it still runs: ports published on one address, name
  servers chosen for the agent's containers, an entry for a numeric user that the image does not know, and a release
  deployed to a stopped instance whose ports are still in use. **Verified:** `internal/agent/docker_native_test.go` with
  real Docker containers, `internal/agent/supply_test.go`, `internal/resolve/resolve_test.go`, and
  `cmd/runtime-agent/provider_test.go`.
- [x] Data at the source of a move kept by default, listed with its size, machine, and instance, and deleted on
  request. Real two-agent tests exercise fence retention, measurement, reporting, listing, and detached erasure,
  including an erasure queued while the former agent is stopped and completed after its restart.
- [x] Optional retention rule for that data, with a preview and counted from the acceptance of the move. Tests prove
  the preview, permission, rule persistence, acceptance boundary, queued deletion, and deletion of the moved data
  through the real former agent once the period has passed.
- [ ] Machine maintenance, draining, and evacuation

**Complete when** templates for a Minecraft server, a Discord bot, a database, a website, and a background worker
install and run without a panel, isolation tests find no access between instances, and an instance moved between
machines under injected failures never runs twice or loses data.

### Phase C: Operational management

Depends on phase B and milestones 7, 8, 12, and 13. The live console and file management need only the agent session
channel and milestones 7 and 8. The transfer core needs only milestones 6 and 9.

#### Large-file transfers

One subsystem moves every large file: assets, file manager transfers, backups, data of relocated instances, and data
from a panel. It extends the asset transfers of milestone 9 and works over HTTPS with the agents' existing connections
and credentials. No feature that uses it may need object storage, which only takes load off the control plane.
[File Transfers](+docs/file-transfers.md) defines the contract.

**Transfer core.** Built before instances move between machines in phase B:

- [x] Throughput that round-trip time does not limit, with memory bounds, measured at realistic latencies. **Measured:**
  130 MB/s up and 146 MB/s down for 2.5 GiB through two servers at a simulated 50 ms, with 55 MiB more memory. Not yet
  over a real long-distance network with packet loss
- [x] Transfers in verified parts that resume after a client, server, or agent restarts, with or without object storage
- [ ] **Partial:** SHA-256 verification from end to end for every transfer, whatever its size and route. Works on the
  relay and for uploads, including those straight to storage. The storage route between agents and the direct route do
  not exist yet
- [ ] **Implemented:** Bounded concurrency and backpressure, so that transfers do not delay deployments, consoles, or
  each other. Slots, turns, and memory are tested, deployments and consoles beside a saturated server are not
- [x] A relay between agents through the control plane, for which no agent has to accept connections
- [x] Transfers of whole directory trees, and of only what changed since an earlier copy. **Verified:** an
  incremental final pass lists the full manifest, reuses unchanged file content verified by the destination, carries
  changed, new, and removed entries, verifies the complete tree, and is exercised by tree, agent, and two-agent
  integration tests. The final pass still hashes the whole source tree rather than using a cheaper filesystem
  identity or time check
- [x] One record for each transfer, with progress, cancellation, and recovery, the same in the API, CLI, and dashboard
- [x] Cleanup of abandoned transfers, unfinished multipart uploads, and temporary objects
- [x] Limits for transfers and archives set by the operator, instead of fixed ceilings
- [ ] **Partial:** Operation behind a proxy that limits requests. Parts fit a configured size, uploads resume through
  gateway failures and lost completions, and agents can be given another address. Verified with a test proxy and the CLI.
  Long file changes are background jobs. Storage acceptance still needs a connection without the proxy

**Faster routes.** Not needed before instances move:

- [ ] Direct transfers between agents where one can reach the other, with the relay as the fallback

**Storage profiles:**

- [x] Named storage profiles, on a local filesystem or any S3-compatible service, with their own endpoint, region,
  bucket, prefix, addressing style, and credentials
- [x] Separate choices of profile for assets, temporary transfers, and backups. They may share one, and never have to
- [ ] Credentials, permissions, retention, and cleanup kept apart for each purpose, even within a shared profile
- [ ] **Partial:** Multipart transfers directly between agents or browsers and S3-compatible storage. The CLI and the
  dashboard send assets straight to storage, with the server as the fallback. The requests were tested against Versity
  Gateway and Garage, but not yet from a browser that applies a CORS rule. Agents do not use the route yet
- [x] Drafts that can refer to an asset still being verified, and publication refused until the server has confirmed it
- [x] Tests against at least two self-hosted S3-compatible services, with a documented list of compatibility limits
- [x] Tests against Cloudflare R2 below a prefix of their own, also with a read-only key as imported backups use it
- [x] The same tests against Amazon S3

**Users of the subsystem:**

- [ ] **Partial:** Assets moved onto the shared core, with local storage and agent caches verified across several
  machines. Uploads use the core. The caches have not been verified across machines
- [ ] **Partial:** File manager uploads and downloads that resume, are always verified, and use object storage where it
  exists. They resume and are verified over the relay, also a file of 17 GiB, and folders as archives. Object storage is
  not used yet, and a browser cannot verify what it saves
- [ ] Transfers of files between instances

**Order of the work.** Each workstream owns its migration, so those listed as parallel can be built at the same time.
The API document and the ledger of audit actions are shared. The first workstream adds the common parts of both.

| Workstream | Migration | Needs | Parallel with |
| --- | --- | --- | --- |
| 1. Record, claims, parts, resumable digests, relay, limits, and cleanup. Assets move onto them | `00141` | - | 2 |
| 2. Storage profiles, purposes, self-test, existing settings, and tests with Garage | `00140` | - | 1 |
| 3. File manager: resumable uploads and downloads, copies between instances, CLI, and dashboard | `00142` | 1 | 4, 5 |
| 4. Directory trees, moves between machines, and the data they leave behind | `00143` | 1 | 3, 5 |
| 5. Direct uploads, their verification before publication, and storage as a route. | `00144` | 1, 2 | 3, 4 |
| 6. Direct connections between agents | `00145` | 4 | 7, 8 |
| 7. Backups, retention, and restoration, then import of panel backups | `00146` | 2, 4 | 6, 8 |
| 8. DVC import | `00147` | 1, 2 | 6, 7 |

#### Console, files, and automation

- [x] Live console, commands, and searchable history with retention
- [ ] **Partial:** Filtering of known values before console recording. Verify provider reconnections, rotation during
  deployment, and sustained output with many secrets
- [x] Masked file previews and checks at the source of inherited secrets in observed and desired releases
- [x] Live and historical resource use for each instance, with explicit range and aggregation, freshness and unknown
  rules, and a resumable live stream. **Verified:** history range, aggregation and retention, stale and unknown values,
  live stream resume, freshness flips and permission loss, and the CLI and dashboard views are tested
- [x] File browsing and editing that shows which paths Runtime manages
- [x] Uploads, downloads, compression, and extraction
- [x] Copying files, changing their mode, and searching for them. **Verified:** staged copies of files and folders with collision, link, secret, managed, size, entry, cancellation, and cleanup checks; safe mode changes; bounded name, content, and metadata search that hides rendered content without `secret.reveal`; all three on live directories and volumes through the API, CLI, and dashboard, including cross-server forwarding and permission withdrawal (`internal/agent/files/operations_test.go`, `internal/agent/operations_test.go`, `internal/control/sessions/sessions_test.go::TestFileOperationsAcrossServers`, `web/tests/unit/files.test.ts`, `web/tests/visual/screens.spec.ts`)
- [x] Regular expressions and adjustable limits for file searches, with a default and a maximum for each limit set by the
  operator, defaults that people save for themselves, and results that name each limit reached and count what was skipped
  (`internal/filesearch/pattern_test.go`, `internal/agent/files/search_limits_test.go`,
  `internal/control/sessions/search_test.go`, `web/tests/unit/file-search.test.ts`)
- [x] SFTP for conventional clients and scripts, with Runtime identities, instance permissions, and auditing. Runtime
  itself never depends on it
- [x] Deleting, copying, compressing, extracting, and fetching as background jobs with progress, cancellation, and
  history. **Verified:** jobs that outlive their author's sign-in, a restart of every server, a restart of the agent, and
  a cancellation while the agent is away; what remains after cancelling each kind; recovery from each recorded step;
  permissions, isolation, idempotency, protected paths, and withdrawn access; and the CLI and dashboard
  (`internal/control/sessions/jobs_test.go`, `internal/agent/jobs_test.go`, `internal/agent/files/withdraw_test.go`,
  `internal/command/command_test.go`, `web/tests/unit/jobs.test.ts`, `web/tests/live/sessions.spec.ts`)
- [x] Personal SSH keys for file access
- [x] Fetching a remote file into an instance, with internal addresses refused. **Verified:** an agent-side guarded
  client accepts only HTTP and HTTPS, refuses credentials in the address, proxies, private, loopback, link-local,
  carrier-grade NAT, multicast, unspecified, reserved, IPv4-mapped, zoned, and post-resolution addresses on every
  redirect, stages content atomically with size, digest, cancellation, cleanup, managed, held, and moving rules, and
  serves the API, CLI, and dashboard (`internal/outbound/fetch_test.go`,
  `internal/agent/files/fetch_test.go`, `internal/agent/operations_test.go::TestSessionFetchesRemoteFiles`,
  `internal/agent/operations_test.go::TestSessionFetchRefusesInternalAddresses`,
  `internal/control/sessions/sessions_test.go::TestFileOperationsAcrossServers`,
  `internal/control/fleet/migrations_test.go::TestRelocationMovesOneWriterAndKeepsSourceData`,
  `internal/command/session_test.go::TestFileFetchSendsTheAddressAndDestination`,
  `web/tests/unit/files.test.ts`, `web/tests/visual/screens.spec.ts`)
- [x] Paths that a template or a policy protects. **Verified:** template settings paths, declared volumes, and explicit
  patterns; protected policies at workspace, group, application, and instance level, limited to a volume or not;
  inclusion by a group; exemption by `secret.reveal` where a rule is defined; every file operation, transfers, SFTP,
  Loop, discovery, and live uploads; case, Unicode, link, and traversal checks; approval, audit, and removal; and
  non-interference of backups (`internal/protection/protection_test.go`, `internal/agent/files/protection_test.go`,
  `internal/control/protections/protections_test.go`, `internal/control/sessions/protected_test.go`,
  `internal/control/transfers/protection_test.go`, `internal/control/sftp/protection_test.go`,
  `internal/control/discovery/discovery_test.go`, `internal/control/loop/access_test.go`)
- [x] Live file changes subject to ownership, permissions, and governance
- [ ] **Partial:** Live file changes subject to Loop. The control plane handles them, but agents do not report them yet
- [x] Console and file screens in the dashboard, with live files and configuration in one place, as a tree or an explorer
- [x] Manual and batch backups, verification, retention, restoration and acceptance, moved by the transfer subsystem
  and covered by executed tests. Backups include every persistent volume alongside live files, may select volumes, and
  restore live-only backups without touching volumes; the manifest carries volume identities and volume declaration
  entries, exclusions support `volume:<name>/` patterns, and restore journals swaps and preserves replaced volumes
- [x] Restores check the author's rights again immediately before they replace data, and can be undone before acceptance
  and for 7 days afterwards
  **Verified:** withdrawn rights before and during the swap, undo and its interruption at every step, expiry, early
  deletion, refusals, and two competing servers are tested with the real backup handler and agent
- [x] Scheduled backup policies with five-field cron expressions, IANA time zones, missed-run and overlap rules,
  next-run previews, and a durable scheduler loop that deduplicates each policy occurrence across servers
  **Verified:** schedule contract and preview, automatic policy backups, missed-run skip and catch-up, exemptions and
  disabled policies, overlap skip and cancel, interrupted occurrence recovery, and two servers without duplicates are
  tested with the real backup handler and agent
- [x] Backups protected from retention and removal
- [x] Backups use a storage profile of their own, tested with the local store and with an S3-compatible fake for
  creation, verification, restoration, and deletion
- [ ] Settings for one instance, and delegated access to console, files, backups, or schedules alone
- [x] Quotas on what a delegated user can create, covering instances, backups and backup storage, applications,
  environments, groups, templates, assets and asset storage, datastores, and workflows, at workspace, group, and
  application scopes and optionally for one user or token, with inheritance, tightest-room combination, concurrent
  reservations, previews with sources, audited management, CLI, dashboard, and MCP. **Verified:** package, server,
  backup-completion, CLI contract, MCP session, and dashboard tests cover inheritance and principal kinds, concurrent
  last slots, asset and backup byte reservations and release, refusals and audit, permissions and workspace isolation,
  system exemption, hidden-scope preview omission with continued enforcement, and scaling reconciliation
- [x] Administrative hold that keeps an instance stopped until it is released, at workspace, group, application, and
  instance levels with optional expiry, bulk hold and release, and enforcement on starts, restarts, deployments,
  sessions, backups, schedules, and workflows. **Verified:** fleet, server, backup, CLI contract, and web unit tests
  cover stopping, refusal at each boundary, release, expiry, strictest combination, concurrent start and hold,
  recovery, permissions, auditing, and events
- [ ] Every operation available through the dashboard, API, and CLI, and through MCP where it is suitable

#### Fleet management

[fleet-management.md](+docs/fleet-management.md) defines the levels, shared policies, bulk operations, and interface.

- [ ] A workspace overview that begins with what needs attention, and counts unknown instances separately
- [ ] Filtering, searching, and sorting of instances on the server, with filters that can be shared and saved
- [ ] Selection of every match, not only of those on a page, which can be turned into a group
- [x] One bulk operation with a fixed list of targets, batches, a failure limit, a result for each instance, and a retry
  of those that failed
- [ ] **Partial:** Backup policies can be shared by workspace, group, application, or instance targets, with coverage
  previews and recorded exemptions. The other policy families still use the earlier governance shape
- [ ] **Partial:** Backup policies with optional schedules, coverage, storage used, and bulk backup and restore batches
  work at workspace, group, application, and instance level, with per-target results and retries. Group resolution
  includes home, included, and rule-matched members
- [ ] **Partial:** Monitoring for a workspace or group: combined health and use, comparison of members, and published
  attention rules work through the overview API, CLI, dashboard, and MCP, with hidden members counted as incomplete and
  bounded queries tested at 300 instances. MCP samples live usage for a bounded wait because its transport does not
  push stream events. Configurable alert policies and notifications are still planned
- [ ] Transfers for a workspace or group, and one file sent to many instances
- [ ] Commands sent to many instances, with the answer of each
- [ ] Lists and overviews tested with 5,000 instances, 500 groups, and 1,000 people

#### Groups

[groups.md](+docs/groups.md) defines homes, included members, access, and how both are shown.

- [x] Groups that include other groups, applications, and instances, by reference and by rules, besides what lives there
- [x] Nesting to any depth with several parents, and circles refused even when changes happen at the same time
- [x] Each instance resolved once, with every reason for its membership
- [x] A preview of what a change adds or removes in a group and those above it
- [x] Grants whose effect on included members is automatic, needs approval, or is absent
- [x] Changes that would widen somebody's access refused, or held for approval, unless their author may grant it
- [x] Moves that publish a revision, with a preview of changed settings, so that old revisions stay reproducible
- [x] A permission to organise groups without changing configuration
- [x] Activity of a group or an instance from the audit log, within what the reader may see, in the dashboard, CLI, API,
  and MCP
- [x] MCP tools that inspect a group, preview a change to its members, and apply it at the previewed version
- [ ] A page for each group with its state, members, access, and activity, and with every capability as it arrives
- [x] Bulk operations that cover everything in a group and act on each instance once
- [ ] Workflows that cover everything in a group and act on each instance once
- [ ] Workflows that cover a new member at once, unless their author requires approval
- [ ] A dashboard that always tells what lives in a group from what is also in it, checked with people who have not read
  the documentation

#### Workflows

These build on [groups](#groups).

- [x] Workflows defined once for an instance, a group, or a workspace, instead of a schedule for every server.
  **Verified:** definitions at workspace, group, and application scopes target scopes and instances, with overlapping
  targets deduplicated and provenance recorded. Included-group membership waits for its resolver.
- [ ] **Partial:** Steps for power, commands, backups, deployments, and waiting, which end only when the work itself
  has ended. **Implemented and verified:** all five step kinds run in order and wait for their work with fake actions;
  the server adapter routes power and deployment steps through ordinary operations and deploy releases, commands
  through the console path, and backup steps through `workflows.BackupAction`, which the backups domain now implements.
  A real workflow backup step runs through the real backup handler and agent, records its backup ID, and adopts the
  existing backup when a run resumes with the same key. Power, command, and deployment steps are not yet exercised by a
  full agent round trip in the tests
- [x] Schedules with time zones, rules for missed and overlapping runs, and a preview of the next runs.
  **Verified:** next-run calculations across time zones and daylight saving, missed-run skip and catch-up, overlap
  skip and preview lists are tested.
- [x] A recorded result for every run, step, and instance, with retries, time limits, and cancellation.
  **Verified:** restart recovery, two servers without duplicates, retries, timeouts, cancellation, and per-instance
  results are tested.
- [x] Batches and a failure limit, so that one workflow does not stop every instance at once.
  **Verified:** batch order, failure limit, skipped remainder, partial failure, and retry of failed instances are
  tested.

#### Datastores

A datastore is any service that keeps data for applications. Runtime can record and bind one of any kind. Creating
databases and accounts is an optional ability of a driver.

- [x] A registry of datastores of any engine, each with an endpoint, named outputs, an owner, and the scopes that can
  use it
- [x] Bindings that give an application a datastore's outputs as variables or files, with credentials held as secrets
- [ ] A list of everything that uses a datastore, checked before its removal or rotation. **Partial:** the usage list,
  refusal to remove a bound datastore, pinned versions across rotation, and explicit `rotate_credential` and
  `retire_credential` driver operations work; real engine drivers still have to perform actual account changes.
- [ ] Drivers for PostgreSQL, MariaDB and MySQL, MongoDB, and Redis and Valkey, which create, adopt, archive, and remove
  databases and accounts. **Partial:** the driver contract and a deterministic fake driver cover create, adopt,
  archive, remove, and credential state; no real engine driver is implemented.
- [ ] Drivers that run on an agent near the datastore, so that neither its port nor its administrator password leaves
  that network
- [x] A documented protocol for external drivers, for other engines, hosted services, and existing tools.
  **Verified:** external HTTP drivers are configured from installation settings, dispatched with signed requests,
  safe-address checks, timeouts, retries, idempotent request IDs, strict response validation, and credential rotation
  and retirement operations, exercised against an `httptest` service.
- [ ] Credential rotation that keeps the old password valid until every application uses the new one. **Partial:**
  immutable secret versions, pinned bindings, and explicit retirement operations keep the previous value usable until
  a binding is updated or an operator retires the old credential; real database engines still await real drivers.
- [x] Separate permissions to use, reveal, create, and destroy, with fresh authentication for the last three

**Complete when** someone with delegated access can run an application day to day without a panel or machine login,
tests prove that no console, file, transfer, or schedule route bypasses permissions, policies, or auditing, a
multi-gigabyte transfer survives a restart of each participant, and a backup restored on another machine passes
verification. All of this holds on several machines with local storage only.

### Phase D: Migration compatibility

Depends on phases B and C and on the Pterodactyl and Pelican providers in milestone 10, which stay supported.

- [ ] Change of an application's provider from Pterodactyl or Pelican to native execution, keeping its configuration,
  releases, history, and permissions, and moving its data with one writer at all times
- [ ] **Partial:** Import of nodes, instances, templates, startup settings, limits, and port allocations. Definition
  import turns Eggs into template versions, servers into applications, targets, instances, and releases, and nodes and
  allocations into target labels and fixed workload ports. Memory, swap, disk, and CPU limits, additional allocations,
  and a server's own startup command are converted. Nodes do not become enrolled agents, and a server's stop behaviour
  comes from its Egg. **Verified:** the panel import tests cover Pterodactyl 2.x, Pterodactyl 1.x nests, Pelican,
  pagination, rate limits, idempotent re-import, and `internal/control/panelimports/compatibility_test.go`
- [ ] **Partial:** The environment of both panels for imported Eggs, and by choice for any workload, with the server UUID
  kept through import and relocation. **Verified:** `internal/resolve/panel_test.go`, `internal/egg/panel_test.go`,
  `internal/agent/panel_values_test.go`, and `internal/control/fleet/identity_test.go`. Not yet compared with a real
  server of either panel
- [ ] **Partial:** Import of variables and secrets without exposing their values. Secret-named Egg variables are stored
  as encrypted secrets and literal variables as configuration entries; reports, responses, logs, and the scanned tables
  contain no values. Secret classification is by Egg name convention, and there is no review UI for changing a class
- [ ] Transfer of files and volumes through the transfer subsystem, with integrity checks and a short final stop
- [ ] **Partial:** Import of the panel's backups and their metadata by reference from an S3-compatible `imports`
  profile, with checksum and size verification and a derived Runtime file list. Listing backups through the panel API
  and reading archives from a Wings machine's local backup directory are not implemented yet
- [x] Import profiles that belong to a workspace, for panel backups and DVC, with encrypted credentials, refused private
  addresses, and an optional list of workspaces for each profile of the operator. **Verified:** tests cover isolation,
  the list, address checks at connection time, secrecy, key rotation, and deletion while in use, and import a DVC
  repository and a panel backup from an S3-compatible server through a workspace's profile
- [x] Restoration of imported backups from the storage that already holds them, without copying them first
- [x] Imported backups never deleted by Runtime's retention, and verified handover into a `backups` profile that leaves
  the panel's original archive untouched
- [ ] **Partial:** Import of permissions, schedules, and databases. Panel owners and subusers whose email matches a
  workspace member receive operator or viewer grants at the new application; unmatched emails, schedules, and databases
  are listed as unsupported items. Schedule conversion to workflows and database records remain unimplemented
- [ ] **Partial:** Dry run that lists differences and everything with no equivalent. A dry-run plan reports every
  planned scope, template, target, instance, release, variable, secret, grant, and unsupported item before execution,
  and a second import of unchanged definitions publishes nothing. Live file, volume, backup, and data differences are
  not compared yet
- [ ] Controlled cutover for one instance at a time, and a tested return to the panel

**Complete when** test installations of Pterodactyl v2 and Pelican migrate with verified data, whether or not Runtime
already managed their servers through a provider, and a migration interrupted at any step can be resumed or returned to
the source without data loss.

### Phase E: Production verification

Depends on phase D and milestone 14.

- [ ] Oceanias workloads moved from Pterodactyl to native execution as the reference migration
- [ ] Machine failure, evacuation, restoration, and agent upgrades rehearsed on production-like load
- [ ] Load results for consoles, transfers, metrics, and instance density published with their workload
- [ ] Independent security review of isolation, sessions, and file access
- [ ] Capability matrix repeated against the current panel releases

**Complete when** the reference workloads have run natively through deployment, restoration, machine maintenance, and
machine failure without the panel, and no capability in the matrix is unresolved.

## 18. Documentation and developer experience

People can install, understand, operate, and extend Runtime from its public documentation, without reading the source or
the contributor guides. [Public Documentation](+docs/public-documentation.md) holds the rules. Pages follow the
capabilities they describe, so this milestone advances with every other one.

**Infrastructure**

- [x] A documentation site built from `docs/` with search, navigation, both themes, and the Vontask design
- [ ] Publication at `vontask.com/docs/runtime` from a checked commit on `main`
- [ ] Documentation of each release beside that of the development version
- [x] Visible status for available, experimental, and planned capabilities

**Reference and checks**

- [x] API reference generated from `api/openapi.yaml`
- [x] CLI reference generated from the command definitions
- [ ] Reference for configuration schemas, permissions, events, metrics, limits, and error codes from their sources.
  **Implemented:** permissions and error codes
- [x] Examples of configuration, requests, and commands checked against their schemas
- [ ] Checks for links, anchors, descriptions, and accessibility in continuous integration. **Implemented:** `task
  docs:check` passes locally and the `docs` job runs it; the job has not run in continuous integration yet
- [ ] Published compatibility rules for the API, CLI, agents, and stored data

**Content**

- [x] Getting started: introduction, installation, first deployment, backup and upgrade, and coming from other
  platforms
- [x] Concepts: workspaces, groups, applications, instances, environments, inheritance, revisions, and releases
- [x] Configuration: files, patches, variables, secrets, assets, templates, resolution, and provenance
- [x] Explain protected paths, masked previews, role warnings and the limits of redaction in the public access guide
- [x] Deployment: releases, rollouts, readiness, hooks, rollback, recovery, and each provider
- [x] Applications: limits, networking, console, files, and native hosting
- [ ] Loop: policies, ownership, conflicts, safeguards, discovery, and worked examples
- [ ] Fleet: placement, moving and cloning, backups, workflows, datastores, and monitoring
- [x] Security: sign-in, permissions, approvals, the audit log, agent trust, and disconnected operation
- [x] Secret permissions, migration of custom roles, and the limits of redaction when applications run arbitrary code
- [x] Integrations: continuous integration, webhooks, object storage, panels, and MCP
- [x] Troubleshooting by symptom, with every error code that people can meet
- [ ] **Partial:** Complete examples for a web service, a worker, a chat bot, a scheduled job, and a game server. All
  have pages and were run, but the chat bot only up to its sign-in, because that needs a real token

**Developer experience**

- [ ] Client library for Go with examples, and guidance for generating others from the specification
- [ ] Guides for external datastore drivers, webhook receivers, and approval integrations
- [ ] Contributor introduction that leads from a clean checkout to a merged change
- [ ] **Partial:** Installation and upgrade tested from the published pages alone. The commands of the pages were run on
  an empty Linux machine up to a reachable web service, with a certificate from Caddy's own authority instead of a public
  one. Backup, restoration, and an upgrade across two migrations were run as well. The pages have not been followed by
  somebody who did not write them

**Complete when** somebody who has never seen Runtime can install it, deploy an application, recover from a failed
deployment, and update Runtime using only the site, every available capability has a page, and no example or reference
can differ from the product without failing a check.

## 19. Branding, themes, and extensions

Installations can change their branding, themes can restyle the dashboard, and packages may add bounded backends and
dashboard parts. [+docs/extensions.md](+docs/extensions.md) owns the contract. Every extension interface is experimental
in `v0alpha1`. Branding needs no package and stays available in safe mode.

- [x] Installation-wide branding stored in PostgreSQL: optional application and short names, light and dark accent
  colours with derived WCAG AA tones, light and dark logos, a square mark, a favicon, an optional support link and
  label, and a plain-text sign-in message, with a public read endpoint that exposes nothing else, an installation
  administrator permission, optimistic version checks, a reset to defaults, and an audit action for every change.
  **Verified:** `internal/control/branding/branding_test.go` covers the public read across two servers, updates,
  conflicts, reset, refusal of a non-administrator, and audit records; `internal/command/branding_test.go` and
  `internal/command/command_test.go` cover the commands
- [x] Branding images accepted as PNG, WebP, SVG, or ICO by content up to 512 KiB and 2048 pixels a side, with SVG
  scripts, event handlers, foreignObject, and external references refused, served from digest addresses with immutable
  caching, `nosniff`, and a policy that blocks scripts. **Verified:** `internal/control/branding/image_test.go` and
  the image cases of `internal/control/branding/branding_test.go`
- [x] Branding shown in the shell, sign-in and setup pages, document title, favicon, and the issuer of new authenticator
  enrolments, with a branding screen offering a live preview of the shell and sign-in page in both themes, colour
  contrast feedback, and image pickers and drop targets. **Verified:** `internal/control/branding/branding_test.go`
  checks the authenticator issuer; `web/tests/unit/branding.test.ts` checks colour derivation and contrast;
  `web/tests/visual/branding-screens.ts` checks the screen and its accessibility
- [x] Theme packages with light and dark tokens, validated CSS, local assets, preview, custom CSS and export.
  **Verified:** `TestExtensionThemesActivationExportAndCustom` in `internal/control/server` covers installing a packaged
  theme, rewriting local asset URLs, light and dark tokens, activation with revision checks and ETag revalidation,
  deactivation, refusal to remove the active theme, exact archive export, custom theme versions that inherit tokens,
  custom export and theme audit actions; `TestExtensions` in `test/e2e` installs and activates Aurora on the real server
  and serves its theme file under the package headers; `web/tests/visual/extensions.spec.ts` and the theme screens of
  `web/tests/visual/screens.spec.ts` cover browser theme preview and the theme editor; the observed run of the real
  server image under `--read-only` with Aurora activated served the theme without a writable root.
- [x] Editable theme management in the dashboard: theme gallery, browser preview with keep or end, theme editor with
  token controls and contrast feedback, server-validated stylesheet and save as new version. **Verified:**
  `web/tests/visual/extensions.spec.ts` covers starting and ending a browser preview and restoring the installation
  theme; the extension screens in `web/tests/visual/screens.spec.ts` cover the themes gallery, preview bar, theme editor
  defaults and invalid stylesheet feedback; `TestExtensionThemesActivationExportAndCustom` covers validated custom
  versions and export.
- [x] Package format, manifest validation, archive limits, signatures, trusting publisher keys and deterministic
  dependency resolution. **Verified:** `TestExtensionPackagesFilesTombstonesAndDependencies`,
  `TestExtensionPublisherKeysSignaturesAndState`, `TestExtensionHostileAndOversizedArchives`,
  `TestExtensionConcurrentInstallAcrossServers` and `TestExtensionRemovalSerialisesWithDependentInstall` in
  `internal/control/server`, with the package rules tested in `internal/extension`.
- [x] Publisher key revocation serialised with installation and package updates across servers, so whichever commits
  first wins, a package signed by a revoked key is refused with a stable blocker code, and versions installed while
  the key was trusted still update and roll back. **Verified:**
  `TestExtensionPublisherKeyRevocationWaitsForInstallation` holds an installation at the signature check with a
  PostgreSQL lock and proves a second server's revocation waits for its commit;
  `TestExtensionPublisherKeyRevocationRefusesLaterInstallAndUpdate` proves a later package update is refused with
  `package_blocked` and `unsigned_confirmation_required`, explicit confirmation still installs as unsigned, and
  installed versions keep serving updates and rollback.
- [x] Runtime updates through the updater and automatic restore preserve installed packages, the active theme,
  activations with approvals and settings, plugin storage, schedules and events without losing or repeating a recorded
  schedule occurrence, and a server built for another extension API version degrades plugins with `api_incompatible`
  instead of failing to start, after which a compatible server lifts exactly that degradation by itself and mixed API
  versions do not overwrite each other's state. **Verified:** `TestServerReplacesItsDatabaseSafely` in `internal/updater`
  replaces a real server through its updater with installed theme and plugin packages, a failing migration restored
  from the automatic copy, a successful migration, a release built with an incompatible extension API version, a
  return to a compatible release, and a mixed pair of servers with different extension APIs;
  `TestExtensionCompatibleServerLiftsOnlyIncompatibleDegradation` proves circuit-breaker and person-deactivated states
  are left alone.
- [x] Chunked archive storage in PostgreSQL, package management endpoints, theme activation, state and CLI
- [x] Dashboard screens for installed packages, publisher keys, themes and safe mode. **Verified:** the extension
  screens in `web/tests/visual/screens.spec.ts` cover installed packages, install review, unsigned confirmation,
  blocked packages, removal with dependants, themes, theme preview, theme editor defaults and invalid CSS, publisher
  keys, adding a key, extension settings, disabled extensions and safe mode on sign-in and overview;
  `TestExtensionsDisabledStopsRuntimeButAllowsManagement` and `TestExtensions` exercise the extension management API
  while disabled.
- [x] Workspace plugin management and placement: a Plugins area lists activations with their state, scope and degradation
  reason and the installed plugins a workspace manager may activate at a chosen scope; one activation page reviews and
  decides permissions, outbound hosts, events, schedules and storage with plain explanations, edits settings with
  write-only secrets, shows recent logs, and offers update, rollback, retry, deactivation, reactivation and removal with
  explicit storage deletion confirmation; active activations place workspace pages in navigation, overview widgets and
  group, application and instance panels in sandboxed frames, while safe mode, disabled extensions, degraded activations
  and workspaces without plugins load no frame and leave pages unchanged; plugins are marked experimental throughout.
  **Verified:** `pnpm -C web typecheck`; `pnpm -C web lint`; `pnpm -C web exec vitest run
  tests/unit/plugin-screens.test.ts` (5 tests); `pnpm -C web exec playwright test
  tests/visual/plugin-screens.spec.ts` (10 tests covering activation at a chosen scope with approval, a degraded plugin
  and retry, write-only secret settings, update, rollback, deactivation, reactivation, removal with storage
  confirmation, a placed widget and plugin page with instance panel and frame request, a failed frame's error card,
  safe mode, disabled extensions, and an unchanged page without plugins)
- [x] Workspace activations at chosen scopes, approvals that refuse permissions the approver lacks, and audit records
  naming both plugin and person. **Verified:** `TestActivationApprovalNeedsOwnPermissionAndScope`,
  `TestActivationIsolationBetweenWorkspaces`, `TestActivationApprovalAndDispatchRequireDependencies` and
  `TestExtensionDispatchRightsHostCallsAndAudit` in `internal/control/server`; `web/tests/visual/plugin-screens.spec.ts`
  also covers activation at a chosen scope with approval.
- [x] Plugin principals in the access model, with intersection against the calling person's permissions. **Verified:**
  `TestActivationApprovalNeedsOwnPermissionAndScope` and `TestExtensionDispatchRightsHostCallsAndAudit` prove held
  permission checks, refusal for a limited caller where the plugin alone could read, background calls using only
  plugin approval and audit attribution naming both plugin and person; `TestActivationIsolationBetweenWorkspaces` covers
  workspace isolation.
- [x] wazero backend runtime with the `v0alpha1` ABI, host calls, real example backends and degraded circuit behaviour.
  **Verified:** `TestExtensionDispatchRightsHostCallsAndAudit` covers host calls, refusal of automation-only operations,
  outbound host checks, per-activation secrets and audit; `TestMaintenanceNotesDashboardPayloadReachesRealBackend` runs
  the real maintenance-notes backend with its payload; `TestExtensions` runs the real example packages on wazero across
  two servers; `TestActivationCircuitOpensAndRetryCloses` covers degradation and retry.
- [ ] **Partial:** Backend memory, call time, queue and log limits and the compiled-module cache bound remain to be
  verified; unit tests for them exist in `internal/extension/host`.
- [x] Sandboxed dashboard frames, validated message bridge, extension points, error cards and package content security
  policy for scripts, styles, images, fonts, connections, forms and framing. **Verified:**
  `TestActivationFrameAddressAndPlacementState` covers digest-addressed frames, approved permissions and placement
  state; `TestExtensions` checks package file headers and policy; `TestExtensionsDashboard` proves the maintenance-notes
  page opens in a sandboxed frame on the real server and saves and lists a note through the bridge;
  `web/tests/visual/plugin-screens.spec.ts` covers placed widget, navigation page and instance panel, frame requests,
  the failed-frame error card, safe mode and disabled extensions.
- [x] Frame hardening and browser coverage: package responses carry a connection allowlist that keeps frames on their
  own package files and blocks WebRTC and outside DNS or speculative connections in Chromium 152 and later, remove
  WebRTC constructors before plugin code through a server-injected bootstrap, and bind the bridge handshake to a proof
  from the loaded document so navigation before load, between load and handshake or after handshake never transfers or
  keeps a port. HTML, SVG, XML and XHTML package files run only in an opaque sandbox when rendered and are served as
  attachments for direct document openings. **Verified:** `TestFrameBootstrapInjectionFollowsDoctype`,
  `TestPackageHeadersAllowOnlyPackageAndBlockWebRTC` and `TestRenderablePackageFilesAttachForDirectOpening` in
  `internal/control/extensions`; `web/tests/visual/frame-egress.spec.ts` proves STUN traffic reaches a local UDP
  listener without the protection and is blocked by `Connection-Allowlist`, and reads the Chromium net log to show DNS
  prefetch, preconnect, link prefetch and speculation rules are blocked; `web/tests/visual/frame-navigation.spec.ts`
  covers all three navigation moments in Chromium; `web/tests/visual/frame-files.spec.ts` covers hostile HTML, SVG, XML
  and XHTML openings directly and in objects; `web/tests/live/extensions.spec.ts` covers the real server headers and a
  hostile package while signed in. The guarantee for WebRTC and DNS hints applies to Chromium. Firefox and Safari
  provide no control that could enforce it, which the contract and the public security page document as a limit of the
  supported security model.
- [x] Activation storage, encrypted secret settings registered with the master key ring, event deliveries and schedules
  with durable claims across several servers. **Verified:** `TestActivationSecretSettingIsNotDisclosed` proves sealed
  rows with wrapped keys and no plaintext in responses, audits or logs; `TestExtensionDispatchRightsHostCallsAndAudit`
  proves each activation reads only its own secret; `TestActivationRemovalKeepsOrDeletesStorage` covers retention and
  explicit deletion; `TestExtensions` proves storage survives update, rollback, deactivation and database restore, an
  event reaches the plugin through the database courier, and a due schedule runs once across two servers.
- [x] Activation lifecycle including updates, rollback, degradation, removal and storage confirmation. **Verified:**
  `TestActivationUpdateRequestsExtraRightsBeforeSwitch`, `TestActivationRollbackKeepsWithdrawnRights`,
  `TestActivationCircuitOpensAndRetryCloses` and `TestActivationRemovalKeepsOrDeletesStorage` in
  `internal/control/server`; `TestExtensions` covers update, rollback, deactivation, reactivation, removal and storage
  deletion on the real server; `web/tests/visual/plugin-screens.spec.ts` covers the corresponding dashboard actions and
  confirmations.
- [x] Safe mode through the dashboard address, CLI, server command and environment variable. **Verified:**
  `web/tests/visual/extensions.spec.ts` covers `?safe-mode=1`, keyboard entry and survival across navigation;
  `web/tests/visual/plugin-screens.spec.ts` covers safe mode and disabled extensions without plugin frames;
  `TestExtensionsDisabledStopsRuntimeButAllowsManagement` and `TestExtensionThemesActivationExportAndCustom` prove
  disabled extensions stop calls, files and theme while management continues; `TestExtensions` covers
  `runtime-server extensions disable` and `enable`, and `RUNTIME_EXTENSIONS=off`;
  `TestExtensionServerCommandsReachTheContract` in `internal/command` covers the CLI commands and
  `TestExtensionsCommandChangesStateWithSystemAudit` in `cmd/runtime-server` covers the server command.
- [x] Experimental Go backend SDK, TypeScript dashboard SDK, example packages and their tests, a reproducible example
  build and pack task, and `runtime extension new <publisher/name>` scaffolding for theme, backend, dashboard and full
  plugin packages. **Verified:** `go test -count=1 -timeout=180s ./internal/command -run
  'TestExtensionNew|TestExamplePackages|TestCommittedDashboardSDK|TestExtensionPackInspect'`; example backend tests in
  `examples/extensions/maintenance-notes/backend` and `examples/extensions/operations/backend` with `plugin.FakeHost`;
  `task examples:build` packs all three archives; `TestExtensions` installs, activates and runs the example packages on
  the real server, and `TestExtensionsDashboard` proves the maintenance-notes page renders in a frame and saves a note.
- [x] Public documentation for branding, themes, plugins and packages, extension authoring, safe mode and recovery,
  including CLI and API examples. **Verified:** `pnpm -C docs build` and `pnpm -C docs check` pass, covering the pages
  under `docs/src/content/docs/security/` and `docs/src/content/docs/reference/`, CLI and API examples, links and
  browser checks

**Complete when** an installation administrator can install signed packages and confirm unsigned ones, a workspace
member can activate a plugin with approved permissions, its backend and dashboard part work within every limit, updates
and rollback preserve storage, safe mode recovers from a broken theme or plugin, and executed tests prove cross-server
claims, isolation, intersection, auditing and behaviour with no extension installed.

## Next workstreams

1. Finish milestones 1 to 8 for the Docker and file providers, starting with agent recovery and isolation.
2. Native execution (milestone 17, phase B), together with the live console and file management from phase C, which also
   serve the existing Docker provider. The [transfer core](#large-file-transfers) comes before instances move between
   machines.
3. Backups, then groups, workflows, and datastores, in that order. Each is built for the whole fleet from the
   start, and access management for a workspace follows groups.
4. Signed policy bundles and drift observation, in preparation for Loop.
5. Branding, themes, and extensions (milestone 19) after access and the dashboard exist, and before public release.
