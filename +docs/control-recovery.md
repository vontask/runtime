# Control Recovery

Runtime backs up its own control plane, so that a new server can take the place of one that was lost. A backup holds the
database, the configuration, the encryption keys, the installed extensions, and the stored assets. It concerns the whole
installation, and only an installation administrator may manage it. The data of instances has backups of its own, which
belong to a workspace.

This guide defines the contract. [installation.md](installation.md) leads an operator through the commands.

## Annotated Contents

- [Who decides what](#who-decides-what) - **Mandatory:** Settings that only the operator of the server may change.
- [Content](#content) - **Mandatory:** What a backup holds, what it leaves out, and how it stays consistent.
- [Encryption and signatures](#encryption-and-signatures) - **Mandatory:** Recovery keys, names, and the signer.
- [Stored form](#stored-form) - **Mandatory:** Keys, the order of writing, and the archive.
- [Runs](#runs) - **Mandatory:** Leases, repetition, verification, and the result.
- [Retention](#retention) - **Mandatory:** What is deleted, and when nothing may be.
- [External backups](#external-backups) - **Mandatory:** Other tools, and what Runtime claims about them.
- [Overdue backups](#overdue-backups) - **Mandatory:** When a warning begins and where it appears.
- [Restoration](#restoration) - **Mandatory:** Refusals, repetition, and what changes in the restored database.
- [Limits](#limits) - **Mandatory:** What an operator has to know before relying on a backup.
- [Management](#management) - **Mandatory:** Permissions, audit records, events, metrics, and interfaces.

## Who decides what

| Decided by | Settings |
| --- | --- |
| Operator, in the environment of the server | Public recovery keys, the directory, the bucket and its credentials, and additional files |
| Installation administrator, through the API | Mode, schedule, number of backups to keep, and hours until a warning |

A backup contains the master key. An administrator who could name the recipient or the destination could therefore take
every secret of the installation, which the dashboard otherwise never allows. Keep it that way: no endpoint may accept a
recovery key or a destination.

An installation has at most one directory and one bucket, and a backup goes to both independently. A destination must not
share its place with the live assets or any storage profile, and a directory must not contain the master key. The server
does not start with such settings. It never creates the directory itself, since a missing one usually means that a disk
is not mounted.

## Content

| Part | Source |
| --- | --- |
| Database | A copy of every table, in a form of its own that needs no PostgreSQL programs |
| Configuration | Every `RUNTIME_` variable of the server and every file that one of them, a storage profile, or a driver names |
| Keys | All master keys that the server holds |
| Extensions | Part of the database, which holds their archives |
| Assets | Every object that the copied database refers to |
| Additional files | What `RUNTIME_RECOVERY_FILES` lists, if the server can read it |

The setup token is left out. So are the archives of instance backups and the content of unfinished transfers, which stay
in their own storage. The Compose files and the settings of a reverse proxy are outside the server's container, and are
included only when they are mounted and listed.

One read-only transaction produces both the copy of the database and the list of assets, so the two always agree. An
asset that arrives later belongs to the next backup. An asset that is discarded later must survive until it has been
copied. The collection of assets therefore deletes no bytes while a run holds a lease, and the run takes its lease before
the transaction begins.

An asset that is missing or no longer matches its recorded digest fails the backup. A backup that left it out would
look complete and would not be.

## Encryption and signatures

Everything except the manifest is encrypted with [age](https://age-encryption.org) for one or more public recovery keys.
The server knows only these, so it can make backups and cannot read them. Scheduled and manual backups are refused
without a recipient. **Losing every private recovery key makes all backups useless**, and nobody can change that
afterwards.

Nothing is written in plain text. The copy of the database passes through compression and encryption on its way to the
destination and is never stored beside it, so neither a failure nor a crash leaves one behind.

The server signs each manifest with a key that is stored encrypted in the database. The signature covers the size and
SHA-256 digest of every encrypted object. Its public part, the signer, appears in the dashboard. Whoever restores a
backup compares it with a note that was kept elsewhere. Without this comparison, somebody with write access to the
destination could replace a whole backup by one of their own, since public recovery keys are no secret.

An asset is named by a keyed digest of its content and recipients. Equal content therefore is recognised and stored once,
and the name does not disclose the digest, which would let an observer recognise a published plugin. Somebody who can
read the destination still learns how many objects there are, how large they are, and when each one arrived.

## Stored form

```text
<installation>/backups/<backup>.database.age
<installation>/backups/<backup>.contents.age
<installation>/backups/<backup>.json
<installation>/assets/<prefix>/<name>.<object>
```

A bucket holds these keys below its prefix, and a directory holds them below `objects`. Each upload of an asset gets a new object ID, so sending it again never replaces what an older backup refers to. The
manifest is written last. Without it a backup does not exist, and a reader ignores its other objects. It carries the
version of the format, and a program refuses a newer one.

The archive for standard output is a tar file with the same keys. Objects are split into numbered parts, since a tar
entry needs its size in advance.

## Runs

A run makes one backup for one destination. Only one runs at a time in the whole installation, including those of the
command line. It holds a lease that its process renews. When the process dies, another server queues the run again.

- A run is repeated up to three times after an interruption or while a destination is unreachable, each time after a
  longer pause. Any other failure ends it at once.
- Every attempt has a new backup ID. Assets that an earlier attempt delivered are recorded and are not sent again.
- Each new object is read back and compared with its size and digest. So is every asset that the destination already has.
  One that is missing or damaged is sent again, which also repairs older backups for later ones.
- A schedule has five cron fields and a time zone. Occurrences that were missed while no server ran are made up for by
  one backup.

## Retention

Retention follows a successful backup and keeps the newest ones at each destination. A failed backup neither counts nor
causes a deletion. Retention deletes a manifest before the objects that only it names, so an interruption leaves unused
objects and never a backup with gaps.

An object that no manifest names is deleted after a day, because something may still be writing it. While a manifest
cannot be read or has an unknown signer, nothing is deleted that it could need. The run then succeeds with the code
`retention_incomplete`, and somebody has to remove or repair that manifest.

Two installations may share a destination only as long as their IDs differ. A restored copy has the ID of its original,
so it must not back up to the same place while the original exists.

## External backups

With the mode `external`, other tools store the backups. They have two ways to get one:

- `runtime-server recovery create` writes the same encrypted backup into a directory or, as an archive, to standard
  output. It counts as a run, so it never overlaps with another one.
- They copy the database, the assets, and the keys by themselves.

Either way, the tool reports the outcome through the API or with `runtime-server recovery report`. Runtime records what
it was told and labels it as a report. It must never present such a backup as verified.

## Overdue backups

A backup is overdue when a watched destination has had no success for the configured number of hours. In the mode
`managed` each configured destination is watched, and in the mode `external` the reports are. A new mode starts the
clock, so a fresh installation has time for its first backup.

The server records the beginning once, as an audit record, an event, and a warning in its log. The dashboard and the
metrics show it until a backup succeeds.

## Restoration

`runtime-server recovery restore` needs a database, the private recovery key, and the backup. It works with the program
of the same or a newer version and refuses a backup whose migrations it does not know. It never accepts the key as an
argument, because arguments are visible to other users and stay in the history of a shell.

The order is fixed:

1. Open the contents, and check the digest of the database copy. Nothing has changed if this fails.
2. Refuse a database that has tables and asset storage that has objects, unless `--force` is given.
3. Empty the database and mark it. A server does not start on a marked database and reports `schema_restoring`.
4. Restore the assets, and compare each with its original digest.
5. Apply exactly the migrations that the backup had, load the tables, and check the foreign keys in one transaction that
   also removes the mark.

Repeating the command after an interruption continues with what is missing. The server applies newer migrations when it
starts.

Some rows describe the original server and are changed in step 5. Sessions end, since the backup could have been read by
others. Storage profiles are released, so that the server adopts the new locations. Events are removed and webhooks
continue from the present, because their order depends on transaction IDs of the original database. Backups of Runtime
are switched off until an administrator chooses a mode, so that a rehearsal cannot change the backups of the original.
The audit log continues in a new segment as [audit-log.md](audit-log.md#database-restores) describes.

The command cannot know what happened after the backup. It therefore tells the operator to stop the original server, to
enrol later agents again, to repeat revocations, and to deploy again what was deployed since.

## Limits

- Reading every asset back makes a backup reliable and costs bandwidth for the whole set each time, which a provider may
  charge for.
- `recovery keygen` makes an X25519 key, which a future quantum computer could break. A post-quantum key from `age-keygen
  -pq` is accepted instead, but its public part has about 2,000 characters.
- A change of the recipients sends every asset again, because nobody can encrypt existing objects for another key.
- A backup keeps the master keys of its time. Replacing the master key does not protect secrets in older backups.
- The copy of the database holds a transaction open. A migration that needs a table waits for it and can end with
  `schema_busy`.
- Runtime cannot see whether the directory lies on the same disk as PostgreSQL. The operator has to choose another
  machine or disk.
- The server can delete what it can write. Versioning or object lock on the bucket protects backups from a server that
  was taken over.

## Management

- **Permissions.** Every endpoint needs an installation administrator. An API token never is one.
- **Audit log.** `recovery.settings_changed`, `recovery.requested`, `recovery.finished`, `recovery.reported`,
  `recovery.overdue`, and `recovery.restored`.
- **Events.** Every workspace receives `runtime.backup_succeeded`, `runtime.backup_failed`, `runtime.backup_overdue`, and
  `runtime.backup_settings_changed` without details, as [event-webhooks.md](event-webhooks.md#backups-of-runtime) lists.
- **Metrics.** [telemetry-metrics.md](telemetry-metrics.md) lists the gauges.
- **Interfaces.** The API, `runtime recovery`, the dashboard under Settings, and `runtime-server recovery` on the server.
  The MCP server has only the reading tool `read_recovery`.
