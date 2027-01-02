---
title: Backups
description: Verified backups of instances, their restoration, and how to undo a restore.
status: experimental
sidebar:
    order: 20
---

A backup is a verified archive of an instance's files and persistent volumes. It is stored on the server or in
S3-compatible storage, away from the machine that runs the instance. This page covers a single backup, its restoration,
and the way back. Policies and schedules that cover many instances exist as well and will get a page of their own.

## Back up an instance

In the dashboard, open **Infrastructure**, then **Backups**, choose the instance, and create a backup, or use the command line:

```sh
runtime backup create <instance>
runtime backup list --instance <instance>
```

The state becomes `available` once the stored copy has been read back and its checksum compared. The application keeps
running meanwhile, so a file that changes during the backup may be newer than the others.

## Restore a backup

You need `backup.restore` at the instance and `backup.read` at the backup.

```sh
runtime backup restore <backup>
runtime backup restores --instance <instance>
```

Runtime copies the archive to the machine and verifies it there while the application keeps running. It then stops the
application, puts the restored data in place, and starts the application again if it was running before. Configuration
that a release manages keeps its current content, because a backup does not contain it.

Your permission is checked again immediately before the application stops. If it has been withdrawn since you asked, for
example because your token was revoked, the restore fails with `forbidden` and the instance keeps running with the data it
has.

## Accept or undo a restore

The data from before the restore stays on the machine, which therefore needs space for both. Check the application, and
then decide.

**If the restored data is right, accept it.** The previous data is kept for another 7 days and then deleted. An operator
can change this period with `RUNTIME_RESTORE_RETENTION` on the server, for example to `48h`.

```sh
runtime backup accept <restore>
```

**If it is wrong, undo the restore.** This works before you accept it and until the 7 days have passed. The list of
restores shows the exact end.

```sh
runtime backup undo <restore> --reason "The backup was older than expected"
```

The application stops while the previous data is put back. Whatever it wrote since the restore is taken out of use and
kept on the machine for 7 more days. Runtime cannot put that data back for you, so copy what you need from the machine
before it is deleted.

An undo restores files and volumes only. Records in a database server stay as they are.

### When an undo is refused

| Code | What happened |
| --- | --- |
| `undo_expired`, `restore_data_deleted` | The previous data is no longer there |
| `restore_superseded` | A later restore, a reinstallation, or an upgrade procedure changed the data. Undo later restores first |
| `restore_moved` | The instance runs on another machine now, and the previous data stayed behind |
| `instance_busy` | Another operation is running. Try again when it has finished |
| `instance_held`, `instance_moving` | The instance is on hold or is being moved |

An ordinary deployment after the restore does not prevent an undo.

## Free the space earlier

Once a restore has been accepted or undone, you can delete what it kept without waiting. This is final, and an accepted
restore can no longer be undone afterwards.

```sh
runtime backup delete-replaced <restore> --confirm
```
