# Backups

A backup is a verified `.tar.gz` archive of an instance's data plus a JSON Lines list of the files it contains, both kept as
objects of the `backups` purpose. [file-transfers.md](file-transfers.md) defines how their bytes travel, how they are
verified, and how backups imported from a panel differ. This guide owns the backup domain: policies, records, retention,
protection, restore, access, and the answers that [fleet-management.md](fleet-management.md#designing-a-capability)
requires.

## Annotated Contents

- [What exists](#what-exists) - **Mandatory:** Policies, exemptions, backups, restores, and batches.
- [Content](#content) - **Mandatory:** What is archived, what is left out, and what the list records.
- [Creating a backup](#creating-a-backup) - **Mandatory:** Transfers, running and stopped, verification, and failure.
- [Scheduled backups](#scheduled-backups) - **Mandatory:** Policy schedules, occurrences, missed runs, overlap, and previews.
- [Restoring](#restoring) - **Mandatory:** Staging, authority, swapping, acceptance, undo, and recovery.
- [Retention and protection](#retention-and-protection) - **Mandatory:** What may be deleted and what never is.
- [Storage profiles](#storage-profiles) - **Mandatory:** The `backups` purpose and local storage.
- [Fleet management](#fleet-management) - **Mandatory:** Workspace, group, instance, policies, exemptions, and bulk work.
- [Access and auditing](#access-and-auditing) - **Mandatory:** Permissions, isolation, and audit actions.
- [Interfaces](#interfaces) - **Mandatory:** Public API, CLI, dashboard, and events.
- [Panel backups](#panel-backups) - **Mandatory:** Ownership of external records.
- [Limits and unknowns](#limits-and-unknowns) - **Mandatory:** What is not promised yet.

## What exists

- **Backup policy.** A named rule attached to a workspace, a group, an application scope, or one instance. It selects
  content exclusions, how many backups and for how long they are kept, and whether backups it creates start protected.
  Every enabled policy that reaches an instance applies. A policy reached in several ways applies once. A policy may
  carry one optional schedule, described under [scheduled backups](#scheduled-backups).
- **Exemption.** Removes one instance from one policy without leaving the group. It records its author, a reason, and an
  optional end. Only a holder of `schedule.manage` at the policy's target may add or remove one, and every change is
  audited. An expired exemption stops applying at its end time and remains in history until removed.
- **Backup.** One archive and its list. The record names the instance, policy or manual origin, author, state, size,
  digests, storage location, selected volumes, whether it was taken from a running application, and whether it is
  protected. External backups have `owner: external` and are never selected by retention.
- **Restore.** One request to put a backup on an instance. It records the backup, target instance, staged transfers, the
  restore operation, state, acceptance, and undo. Replaced data stays on the machine until the undo window has ended.
- **Backup batch.** A bulk backup or restore with targets fixed when the batch is created. Every target gets one item
  with its own state and result.

Lists of backups are ordinary domain records. A backup shown on a group or in the workspace is the same record as the one
shown on the instance.

## Content

A backup archives the instance's live data directory, which is what the file provider exposes and what a container sees
as its files directory, together with every persistent volume of the instance. A volume is one real directory at
`volumes/<instance-id>/<name>` on the agent's data directory whose name is valid for a workload volume. Entries that are
links, files, or have names that are not valid volume names are not owned volumes and are never read. A selected volume
must be such a directory of the instance; otherwise the backup fails with `volume_invalid`. A volume taken over from a
removed instance or no longer named by a release still belongs to the instance and is therefore included by default.
Volumes are read without stopping the application unless the backup itself requests a stop.

- **Volume selection.** `volumes` on a backup creation request selects volume names. An absent or empty list takes every
  owned volume at the time of packing. A non-empty list records those names with the backup, passes them to its archive
  transfer, and makes the backup fail with `volume_invalid` if one is not owned by the instance.
- **Archive layout and collision handling.** Live files keep their paths at the root of the tar archive. Volume files are
  stored below the reserved archive prefix `.runtime-backup/volumes/<name>/<path>`, where `<path>` is relative to the
  volume. Live paths whose segments begin with `.runtime-` are always left out, so a live file can never occupy the
  volume prefix or redirect a volume path. Volume names are validated against the same pattern that workload volumes use,
  so a manifest cannot name another instance or escape the volumes directory. A restored archive cannot have a live path
  and a volume path for the same entry, because each archive member is matched against the list by both its volume
  identity and its path.
- **List format.** The list is JSON Lines. A file entry has `path` relative to the live directory or to the volume named
  by `volume`, which is absent for live files. It records size, permissions, modification time, the SHA-256 digest of the
  archived bytes, and `changed` when applicable. Every backed-up volume, including an empty one, has a declaration entry
  at the end of the list with `kind: "volume"` and `volume`, and no path, size or digest. Backups that contain only live
  files have neither volume declarations nor `volume` fields; they remain readable and restore only live files, leaving
  every volume on the target untouched.
- **Runtime-managed files.** Releases reproduce their files, including rendered files. Managed files are never stored in
  an archive. A rendered live path is named in the list with `rendered: true` and no digest. Volumes contain no managed
  or rendered files, and `rendered` is never set on a volume entry.
- **Reserved names.** Runtime temporary names beginning with `.runtime-` are never included in either live files or
  volumes.
- **Excluded paths.** The policy or request's `exclude` patterns. `*` matches within one path segment and `**` spans
  segments; a pattern naming a directory excludes everything below it. Patterns without a volume prefix apply only to
  live files. `volume:<name>/<pattern>` applies within that named volume, and `volume:<name>` or `volume:<name>/` excludes
  the whole volume's contents. Patterns for another volume do not affect a volume's entries.
- **Links and special files.** They are not followed in live files or volumes. Counted as skipped.

Each regular file is listed with path, optional volume, size, permissions, modification time, SHA-256 digest of the
archived bytes, and `changed` when the file changed while it was packed. A file that disappeared is omitted and counted.
The backup record says whether the instance was observed running (`running: true`) or stopped when it was created; the
desktop and JSON fields show both plainly. If a file or volume file changes while it is packed in a way the archive cannot
continue, the transfer fails with `source_changed` rather than storing a mixed copy. Live files and volumes are read in one
pass without a filesystem-wide snapshot, so a backup of a running application is not a point-in-time snapshot across
them.

Archives are packed on the agent in sections as [file-transfers.md](file-transfers.md#files-of-an-instance) defines, so
the machine needs no space for a whole copy and an interrupted upload continues. The list is packed beside the archive and
sent as a second object of its own after the archive verifies.

## Creating a backup

Creation is one record with two transfers of purpose `backups`, the archive first and the list second. The source is the
agent, the destination is an object in the storage profile assigned to `backups`. The server requests parts from the
agent through the relay, stores parts in the profile, reads the object back to verify the digest, and only then marks the
archive available. The list is verified the same way. Until both are available the backup is `creating`, `uploading`, or
`verifying`. Failure records `failed` with a stable code and removes the unfinished object.

- **Delegated quotas.** A backup counts against the applicable quotas described in
  [administrative-holds.md](administrative-holds.md#delegated-quotas). If the finished archive and list would exceed
  a `backup_bytes` limit, the backup fails with `quota_exceeded` instead of becoming available, releasing its count
  and bytes, and the refusal is audited.
- **Running versus stopped.** A backup taken while the application runs is marked `running`. Files that changed during
  packing are flagged or, when the archive cannot continue with a consistent version, fail with `source_changed`. A
  stopped backup uses the normal operation machinery to stop the instance, packs, and starts it again if it was running.
  An instance that cannot be stopped fails with its operation's code. Volumes are packed by the same archive pass, so a
  volume that changes mid-pack is detected the same way.
- **Resuming.** Every part, digest calculation, and object upload belongs to the transfer record, so another server
  continues an interrupted backup. The agent keeps sections until the transfer ends.
- **Wrong digest or damage.** A part mismatch is refused and sent again. A whole object whose digest differs from the
  agent's is rejected, deleted, and recorded as failed with `digest_mismatch`.
- **Lost connection.** The transfer waits with `participant_away`; nothing is marked available until verification
  succeeds.
- **Two servers.** Only the target claim holder writes each part to storage. Another request gets `transfer_busy` and
  retries; no part is written twice.
- **Permission withdrawn.** Every renewal and part rechecks `backup.create` in the author's name. Loss cancels the
  transfer with `forbidden` and fails the backup.
- **Insufficient space.** The agent reports `insufficient_space`; the backup waits if the transfer can continue later or
  fails with that code and leaves no object.

A backup records its origin in `source`: `manual`, `policy` for a scheduled backup, or `workflow` for a backup step. A
workflow backup is an ordinary backup: it is visible, protected, retained, restorable, and transferred through the same
path. A workflow step supplies a deterministic idempotency key derived from its run, step, instance, and attempt, so a
resumed run adopts the backup it already created and never creates a second one. The step waits until the backup reaches
`available` or `failed`, records the backup ID on its instance result, and fails with the backup's stable code when it
fails. It runs in the run author's name under the workflow authorisation rules in
[workflows.md](workflows.md#permission-and-governance).

## Scheduled backups

A backup policy may have one optional schedule. The schedule is a cron expression with a time zone, missed-run rule,
overlap rule, and next-run preview, using the same model as workflow schedules in
[workflows.md](workflows.md#schedules):

- The expression has five cron fields: minute, hour, day of month, month, and day of week. Values, ranges, lists, and
  steps are accepted; weekday 0 and 7 are Sunday. If both day-of-month and day-of-week are restricted, either matching
  day qualifies.
- The time zone is an IANA name such as `Australia/Brisbane` or `Europe/Berlin`. Zone data is embedded, so results do
  not depend on the host. A local time skipped by a daylight-saving jump does not run; a repeated local time runs once.
- The next-run preview lists coming occurrences in UTC as JSON timestamps, using the same calculation as the scheduler.
- A schedule row is enabled separately from its policy. A disabled schedule has no next run and is not examined. A
  disabled policy still advances its schedule without creating backups, and an instance exempted from the policy is
  skipped.
- An occurrence noticed within the grace period, one minute by default, runs late as normal. An occurrence noticed after
  the grace period is missed: `missedRun: skip` drops it and advances to the following occurrence; `missedRun: run_once`
  creates one catch-up occurrence and advances. Several occurrences that passed since the last look fold into that one
  decision.
- While an earlier scheduled backup of the same policy on an instance is still unfinished, the next occurrence follows
  `overlap`. `overlap: skip` records the occurrence as skipped with code `overlap_skipped` and creates no backup.
  `overlap: cancel` cancels the earlier unfinished scheduled backup with code `overlap_cancelled` and proceeds with the
  new occurrence. A cancellation of a transfer already handed to an agent stops them from continuing to store it.
- Each occurrence is recorded per policy, instance, and scheduled time in `backup_schedule_runs`, with its state, code,
  backup ID, and author. A unique constraint on the policy, instance, and occurrence and another on the backup record
  ensure that two servers can never create the same occurrence twice. A schedule row is locked while it is evaluated and
  its next run advances in the same transaction as the occurrence records.
- The scheduler runs on every server. It claims due schedule rows transactionally with `FOR UPDATE SKIP LOCKED`, creates
  bounded occurrence batches, and processes pending occurrence rows through claims. An interrupted server leaves pending
  rows that another server or a restarted server resumes; a backup created before the crash is adopted by its unique
  occurrence rather than duplicated.
- Scheduled backups use the ordinary creation path for each target instance. Their content exclusions and protection
  are the effective settings of the policies that reach the instance, their `source` is `policy`, their `policyId` is
  the schedule's policy, and their occurrence is recorded. Retention treats them like every other runtime backup.
- Every occurrence runs in the name of whoever last changed the schedule or its policy, so an edit never borrows the
  permissions of an earlier author. If that author's token has been revoked or expired, or the author
  has lost `backup.create` for the instance, the occurrence fails with `forbidden`; background work never gains
  permission from the schedule or policy. While the workspace is at its limit of unfinished backups, an occurrence waits
  instead of failing.

## Restoring

A restore downloads the archive and list from the `backups` profile into the target instance's agent staging area using
ordinary upload transfers, with the server as the sender. The archive digest and size are fixed from the backup record.
The manifest object's digest is verified too. The transfer resumes after restarts on either side.

Once both are staged, a restore operation is queued for the instance. The operation payload carries the backup's selected
volume names, so the agent can check that a selection is present in the list. The agent:

1. verifies the archive and list digest and size again on the machine;
2. parses and validates the list before writing anything: paths must be relative and unique within their scope, volume
   names must be valid, every volume file must belong to a declared volume, rendered entries cannot be volumes, and the
   combined entries and bytes must fit the operator's archive limits;
3. creates a staging directory beside the live data and another beside each target volume
   (`<name>.restore-<restoreId>`), and extracts the archive into them. Every archive member must match the list by volume
   and path; links, special files, traversal paths, reserved names, undeclared volumes, duplicate members and size or
   digest mismatches are refused. An empty declared volume gets an empty staging directory from its declaration. Rendered
   live entries may be absent from the archive by design;
4. preserves the current Runtime-managed files, including rendered ones, in the unpacked live tree; volumes have no
   managed files. Then it gives every entry the mode and the numeric owner and group recorded in the archive. An archive
   without them, such as a panel backup, takes those of the live entry at the same path, or otherwise of the live
   directory. The directory itself always keeps the access of the one it replaces. Only an agent that runs as root can
   assign owners, and Windows records none;
5. stops the application when its provider controls a process, and records that it must stay stopped;
6. writes a restore journal and swaps the live directory and every volume declared by the list, each by renames on its
   own filesystem. Existing live data becomes `files.replaced-<restoreId>` and each existing replaced volume becomes
   `<name>.replaced-<restoreId>` beside its volume.

Volumes that the list does not declare, including every volume during a live-only backup restore, are left exactly as
they are. A volume created, removed from the workload, taken over, or changed after the backup is treated as the target's
current volume of that name when the list declares it and is replaced by the restored version; its previous contents are
kept in the replaced directory like the live data. Restore itself never performs a volume takeover or removal.

The application is started again only if it was running before and the operation was queued with that intent, and only
after all swaps. The journal records the swap plan until the restore has been carried out. A failure during extraction or
before the journal removes only staging and the staged archive and list, leaving live data and volumes untouched. A failed
swap rolls back through the journal and removes the recovered staging. An interrupted swap is resumed from the journal
without extracting again, and a completion marker prevents a second swap. The marker lists what the restore put aside and
which of its files the release owned, and remains for as long as that data does. If the machine lacks space while
staging, the restore fails before anything is replaced; the failure is reported as `archive_invalid` when the archive
write fails.

A restore that fails after its swap began puts the original data back and starts an application that was running. If a
deployment created the live directory again meanwhile, the original stays in its replaced directory instead of
overwriting it. Accepting a failed restore that left data on the machine starts the undo window of that data. The agent
refuses to delete or undo with `restore_unfinished` while a journal still describes an unfinished swap.

### Authority at the swap

Preparing a restore can take hours, so the author's rights are checked once more immediately before step 5, the first
that the instance would notice. The agent asks for a permit in the renewal of its lease, and the server answers in the
transaction that extends the lease:

- The author's token must be usable, and the author must hold `backup.restore` at the instance and `backup.read` at the
  backup. Otherwise the operation fails with `forbidden`, which is audited as `denied`.
- A hold or a move that began meanwhile fails the operation with `instance_held` or `instance_moving`.
- After a refusal the agent deletes staging and the staged archive and list. The instance keeps its data and keeps
  running. If an earlier attempt had already stopped it, the agent starts it again.
- Without an answer nothing is stopped or swapped. The agent asks until its lease ends and then gives the attempt up.
  The staged files remain for the next attempt, which asks again.
- After a permit the swap finishes or rolls back whatever happens to the author's rights. Recovery after a restart
  completes a journal without asking, because stopping halfway would be worse than either result.

The same check guards undoing a restore and deleting its replaced data, where only `backup.restore` is needed. Deletion at
the end of the undo window belongs to the system and has no author to check. A batch creates ordinary restores and is
therefore covered. Workflows have no restore step. An agent that cannot ask lacks the capability `restore_undo`, and the
server refuses its restores with `agent_unsupported`. Restores that were already queued for it wait for its update.

### Accepting and undoing

Until a restore is accepted, the data it replaced stays on the machine without a limit. `POST
/restores/{restoreId}/accept` ends the review and starts the undo window, which is 7 days unless the server sets
`RUNTIME_RESTORE_RETENTION` to another time between `1h` and `8760h`. `undoUntil` shows the end of the window. It is fixed
at acceptance, so a changed setting affects only later ones.

`POST /restores/{restoreId}/undo` puts the replaced data back, both before acceptance and within the window. It needs a
reason of 1 to 500 characters for the audit log. The undo is an operation of its own: the restore is `undoing` until it
has ended and then `undone`. The agent asks for a permit, stops the application, writes a journal, exchanges the live
directory and every restored volume by renames, and starts the application again if it should run. Recovery completes an
interrupted exchange, and a failed one is rolled back, which returns the restore to its earlier state with a `code`.

**Nothing written since the restore is destroyed.** The undo puts that data aside in the same places and the restore
reports `dataKept` and `keptUntil` for a full window from the undo. Runtime does not put it back: an undone restore cannot
be undone again. An operator can still copy it on the machine.

**Files of a release stay those of the current release.** A deployment after the restore is no obstacle. Before the
exchange, the agent replaces the release-owned files in the kept data with those of the live directory, so the instance
runs the release that Runtime believes it runs. Only data that no release owns returns to its earlier state.

Undo is refused when the exchange could be wrong:

| Code | Reason |
| --- | --- |
| `restore_not_ready` | The restore has not finished, or never replaced anything |
| `restore_undoing`, `restore_undone` | It is being undone, or has been |
| `restore_data_deleted` | The replaced data has been deleted, or its deletion has been requested |
| `undo_expired` | The undo window has ended |
| `undo_unavailable` | The restore was carried out before Runtime could undo one |
| `restore_moved` | The instance has moved to another machine since |
| `restore_superseded` | A later restore that still applies, a reinstall, a volume takeover from or to the instance, or a deployment that ran an installation or upgrade procedure changed the data |
| `instance_held`, `instance_moving`, `instance_removing`, `instance_busy` | A hold, a move, the removal, or another operation |
| `agent_unsupported` | The agent lacks `restore_undo` |

A procedure counts because it may have converted data that the current release cannot read in its earlier form. An
application that converts its own data when it starts cannot be recognised, which the operator has to consider. Later
restores are undone in reverse order.

### Deleting replaced data

At the end of the window the server queues an operation that deletes the data, with the completion marker and any leftover
staging. `DELETE /restores/{restoreId}/data` requests the same earlier, for an accepted, undone, or failed restore. An
unaccepted one answers `restore_not_ready`, since its only way back would disappear during the review.

- The marker is deleted first, so an interrupted deletion can never be taken for data that could be put back. Repeating a
  deletion succeeds.
- `dataDeleting` is true from the request until the agent has confirmed the deletion, and `dataDeletedAt` records it. A
  machine that is away deletes the data once it returns.
- A hold, a move, or another operation postpones the deletion. The server tries again five minutes later.
- Undo and deletion lock the same rows. Whichever comes second is refused, also on another server.

Removing an instance deletes its replaced data with the rest. After a relocation the data stays with the former copy and
is deleted together with it; the restore then reports `dataKept: false`. Until it is deleted, replaced data counts
towards `backup_bytes` with the size of the restored archive and list, as the size of the directories is not measured.

A restore and a relocation exclude each other until the relocation has switched: the one that comes second is refused
with `instance_moving` or `instance_busy`. A backup that makes no progress for 24 hours fails with `backup_stalled`.

## Retention

Retention is evaluated for each instance and its policies.

- A runtime-owned backup is kept while it is younger than the strictest applicable `retention_days` or within the largest
  applicable `retention_count` newest available backups for that instance. When several policies reach an instance, all
  add work, so keeping the union of their rules means one policy cannot delete what another expects to keep. The most
  protective values therefore win: the longest day count and the largest count. When no enabled policy reaches an
  instance, the defaults are 30 days and 10 newest backups.
- A backup that is `protected` is never deleted by retention, by deleting its policy, or by ordinary deletion. It must be
  unprotected first, which needs `backup.delete` and is audited.
- External backups are ignored by retention completely. Runtime never deletes their original archive. Deleting an
  external record deletes only the record.
- Deletion removes the stored archive and manifest objects first, then the record, and writes `backup.deleted` with the
  actor and reason. A protected backup answers `backup_protected`.
- Failed or unfinished backups are removed after 30 days along with any unfinished object they left.
- The daily retention sweep is safe to run on every server: each deletion claims its row in a transaction and repeats the
  object deletion until it is confirmed.

## Storage profiles

Backups use the purpose `backups` and use the same profile rules as every other object: a local directory or an
S3-compatible bucket, separate credentials by purpose, keys under `<prefix>/backups/<workspace>/`, and location records
that refuse a moved profile until accepted. No part of backup or restore requires object storage; a local filesystem
profile works on several machines when the directory is shared or the server is the single control plane. The database
records each object's profile, key, size, and digest, and the backup retention query is the `backups` purpose's source of
truth for `storage check`.

Creation and restoration fail with `storage_missing` when the assigned profile has no `backups` credentials, and fail
without writing anything when the profile has moved or is unavailable. A profile used as the source of an imported panel
backup is read through the `imports` purpose, which permits only listing and reading. It is either a profile that the
operator lets the workspace use or an [import profile of the workspace](file-transfers.md#import-profiles), and the
workspace of the backup decides which one a reference means. An external backup keeps the import profile of its
workspace from being deleted until the backup is handed over or its record is deleted. A local profile cannot be an
import source, and a profile with only `backups` credentials cannot be used as one. A handover writes only to a profile
with `backups` credentials, either the assigned profile or the one named in its request.

## Fleet management

- **Workspace.** Shows coverage of every visible instance, failures first, available backup count, protection, storage
  used, policies, and batches. A workspace-level policy applies to every instance in the workspace through the resolver.
  Bulk backup and restore can target the whole workspace.
- **Group or application scope.** Shows the same picture for instances that live in or are included in it, and lets an
  operator create policies on it, back up all its instances, restore a backup to its instances, and see exemptions. A
  group policy reaches instances through the resolver below. Access still comes from grants: seeing a group gives no
  permission to back up its members.
- **Instance.** Shows its backups, which policies reach it and from where, active exemptions, protection, restore
  history, and actions to create, protect, restore, and delete.

**Policy targets and included groups.** The base commit has the scope tree but not the included-groups graph. Policy and
batch targets are therefore resolved through one small interface:

```go
type Resolver interface {
    Instances(ctx context.Context, source database.Source, workspace uuid.UUID, scope uuid.UUID) ([]InstanceRef, error)
}
```

The default resolver walks the scope tree as it exists now (a scope covers applications beneath it through lineage).
When included members land, replacing this resolver adds them in one place; no policy, batch, or API code changes. Every
list or batch response records the resolved sets at the moment of the request, and batches store their targets fixed.

- **Joining or leaving.** A policy on a group starts applying to a new member at its next evaluation and appears in that
  instance's effective policies. Leaving stops it; backups already created remain with the instance and are subject to
  the remaining applicable policies. An exemption belongs to one policy and one instance and ends when the instance
  leaves, because the policy no longer applies.
- **Bulk backup and restore.** A batch fixes its targets at creation: explicit instance IDs, a scope (workspace, group,
  or application) resolved once, or both. Each instance is authorised by itself; a caller lacking permission for one
  gets a `refused` item for it while the others proceed unless `allOrNothing` is set. Running batches take turns, so one
  that cannot finish does not delay the others. Every item ends `succeeded`, `failed`, `refused`, `skipped`, or
  `cancelled`. A failed item can be retried without repeating successful ones. A retry runs in the caller's name and
  needs the permission at every unfinished target. An item records its backup or restore in the transaction that creates
  it, so the batch survives restarts. A caller sees only the targets they may read.
- **Preview.** Before saving a policy, a preview reports the instances that gain or lose it, taking existing exemptions
  and other policies into account. Updating a policy shows the same difference.

## Access and auditing

| Action | Permission |
| --- | --- |
| List and read backups, policies, restores, batches | `backup.read` at the instance's scope, or on any scope that contains it |
| Create a backup, create a batch of backups | `backup.create` for each instance |
| Import or refresh a panel backup | `backup.create` for the instance that receives the record |
| Restore a backup, accept a restore | `backup.restore` at the target instance, and `backup.read` at the backup |
| Undo a restore, delete the data it replaced | `backup.restore` at the instance |
| Delete or unprotect a backup, delete an external record, hand over an external backup | `backup.delete` |
| Protect a backup | `backup.delete` |
| Create, change, or delete a policy or exemption, preview a policy | `schedule.manage` at the policy target, and `backup.read` there |
| Read a policy schedule, preview its next runs | `backup.read` at the policy target |
| Set, change, or remove a policy schedule | `schedule.manage` at the policy target, and `backup.read` there |

Each request authorises against the instance's application and environment, so environment-limited grants work and a
grant at one application cannot reach another. A backup whose instance and backup are in another workspace is
`not_found`. Rows carry the workspace constraint in the database, and queries always filter by workspace. Background work
runs in the author's name and stops with `forbidden` when the author's permission or token ends.

Audit actions: `backup.policy_created`, `backup.policy_updated`, `backup.policy_deleted`, `backup.exemption_added`,
`backup.exemption_removed`, `backup.schedule_created`, `backup.schedule_updated`, `backup.schedule_deleted`,
`backup.schedule_skipped`, `backup.schedule_failed`, `backup.created`, `backup.completed`, `backup.failed`,
`backup.deleted`, `backup.imported`, `backup.handed_over`, `backup.protected`, `backup.unprotected`,
`backup.restore_requested`, `backup.restore_staged`,
`backup.restoring`, `backup.restored`, `backup.restore_failed`, `backup.restore_accepted`, `backup.restore_undo_requested`,
`backup.restore_undone`, `backup.restore_undo_failed`, `backup.restore_deletion_requested`,
`backup.restore_data_deleted`, `backup.restore_deletion_failed`,
`backup.batch_created`, `backup.batch_retried`, `backup.batch_finished`, `backup.policy_previewed`. Failed and denied
actions carry their code and never carry file contents or credentials. Events of the workspace announce state changes: `backup.changed`, `backup.restore_changed`.

## Interfaces

Everything is below `/api/v1/workspaces/{workspaceId}`.

| Request | Purpose |
| --- | --- |
| `GET/POST /backup-policies`, `GET/PUT/DELETE /backup-policies/{policyId}` | Shared backup policies |
| `POST /backup-policies/preview` | Coverage gained or lost by a proposed policy |
| `GET/PUT/DELETE /backup-policies/{policyId}/schedule` | A policy's optional schedule |
| `GET /backup-policies/{policyId}/schedule/next-runs` | Next scheduled occurrences in UTC |
| `GET/POST /backup-policies/{policyId}/exemptions`, `DELETE .../{exemptionId}` | Exemptions |
| `GET /backups`, `GET /backups/summary` | Backups and counts, filtered by instance, scope, state, protection |
| `POST /backups`, `POST /instances/{instanceId}/backups` | Create one backup |
| `GET /backups/{backupId}` | One backup |
| `DELETE /backups/{backupId}` | Delete unless protected |
| `POST /backups/{backupId}/protect` | Set or clear protection |
| `POST /backups/{backupId}/restore` | Restore to the same or another instance |
| `GET /restores`, `GET /restores/{restoreId}`, `POST /restores/{restoreId}/accept` | Restore records and acceptance |
| `POST /restores/{restoreId}/undo` | Put the replaced data back |
| `DELETE /restores/{restoreId}/data` | Delete the data that a restore or its undo put aside |
| `GET /backup-batches`, `GET /backup-batches/{batchId}`, `POST /backup-batches/{batchId}/retry` | Bulk work and retries |
| `POST /backups/imports` | Import or refresh an external panel backup by reference |
| `POST /backups/{backupId}/handover` | Copy an external panel backup into Runtime backup storage |

On the command line: `runtime backup policies ...` including `runtime backup policies schedule get|set|delete|next`,
`runtime backup list|show|create|delete|protect|restore|import|handover|restores|accept|undo`,
`runtime backup delete-replaced`, and `runtime backup batch ...`.
`runtime backup create` accepts `--volume` repeatedly; leaving it empty includes every owned volume. Backup creation
requests accept `volumes`, and a backup record reports the selection as `volumes`. `backup import` takes the instance,
panel, panel backup and server identifiers, recorded name, size, checksum and completion time, and the import profile and
archive key. `backup restore --confirm-unverified` confirms an external archive whose panel recorded no checksum. The
dashboard has a Backups area and instance, group, and workspace views using the same records, including a policy's
schedule and next run, the volume field when creating a backup, the selected volumes on a backup, and import and handover
controls. Restores show what is kept and until when, with undo and early deletion behind a confirmation. In MCP,
`manage_backup` has the actions `undo` and `delete-replaced`. The dashboard never sends one request per instance to
imitate a batch.

## Panel backups

An imported Pterodactyl or Pelican backup is recorded with `source: import`, `owner: external`, its panel metadata,
original archive reference, and checksum as [file-transfers.md](file-transfers.md#backups-of-a-panel) defines. Importing
the same panel backup again updates the same record and never creates a second one; if the record has already been
handed over, only its panel metadata is refreshed and Runtime ownership is kept.

- **States.** A verified import is `available`. An archive the import profile cannot find is recorded as `missing` with
  `backup_missing`, and can be imported again when the archive appears. An archive in a storage class that must be
  requested first is refused with that source's error until the store can read it; an existing `archived` record cannot
  be restored. Restoring a missing or archived record returns its code.
- **Verification.** The import reads the archive once within the operator's archive limits. It checks the recorded size
  and the recorded `sha1:` or `sha256:` checksum, calculates the archive's SHA-256 digest, and derives a Runtime file list
  from the regular files in the archive. `.pelicanconfig` is ignored. Links, special files, unsafe or repeated paths,
  and damaged archives fail with `archive_invalid`; a different checksum fails with `digest_mismatch`; a different size
  fails with `size_mismatch`. A backup whose panel record has no checksum can be imported but restoring it requires
  `confirmUnverified: true`, otherwise the restore is refused with `backup_unverified`.
- **Restoration without a copy.** A restore of an external backup reads the original archive directly from its import
  profile. The archive's SHA-256 digest and size are verified before staging, and the file list is derived again from the
  archive and compared with the digest saved at import. Nothing is written to the import profile.
- **Handover.** `POST /backups/{backupId}/handover` copies a verified external backup into a profile with `backups`
  credentials, assigned by default or named in the request. It needs `backup.delete` at the backup's instance. The copy
  writes new archive and manifest objects under the backups purpose, verifies the archive's digest and size and the
  derived manifest's digest and size, then atomically changes the record to `owner: runtime`. The original archive
  stays where it is and is recorded as `originalProfile`. A panel-locked backup stays protected, and the record keeps
  its panel metadata. If the source changes during the copy the request fails with `backup_changed` and leaves no
  partial objects. A backup already owned by Runtime answers `backup_not_external`.
- **Deletion.** Deleting an external record deletes only that record; the panel's original archive is never removed.
  After a handover, deletion removes Runtime's copied archive and manifest objects and leaves the panel's original
  archive untouched.

## Limits and unknowns

- Live files and volumes share one archive and one set of `RUNTIME_ARCHIVE_ENTRIES` and `RUNTIME_ARCHIVE_BYTES` limits.
  A backup whose combined content exceeds either limit fails, and a restore of one fails with `archive_invalid`. There
  are no separate per-volume limits, no filesystem-wide snapshot, and no incremental or deduplicated storage.
- A creation request selects at most 16 volumes, matching the workload volume limit. Selected volumes are packed and
  restored as one unit; they cannot be restored individually from one backup.
- Panel backup import works by explicit reference to an archive in an `imports` profile. Listing backups through the
  panel API, discovering archives in a Wings machine's local backup directory, and automatically marking an archive as
  `archived` in a remote storage class are not implemented yet. Panel backups have no volume declarations and restore as
  live-only archives.
- An archive containing links, hard links, special files, or paths outside the archive cannot be verified or restored
  safely and is refused. Panel archives that omit empty folders restore correctly because the missing folders are
  created for the files they contain.
- `running` is known from how the archive was taken. The byte count shown during creation comes from the transfer record;
  a total of zero means nothing has been verified yet and is never presented as an empty backup.
- Undo restores files and volumes. It does not reach datastores, and it does not reverse what the application did
  elsewhere.
- Storage used sums verified archive and list sizes. Unknown size, unavailable storage, and instances without a visible
  backup are reported separately by the summary rather than as zero.
