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
| Agents only make requests, and claims return one operation | Console, live metrics, and file browsing | The session channel that `agent-protocol.md` defines |
| An operation is the only way to change an instance | Console commands, file edits, and SFTP | Sessions with their own authorisation, attribution, and limits. Writes to managed paths wait for, or are refused during, an operation |
| The reconciler never moves an instance | Migration, draining, and evacuation | A recorded move that copies data and issues a new placement generation once the old agent has stopped the instance |
| Published ports are open on every address of the machine | Private backends behind a proxy | Ports limited to chosen addresses, and networks that chosen instances share |
| The workload lists only memory and CPU, and they are placement reservations | Enforced limits, disk quotas, and overcommitment | Separate reservations from limits, and add disk and input and output |
| One `files` directory holds configuration and data | Volumes, shared storage, and separate backup and quota rules | Named volumes declared by the workload. The `files` directory remains the managed area |
| Resources are part of a release | Resizing one instance without a deployment | Decide which settings belong to the target, and keep releases reproducible |
| A workload has one image and command | Installation, upgrades, and one-off jobs | Installation steps as recorded, repeatable operations with their own image and limits |
| Grants stop at an application and environment | Access to one instance | None. `domain-model.md` makes a delegated instance a separate application |
| `operator` covers every lifecycle action | Delegating only the console, or only files | Each route checks the console, file, backup, or schedule permission that `domain-model.md` reserves. Custom roles grant them separately |
| An agent belongs to one workspace | Several tenants sharing a machine | Close the gaps that `agent-protocol.md` lists under container isolation. Tenants on one machine share a workspace until then |
| Rendered files may contain secrets | File browsing, SFTP, and backups | Reading a rendered file needs permission to reveal the secrets in it. Backups leave out or encrypt rendered files |
| PostgreSQL holds all history | Console output and metrics from many instances | Keep recent output on the agent and long history in configurable storage. The database holds only references |

A console can print or accept secrets. Audit records name the session, the person, and that a command was sent, and
never contain the output. Whether they include the command is a policy choice with a safe default.

## Decisions that already fit

- **Capabilities.** Providers already declare what they can do. Console, statistics, files, volumes, backups, and
  installation become further capabilities, so an external panel can offer some and lack others honestly.
- **Leases and the ledger.** Backup, restore, installation, and migration are operations. They reuse the same fencing,
  replay protection, and recovery.
- **The gate.** A schedule is another origin. It gets no permission of its own and passes the same policies as the
  person who created it.
- **Placement.** Reservations, labels, cordons, and unsatisfied demand already describe what draining and external
  machine provisioning need.
- **Manifest format.** The manifest carries a format number, so workloads can gain fields without changing the digests
  of releases that exist.

## Templates

A template is a versioned definition with typed inputs. Applying one creates ordinary entries, variables, a workload,
and target settings, and records the template version. The result has the same revisions, inheritance, and policies as
anything written by hand. Updating to a newer template version is a draft with a visible difference, never a silent
change.

Behaviour that depends on the application belongs in its template: how to stop it, how to recognise readiness, which
paths are data, and which commands save state before a backup.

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
