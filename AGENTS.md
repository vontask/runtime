<!-- INSTRUCTIONS-SHARED:START -->

## Shared Instructions — CRITICAL

### Mandatory Guides

These guides apply to every task, whatever it does:

- [`+docs.shared/agent-workflow.md`](+docs.shared/agent-workflow.md)
- [`+docs.shared/code-performance.md`](+docs.shared/code-performance.md)
- [`+docs.shared/code-style.md`](+docs.shared/code-style.md)
- [`+docs.shared/design-patterns.md`](+docs.shared/design-patterns.md)
- [`+docs.shared/execution-discipline.md`](+docs.shared/execution-discipline.md)

Before implementation, identify and read all applicable instruction documents in full. Read the actual files, not previews, excerpts or summaries. If a tool truncates its output, retrieve the remaining content using bounded reads until the end of the document is reached. Do not begin implementation until this prerequisite is satisfied. If a required document cannot be read completely, report the blocker. These requirements also apply to delegated agents.

A mandatory guide already present in full and at its current revision in your context, for example delivered by your harness's native instructions, does not need to be retrieved again. A partial, summarised or outdated copy does not count.

### Task-Specific Guides

Read `+docs.shared/editorial-standard.md` for all human-readable text, including
internal engineering prose, in every language.

All other guides stay discoverable through the table of contents of
`+docs.shared/AGENTS.md` and its guide-selection rules. Load each one only when
it applies to the task.

### Precedence

Always prefer the authoritative shared guides available in your local agent
environment over repository-local `+docs.shared/` copies, which may be
outdated; this replacement applies only to `+docs.shared/`. If the local agent
environment does not provide equivalent shared instructions, read the
mandatory guides above and `+docs.shared/AGENTS.md` from `+docs.shared/`.

Repository-specific instructions remain binding. Read the repository's own
`AGENTS.md`, applicable `+docs/` guides, and other project-specific,
additional or overriding requirements; do not skip them.

<!-- INSTRUCTIONS-SHARED:END -->

## Vontask Runtime

Runtime is pre-release software. Read `ROADMAP.md` for what exists and what to do next, then the guides that own the area
you are changing.

