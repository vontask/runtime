---
title: Files
description: Maintaining the files of an application that Runtime does not start, such as a system service.
status: experimental
sidebar:
    order: 2
---

An application does not have to run in a container to benefit from shared configuration. The provider `files` places the
files of a release on a machine and keeps them up to date, while something else uses them: a system service, a scheduled
job, or a container that you manage yourself.

```sh
runtime target set storefront/scripts --env production --provider files --replicas 1
runtime apply storefront/scripts nightly.sh --kind file -f nightly.sh --executable -m "Add the nightly script"
runtime deploy storefront/scripts --env production --wait
```

`runtime instance list` shows the instance as `managed`. This means that the files are in place, and says nothing about
the program that uses them.

## Where the files are

Each instance has a directory of its own below the agent's data directory:

```text
/var/lib/vontask-agent/instances/<instance-id>/files
```

The ID stays the same through all deployments, so a service can refer to this path. Only the agent's account, usually
root, can open the data directory, because it can contain secrets. A program that runs under another account needs the
files to be made available to it. In a systemd service, this line in the section `[Service]` does so:

```text
BindReadOnlyPaths=/var/lib/vontask-agent/instances/<instance-id>/files:/etc/storefront
```

For a container of your own, mount the directory as a volume.

## What differs from Docker

| | |
| --- | --- |
| Replacing files | The files change while the program is running, because Runtime cannot stop it. Each file is replaced as a whole, but the program can see old and new ones side by side |
| Restarting | The program has to be told to read its files again. Starting and stopping through Runtime is refused |
| Readiness | A deployment succeeds once all files are in place. Readiness checks and hooks do not run |
| Rollback | Works as usual when you ask for it. Runtime cannot notice by itself that the program has a problem |
| Consoles, limits, and volumes | Not available |

systemd can react to a change by itself. A path unit that watches a file with `PathChanged=` starts a service, which can
then restart your application.

If the program can run in a container, prefer [Docker](/docs/runtime/deployment/providers/docker). Runtime can then
check whether the new files work, and return to the old ones if they do not.
