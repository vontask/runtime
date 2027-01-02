---
title: Rollouts
description: How a deployment moves through the instances of an application, and how to scale, restart, and cancel.
status: experimental
sidebar:
    order: 1
---

A target states how many instances an application has in one environment. A deployment moves all of them to one release,
in steps, so that the application stays available as long as enough instances are running.

## The order of events

1. Runtime resolves the configuration into a release, unless you name an existing one.
2. If a policy requires an approval, the deployment waits for it.
3. Each agent downloads what it is missing, writes the whole release into a directory of its own, and verifies it. The
   application keeps running meanwhile.
4. The agent stops the application, puts the files in place, starts it, and waits until it is
   [ready](/docs/runtime/deployment/readiness).
5. As soon as an instance is ready, the next one follows. When all of them are, the release becomes the **active** one.

If the deployment cannot start, for example because the application has no target in the environment or an instance is
on hold, `runtime deploy` fails without creating a release.

New instances, for example after scaling, receive the active release. A deployment that fails halfway does not change
which release is active.

## Keeping the application available

`--max-unavailable` limits how many instances may be out of service at the same time. The default is 1:

```cli
runtime target set storefront/web --env production --provider docker --replicas 4 --max-unavailable 2
```

With four instances and a limit of two, at least two keep serving throughout. A higher limit makes the deployment faster
and leaves less reserve. With only one instance there is always a short interruption, because the old one has to stop
before the new one starts.

An instance that is already out of order counts towards the limit, whatever the reason. Runtime updates such instances
first, since that takes nothing further away. If more instances are down than the limit allows, the deployment waits and
says so.

None of this helps if requests keep arriving at an instance that is being replaced. Put a proxy or load balancer in
front of the instances, and use [hooks](/docs/runtime/deployment/hooks) to tell it when one is about to stop.

## Following a deployment

`runtime deploy` with `--wait` prints the progress and ends with exit code 7 if the deployment fails:

```text
Deployment running: 0 of 3 succeeded, 0 failed.
Deployment running: 1 of 3 succeeded, 0 failed.
Deployment succeeded: 3 of 3 succeeded, 0 failed.
```

To see what happened on one instance, list the operations of the deployment and read one of them:

```sh
runtime operation list --deployment <deployment-id>
runtime operation watch <operation-id>
```

The dashboard shows the same on the **Deployments** page, with the steps of every instance.

| State | Meaning |
| --- | --- |
| `awaiting_approval` | Nothing has happened yet, because an approval is missing |
| `running` | Instances are being updated, or the deployment waits for one that is unavailable |
| `succeeded` | Every instance has the release |
| `failed` | At least one instance could not be updated |
| `cancelled` | Somebody cancelled it, or a newer deployment replaced it |

## Cancelling

```sh
runtime deployment cancel <deployment-id>
```

Instances that have not begun keep their release. If the agent has already stopped an application to replace it, it
finishes the replacement, because giving up there would leave the application down. Instances that were updated before
keep the new release. To return to a uniform state, deploy the release that you want. A new deployment of the same
application and environment replaces an unfinished one by itself.

## Scaling

```cli
runtime target scale storefront/web 4 --env production
```

Scaling takes effect at once and needs neither a release nor an approval. When you reduce the number, instances that do
not work are removed first, and then those with the highest numbers. **A removed instance takes its data with it.** The
files stay on the machine for 30 days, and volumes until you
[delete them](/docs/runtime/applications/volumes#after-an-instance-is-removed), but a new instance begins empty.

An instance for which there is no suitable machine remains `pending`. `runtime capacity` names the reason for every
agent.

## Starting, stopping, and restarting

To restart a whole application without changing its release, use a rolling restart. It keeps to the same limit as a
deployment:

```cli
runtime restart storefront/web --env production --wait
```

Individual instances can be controlled directly:

```cli
runtime instance stop web-production-0 --app storefront/web --env production --wait
```

A stopped instance remains stopped through deployments and reboots until somebody starts it. It receives new releases
anyway, so it is up to date when it starts.

For many instances at once, `runtime bulk` works on a selection in batches and pauses when too many fail. Look at the
selection first:

```sh
runtime bulk preview --scope sydney --env production
runtime bulk restart --scope sydney --env production --yes --wait
```

`--scope` also accepts a group that only [includes](/docs/runtime/concepts/groups#being-included-in-a-group) the
applications. A bulk restart does not respect `--max-unavailable`, because you chose the instances yourself. Limit it
with `--parallel` and `--batch`, or use `runtime restart` to keep an application available.

## Changing files without a restart

An application that reads its files again while it runs does not have to be stopped. Set `live: true` in its workload,
and a deployment replaces the files underneath it. Use this only if the application copes with seeing old and new files
next to each other for a moment.

You can also ask for this once, without changing the workload, with `runtime deploy --live` or in the deployment dialog.
Such a deployment is refused with `restart_required` if the release differs in more than files and change hooks. To have
the application read particular files again, add a [change hook](/docs/runtime/deployment/hooks#change-hooks).
