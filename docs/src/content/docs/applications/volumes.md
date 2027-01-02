---
title: Volumes and data
description: Where an application keeps its data, what a deployment leaves alone, and what happens to data after an instance is removed.
status: experimental
sidebar:
    order: 3
---

An application writes to one of three places, and they differ in how long the content survives:

| Place | Survives a deployment | Survives the removal of the instance |
| --- | --- | --- |
| A volume | Yes | Yes, until somebody deletes it |
| The directory of the release, at `mount` | Yes, except for files that Runtime delivers | For 30 days |
| Anywhere else in the container | No | No |

Use a volume for everything that you would miss, such as a database, a world, or uploads:

```yaml
volumes:
  - name: data
    mount: /var/lib/postgresql/data
    sizeBytes: 21474836480
```

The name identifies the volume, so keep it when you change `mount`. Removing a volume from the workload only stops it
from being mounted. Its content stays on the machine.

## One volume for each instance

A volume belongs to a single instance on a single machine. Three instances of an application have three separate volumes
with the same name. Two consequences are easy to overlook:

- **A new instance begins with empty volumes.** This also applies if you scale down to zero and up again. To pause an
  application with data, use `runtime instance stop`.
- **Several instances do not share data.** An application whose instances need the same files has to store them in a
  service that all of them reach.

Runtime has [no backups of volumes](/docs/runtime/fleet/backups) yet. The data exists only on that machine. Back up what
you cannot afford to lose with the tools of the application, for example a database dump that is copied elsewhere.

## After an instance is removed

Scaling down or archiving an application removes instances, but not what they stored. This lists what is left, on all
machines:

```cli
runtime data list
```

```text
INSTANCE            REMOVED               VOLUMES  FILES
store-production-0  2027-01-01T01:32:31Z  data     true
```

### Getting the data back

An instance can take over the volume of a removed one on the same machine. It has to be stopped, because two programs
must not write to the same data:

```sh
runtime instance stop store-production-0 --app storefront/store --env production --wait
runtime data take store-production-0 data <removed-instance-id> \
  --app storefront/store --env production --replace --wait
runtime instance start store-production-0 --app storefront/store --env production --wait
```

`--replace` allows this even if the instance has already written something of its own. Nothing is lost in the process.
The two volumes change places, so that you can undo it in the same way.

In the dashboard, open **Instances**, then **Retained data**, and choose **Use data** beside the removed instance.

### Deleting it for good

```sh
runtime data delete <removed-instance-id> --wait
```

This deletes the volumes and the files of the removed instance and cannot be undone. Until somebody does it, volumes
take up space on the machine without any limit in time.