- [`+docs/system-architecture.md`](+docs/system-architecture.md): processes, trust boundaries, package map, and operation coordination.
- [`+docs/interface-design.md`](+docs/interface-design.md): the dashboard's navigation, terminology, design tokens, components, and interaction.
- [`+docs/branding.md`](+docs/branding.md): installation-wide identity, image rules, accent tokens, and the branding endpoints.
- [`+docs/domain-model.md`](+docs/domain-model.md): vocabulary, revisions, desired and observed state, and permissions.
- [`+docs/fleet-management.md`](+docs/fleet-management.md): managing workspaces, groups, and instances alike, for every capability.
- [`+docs/groups.md`](+docs/groups.md): homes and included members, access through groups, and their presentation.
- [`+docs/account-access.md`](+docs/account-access.md): sign-in, second factors, recovery, caller addresses, and limits.
- [`+docs/configuration-resolution.md`](+docs/configuration-resolution.md): inheritance, semantic patches, and variables.
- [`+docs/application-templates.md`](+docs/application-templates.md): versioned templates, typed variables, and Egg import.
- [`+docs/datastores.md`](+docs/datastores.md): the datastore registry, outputs, bindings, rotation, permissions, and drivers.
- [`+docs/asset-storage.md`](+docs/asset-storage.md): plugins, archives, and other large files, from upload to deletion.
- [`+docs/file-transfers.md`](+docs/file-transfers.md): moving large files, their verification, and storage profiles.
- [`+docs/instance-migration.md`](+docs/instance-migration.md): relocating and cloning instances, retained source data, and retention.
- [`+docs/deployment-integrity.md`](+docs/deployment-integrity.md): staging, promotion, ownership, and recovery.
- [`+docs/deployment-rollouts.md`](+docs/deployment-rollouts.md): placement, scaling, rollouts, the gate, and evidence intake.
- [`+docs/agent-protocol.md`](+docs/agent-protocol.md): agent requests, leases, reports, and providers.
- [`+docs/instance-sessions.md`](+docs/instance-sessions.md): consoles and live files, and the protocol for browsers.
- [`+docs/native-execution.md`](+docs/native-execution.md): future native operations, and the contracts they must change.
- [`+docs/administrative-holds.md`](+docs/administrative-holds.md): administrative holds and the planned contract for delegated quotas.
- [`+docs/workflows.md`](+docs/workflows.md): workflow definitions, schedules, runs, steps, and per-instance results.
- [`+docs/capability-matrix.md`](+docs/capability-matrix.md): panel capabilities, their status here, and reusable code.
- [`+docs/panel-providers.md`](+docs/panel-providers.md): Pterodactyl and Pelican contracts, races, and file access.
- [`+docs/panel-imports.md`](+docs/panel-imports.md): panel connections, dry-run plans, idempotent definition import, and unsupported items.
- [`+docs/change-governance.md`](+docs/change-governance.md): policies, proposals, approvals, and live drift.
- [`+docs/loop-synchronisation.md`](+docs/loop-synchronisation.md): live changes, safeguards, live application, and discovery.
- [`+docs/extensions.md`](+docs/extensions.md): branding, themes, packages, plugin sandboxes, plugin permissions, the dashboard bridge, and safe mode.
- [`+docs/sensitive-values.md`](+docs/sensitive-values.md): detecting and adopting credentials, and converting variables.
- [`+docs/git-mirroring.md`](+docs/git-mirroring.md): one-way copies of configuration in Git, their format, and recovery.
- [`+docs/audit-log.md`](+docs/audit-log.md): coverage, attribution, integrity, and failure behaviour.
- [`+docs/event-webhooks.md`](+docs/event-webhooks.md): messages, signatures, retries, and external approvals.
- [`+docs/api-compatibility.md`](+docs/api-compatibility.md): changes to the public contract, client duties, and the SDK.
- [`+docs/telemetry-metrics.md`](+docs/telemetry-metrics.md): Prometheus metrics, and measured use of machines and instances.
- [`+docs/key-rotation.md`](+docs/key-rotation.md): replacing the master key, and rotating secrets.
- [`+docs/disconnected-operation.md`](+docs/disconnected-operation.md): retained policy, offline limits, evidence, and reconnection.
- [`+docs/decision-log.md`](+docs/decision-log.md): settled decisions and open questions.
- [`+docs/development-workflow.md`](+docs/development-workflow.md): tasks, test suites, and the local environment.
- [`+docs/public-documentation.md`](+docs/public-documentation.md): the documentation for users in `docs/`, its checks, and publication.
- [`+docs/mcp-server.md`](+docs/mcp-server.md): the MCP server's boundary, tools, results, and client setup.
- [`+docs/release-management.md`](+docs/release-management.md): versions, tags, and published artifacts.
- [`+docs/runtime-updates.md`](+docs/runtime-updates.md): updates of the control plane and agents, their verification, and recovery.
- [`+docs/control-recovery.md`](+docs/control-recovery.md): backups of the control plane itself, recovery keys, retention, and restoration.
- [`+docs/regression-catalogue.md`](+docs/regression-catalogue.md): failures from the reference implementation that must not return.
- [`+docs/migration-considerations.md`](+docs/migration-considerations.md): mapping from the reference implementation.

### Working rules

- Change the owning guide in the same commit when a contract changes. Guides describe contracts. `ROADMAP.md` records status.
- Change the public page in `docs/` together with behaviour that users see, as `+docs/public-documentation.md` requires.
- Update the relevant roadmap entries when you complete functionality. An item is checked only when a working
  implementation has been verified by an executed test or an observed run. Interfaces, placeholders, and compilation do
  not count.
- Design every management capability for a workspace, a group, and an instance, as `+docs/fleet-management.md`
  requires.
- Before you add or change any screen, read `+docs/interface-design.md` and the shared `interface-design.md`, follow
  [Adding or changing a page](+docs/interface-design.md#adding-or-changing-a-page), and attach the screenshots to the
  handback.
- Change `api/openapi.yaml` before changing a public endpoint, then regenerate. Never edit generated files. Acknowledge a
  breaking change as `+docs/api-compatibility.md` requires.
- Never edit an applied migration. Add a new one.
- Never put a secret value in a log, error, event, audit record, test snapshot, or release manifest.
- Never modify the Oceanias Runtime repository or any production system.

### Verification

- Targeted verification is the default. Run tests for the changed package and its direct consumers while iterating, not the full suite.
- Run full integration, end-to-end, visual, or migration suites only for shared contracts, migrations, `go.mod` or `go.sum`, `api/openapi.yaml`, shared test infrastructure such as `controltest` and `assettest`, or before landing or integration.
- Use `task test:changed` to map working tree changes to affected checks. Preview the plan with `task test:changed -- --dry-run`, narrow it with `--only go,web` (the kinds are `go`, `web`, `visual`, `e2e`, and `panel`), and pass Go test flags such as `-run Name` after `--`.
- One session owns final verification. Subagents run narrow tests only, and one integration or final session runs the combined integration, end-to-end, and visual suites once.
- Never run heavy or full suites concurrently, including across worktrees or agents. Contention has produced false failures; run suites one at a time and stop `task dev` before heavy suites that share Docker and `.data/`.
- Every handback lists the exact test commands run and how long each took, or states which checks were not run and why. A full suite is not the default proof of a focused change.
