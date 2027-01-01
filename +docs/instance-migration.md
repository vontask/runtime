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
- [Importing data of another system](#importing-data-of-another-system) - **Mandatory:** Bringing a directory of the
  machine into an instance, its passes, and the way back.
- [Workspace, group, and instance](#workspace-group-and-instance) - **Mandatory:** The three levels of fleet
  management.
- [Limits and gaps](#limits-and-gaps) - **Reference:** What this first implementation deliberately leaves out.
- [Interfaces](#interfaces) - **Mandatory:** Requests, command-line parity, and the dashboard.

## Record and states

A relocation moves one existing instance to a different agent of the same workspace. A clone creates a new instance
of the same application and environment, with a copy of the source's files and volumes, on a chosen agent. Each is a
row in `instance_migrations`, identified by a UUID, and records the source instance, the target instance, both
agents, the source placement, the release to run at the destination, the author, the first and final transfers, the
stop and deploy operations, the settling deadline, the verified list digest, entry count and total bytes, and the
final code and times.

| State | Meaning |
| --- | --- |
| `reserving` | The request exists. No work has begun |
| `copying` | A clone, or the initial pass of a relocation, packs and sends the data while the source runs or stays as it was |
| `stopping` | The initial copy is complete. A relocation has queued a quiescing stop operation on the source agent |
| `settling` | The source is stopped under a durable hold. The final incremental pass copies what changed and verifies both manifests |
| `switching` | Reserved for the single placement transaction; the implementation moves from `settling` directly to `starting` |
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
   An unfinished restore refuses it with `instance_busy`, an administrative hold with `instance_held`, and an instance
   that Pterodactyl or Pelican runs with `provider_unsupported`, because its files belong to the panel. A relocation
   keeps the instance's release, so it refuses a different `releaseId`.
2. In `copying`, the source agent surveys and packs the live files and every volume while the source keeps running
   and writable. The destination receives and verifies the stream into its own staging directory for this job. It
   does not place the staging directory into the destination instance paths yet. Changes after or during this pass
   are not authority for the destination.
3. When the initial pass is verified, the server checks holds and the destination's capacity again and waits for work
   that is still open on the instance. Only then does it read the instance's release and whether it runs, so a
   deployment finished during the copy is not undone by the move. It then enters `stopping`, sets the instance's desired
   state to stopped and queues an ordinary `stop` operation with `quiesce` on the source agent. The agent records a
   durable `held` mark before stopping, so a restart cannot start the application and file sessions cannot write it.
   From this moment until the switch, commands, deployments, removals, and file changes for the instance fail with
   `instance_moving` or `instance_busy`. Only after the stop operation succeeds does `settling` begin.
4. In `settling`, the server creates the final transfer with a deadline, 30 minutes by default and configurable with
   `RUNTIME_SETTLE_TIMEOUT`. The source lists everything anew, reuses content already verified by the destination,
   and carries only changed, new, or missing files. The destination applies changes inside the same staging tree,
   deletes entries absent from the final list only within that tree, restores modes and times, verifies every file
   and the complete manifest, and only then may commit. The final transfer has priority over earlier passes, and no
   new operation is created for the source.
5. After the verified final pass is complete, one transaction checks that the instance is still on the source agent at
   the same placement, is not held, and has no other open work, checks the destination's capacity, changes the
   assignment to the destination and raises the placement generation. It creates the deployment operation at the new
   generation, copies the verified list digest, entry count, and byte count into the record and audit log, and records
   one `moved_data` row for the old placement. No other transaction can observe the instance owned by both.
6. The old agent learns of the new generation in its next report verdict. The fence carries `retain` for a
   relocation: the agent stops the application, records that it is fenced, and sets the old files and volumes aside
   under `moved/<instance>/<old placement>/`. It can never start or change that instance again without an operation
   of at least the new generation.
7. The destination receives the `deploy` operation with the new generation, renders the release over the committed
   files and volumes, starts the application if it should run, and reports the result.

The instance keeps its UUID and its [server UUID](domain-model.md#server-uuid). Values that depend on the machine, such
as its address, location, and time zone, are resolved again by the deployment at the destination.

Cancelling before the switch returns the source. The server cancels the active transfer, ends queued work, and if the
stop had been queued, restores `desired_running` and queues a `start` operation at the unchanged source placement. A
start clears the durable hold. An instance that an administrative hold reached meanwhile returns without that start and
stays stopped. Cancelling during the initial pass before any stop leaves the running source alone and
creates no extra start. Cancelling after the switch is refused with `migration_switched`. The source is usable again.

## Transfer passes and the bounded first implementation

A transfer between agents uses only the existing transfer core, so agents still accept no inbound connections. The
relay through the control plane is available and is the route the tree transfer executor currently accepts. Storage
and direct routes for tree transfers are not wired yet. A local storage profile is never needed for a move across
machines.

Each relocation uses two passes of the same tree job, named by the migration ID. A clone uses one complete pass.

- **Initial pass while running.** The source agent walks the live files directory and every volume, writes a manifest
  with each entry's path, kind, size, mode, owner, modification time and SHA-256 digest for files and its link target
  for symbolic links, then appends every file's content. The whole stream is one transfer with parts, offsets, retries,
  relay, verification, and placement from the transfer core. Files are hashed during the survey and again as they
  are packed; a file that changes between the two fails with `source_changed`, and the operator can retry. Packing is
  deterministic for unchanged input. The destination unpacks into a staging directory for the job and keeps it after
  the first pass; it never commits that staging to live instance paths.
- **Stop confirmation.** The source application is stopped only after the first verified pass. The quiescing stop
  leaves a durable held mark on the source agent before the process stops. Recovery, crash policies, and a restarted
  agent keep it stopped; file changes and new operations are refused while it is held.
- **Final incremental pass.** The source agent surveys everything again and writes a complete manifest. A file whose
  path, kind, size, and digest equal a file from the previous manifest is marked `reuse`: its content is not sent.
  Changed, new, and missing files carry their full content. The destination deletes entries that the final manifest no
  longer contains only inside the job's staging directory, replaces changed files by writing a temporary file and
  renaming it, restores owners, modes, times, and links, then reads every reused file back and hashes it. It verifies
  the complete tree against the final manifest before committing. A reused file that is missing, damaged, or changed
  fails with `tree_invalid` rather than completing a partial copy. The final pass is a verified stream carrying a full
  manifest, not a separate per-file request protocol; the manifest list digest, entry count, and total bytes go into
  the transfer, the migration record, and the audit log.
- **Bounded settling.** The final pass has a deadline measured from the moment the stop is confirmed, 30 minutes by
  default. A final pass that does not finish by then, or that fails or is cancelled, returns the source: the server
  cancels the final transfer, marks the migration failed with `settling_timeout` or the transfer's code, clears the
  source stop desire, and queues a start at the unchanged source placement. The destination never receives the
  placement generation, and any staged data at the destination is not live.
- **One writer and placement.** Staging stays under the destination agent's transfer directory. Only a successful final
  pass (or a successful clone pass) commits by renaming the staged `files` directory and each staged volume into the
  destination instance paths, under the transfer's placement permission and before the destination starts. A destination
  that already holds files or a volume for the instance fails with `destination_exists` instead of overwriting them.
  Data that an abandoned move of the same instance placed there is the exception: a marker beside it records that no
  deployment has adopted it, and a later move may replace it. The split between initial staging and final commit
  prevents the destination from writing live instance paths while the source still runs.
- **Resume and source_changed.** The packed stream for each pass is written under a temporary name and renamed only
  when complete. The transfer core resumes parts after a client, server, or agent restart. A restarted source agent
  reuses the finished spool and its manifest for the job; a restarted destination resumes its received stream and
  applies a full pass by rebuilding staging from the verified stream. An incremental final pass applies idempotently
  inside staging and verifies the whole tree. A change during survey or packing fails that transfer with
  `source_changed`; before the stop such a failure leaves the running source alone, and after the stop it restores the
  source through the normal failure path.
- **Access.** Each entry, including the files directory and every volume root, carries its mode and its numeric owner
  and group. An application that runs as another user can therefore use its data after the move. Only an agent that runs
  as root can assign owners; any other agent leaves the files to its own user. Windows records no owners.
- **Verification limits.** Modes and modification times are restored, symbolic links are recreated without being
  followed, and hard links become separate files. Sockets, pipes and devices are left out. The report names special
  files as not moved. Windows filesystems do not preserve Unix permission bits; the content, kind, links, and list
  membership still verify there. Modification times are restored with filesystem precision on the destination.
- **Cleanup.** A committed final pass removes the destination job directory and a failed or cancelled final pass
  discards its staging. A successful initial pass keeps the destination staging for the final pass; if the migration
  is cancelled or fails before the final pass is ever claimed there, that hidden job directory remains and the agent
  removes abandoned job directories after seven days. It never holds live instance paths. The source keeps its small
  manifest for the job until the job finishes, and abandoned job directories are removed on the same seven-day rule.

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
  relocation has already moved it away. While the agent has not yet set the placement aside, the erasure fails with
  `moved_data_unsettled`, and the retention rule tries again after 15 seconds. It repeats any other
  failed erasure after five minutes.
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

A clone copies the source's files and volumes to a new instance on a chosen agent in one complete verified pass. It
never stops or fences the source, and the source keeps running and writable. The copy is a point-in-time consistency
attempt: if a file changes while it is surveyed and packed, packing fails with `source_changed` and the clone fails
without touching the source; the operator can retry, ideally while the application is quiet. There is no application
quiesce or snapshot yet.

- Protected policies that are limited to the source instance are copied for the new one, as described in
  `instance-sessions.md#protected-paths`, so that its copy of the data is as restricted as the original.
- The new instance has its own UUID, the next ordinal in the application and environment, a name supplied by the
  caller or the source's name followed by `-clone`, the source's release unless another is named, the source's
  reservations, and placement 1 on the destination agent. The target's replica count rises by one so the reconciler
  treats the clone as a replica; while a clone is open its destination deployment is held back from ordinary
  reconciliation until the copy is complete.
- The clone does not inherit the source's [server UUID](domain-model.md#server-uuid), because both run at once. Its
  application sees the clone's own UUID. Data that is keyed by the source's UUID, such as a folder with that name, has to
  be renamed by hand, and a licence for it does not cover the clone.
- Another `releaseId` must be a release of the same application and environment, and the caller needs the permission
  and approval that deploying it would need.
- A hold that reaches the clone before its deployment fails the clone with `instance_held`.
- The source's `desired_running` decides by default whether the clone should start; `targetRunning` overrides it.
- Once the verified copy is placed, the server queues an ordinary `deploy` operation for the clone at its
  destination. The clone reaches `accepted` when that deployment succeeds. Its completion audit record names both
  the source and the clone. Verification of a clone is therefore the verified transfer plus a successful deployment
  on the destination.
- Cancelling a clone before its deployment is queued cancels the transfer, removes the clone from the target's
  replica count and marks the clone for removal. A clone whose deployment failed stays as a failed record and a
  stopped instance so the data and operation output can be inspected; it is not silently deleted.

Data that an earlier restore replaced is not copied. It stays with the source's retained data and is deleted with it, and
the restore can no longer be undone, as [backups.md](backups.md#accepting-and-undoing) defines.

## Failure and recovery

| When it fails | What the record and instances show | What the source can do |
| --- | --- | --- |
| Request refused (permission, busy, unplaced, capacity, same agent, agent cannot transfer) | No record, or a `failed` clone attempt before any data moved | Nothing changed |
| Initial pass fails or is cancelled while the source runs | `failed` or `cancelled` with the transfer's code; the running source is left alone and no extra start is queued | Source remains running and writable at its unchanged placement |
| Source cannot be stopped or stop operation fails | `failed` with the operation's code; a start operation is queued if the source should run | Source becomes usable at its unchanged placement; the durable hold is cleared by the start |
| Final pass fails, is cancelled, or exceeds the settling deadline | `failed` with the transfer's code or `settling_timeout`; the final transfer is cancelled and staged destination data is not live; source is restarted when it should run | Source is usable at its unchanged placement; no split ownership |
| Server restarts during any step | The open row is advanced again from operation, transfer, and held state | The source stays stopped while settling if it was already stopped; the final pass resumes from its transfer state and eventually succeeds or returns it |
| Destination capacity is insufficient | `failed` with `insufficient_capacity`, before the source stops where that is already known, otherwise before the switch | Source keeps running or is restarted; no split ownership |
| A hold reaches the instance before the switch | `failed` with `instance_held` | Source keeps its placement and stays stopped until the hold is released |
| Switch transaction fails | Rolled back completely; same as a failed final pass | Source is usable |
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
Before the first transfer begins, the author's `file.write` permission is checked again. This is always the author of the
migration, whether a request or the background worker advances it. A migration whose author has lost the permission fails
with `forbidden`.
Nothing in a migration grants access to a new scope: a clone lives in the same application and environment as its
source, so every existing grant that reaches the source reaches the clone too, and the request itself is authorised
for that scope. Administrative changes such as the retention rule pass the configured governance gate and can be
subjected to approval policies. A relocation or clone is an operational action like a stop or deployment; it creates
no configuration revision and needs no deployment approval. The audit log records the migration and instance IDs and
agent IDs, never file contents or secrets. The transfer's own audit records follow the transfer purpose rules.

## Importing data of another system

An import brings a directory that already lies on an instance's machine into the instance, such as the server directory
that another panel's daemon manages there. Nothing crosses the network. It uses the manifest, the reuse of earlier
passes, and the verification of a [tree transfer](file-transfers.md#directory-trees), but copies file by file instead of
packing a stream, because a stream would need the space a third time and fails whenever a source in use changes.

### What the machine allows

`RUNTIME_IMPORT_ROOTS` in the agent's own configuration lists absolute directories, separated by commas. Without it, the
agent imports nothing and does not report the capability `data_import`. The control plane can name only a directory
strictly beneath a root, so it never gains a way to read other data on the machine. An agent refuses to start with a root
that overlaps its data directory.

The agent opens the source through the root, which confines every lookup, and never writes to it. A pass fails with
`source_refused` if the source holds a link that leads outside it, directly or through other links, or a socket, pipe, or
device. Excluding the entry is the way past it. Links within the source are kept as they are. A hard link becomes a file
of its own.

### Passes

| State | Meaning | Next |
| --- | --- | --- |
| `copying` | A pass copies what is missing. The source may be in use | `waiting` |
| `waiting` | No pass runs. `code` and `message` say why the last one failed, if it did | `copying`, `finishing`, `cancelling` |
| `finishing` | The final pass runs | `completed`, `waiting` |
| `completed` | The verified copy is the instance's data | |
| `cancelling` | The agent ends the pass and deletes the copy | `cancelled`, `completed` |
| `cancelled` | The instance has the data it had before | |

A copy pass trusts size and modification time. It leaves out whatever changes under it and reports the number as
`unsettled`. The final pass reads every file on both sides, copies what differs, deletes what the source no longer has,
writes everything to disk, verifies the whole tree, and then lists the source once more. If anything was written, created,
or deleted since the pass began, even with its size and time put back, it fails with `source_changed`. The comparison
includes the inode and its change time on Linux. On other systems it relies on size, mode, and modification time.

Runtime cannot know whether another system has stopped writing. The request for the final pass therefore has to carry
`sourceStopped: true`, and the audit log records who confirmed it.

### One consistent state

The copy is built in `<data>/instances/<instance-id>/imports/<import-id>`, and the instance keeps its own data until the
final pass has verified the copy. The exchange then uses the journal of a [backup restore](backups.md), so an agent that
is interrupted finishes or reverts it before anything else happens to the instance. The data that was replaced is deleted
last.

From the first pass until the import is completed or cancelled, the agent's own record blocks the instance. Starts,
deployments, and file changes fail with `instance_importing` on the agent and on the server, even after a hold has been
released or the agent has restarted. A rollout waits for the import. Stopping and removing stay possible, and removal
deletes the copy.

Files of the release stay Runtime's: the import skips them in the source, and the current ones are carried into the copy.
A source that has a folder where the release has a file, or the reverse, fails with `path_obstructed`.

Modes are kept. Every entry is given to the user that the application runs as: `owner` of the request, or `user` of the
workload, or the numeric user that the image names. An image that names its user by name needs `owner`, and the pass
fails with `owner_unknown` without it. An agent that does not run as root cannot assign owners and leaves the copy to
itself. It therefore accepts only an application that runs as root in its container or as the agent's own user. Any other
pass, including one whose `owner` is not the agent's own user, fails with `owner_unassignable` before anything is copied
or blocked. An agent on Windows records no owners and checks nothing.

### Which instances can receive data

The instance runs in native Docker, has a release, is stopped, and has no other work. It must never have started, or be
on [administrative hold](administrative-holds.md), so that nobody imports over an application in service by accident.
Data it already has is refused with `data_occupied` unless the request sets `replace`. The target is the live directory
or one volume that the release declares. The workload's `diskBytes`, the volume's size, and the machine's free space are
checked before a pass writes.

### Failure, retry, and cancellation

An interrupted or failed pass leaves the import in `waiting` and its copy in place, so the next one continues from there.
A repeated final pass whose first result was lost returns the same result. Cancelling ends a running pass, deletes the
copy, and unblocks the instance. If the verified copy had already taken its place, the import completes instead. An
import whose agent was revoked, or whose instance has left the machine, is cancelled in the record alone, because nothing
can reach the copy.

### Permissions and audit

Every change needs `instance.control` and `file.write` at the instance. Creating an import also needs `agent.manage` at
the workspace root, because the directory belongs to the machine and may hold anybody's data. Reading needs
`instance.read`. The audit log and the event stream record `instance.import_requested` with the path, patterns, and owner,
`instance.import_continued`, `instance.import_finish_requested`, `instance.import_cancelled`, and
`instance.import_completed` with the digest of the verified list. Each pass is an operation of kind `import` with its own
evidence, and its events show how far it has come.

### Limits

- An import takes one instance. No bulk mechanism starts imports, because each needs its own path.
- A pass occupies one of the agent's concurrent operations for as long as it runs.
- The machine needs room for a second copy, and with `replace` for the instance's old data until the end.
- The final pass reads the whole source and the whole copy, whatever the earlier passes did.
- Extended attributes, access control lists, and hard links are not kept.
- The dashboard shows an import only as an operation of the instance.

Tests cover the passes, the boundaries of the roots, injected interruptions, and ownership:
`internal/tree/mirror_test.go`, `internal/agent/importing_test.go`, `internal/control/fleet/intake_test.go`, and
`internal/control/relocation/import_test.go`. `TestDockerRunsOnImportedData` runs a container on the result.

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
  setting, not a per-group policy; there is no exemption model yet because there is no policy object yet.
  [Administrative holds](administrative-holds.md) refuse a request and end an open move before its switch. The
  retention rule leaves the data of a held instance alone until the hold ends.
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
the HTTP relay together. They verify a relocation that copies while the source runs and carries files changed, added,
and removed after the initial pass through the final incremental pass without restarting the source, with unchanged
content not sent again; one start at the destination; source restore after a failed stop; cancel during settling that
restores the source and leaves destination live paths empty; a final-pass timeout that restores the source; a
destination deployment failure after the switch that leaves the source stopped forever; clone without stopping the
source; fence retention with measured listing; detached erasure including one queued while the former agent was
offline and resumed after restart; and retention-triggered deletion by the real former agent. The removed-instance
erasure and other agent operations also remain covered by their existing tests.

- The final pass still surveys and hashes the whole source tree to build its full manifest; it saves network bytes by
  not carrying unchanged content, but it is not yet a separate per-file survey exchange or a metadata-only fast path
  where filesystem identity and times prove a file unchanged. The source agent therefore reads every file during the
  final survey and reads changed files again for packing.
- A successful initial pass keeps hidden destination staging for the final pass. If the migration is cancelled or
  fails before a final pass is claimed on the destination, that job directory is not actively deleted there and is
  removed by the agent's seven-day abandoned-job cleanup. It is never placed into live instance paths.
- Tree transfer runs over the relay; the storage and direct routes for tree transfers are not wired in this change.
  Local storage is not required, and agents need no inbound access.
- Windows filesystems do not preserve Unix permission bits; verification there checks kinds, links, sizes, digests,
  and manifest membership rather than Unix modes.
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
| `GET /data-imports` | List imports, filtered by `instanceId`, `state`, cursor, and limit |
| `POST /data-imports` | Import a directory of the machine and begin the first pass; idempotency key supported |
| `GET /data-imports/{importId}` | Read one import and the result of its last pass |
| `POST /data-imports/{importId}/copy` | Run another copy pass |
| `POST /data-imports/{importId}/finish` | Run the final pass, with `sourceStopped: true` |
| `POST /data-imports/{importId}/cancel` | Delete the copy and unblock the instance |
| `GET /retained-data` | Removed-instance data in `items` and moved data in `moved` |
| `DELETE /retained-data/{instanceId}?agentId=&placement=&confirm=` | Delete data of a former placement |
| `GET /retained-data/retention`, `PUT /retained-data/retention` | Read or change the moved-data retention rule |
| `GET /retained-data/retention/preview?days=N` | Preview what a rule would delete now |

On the command line these are `runtime data relocate`, `runtime data clone`, `runtime data migrations`,
`runtime data migration`, `runtime data accept`, `runtime data cancel`, `runtime data retention get|set|preview`, and
`runtime data delete` with `--agent`, `--placement`, and `--confirm`. Imports are
`runtime data import start|copy|finish|cancel|list|get`. The dashboard uses the same requests on the
instance page and the retained-data page.

Agents receive no new request paths. A relocation or clone transfer is an ordinary transfer with purpose `relocate`
or `clone`; tree pass transfers carry their job ID, pass name (`initial`, `final`, or `copy`), and commit flag in the
internal transfer details, and a relocation stop carries `quiesce`. The public record adds `settling`,
`finalTransferId`, `settleDeadline`, `listDigest`, `entries`, and `bytes`. The other protocol additions are the
retention flag on a fence, the `moved` list in a report, and the `erase` placement payload of a detached erasure
operation. Older agents do not advertise the transfer capability or omit these fields, so the server refuses them
for migrations with `agent_cannot_transfer` rather than guessing.
