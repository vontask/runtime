# Administrative Holds and Delegated Quotas

An administrative hold keeps an instance stopped until it is released. It protects data while leaving it in place: files, volumes, and backups stay, but every action that starts an application or changes its runtime state is refused. [fleet-management.md](fleet-management.md) requires such restrictions to work at the workspace, group, and instance levels and to combine by taking the strictest rule. This guide owns holds and the planned contract for delegated quotas. [ROADMAP.md](../ROADMAP.md#native-execution-and-operations) records what is verified.

## Annotated Contents

- [Holds](#holds) - **Mandatory:** Targets, effective rules, permissions, and what is refused.
- [Lifecycle](#lifecycle) - **Mandatory:** Applying, stopping, expiry, release, and recovery.
- [Interfaces](#interfaces) - **Mandatory:** API, CLI, dashboard, bulk operations, and audit.
- [Delegated quotas](#delegated-quotas) - **Mandatory:** Planned contract for counts and storage.
- [Decisions and limits](#decisions-and-limits) - **Reference:** What is settled and what remains.

## Holds

A hold names exactly one target: a scope (the workspace root, a group, or an application) or one instance. A hold on a scope covers every instance that the scope contains, including instances that join later through an included group, a rule, or scaling. An instance hold covers only that instance. Holds are not inherited configuration: they are a restriction that all applicable holds impose together.

The effective holds of an instance are every unreleased, unexpired hold whose scope is an ancestor of the instance's home, or a group that contains it directly or through another group, plus any hold on the instance itself. The instance is held while at least one of them is active. Releasing one hold leaves the others in force. There is no exemption.

Applying and releasing a hold needs `instance.control` at its target: for a scope, a grant covering that scope without an environment limit, and for an instance the permissions of that instance, including through a group that includes it. The target must be visible; otherwise the request fails with `not_found`. Listing holds needs `instance.read` at the scope of each hold.

While an instance is held:

- starts, restarts, reinstalls, deployments, restores, and any operation that would run the application fail with `instance_held`;
- console and file session requests fail with `instance_held`, and an open session ends with that reason;
- manual backups and backup restores fail with `instance_held`; a backup schedule records its occurrence as `skipped` with code `instance_held`;
- workflow power, command, backup, and deploy steps fail for that instance with `instance_held`;
- bulk start, restart, and reinstall results record `skipped` with `instance_held` for each held instance.

Stopping, removing, and releasing a hold remain allowed. Reading state and files through ordinary reads, backups, and audit records remains allowed. A hold changes no data and expires nothing.

## Lifecycle

A hold records its author, a reason of 1 to 500 characters, and an optional expiry time. Applying a hold is one transaction that authorises the request, takes the workspace hold lock, locks the affected targets in sorted order, inserts the hold, and stops every affected instance: desired running becomes false, queued starts and deployments for it are cancelled with `instance_held`, and a stop operation is queued when an agent can reach it. A second active hold on the same target fails with `hold_active`.

An expired hold is inactive even before its row records the expiry. Creating a new hold for the same target first records any expired hold as released with the system actor and reason `expired`. Releasing marks an active hold released with the releasing principal, time, and optional reason; releasing one that is already released or expired fails with `hold_inactive`. Release does not start an instance; a person starts it again when ready.

The hold and every stop decision commit together with the audit record and event. Every boundary that can run or change an instance checks the effective holds again in the transaction that takes the instance's target lock or starts a session, so a concurrent hold and start cannot both win. A restart of the server or agent changes nothing: holds live in the database, the reconciler keeps held instances stopped and does not start new members, and agents receive only operations that were permitted when queued or claimed.

## Interfaces

| Operation | Meaning |
| --- | --- |
| `GET /workspaces/{workspaceId}/holds` | List holds the caller may read, newest first, optionally filtered by `scopeId`, `instanceId`, or `active` |
| `POST /workspaces/{workspaceId}/holds` | Apply a hold to `scopeId` or `instanceId` with `reason` and optional `expiresAt` |
| `POST /workspaces/{workspaceId}/holds/{holdId}/release` | Release an active hold with an optional reason |
| `POST /workspaces/{workspaceId}/bulk-operations` | Actions `hold` and `release` apply or release one hold on each target with a per-instance result |

Instances include their effective holds in reads. The audit log records `hold.applied` and `hold.released` with the target, reason, and expiry, and the event stream publishes those actions; failures are recorded by the contract middleware like every other operation. Holds do not go through an administration proposal: they are an operational restriction like stop, not a change to access or policy.

The CLI uses `runtime hold list`, `runtime hold apply`, and `runtime hold release`, and `runtime bulk hold` and `runtime bulk release`. The dashboard shows an instance's hold, its reason, author, and expiry on the instance and list views, and offers apply and release where the caller has `instance.control`. Scope pages offer a hold for that scope.

## Delegated quotas

This part is a contract for planned work. Quotas limit what a delegated user or token may create without giving them more access:

- Counts cover backups, datastores or databases, ports, and schedules. A total backup size limit counts the archive and manifest objects of available and unfinished backups, and a restore reserves space until it finishes.
- A quota belongs to a scope and optionally one principal (user or token). Quotas inherit through homes like configuration, and several applying to one principal all apply: the tightest count and the tightest total size decide. A workspace quota applies to everyone unless a principal quota at the same or a descendant scope is stricter.
- Creating a resource counts existing rows plus reservations of concurrent requests under a row lock on the quota, so two requests cannot both take the last slot. Exceeding a limit fails with `quota_exceeded`, naming the resource, limit, used amount, and the scope that set it.
- `GET` previews show the limits and current use for each resource and the source of each limit. Changing or removing a quota needs `policy.manage` at its scope and is audited. Deleting a resource releases its count; retention and deletion of backups follow `file-transfers.md` and the backup contract.

No quota tables, endpoints, enforcement, or tests exist yet. The roadmap entry remains unchecked until they do.

## Decisions and limits

- Holds cover scopes and instances, not environments. A hold on an application stops every instance of that application in every environment.
- Expiry is evaluated against the server's database clock; no background job deletes expired holds, so their history stays readable.
- Bulk hold requires one reason for all targets and uses the same hold lock per target. An instance already held for that target ends skipped with `hold_active`; other instances still receive the hold.
- Only files, data, and backups are kept automatically; a hold does not prevent an explicit retention deletion or instance removal.
