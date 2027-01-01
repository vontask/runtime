---
title: Many instances at once
description: Restarting, stopping, and starting a selection of instances in batches that end when too many fail.
status: experimental
sidebar:
    order: 1
---

Sometimes a whole region has to restart, or everything in a test environment should stop for the weekend. A bulk
operation does this in one step. It works through the selection in batches, records the result of each instance, and
pauses by itself if too many fail.

To restart a single application while it stays available, use [`runtime restart`](/docs/runtime/deployment/rollouts)
instead. A bulk operation does not respect the limit for instances that may be missing, because you chose the instances
yourself.

## Choosing the instances

The preview shows which instances a selection contains and which of them you are not allowed to control:

```cli
runtime bulk preview --scope sydney --env production
```

`--scope` accepts applications and groups, including groups that only
[include](/docs/runtime/concepts/groups#being-included-in-a-group) the applications. An instance that is reached in
several ways counts once. `--env`, `--app`, `--label`, `--provider`, and `--search` narrow the selection further, and
`--all` covers the whole workspace.

In the dashboard, select the instances in the list and choose the action.

## Starting the operation

The preview also prints a digest that identifies exactly this selection. Pass it on to be sure that nothing was added in
the meantime:

```cli
runtime bulk restart --scope sydney --env production --digest <digest> --wait
```

If the selection has changed since, Runtime refuses the operation with `targets_changed`, and you look at the preview
again. In a script that should always act on the current selection, use `--yes` instead.

These options determine how carefully Runtime proceeds:

| Option | Default | Meaning |
| --- | --- | --- |
| `--batch` | 25 | The size of a batch. The next one begins when the previous one has ended |
| `--parallel` | 5 | How many instances are worked on at the same time |
| `--failure-limit` | 3 | The operation pauses when more instances than this have failed |
| `--require-all` | Off | Do nothing at all if you may not control one of the instances |

Without `--require-all`, such instances are listed as `refused`, and the others are processed.

`runtime bulk stop` and `runtime bulk start` accept the same options. A stopped instance remains stopped until somebody
starts it, even through deployments.

## Following and correcting

The operation runs on the server and continues if you close the terminal. With its ID you can look at the results, or
only at the failures:

```cli
runtime bulk results <bulk-id> --failed
```

If the operation has paused, find out the cause first. `runtime bulk resume` then continues with the remaining
instances, and `runtime bulk cancel` ends it. Instances that have already been processed stay as they are.

After an operation has ended, `runtime bulk retry` creates another one that contains only the failed instances.
