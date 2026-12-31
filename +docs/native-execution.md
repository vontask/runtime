# Native Execution

How Runtime can grow from deploying applications to operating them completely, so that a separate management panel is
optional. This guide holds the rules for that work and the present contracts it will have to change. The deliverables
are in milestone 17 of the [roadmap](../ROADMAP.md#17-native-execution-and-operations).

## Annotated Contents

- [Direction](#direction) - **Mandatory:** What native execution is, and what it must not become.
- [Three kinds of state](#three-kinds-of-state) - **Mandatory:** Configuration, data, and operational records.
- [Constraints in present contracts](#constraints-in-present-contracts) - **Mandatory:** What must change first.
- [Decisions that already fit](#decisions-that-already-fit) - **Reference:** Contracts that only need extension.
- [Templates](#templates) - **Mandatory:** How reusable definitions relate to applications.
- [External panels](#external-panels) - **Mandatory:** Providers, migration, and reuse of their code.

## Direction

Native execution extends the `docker` provider and the agent. It is not a subsystem beside them. Applications,
environments, targets, instances, releases, operations, grants, policies, and audit records keep their one meaning, and
a game server is an application like any other.

- No separate server, node, egg, or allocation model. Imported concepts become existing ones.
- No feature that only one kind of application can use, unless a template supplies the difference.
- Where Pterodactyl and Pelican handle something differently, compare both and take the stronger design, or combine
  them. Neither panel is the default reference, and matching either one is the minimum rather than the goal.
- Every capability is offered through the public API first. The dashboard, CLI, and MCP server use that API.
- Everything works in a self-hosted installation without an external service.
- Runtime manages work on enrolled machines. It does not buy or create machines.

## Three kinds of state

| State | Examples | Authority | Changed by |
| --- | --- | --- | --- |
| Deployed configuration | Files, variables, and workload in a release | Published revisions | Deployment, or Loop within its policy |
| Application data | Worlds, databases, uploads | The application and its operators | File sessions, transfers, and restores |
| Operational records | Console output, metrics, schedules, backups | Runtime | Runtime, with retention limits |

File tools show which kind each path is. Editing a managed path is a live change: the ownership rules in
`deployment-integrity.md` and the live drift policy in `change-governance.md` decide whether it is kept, proposed,
restored, or refused. A file browser must never become a way around either. Application data is not versioned
configuration, so deployment and rollback leave it alone, and only a backup can bring it back.

## Constraints in present contracts

None of these blocks present work. Each must be settled in its owning guide before the capability that needs it.

| Present contract | What it obstructs | Change required |
| --- | --- | --- |
| Agents only make requests, and claims return one operation | Live metrics | None for the console and files, which use the session channel in `agent-protocol.md`. Metrics need a kind of session of their own |
| An operation is the only way to change an instance | SFTP | None for commands and file changes, which `instance-sessions.md` defines. SFTP needs sign-in with Runtime identities and must use the same rules for changes |
| The reconciler never moves an instance | Migration, draining, and evacuation | A recorded move that copies data and issues a new placement generation once the old agent has stopped the instance |
| Published ports are open on every address of the machine | Private backends behind a proxy | Ports limited to chosen addresses, and networks that chosen instances share |
| Storage limits are counted by the agent and act afterwards | Tenants who would fill a disk on purpose | None for limits and overcommitment, which `agent-protocol.md` defines. Exact limits need quotas of the filesystem as a further capability |
| Volumes belong to one instance on one machine | Moving an instance with its data, and shared storage | None on one machine, where `agent-protocol.md` defines how a replacement takes over a volume. Moving one needs the recorded move above |
| Resources are part of a release | Resizing one instance without a deployment | Decide which settings belong to the target, and keep releases reproducible |
| Procedures belong to a release | One-off jobs | None for installations and upgrades, which `deployment-integrity.md` defines. A job needs an operation of its own that runs a procedure on request |
| Grants stop at an application and environment | Access to one instance | None. `domain-model.md` makes a delegated instance a separate application |
| `operator` covers every lifecycle action | Delegating only the console, or only files | None for the console and files. Backup and schedule routes check the permissions that `domain-model.md` reserves |
| An agent belongs to one workspace | Several tenants sharing a machine | Close the gaps that `agent-protocol.md` lists under container isolation. Tenants on one machine share a workspace until then |
| Rendered files may contain secrets | SFTP and backups | Reading a rendered file needs `secret.reveal`, as `instance-sessions.md` defines. Backups leave out or encrypt rendered files |
| PostgreSQL holds all history | Metrics, and console output older than the agent keeps | Recent output stays on the agent. Long history needs configurable storage, with only references in the database |

A console can print or accept secrets. Audit records name the session, the person, and that a command was sent. They
never contain the command or the output.

## Decisions that already fit

- **Capabilities.** Providers already declare what they can do, such as console, crashes, volumes, procedures, and
  limits. Backups become a further one, so an external panel can offer some and lack others honestly.
- **Leases and the ledger.** Backup, restore, installation, and migration are operations. They reuse the same fencing,
  replay protection, and recovery.
- **The gate.** A schedule is another origin. It gets no permission of its own and passes the same policies as the
  person who created it.
- **Placement.** Reservations, labels, cordons, and unsatisfied demand already describe what draining and external
  machine provisioning need.
- **Manifest format.** The manifest carries a format number, so workloads can gain fields without changing the digests
  of releases that exist.

## Templates

A template is a versioned definition with typed inputs, which an application pins through its workload entry.
`application-templates.md` defines templates and the import of Eggs. The result has the same revisions, inheritance, and
policies as anything written by hand, and updating to a newer version is a draft with a visible difference, never a
silent change. Target settings, such as the number of replicas, are not part of a template.

Behaviour that depends on the application belongs in its template: how to stop it, how to recognise readiness, and
which paths are data, which it declares as volumes. Commands that save state before a backup are still to be added.

## External panels

Pterodactyl and Pelican remain supported providers. Adopting Runtime must not require replacing them, and replacing them
must be possible one instance at a time.

Migration copies, verifies, and then moves authority:

1. Import definitions without changing the source, and report everything that has no equivalent.
2. Copy data while the source still runs, then stop it and copy the remainder.
3. Verify the copy and the resolved configuration, and start the instance under Runtime.
4. Keep the stopped source until the new instance is accepted. Returning to it is a tested step.

Only one side may run an instance or write its data at any moment.

Code from other projects may be reused when it fits this design. Pterodactyl's Panel and Wings and Pelican's Wings are
published under the MIT licence, and Pelican's Panel under the AGPL-3.0. Check the licence at the exact commit, keep its
notices, record the origin, and import only what is needed. Reused code must follow the same operation, permission, and
audit rules as everything else.
