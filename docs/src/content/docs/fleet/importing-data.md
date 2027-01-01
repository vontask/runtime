---
title: Importing existing data
description: Bringing a directory that another system keeps on a machine into an instance, with a short interruption and a verified copy.
status: experimental
sidebar:
    order: 11
---

If an application already runs on a machine, its data may be far too large to upload again. Runtime can copy the
directory on the machine itself and give the copy to an instance there. Most of the copying happens while the old
application is still running, so it has to be stopped only for the last, short part.

The instance cannot start until the whole copy has been verified. The source is only read, never changed or deleted, so
the way back is to start the old application again.

## Before you start

You need:

- an instance in native Docker on the machine that has the data, with a release deployed;
- an agent that runs as root, so that it can give the files to the user of the application;
- enough free space on the machine for a second copy;
- control of the instance, permission to change its files, and the permission `agent.manage` for the workspace, because
  the directory may hold data that has nothing to do with the instance.

The new instance and the old application often want the same port. Give the instance another one until the old application
is gone.

## Allow the directory on the machine

Whoever administers the machine decides what Runtime may read there. List one or more directories in the agent's
settings, separated by commas, and restart the agent:

```properties
RUNTIME_IMPORT_ROOTS=/var/lib/other-panel/volumes
```

Only directories beneath these can be imported. If the agent runs in a container, mount the directory into it at the same
path, read-only. Remove the setting when you have finished.

## Prepare the instance

An instance can receive data if it has never started or is on administrative hold. Apply a hold, which also stops it:

```cli
runtime hold apply --instance lobby-0 --reason "Importing the old server"
```

Files that belong to the release stay as the release has them, and the import leaves their counterparts in the source
behind. Everything else the instance has is replaced, for which you have to ask explicitly with `--replace`.

## Copy while the old application runs

```cli
runtime data import start lobby-0 /var/lib/other-panel/volumes/7f3c --exclude "logs/**" --replace --wait
```

The command waits for up to 30 minutes, and `--timeout 6h` extends that. The pass continues even if the command ends. The
import's ID is in `runtime data import list`, together with the result of the last pass. Files that changed during the copying are
counted as unsettled and come with the next pass. Repeat the pass shortly before you switch, so that little is left:

```cli
runtime data import copy 0198a0c0-0000-7000-8000-000000000001 --wait
```

To fill a volume instead of the files of the instance, add `--volume` with its name. If the image names its user by name
instead of by number, the pass ends with `owner_unknown`. Add `--owner 1000:1000` with the numbers it uses.

## Switch over

Stop the old application, and make sure that nothing starts it again. Runtime cannot check this, so you confirm it:

```cli
runtime data import finish 0198a0c0-0000-7000-8000-000000000001 --source-stopped --wait
```

This pass compares the content of every file, copies what has changed, and deletes what the source no longer has. It
fails with `source_changed` if anything is still writing to the directory. The instance then keeps its previous data, and
you can repeat the pass after you have found the writer.

When it has succeeded, release the hold, whose ID `runtime hold list --instance lobby-0` shows:

```cli
runtime hold release 0198a0c0-0000-7000-8000-000000000002
```

Then start the instance:

```cli
runtime instance start lobby-0
```

## Stop an import

```cli
runtime data import cancel 0198a0c0-0000-7000-8000-000000000001 --wait
```

This deletes the copy and leaves the instance with the data it had before. It is possible until the final pass has
succeeded.

## What can go wrong

| Code | Meaning |
| --- | --- |
| `import_disabled` | The agent's settings list no directories to import from |
| `instance_started` | The instance has run before and is not on hold |
| `data_occupied` | The instance has data of its own, and `--replace` is missing |
| `source_refused` | The directory is not beneath an allowed one, or it holds a link that leads outside it or a special file. Exclude such an entry |
| `source_changed` | Something wrote to the directory during the final pass |
| `owner_unassignable` | The agent does not run as root, so it cannot give the files to the user of the application |
| `owner_unknown` | The user of the application is not known as a number |
| `instance_importing` | An import is unfinished, so the instance cannot start or change. Finish or cancel the import |
| `insufficient_space` | The machine has too little room for the copy |

If a pass is interrupted, for example by a restart of the machine, Runtime repeats it. Nothing that has already been
copied is copied again unless it has changed.
