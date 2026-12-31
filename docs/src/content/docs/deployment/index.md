---
title: Deployment
description: Releases, rollouts, readiness checks, hooks, rollback, recovery, and the providers that run an application.
status: experimental
---

A deployment turns a published revision into a running release. Runtime builds the release, stages it on the agents that
will run it, and promotes it only after the new instances are ready. If the new release does not become ready within its
configured limits, the deployment stops and the previous release is restored.

This section explains the path from a revision to a running application, what happens when a machine or the server
disappears in the middle, and how each provider runs an application on its machine.

## What works today

- **Releases.** A release is built from a revision and a content digest. Rebuilding the same inputs gives the same
  digest, and retention keeps everything that a release or a rollback can still reach.
- **Rollouts.** A rollout is limited by a target's maximum unavailable instances, waits for readiness, and stops on
  failure. Rolling restarts and lifecycle commands for several instances at once use the same machinery.
- **Hooks.** Runtime can run drain, validation, and traffic restoration hooks through an agent command, a provider
  console, or an HTTP request, within the permissions and timeouts set for each hook.
- **Rollback and recovery.** A release that never becomes ready is rolled back to the last known good release. An agent
  recovers from a crash at any promotion step, and an interrupted promotion resumes without briefly restarting the old
  release.
- **Providers.** Docker, a file-only provider for externally managed applications, Pterodactyl 2.x, and Pelican 1.x are
  implemented and tested. Placement by labels and reserved resources, and desired replica counts, are reconciled
  automatically.

## Planned capabilities

Docker Compose and Kubernetes are planned providers and do not work yet. Moving an application to native execution, with
machine maintenance and evacuation, belongs to the
[native execution milestone](https://github.com/vontask/runtime/blob/main/ROADMAP.md#17-native-execution-and-operations).

## Documents in this section

The pages that follow cover releases and their contents, rollouts and readiness, lifecycle hooks, rollback and recovery,
and a page for each provider, followed by troubleshooting.

The planned provider pages are [Docker Compose](/docs/runtime/deployment/docker-compose) and
[Kubernetes](/docs/runtime/deployment/kubernetes).
