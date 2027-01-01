# Deployment Integrity

An agent prepares a complete release beside the application, verifies it, and only then changes live files. An
interruption at any point leaves either the previous release or a promotion that can be finished.

## Annotated Contents

- [Instance layout](#instance-layout) - **Mandatory:** Where live files and Runtime's own state are kept.
- [Preparation](#preparation) - **Mandatory:** Everything that must be true before promotion.
- [Procedures](#procedures) - **Mandatory:** How installations and upgrades run, repeat, and fail.
- [Promotion](#promotion) - **Mandatory:** The journalled order of live changes.
- [Supplied directories](#supplied-directories) - **Mandatory:** Live files whose location a provider chooses.
- [Ownership](#ownership) - **Mandatory:** Which files Runtime may replace or delete.
- [Recovery and rollback](#recovery-and-rollback) - **Mandatory:** What happens after a crash or a failed start.
- [Retention](#retention) - **Mandatory:** When removed instances and old rendered files are erased.
- [Filesystem guarantees](#filesystem-guarantees) - **Reference:** What atomicity is and is not provided.

## Instance layout

```text
<data>/instances/<instance-id>/files     live files, mounted into the application
<data>/instances/<instance-id>/state     trees, journal, and state, never visible to the application
<data>/volumes/<instance-id>/<name>      volumes, which no deployment or removal changes
```

`state` sits beside `files` so an application cannot alter the evidence used to recover it. Both share one filesystem
because renames between them must be atomic. The data directory admits only the agent's account, so nobody else on the
machine can reach files containing substituted secrets. Inside the container every user can read and change `files`.

## Preparation

1. Download each referenced object to a temporary file, verify its SHA-256 digest and size, and rename it into the
   cache. An interrupted asset is resumed instead, as `asset-storage.md` describes. If the release would not fit on the
   disk, nothing is downloaded.
2. Write the complete tree into a new staging directory and substitute variables.
3. Record the digest, size, and mode of every rendered file in a tree manifest.
4. Keep a copy of every template in the tree, with the position of each substitution and whether it is secret, but
   never its value. Loop needs both for as long as the tree exists, and the cache may evict the original.
5. Flush the tree to disk and write a `READY` marker containing the manifest digest.

A tree without a valid `READY` marker is never promoted and is deleted on recovery. A tree is reused only when its
release, variable inputs, host ports, and renderer version match and all of its files still match the manifest. Of the
values the agent supplies, only those the content refers to count. A tree from before positions were recorded is still
reused, because its files would not differ. Timestamps are never evidence that a file is
unchanged.

## Procedures

A workload can define two programs that run to their end in containers of their own, with their own image, command,
user, environment, limits, and `timeoutSeconds`, which is 1,800 by default. Such a container has the same isolation as
the application and is removed afterwards. The workload's image, user when the procedure uses the workload's image,
mount, and limits apply when the procedure omits them.

- **Command.** A procedure with a `script` runs it through the shell named by `command` plus its options, which
  default to `/bin/sh`. A procedure without a `script` runs `command` as its program and arguments, replacing the
  image's entry point. A procedure needs a `script` or a non-empty `command` whose first argument is a program.
- **User.** `user` is a non-negative numeric user, or a user and group joined by a colon, such as `1000` or
  `1000:1001`. Names are refused because only the image could resolve them. An omitted user follows the workload's user
  when the procedure uses the workload's image, and otherwise keeps the image's own user, which is root for the images
  of both panels and the shipped templates. Imported Eggs run as root explicitly.
- **CPU limit.** `limits.cpuMillis` is the most processor time the procedure may use in millicores, in the same unit
  and with the same minimum of `10` as a workload limit. The dashboard accepts cores and writes millicores. A limit of
  `0` leaves the procedure's limits to come from the workload; when any limit is set for a procedure, that object
  replaces the workload's limits for its container. The other limits apply as they do to an application: disk only for
  an installation, and no disk weight. The agent refuses a CPU limit above the machine's capacity before it creates
  the container.

**`install`** produces the application's own files, such as a server's JAR, in a new and empty directory.

- It runs during preparation, while the previous release keeps running.
- Only when it has exited with code zero, within its time and disk limits, is the result sealed with the digest of every
  file. A failed, interrupted, or cancelled run is deleted as a whole and never promoted, so an instance cannot start
  half installed.
- The result is reused while the procedure and its values stay the same. A change to its image, script, or environment
  leads to a new run. The `reinstall` command asks for one with an unchanged procedure.
- Installed files are promoted before those of the release, which win where both have a path. The application may change
  its installed files afterwards. They are not reported as drifted, and are replaced only by another installation.

**`upgrade`** changes live data, such as a database schema. It runs once for each content of a release, after promotion
and before the first start, with the application stopped and its volumes mounted. If the agent restarts meanwhile, the
container keeps running and the next attempt waits for it. If its outcome cannot be determined, the operation fails
unless the procedure is marked `repeatable`. A failed upgrade restores the previous files like a failed start, but
Runtime cannot undo what the program did to data.

The output of both is recorded with the operation while they run, with secret values replaced. The first 60 parts of up
to 2,000 bytes are kept, then only the end. Each event is marked as coming from its procedure, naming the procedure and
its phase: `started`, `output`, `succeeded`, or `failed` with the failure code. That marker distinguishes procedure
output from deployment progress and lifecycle hook output in the public API and dashboard.

| Code | Meaning |
| --- | --- |
| `install_failed`, `upgrade_failed` | The program exited with another code, or reached its memory limit |
| `procedure_timed_out` | It did not finish in time |
| `limit_exceeded` | An installation wrote more than `diskBytes` allows |

## Promotion

The application is stopped first unless the workload declares that files may change while it runs, or the deployment is
live as `deployment-rollouts.md` defines. Recovery and rollback of a live deployment do not stop it either. If the release has a
`drain` hook, it runs before the stop, once staging has finished. The stop must also
prevent the provider from restarting it before promotion ends. The `files` provider cannot stop anything, so choosing it
accepts live promotion.

1. Write the journal, naming the incoming and outgoing trees, and flush it.
2. Delete files owned by the outgoing tree that the incoming tree does not contain, along with directories left empty.
3. Copy each differing file to a temporary name in its destination directory, flush it, and rename it into place. A file
   that already has the right content is not written and keeps its modification time.
4. Create the directory `.runtime` among the live files if it is missing. Its absence later shows that they were wiped
   or replaced as a whole. No release, listing, or archive contains it.
5. Write `COMPLETE`, make the incoming tree active, and remove the journal.

Every step can be repeated, so recovery reruns the whole sequence.

## Supplied directories

A provider may decide where the live files are, as a panel does. Staged trees, backups, and the journal then stay in the
agent's data directory, and only the live files are elsewhere:

- The directory must exist. The agent never creates it, and refuses to work unless it runs as root or as the directory's
  owner.
- Each staged file gets the owner of the directory, and a mode without access for others, before it replaces a live file.
- Both filesystems must have room for the changed files.
- The provider prevents others from starting the application from the stop until the start. Recovery releases an
  instance only after its files are consistent.
- A removal moves the files into the agent's data directory before the provider deletes the original. Links are moved
  and never followed. An interrupted move is repeated.

## Ownership

Runtime owns exactly the paths in the active tree manifest. It never deletes any other path, so worlds, databases,
logs, and generated files survive every deployment and rollback.

A path that a release introduces may already exist with different content. Before replacing it, or a managed file that
was edited since the last promotion, Runtime copies the live content to a bounded backup area and reports the path as
drifted. The same applies before deleting an owned file that was edited. Drift found by Loop follows the policy in
`change-governance.md`. Promotion never writes through a symbolic link and refuses a destination whose parent resolves
outside `files`.

People can change live files through sessions, including owned ones under the conditions in `instance-sessions.md`. Such
a change never alters the manifest, so the file counts as drifted. It takes the instance while files are put in place
and therefore cannot overlap with a promotion.

A single drifted file can also be restored without a promotion. The same rules for links and backups apply, and the
backups count towards the same limits. Immediately before the rename, the live file is compared with its backup again.
If it changed meanwhile, the newer content is backed up too, and after four such attempts the file is left as it is. A
restoration needs no journal, because each file is replaced as a whole. Recovery deletes what an interrupted one left
beside its destination.

## Recovery and rollback

On start, before claiming work, the agent looks for a journal. If the incoming tree is `READY` and verifies, promotion
runs again. Otherwise the outgoing tree is promoted back. If neither verifies, the instance is reported as `damaged` and
is not started.

Before stopping an application the agent records which tree it is about to promote. If it is interrupted between the
stop and the journal, it promotes that tree on start instead of briefly starting the old release. The operation was
authorised when it began. If the tree can no longer be promoted, the previous release starts.

A release becomes last known good after its instance passes readiness. If a deployment fails to start or become ready,
the agent promotes the last known good tree, starts it, and reports the operation as failed with the rollback result.
A first deployment has nothing to roll back to, so its instance is left stopped.

Pruning by count keeps the active, previous, and last known good trees.

## Retention

Both periods in this table are agent settings, and either may be `never`.

| What | Default | Counted from |
| --- | --- | --- |
| Files of a removed instance | 30 days | Its removal |
| Release trees, and backups of rendered files, that no rollback needs | 7 days | Their creation |

Volumes are not on this list. They are kept until somebody asks for their deletion, as `agent-protocol.md` describes.
That request also deletes the files of the removed instance before their period ends.

`file-transfers.md` defines when unfinished transfers are deleted.

The second period limits how long a replaced secret stays on the machine. The trees of the active and the last known
good release are always kept, and so are files an unconfirmed release took over. Nothing is erased while a promotion is
unfinished.

The agent looks for expired data at start and every hour, by its own clock and without the control plane. When an
instance is busy at that moment, it looks again every minute until it has reached them all. It journals each erasure
before it begins and its outcome afterwards as `instance.erased` or `release.erased`, and repeats one that failed or was
interrupted. While an instance with the same ID exists on the machine, its earlier files are kept regardless of age.
Erasure deletes a symbolic link and never what it points to, and ignores anything in the retention directory that the
agent did not put there. Damaged records that were set aside are kept.

### Data of moved instances

An instance that moves to another machine leaves its files and volumes on the former one. They are kept without a time
limit by default, and the periods above do not apply to them.

- **Overview.** `GET /retained-data` lists them beside the data of removed instances. Each entry names the instance and
  its application, the machine that holds the data and the one the instance runs on now, the move and whether it was
  accepted, the size of the files and of each volume, when they were measured, and when a rule will delete them. The
  list also gives totals for each machine and for the workspace. The dashboard and CLI show the same.
- **Size.** The agent measures the data when the instance leaves, and again when something in it was deleted. If the
  machine is away, the last measurement remains with its time.
- **Deleting.** `DELETE /retained-data/{instanceId}` names the machine as well, because the instance itself is alive
  elsewhere. The agent erases only the data of the placement generation that ended there, and never the live data,
  even if the instance has moved back since. While the move is not accepted, the request also has to say that no way
  back is needed. Permissions, auditing, and journalling are those for removed instances.
- **Retention rule.** A workspace can set a number of days after which such data is deleted. There is no rule by
  default. The period counts from the acceptance of the move, so data of a move that nobody accepted is never deleted
  by a rule. A preview shows what a new rule would delete and how much space that frees. Changing the rule needs
  `policy.manage`, is audited, and can need [approval](change-governance.md). The server queues each deletion as an
  operation, so an agent without contact deletes nothing on its own.

## Filesystem guarantees

One file is replaced atomically by rename on the same filesystem. A set of files is not. An application reading
during promotion could see both releases, which is why it is stopped by default. Directory flushes are requested on
platforms that support them. Windows does not, so a power loss there may lose the latest rename. Recovery handles this
because the journal is removed only after the active tree is recorded.
