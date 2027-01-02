# Vontask Runtime

Deploy, configure, and operate applications on infrastructure you already have.

> [!WARNING]
> **Runtime is pre-release software under active development.** Do not use it in production. Interfaces and stored data
> can change without a migration. A commit on `main` or a passing build is not a release.

**[See the roadmap](ROADMAP.md)** for what works, what is partial, and what is planned.

## What Runtime is for

Runtime is intended to manage an application's whole lifecycle, from a single Discord bot to a fleet of independently
configured servers. A control plane holds application definitions, shared configuration, and history. A background
service called an agent runs beside the applications, deploys exact releases, and reports what it observes.

It does not create machines, networks, or operating systems. Use Terraform, Ansible, or your existing tools for those.

## What works today

The end-to-end tests cover the path from an empty server to a running container: enrolling an agent, publishing
configuration, deploying it, rolling back a failed release, and following each step in the API, CLI, and dashboard.

- **Configuration:** drafts, inheritance across groups and environments, semantic patches, variables, encrypted secrets,
  and reproducible releases.
- **Fleet:** homes and included members in groups, access and approval policies, bulk operations, workflows and
  schedules, and centralised queues of operations and deployments.
- **Data:** resumable assets in local or S3-compatible storage, backups with policies, retention, protection, and
  restore, datastore bindings with secret outputs, and explicit volume and file handling.
- **Deployment:** placement, limited rollouts, readiness checks, crash recovery, and rollback, for Docker containers,
  Pterodactyl, Pelican, and files that another system runs.
- **Operations:** live consoles, file sessions, instance relocation and cloning with retained source data, resource use
  reports, and a tamper-evident audit log with optional approval policies.

Not available yet: Docker Compose, Kubernetes, custom application metrics, Loop, exact filesystem quotas, SFTP, and
complete native replacement of the external panels. The [roadmap](ROADMAP.md) has the exact status.

## Development

You need Go 1.27, Node 24, pnpm, Git, and Docker with Compose. With [Task](https://taskfile.dev) installed:

```sh
task setup
task dev
```

`task dev` starts PostgreSQL, the server, the dashboard, and an agent, then prints an address and sign-in details.
`task test` runs the fast tests. The [development guide](+docs/development-workflow.md) lists every task and shows
how to run them without installing Task. For a single-host evaluation installation and recovery drill, see the
[self-hosted guide](+docs/installation.md). Contributors and agents should start with [AGENTS.md](AGENTS.md).

## Releases

[Alpha releases](https://github.com/vontask/runtime/releases) are available for evaluation. Any of them may change or
remove what an earlier one offered, and no stable version exists yet. A release is always a version tag with published
artifacts, as [Release Management](+docs/release-management.md) describes. Do not treat `main` as one.

## Licence

[GNU Affero General Public License v3.0](LICENSE). The self-hosted product includes every feature.
