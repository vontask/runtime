# Instance Migration

An instance can move to another machine, or be copied beside its source. A relocation keeps one writer at every
moment and leaves the data of the former placement on its machine. A clone never stops its source and becomes one
extra replica. Both use the operation, fencing, transfer, audit, and permission rules of the rest of Runtime.

The [file transfers](file-transfers.md#directory-trees) guide owns the stream and the
[agent protocol](agent-protocol.md#placement-generations) owns placement generations. This guide owns the record,
the steps, the data left at the source, and the permissions.

## Annotated Contents

- [Annotated Contents](#annotated-contents)
- [Record and states](#record-and-states) - **Mandatory:** What a relocation or clone is and which step may follow.
- [One writer](#one-writer) - **Mandatory:** Stopping, switching, starting, and fences.
- [Transfer passes and the bounded first implementation](#transfer-passes-and-the-bounded-first-implementation) -
  **Mandatory:** What is copied, how it is verified, and what is not yet optimised.
- [Data at the source](#data-at-the-source) - **Mandatory:** What stays, how it is listed, deleted, and retained.
- [Cloning](#cloning) - **Mandatory:** A copy that never stops its source.
- [Failure and recovery](#failure-and-recovery) - **Mandatory:** What every failed step leaves behind.
- [Permissions, governance, and auditing](#permissions-governance-and-auditing) - **Mandatory:** Who may act, what is
  recorded, and where policies apply.
- [Workspace, group, and instance](#workspace-group-and-instance) - **Mandatory:** The three levels of fleet
  management.
- [Limits and gaps](#limits-and-gaps) - **Reference:** What this first implementation deliberately leaves out.
- [Interfaces](#interfaces) - **Mandatory:** Requests, command-line parity, and the dashboard.

## Record and states

A relocation moves one existing instance to a different agent of the same workspace. A clone creates a new instance
of the same application and environment, with a copy of the source's files and volumes, on a chosen agent. Each is a
row in `instance_migrations`, identified by a UUID, and records the source instance, the target instance, both
agents, the source placement, the release to run at the destination, the author, the transfer, the stop and deploy
operations, and the final code and times.

| State | Meaning |
| --- | --- |
| `reserving` | The request exists. No work has begun |
| `stopping` | A relocation has queued a stop operation on the source agent. A clone creates its transfer here |
| `copying` | The source agent packs and sends the data through the transfer subsystem |
| `switching` | Reserved for the single placement transaction; the implementation moves from `copying` directly to `starting` |
| `starting` | The destination owns the deployment and starts the instance |
| `started` | A relocation's destination has started and waits for a person to accept it |
| `accepted` | Complete. A clone reaches this when its destination has started; a relocation when a person accepts it |
| `failed` | Ended without success. `code` says why and `message` describes the effect safely |
| `cancelled` | A person cancelled it before the placement switched |

A unique partial index allows one unfinished migration per source instance and one per target instance. A second
request for an instance with an open migration fails with `migration_active`. Terminal rows stay as history.

The server advances every open migration from its background loop and immediately after a request. Recovery reads
the same row, operation results, and transfer state as the first attempt, so restarting a server loses no step.

## One writer

A relocation never lets two machines run the same instance.

1. The request requires the source instance to be placed, reachable, not removed, and free of other open operations.
2. In `stopping`, the server sets the instance's desired state to stopped and queues an ordinary `stop` operation
   on the source agent. Only after that operation succeeds does `copying` begin. While the source is stopped, no new
   operation for it is created by this workflow.
3. After the verified copy is complete, one transaction in `switching` checks that the instance is still on the
   source agent at the same placement, checks the destination's capacity, changes the assignment to the destination
   and raises the placement generation. It creates the deployment operation at the new generation and records one
   `moved_data` row for the old placement. No other transaction can observe the instance owned by both.
4. The old agent learns of the new generation in its next report verdict. The fence carries `retain` for a
   relocation: the agent stops the application, records that it is fenced, and sets the old files and volumes aside
   under `moved/<instance>/<old placement>/`. It can never start or change that instance again without an operation
   of at least the new generation.
5. The destination receives the `deploy` operation with the new generation, renders the release over the copied
   site and data files, starts the application if it should run, and reports the result.

Every file change and operation for the instance fails during the stop and switch with `instance_moving` or
`instance_busy` because the open operation holds the instance. The source is stopped before the copy, so the copy is
the final pass and no second pass is needed for that stop.

Cancelling before the switch returns the source. The server cancels the transfer, ends queued work, restores
`desired_running`, and queues a `start` operation at the unchanged source placement. The source is usable again.

## Transfer passes and the bounded first implementation

A transfer between agents uses only the existing transfer core, so agents still accept no inbound connections. The
relay through the control plane is available and is the route the tree transfer executor currently accepts. Storage
and direct routes for tree transfers are not wired yet. A local storage profile is never needed for a move across
machines.

This first implementation is bounded and documented as such:

- **One stopped pass.** A relocation stops the source, then copies the whole tree as a single verified stream. It does
  not yet copy while running, then stop for a final incremental pass as `file-transfers.md` describes. The
  interruption therefore lasts for the whole copy. The format and states leave room for earlier passes later.
- **A verified stream, not a survey protocol.** The source agent walks the live files directory and every volume,
  writes a manifest with each entry's path, kind, size, mode, modification time and SHA-256 digest for files and its
  link target for symbolic links, then appends the file content. The manifest carries a list digest and the whole
  stream is a single transfer with parts, offsets, retries, relay, verification, and placement from the transfer core.
  This is a clearly bounded first implementation of directory trees rather than a survey and content exchange of
  individual files. Files are hashed during the survey and again as they are packed; a change between the two fails
  with `source_changed`. Packing is deterministic for unchanged input.
- **Resume.** The packed stream is written beside the transfer records under a temporary name and renamed only when
  complete. The transfer core resumes parts after a client, server, or agent restart. A restarted source agent reuses
  the finished spool; a restarted destination resumes its received file at the missing parts and unpacks only after
  verification. A partially unpacked staging directory is deleted and rebuilt from the verified stream.
- **Verification.** The destination verifies each part, the whole stream digest, the manifest list digest, and every
  file's digest while unpacking. Only then does it place the files and volumes under the transaction's placement
  permission. Modes and modification times are restored, symbolic links are recreated without being followed, and
  hard links become separate files. Sockets, pipes and devices are left out. The report names special files as not
  moved.
- **No incremental file reuse yet.** Unchanged-file optimisation, per-file history across passes, and a separate
  final survey are future work. Every move copies all bytes once while stopped.
- **Placement.** Files are staged under the destination agent's transfer directory, unpacked into a staging
  directory, then renamed into the instance's `files` directory and each volume directory. A destination that already
  holds files for the instance fails with `destination_exists` instead of overwriting them.

## Data at the source

The former machine keeps the old placement's files and volumes by default, including the instance's old release
state directory and every volume. They are separate from live data, so an instance that later returns to the same
machine cannot collide with or overwrite them.

- **Overview.** `GET /workspaces/{workspaceId}/retained-data` returns `items` for removed instances and `moved` for
  data left by relocations. Each moved entry names the instance and application, the agent and placement that hold
  it, whether files are present, each volume with its measured size, the file size when measured, when it was
  measured, and when the move was accepted. The dashboard shows the same list and sizes.
- **Measurement.** The source agent measures files and volumes when it sets them aside and reports them as `moved`
  in its regular report. The server updates only rows recorded by a switch, so an agent cannot invent an entry. If the
  agent is away, the last measurement and its time remain and sizes are shown as not measured.
- **Deleting.** `DELETE /workspaces/{workspaceId}/retained-data/{instanceId}` with `agentId` and `placement` queues a
  detached `erase` operation on the former agent. It needs `instance.control` and `file.write` for the instance's
  current scope. Before acceptance the request also needs `confirm=true`, otherwise it fails with
  `move_not_accepted`; deleting then removes any way back to the source. The former agent deletes only
  `moved/<instance>/<placement>/` of the placement that ended, never live data. Repeating a request while its erasure
  is open returns the same operation. The erasure operation is still an ordinary operation with a lease, attempt,
  results and evidence; it differs only in not requiring the instance to remain assigned to that agent, because a
  relocation has already moved it away.
- **Retention rule.** A workspace can set one whole number of days, from 1 to 3650, in `moved_data_retention`.
  There is no rule by default and no data expires automatically on the agent. The period counts from `accepted_at`
  of the move, so data of a move that was never accepted is never deleted by a rule. `GET` and `PUT`
  `/workspaces/{workspaceId}/retained-data/retention` read and change it; a null `days` removes it. Changing it needs
  `policy.manage` at the workspace root, is audited as `retention.updated`, and passes the control plane's
  administrative change gate when one is configured. `GET /retained-data/retention/preview?days=N` lists what a rule
  of N days would delete now and the bytes it would free, using the same condition as the background sweep. Each
  deletion that becomes due is queued as a detached erasure operation, so an agent that is offline deletes nothing on
  its own and the server repeats the sweep when it reconnects.

## Cloning

A clone copies the source's files and volumes to a new instance on a chosen agent. It never stops or fences the
source, and the source keeps running and writable. The copy is a point-in-time consistency attempt: if a file changes
while it is surveyed and packed, packing fails with `source_changed` and the clone fails without touching the source;
the operator can retry, ideally while the application is quiet. There is no application quiesce or snapshot yet.

- The new instance has its own UUID, the next ordinal in the application and environment, a name supplied by the
  caller or the source's name followed by `-clone`, the source's release unless another is named, the source's
  reservations, and placement 1 on the destination agent. The target's replica count rises by one so the reconciler
  treats the clone as a replica; while a clone is open its destination deployment is held back from ordinary
  reconciliation until the copy is complete.
- The source's `desired_running` decides by default whether the clone should start; `targetRunning` overrides it.
- Once the verified copy is placed, the server queues an ordinary `deploy` operation for the clone at its
  destination. The clone reaches `accepted` when that deployment succeeds. Its completion audit record names both
  the source and the clone. Verification of a clone is therefore the verified transfer plus a successful deployment
  on the destination.
- Cancelling a clone before its deployment is queued cancels the transfer, removes the clone from the target's
  replica count and marks the clone for removal. A clone whose deployment failed stays as a failed record and a
  stopped instance so the data and operation output can be inspected; it is not silently deleted.

## Failure and recovery

| When it fails | What the record and instances show | What the source can do |
| --- | --- | --- |
| Request refused (permission, busy, unplaced, capacity, same agent, agent cannot transfer) | No record, or a `failed` clone attempt before any data moved | Nothing changed |
| Source cannot be stopped or stop operation fails | `failed` with the operation's code; a start operation is queued if the source should run | Source remains or becomes usable at its unchanged placement |
| Transfer fails or is cancelled | `failed`; transfer ends and its partial files are deleted; source is restarted when it should run | Source is usable at its unchanged placement |
| Server restarts during any step | The open row is advanced again from operation and transfer state | Source stays stopped while copying if it was already stopped; the copy resumes and eventually succeeds or returns it |
| Destination capacity is insufficient at switch | `failed` before any switch; source is restarted | Source is usable; no split ownership |
| Switch transaction fails | Rolled back completely; same as a failed copy | Source is usable |
| Destination deployment fails after switch | `failed`; the instance belongs to the destination and stays stopped there; data at the source is retained | Destination data was copied; move it back with another relocation, or remove and recreate from a backup. The source's retained data is not live |
| Destination finishes starting | `started` for a relocation until accepted; `accepted` for a clone | Source retains its old data until deleted or the retention rule deletes it |
| Cancel after the switch | Refused with `migration_switched` | Move back with another relocation if needed |
| Source loses contact before switching | The transfer and stop wait; no switch happens without the source's stop result and the transfer | If the source is lost for good, cancel the migration if it is still open; the instance remains assigned to that agent until an operator declares the machine lost |
| Former agent never reports retention | The `moved_data` row exists with no size or report time | It is still listed with the source machine and can be deleted once the agent returns; nothing is deleted by guessing |

Audit records cover the request, the switch, the failed attempt with its code, the cancellation, acceptance, clone
completion, and each deletion. Agent evidence records fences and retained data with the same identity.

## Permissions, governance, and auditing

| Action | Permission |
| --- | --- |
| Request a relocation or clone | `instance.control` and `file.write` for the instance's application and environment |
| Read a migration or list them | `instance.read` anywhere the caller can see the instance |
| Accept a relocation | `instance.control` for the instance |
| Cancel before the switch | `instance.control` for the instance |
| Read moved data and preview a retention rule | `instance.read` anywhere in the workspace |
| Delete data left by a relocation | `instance.control` and `file.write` for the instance, plus `confirm` before acceptance |
| Change the moved-data retention rule | `policy.manage` at the workspace root |

A grant limited to one environment applies as everywhere else. A caller in another workspace receives `not_found`.
Nothing in a migration grants access to a new scope: a clone lives in the same application and environment as its
source, so every existing grant that reaches the source reaches the clone too, and the request itself is authorised
for that scope. Administrative changes such as the retention rule pass the configured governance gate and can be
subjected to approval policies. A relocation or clone is an operational action like a stop or deployment; it creates
no configuration revision and needs no deployment approval. The audit log records the migration and instance IDs and
agent IDs, never file contents or secrets. The transfer's own audit records follow the transfer purpose rules.

## Workspace, group, and instance

- **Instance.** Every operation, listing, acceptance, cancellation, deletion, and retention decision is available on
  one instance through the API, CLI, and instance page. The instance page shows open and past relocations and clones,
  offers Relocate and Clone by choosing a destination agent, and offers Accept and Cancel where permitted.
- **Group.** A group shows the migrations of its members through the workspace list filtered by the instance IDs the
  caller may read; the same records appear on every group that includes the instance. The group's retained-data view
  uses the same `GET /retained-data` response restricted by its members. There is no separate group record: one
  instance, one migration. Acting on many members is the bulk-operation workstream's responsibility; the integration
  point is the same `instance_migrations` creation and cancellation path for each target, with per-instance
  authorisation and a result for each. This workstream does not add a workspace- or group-wide bulk endpoint.
- **Workspace.** The workspace scope sees totals and all migrations and moved data the caller may read. The
  retention rule is a workspace setting. A relocation or clone is authorised per instance; belonging to a group or
  workspace gives nobody permission by itself.
- **Policies.** The only shared policy added here is the optional moved-data retention rule. It is a workspace
  setting, not a per-group policy; there is no exemption model yet because there is no policy object yet. Holds and
  protection from deletion that apply to an instance should refuse a relocation request; the current implementation
  checks open operations, placement, and capacity, and does not yet consult future hold policies. This is a gap to
  close when holds exist.
- **Counts.** Moved data totals are shown per entry and summed by the dashboard where shown; unknown sizes stay
  "not measured" and are never counted as zero. Migrations are counted per state for the records the caller can see.
- **Filters and indexes.** `GET /instance-migrations` filters by instance, kind, state, and cursor; the indexes
  `instance_migrations_workspace`, `instance_migrations_target_agent` and the active unique indexes serve them.
  Moved data is filtered by agent and instance; `moved_data_workspace`, `moved_data_agent` and the unique placement
  key serve those. The scale goals of `fleet-management.md` have not yet been measured for these endpoints.
- **Joining or leaving a group** changes who can see and act on an instance's migrations; it does not change any
  migration record or retention setting.

## Limits and gaps

This is a working, tested first implementation with deliberate bounds. Real two-agent integration tests in
`internal/control/relocation` run the control plane, the agent operation executor, the tree transfer executor, and
the HTTP relay together. They verify a relocation with one writer and one start at the destination, source restore
after a failed stop, clone without stopping the source, fence retention with measured listing, detached erasure
including one queued while the former agent was offline and resumed after restart, and retention-triggered deletion
by the real former agent. The removed-instance erasure and other agent operations also remain covered by their
existing tests.

- No copy-while-running pass, incremental reuse, or separate final survey; one verified stream carries the whole tree
  while the source is stopped.
- Tree transfer runs over the relay; the storage and direct routes for tree transfers are not wired in this change.
  Local storage is not required, and agents need no inbound access.
- The destination does not yet check every provider capability beyond the existing deployment checks; it checks agent
  transfer capability, capacity reservation, and provider through the ordinary deployment.
- Capacity is checked at switch against reported memory and CPU, but reserved ports are not reallocated for a new
  machine; a fixed port conflict stops the destination deployment and leaves the record failed.
- Retention rule changes do not yet propose an approval record of their own; they call the configured change gate.
- Bulk relocation across a group or workspace, machine draining, evacuation, and automatic retry after a failed copy
  are not implemented. Group and workspace views read the same per-instance records.

## Interfaces

All public requests are below `/api/v1/workspaces/{workspaceId}`.

| Request | Purpose |
| --- | --- |
| `GET /instance-migrations` | List relocations and clones, filtered by `instanceId`, `kind`, `state`, cursor, and limit |
| `POST /instance-migrations` | Request a relocation or clone; idempotency key supported |
| `GET /instance-migrations/{migrationId}` | Read one record and its progress |
| `POST /instance-migrations/{migrationId}/cancel` | Cancel before the switch |
| `POST /instance-migrations/{migrationId}/accept` | Accept a relocation after the destination has started |
| `GET /retained-data` | Removed-instance data in `items` and moved data in `moved` |
| `DELETE /retained-data/{instanceId}?agentId=&placement=&confirm=` | Delete data of a former placement |
| `GET /retained-data/retention`, `PUT /retained-data/retention` | Read or change the moved-data retention rule |
| `GET /retained-data/retention/preview?days=N` | Preview what a rule would delete now |

On the command line these are `runtime data relocate`, `runtime data clone`, `runtime data migrations`,
`runtime data migration`, `runtime data accept`, `runtime data cancel`, `runtime data retention get|set|preview`, and
`runtime data delete` with `--agent`, `--placement`, and `--confirm`. The dashboard uses the same requests on the
instance page and the retained-data page.

Agents receive no new request paths. A relocation or clone transfer is an ordinary transfer with purpose `relocate`
or `clone`; the only protocol additions are the retention flag on a fence, the `moved` list in a report, and the
`erase` placement payload of a detached erasure operation. Older agents do not advertise the transfer capability or
omit these fields, so the server refuses them for migrations with `agent_cannot_transfer` rather than guessing.
