---
title: Installation and upgrades
description: Running a program that installs an application, or that changes its data before a new release starts.
status: experimental
sidebar:
    order: 4
---

Some applications need more than an image and files. A game server may have to be downloaded from its vendor first, and
a web application may have to change its database before the new version can start. A workload can define a program for
each of these. Both run to their end in a container of their own.

| | `install` | `upgrade` |
| --- | --- | --- |
| Purpose | Produces the application's own files | Changes existing data |
| Runs | While the previous release is still running | After the files were replaced, with the application stopped |
| How often | Once, until the procedure or its variables change | Once for each new release |
| If it fails | Its result is discarded, and the running release is not touched | The previous files return, but changes to data remain |

## Installing

The installation starts in an empty directory. What it leaves there becomes part of the application's files:

```yaml
install:
  image: alpine:3.22
  environment:
    VERSION: ${server.version}
  script: |
    set -eu
    wget -O server.jar "https://downloads.example.com/server-$VERSION.jar"
```

`script` is passed to `/bin/sh` unchanged. Placeholders are replaced only in `environment`, so pass values that way.
Anything that you do not set comes from the workload, such as the image.

The result counts only if the whole program succeeds, so an interrupted download cannot leave half a server behind.
Begin scripts with `set -eu`, or an error in the middle goes unnoticed. To repeat an unchanged installation, for example
because the application has damaged its own files:

```cli
runtime instance reinstall survival-production-0 --app community/survival --env production --wait
```

## Upgrading

The upgrade sees the new files and the volumes of the instance:

```yaml
upgrade:
  command: [node, migrate.js]
  repeatable: true
  timeoutSeconds: 600
```

**Runtime cannot undo what an upgrade did to your data.** If the new release does not become ready, the old files return
and have to cope with the changed data. Make such changes in two releases where you can. The first adds what the new
version needs and keeps what the old one uses. The second removes the remainder once you no longer want to go back.

If the machine fails during an upgrade, its outcome may be unknown. With `repeatable: true`, it runs again. Otherwise
the deployment fails, and you have to look for yourself.

An upgrade runs for each instance. If several instances share one external database, several upgrades may try to change
it. Use a migration tool that takes a lock, or keep the migration in a separate application with one instance.

## Limits and output

Each procedure may take 30 minutes unless `timeoutSeconds` says otherwise. Its output is part of the operation, without
the values of known secrets:

```text
install: Running the installation in a container of its own.
install: The installation is complete.
upgrade: Running the upgrade procedure in a container of its own.
upgrade: migrating
upgrade: The upgrade procedure is complete.
start: Starting the application.
```

A failure ends the operation with `install_failed`, `upgrade_failed`, or `procedure_timed_out`.
