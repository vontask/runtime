---
title: Fleet
description: Managing machines, placement, moving instances, backups, schedules, datastores, and monitoring across a fleet.
status: experimental
---

A fleet is every machine and instance a workspace manages. Working on one instance at a time stops scaling long before a
thousand instances. This section is about acting on many instances at once and keeping an overview of what is running
where.

## What you can do today

- **Enrol machines and place instances.** Each agent enrols once with a single-use token and connects out to the server.
  Placement uses labels and reserved resources, reconciles desired replica counts, and reports why a machine is not
  eligible when demand cannot be met.
- **Recover orphaned instances.** Runtime detects instances that exist on a machine without being managed and can adopt
  them safely.
- **Act on many instances.** A bulk operation takes a fixed list of targets, runs in batches, stops at a failure limit,
  records a result for each instance, and can retry those that failed. A bulk operation that covers a group acts on each
  included instance once.
- **Organise with groups.** Groups can include applications and instances by reference and by rule, nest to any depth,
  and grant access automatically to what they include. Moves that change inherited configuration publish a revision.
- **See machine health.** Prometheus metrics cover the control plane and agents. Capacity, reservations, pending demand,
  and each reason an agent is ineligible are available to external provisioners.

## Planned capabilities

A workspace overview that starts with what needs attention, server-side filtering and saved filters, policies shared
by many instances, and monitoring that combines the health of a group are planned. Backups with schedules, verification,
and restoration, workflows that run steps across a group, and datastores with drivers are also planned. Moving and
cloning instances depends on the large-file transfer subsystem and is not complete.

## Documents in this section

The pages that follow cover machines and agents, placement, groups in operation, and bulk operations. The planned pages
are:

- [Moving and cloning instances](/docs/runtime/fleet/moving-instances)
- [Backups](/docs/runtime/fleet/backups)
- [Workflows and schedules](/docs/runtime/fleet/workflows)
- [Datastores](/docs/runtime/fleet/datastores)
- [Fleet monitoring](/docs/runtime/fleet/monitoring)

The planned scope is listed under [Fleet management](https://github.com/vontask/runtime/blob/main/ROADMAP.md#fleet-management)
and the related parts of the native execution milestone in the roadmap.
