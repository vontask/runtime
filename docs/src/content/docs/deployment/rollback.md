---
title: Rollback and recovery
description: What Runtime undoes by itself, how to return to an earlier release, and what happens after a power failure.
status: experimental
sidebar:
    order: 5
---

When a new release does not work, the first two questions are what is running now and how to get back. The answer
depends on when the problem appears.

## The release does not become ready

Each agent keeps the previous release. If the new one does not become ready in time, the agent puts the old files back,
starts the old release, and reports the failure with its reason:

```text
api-production-0: the application was not ready after 15s: the readiness check returned status 404.
Afterwards, the previous release was restored
```

The deployment stops there by default. Instances that were not reached yet keep the old release, so an application with
three instances still has all three after this failure, and the active release has not changed. There is nothing to
repair on the machines. Correct the configuration, publish it, and deploy again. Runtime does not retry by itself,
because the same release would most likely fail again.

An instance that fails its very first deployment has nothing to return to, and is left stopped.

## Some instances were updated before one failed

If the second of three instances fails, the first already runs the new release, and the application is mixed. By default
it stays that way for you to decide. If a mixture is not acceptable, let Runtime return all instances to the previous
release:

```yaml
rollout:
  rollback: true
```

Runtime then creates a second deployment, which appears in the list after the failed one. It passes the same approval
rules as any other.

For an application with many instances, `failureThreshold` lets a rollout continue despite single failures, for example
because of one bad machine:

```yaml
rollout:
  failureThreshold: 3
```

This deployment stops at the third failure. It counts as `failed` even with one, and the release does not become active,
so that nobody overlooks the instance that is missing.

## The problem shows up later

A release can pass its check and still be wrong. Return to the previous successful one:

```cli
runtime rollback storefront/web --env production --wait
```

To go back further, find the release and name it:

```sh
runtime release list --app storefront/web --env production
runtime rollback storefront/web --env production --to <release-id> --wait
```

An old release contains everything that it needs, including the versions of its secrets at that time. It can therefore
be deployed even if the current configuration is broken. Two things need your attention:

- **The configuration still contains the mistake.** The next deployment brings it back. `runtime revision revert` with
  `--undo` prepares a draft that takes back one revision, which you review and publish.
- **The old release uses the old credentials.** If you have replaced a password since, and the old one no longer works,
  create a new release from the corrected configuration instead.

A rollback replaces the files that Runtime manages. Worlds, databases, uploads, and everything else that the application
wrote remain as they are.

## Files that somebody changed

Runtime replaces and deletes only files that came from a release. If somebody has edited one of them on the machine, the
agent makes a copy before it replaces the file. What happens to such edits in general is the subject of
[Live changes](/docs/runtime/loop).

## The machine or the agent fails

An agent writes down each step before it takes it. If the power fails in the middle of a deployment, it reads these
notes at the next start, and either completes the replacement or returns to the previous release. The application never
starts with half of the files from each. You do not have to do anything.

If neither release can be verified, for instance because the disk is damaged, the instance is shown as `damaged` and is
not started. Check the disk before you deploy again.

If a machine is lost for good, its instances are shown as `unknown`. Runtime does not start replacements by itself,
because the machine could merely be cut off and still be running them. When you are certain that it is gone, revoke the
agent, scale the application down by the number of lost instances, and scale it up again:

```sh
runtime agent revoke machine-2
runtime target scale storefront/web 2 --env production
runtime target scale storefront/web 3 --env production
```

Instances of revoked agents are removed first. What was stored only on that machine is lost, as Runtime has
[no backups of volumes](/docs/runtime/fleet/backups) yet.

## How far back you can go

Releases are kept without a limit unless the workspace sets one for those that use large assets. Such a limit never
affects a release that is running, or those of the last ten deployments of an application in an environment.
`runtime retention preview` shows what a rule would remove before you set it.
