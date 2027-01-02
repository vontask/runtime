---
title: Audit log
description: What is recorded, how to search and export it, how to verify that nobody changed it, and how to keep a copy elsewhere.
status: experimental
sidebar:
    order: 6
---

The audit log answers who did what, when, to which resource, and with what result. It is always on. If a record cannot
be written, the change that it describes is refused with `audit_unavailable`, so there is no successful change without a
record.

## What it contains

Runtime records sign-ins, changes to configuration and access, approvals, deployments, the work of agents, console
commands, and access to live files. It also records what was refused or has failed. Revealing a secret and exporting the
log are recorded as well. Ordinary reading, such as opening a page or listing releases, is not.

A record names secrets but never contains their values.

Two things can surprise you when you read it:

- **The actor can be `unknown`.** A failed sign-in did not prove who was trying, and a file that somebody edited on a
  machine does not say who it was. Runtime says so instead of guessing.
- **Some records arrive late.** An agent without a connection notes what it does and delivers it afterwards. Such a
  record carries both the time on the machine and the time of its arrival.

There is one log for each workspace, and one for the installation, which holds sign-ins and the accounts. Reading a
workspace's log needs `audit.read`, which `admin` and `auditor` have. Administering the installation does not include
it.

## Searching

In the dashboard, open **Activity**. With the client, filters can be combined:

```cli
runtime audit list --scope storefront --action deployment.created --from 2027-01-01T00:00:00Z
```

| To find | Use |
| --- | --- |
| Everything one person did, including through their tokens | `--principal` with their user ID |
| What was refused | `--outcome denied` |
| Everything about one request that failed | `--request` with the ID from the error message |
| What happened in a place and below it | `--scope` |
| What happened to everything in a group, including what it only includes | `--group` |
| What happened to one instance | `--instance` with its ID |
| Sign-ins and changes to accounts | `--installation` |

`--group` uses the members that the group has now. Records of an application that has left it are no longer listed
there, but remain under the application itself.

## Checking that nothing was changed

Each record contains a fingerprint of the one before it, and Runtime signs the newest one with a key that is not in the
database. Somebody who edits or deletes a record in the database therefore breaks the chain at that point.

```cli
runtime audit verify
```

`VALID` says that the log can be trusted from beginning to end. `INTACT` says that in addition it was never interrupted
and continued. `PENDING` counts the newest records, which are sealed within a few seconds. Runtime repeats this check
every day and shows problems under **Activity**, then **Integrity check**.

The chain has two limits. It cannot reveal that a record was invented by somebody who controls the database, since it
looks like a real one. It also cannot reveal anything if that person has the master key too, because they can then sign
a new chain. Both can only be discovered by comparison with a copy outside their control.

## Exporting

```sh
runtime audit export --file audit-2027-01.ndjson
runtime audit key
runtime audit verify-file audit-2027-01.ndjson --key-file audit-key.txt
```

An export is a text file with one JSON object on each line. Its last line signs everything before it. Anybody can verify
the file without access to the server. They need the public key from `runtime audit key`, stored by itself in a text
file. Give them the key in a different way from the export, because whoever can replace both can make any file look
genuine.

An export of the complete log proves that no record is missing. An export with a filter, or by somebody who may read
only part of the workspace, proves that its records are genuine, but not that it contains everything.

To prove later that the log was not replaced as a whole, save the output of `runtime audit checkpoint -o json` from time
to time, and pass it to `runtime audit verify --checkpoint`.

## Keeping a copy elsewhere

An operator who controls the server can also control what it stores. If the log has to hold against your own
administrators, send it somewhere they cannot reach. Runtime delivers records to an HTTPS endpoint, to Splunk, as
Elastic Common Schema, or to a bucket in S3-compatible storage:

```sh
runtime audit destination create archive --url https://s3.eu-west-1.amazonaws.com \
  --bucket tidewater-audit --region eu-west-1 --access-key-id AKIAEXAMPLE \
  --lock-days 365 --lock-mode compliance --credential-file - < secret.txt
```

With `--lock-days`, the storage itself refuses to delete an object before that time, provided that the bucket was
created with object lock. Delivery continues where it stopped after an interruption. It can deliver a record twice, so a
receiver should recognise records by `chain` and `sequence`. If a destination keeps failing, its state appears under
**Activity**, then **Log delivery**. Records that it has not received are not deleted from Runtime.

## Retention

Runtime keeps all records unless you set a limit, which is at least 30 days:

```cli
runtime audit retention set 400
```

Deletion leaves a signed note, so the remaining log can still be verified.

## If verification fails

Do not continue the log first. Its state is the evidence.

1. Note the code and the sequence number that `runtime audit verify` reports.
2. Export the log and keep a backup of the database as it is.
3. Compare the export with an earlier one, or with the copy at a destination. This shows what was changed.
4. Find out who had access to the database at that time. Runtime itself never changes a record.
5. Once the damage is understood, accept it and continue:

   ```sh
   runtime audit restart --code <code> --sequence <number> --reason "Restored from the wrong backup on 3 January"
   ```

The records after the break form a new segment. The break stays visible in every later verification and export with your
reason, and the log is never again reported as intact.

Restoring a backup of the database is a harmless cause. Runtime usually recognises it and starts the new segment by
itself. If all servers were stopped and only the data directory was replaced, it cannot notice, and records are missing
without a trace. Record such restorations yourself.
