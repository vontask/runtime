---
title: A scheduled job
description: A nightly clean-up job in a container that runs cron, with its schedule and script kept in the configuration.
status: experimental
sidebar:
    order: 2
---

Runtime has no schedules of its own yet. It keeps applications running, so a job that runs at certain times needs a
program that waits for them. The `cron` of Alpine Linux does this in a few megabytes of memory. In this example it
deletes exports that are older than 14 days.

You need a workspace with the environment `production`, and an agent, as in
[Deploy a web service](/docs/runtime/getting-started/first-deployment).

## 1. Write the schedule and the script

`crontab` starts the script every night at half past two in UTC. The redirection sends the output to the console, where
it can be read later:

```text
# minute hour day month weekday command
30 2 * * * /app/cleanup.sh >/proc/1/fd/1 2>&1
```

`cleanup.sh`:

```sh
#!/bin/sh
set -eu

echo "Removing exports older than ${KEEP_DAYS} days."
find /exports -type f -mtime "+${KEEP_DAYS}" -print -delete
echo "Finished."
```

## 2. Write the workload

`workload.yaml`:

```yaml
image: alpine:3.22
command: [crond, -f, -c, /app/crontabs]
user: "0:0"
mount: /app
environment:
  KEEP_DAYS: ${cleanup.keep-days}
volumes:
  - name: exports
    mount: /exports
resources:
  memoryBytes: 33554432
  cpuMillis: 50
stopSeconds: 60
```

`crond` has to start as root in its container, which `user` states in case a group sets something else. The volume keeps
the files between deployments and belongs to this instance.

## 3. Publish and deploy

`crond` expects a file that is named after the user, so the schedule is placed at `crontabs/root`:

```sh
runtime group create maintenance
runtime application create maintenance/cleanup

runtime draft create "Add the clean-up job"
runtime draft set workload "Add the clean-up job" maintenance/cleanup -f workload.yaml
runtime draft set file "Add the clean-up job" maintenance/cleanup crontabs/root -f crontab
runtime draft set file "Add the clean-up job" maintenance/cleanup cleanup.sh -f cleanup.sh --executable
runtime draft set variable "Add the clean-up job" maintenance/cleanup cleanup.keep-days --value 14
runtime draft publish "Add the clean-up job"

runtime target set maintenance/cleanup --env production --provider docker --replicas 1
runtime deploy maintenance/cleanup --env production --wait
```

Keep the number of instances at 1. Each instance follows the schedule by itself, so two of them would do the work twice.

## Check the result

To see a run without waiting for the night, publish the schedule with `* * * * *` for a moment and deploy it. The
console then shows one run each minute:

```cli
runtime console history cleanup-production-0 --app maintenance/cleanup --env production
```

Runtime watches `crond` and not the job, so a failed run appears in the console only. A run that is due while the
instance is stopped is skipped. If either matters, let the script report its success to a monitoring service.
