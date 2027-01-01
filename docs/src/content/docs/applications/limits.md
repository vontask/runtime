---
title: Resources and limits
description: Reserving memory and CPU for an application, limiting what it can take, and what happens at the limit.
status: experimental
sidebar:
    order: 1
---

Applications on one machine share its memory, processor, and disk. Without limits, one with a memory leak can bring down
all the others. Runtime separates two figures for this: what an application is **promised**, and what it can **take at
most**.

```yaml
resources:
  memoryBytes: 268435456
  cpuMillis: 250
limits:
  memoryBytes: 536870912
  cpuMillis: 1000
  diskBytes: 5368709120
  processes: 200
```

`resources` is the reservation. Runtime places an instance only on a machine on which this much is still unreserved.
`limits` is what the machine enforces while the application runs. This application is promised 256 MiB and a quarter of
a processor, and can use up to 512 MiB and a whole one while they are free.

Memory and disk are given in bytes, and 1 MiB is 1048576. The processor is given in thousandths of a core.

## Choosing the values

Observe the application under normal load first. `runtime instance usage <instance-id>` shows what it uses at the
moment, and the dashboard shows the same beside the instance.

- **Reserve what it normally needs.** If you reserve too little, a machine receives more applications than it can carry.
  If you reserve nothing, the application always fits, and nothing stops you from overloading the machine.
- **Set the memory limit to the peak with a margin.** An application that reaches it is killed.
- **Set the CPU limit generously or leave it out.** Without `limits`, the reservation is also the limit, which can make
  an application needlessly slow.

Limits may add up to more than the machine has, since applications rarely reach their peaks together. Reservations
cannot.

Programs that determine their memory use themselves, such as a Java virtual machine or a database, have to be told the
limit. `${runtime.memory.limit}` contains it in MiB and can be passed in `environment`.

## At the limit

| Limit | What happens |
| --- | --- |
| `memoryBytes` | The application is killed and [started again](/docs/runtime/deployment/readiness#after-a-crash). Its exit code is 137. It cannot swap to disk unless you allow it with `swapBytes` |
| `cpuMillis` | The application becomes slower |
| `processes` | It cannot start further processes or threads. The default is 2,048 |
| `diskBytes` | The application is stopped |
| `ioWeight` | There is no limit. A higher value gives it a larger share while several applications use the disk at the same time |

### Disk space

Runtime adds up the disk space about once a minute, including volumes and whatever the application writes elsewhere in
its container. It can therefore exceed the limit for a short time. Once Runtime has noticed, it stops the application,
and a start is refused:

```text
limit_exceeded: the instance stores more than its workload allows: it uses 83886114 bytes and may use 52428800
```

Delete what is not needed through the [live files](/docs/runtime/applications/files), which also works while the
application is stopped, or raise the limit and deploy. Then start the instance. A single volume can have a limit of its
own, `sizeBytes`.

## When an instance is not placed

An instance for which no machine has enough left remains `pending`. This command shows what is free on each machine and
why an instance does not fit:

```cli
runtime capacity
```

```text
UNPLACED APPLICATION ID               INSTANCES  CAUSE    REASONS
01a2ced0-0532-7ae2-aa3f-8e7c55b7d8c9  1          no_room  Another instance was given host port tcp/8081.
```

Besides memory and processor, a fixed port can be taken, a label can be missing, or a machine can be unable to enforce
one of the limits. Runtime places the instance as soon as something changes that makes room for it.

An agent offers everything that its machine has. If other programs run there too, leave room for them by setting
`RUNTIME_CAPACITY_MEMORY_BYTES` and `RUNTIME_CAPACITY_CPU_MILLIS` on the agent to what Runtime may distribute.
