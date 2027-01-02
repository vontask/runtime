---
title: Moving and cloning instances
description: Relocating an instance to another machine or cloning it, with one writer at all times.
status: experimental
sidebar:
    order: 10
---

An instance can move to another machine together with its files and volumes, or be copied to a new instance. Only one
machine ever runs the instance that moves, so its data is never written in two places.

Both machines need to report to the server, and their agents must support transfers. The destination also needs enough
memory and CPU that no other instance has reserved. You need the permissions to control the instance and to write its
files.

## Moving an instance

Open the instance, choose **Settings**, **Machine**, and then **Move**. The command line does the same:

```cli
runtime data relocate northreach-production-1 syd-02
```

1. Runtime copies the files and volumes while the instance keeps running.
2. It stops the instance and copies what has changed since. The instance is unavailable from here until it has started
   at the destination.
3. It verifies the whole copy, assigns the instance to the new machine, and starts it there.
4. You check that everything works and accept the move.

The instance keeps its name, its release, and its server UUID. Its address changes with the machine, so update whatever
connects to it directly.

Until the instance has been assigned to the new machine, you can cancel, and it runs again where it was. The same
happens by itself when the copy fails. After that, move it back with another move.

**If the instance cannot start at the destination, it stays stopped there.** A fixed port that another application on
that machine already uses is one possible reason. The data at the former machine is kept in any case.

## The data that stays behind

Files and volumes remain on the former machine and take up space there. Delete them under **Instances**, **Retained
data**, where you can also have them deleted automatically a number of days after a move was accepted. Data of a move that
nobody accepted is never deleted automatically.

```cli
runtime data moved
```

Preview what a period of 14 days would delete, and then set it:

```cli
runtime data retention preview 14
```

```cli
runtime data retention set 14
```

## Cloning an instance

A clone becomes a further instance of the same application in the same environment, which raises their number by one.
Choose **Clone** in the same place, or use the command line:

```cli
runtime data clone northreach-production-1 syd-02 --name northreach-trial --stopped
```

The source keeps running. A file that changes while it is being copied makes the clone fail, so clone at a quiet time and
try again if that happens. The clone receives its own server UUID. Data and licences that depend on the UUID of the source
do not work for it until you adapt them.

## What does not work yet

- Emptying a machine for maintenance, and moving several instances at once. Move them one at a time.
- Moving an instance that Pterodactyl or Pelican runs.
- Continuing a move after its copy has failed. Start a new one.

The [roadmap](https://github.com/vontask/runtime/blob/main/ROADMAP.md#phase-b-native-execution-parity) lists the plans for
draining and evacuating machines.
