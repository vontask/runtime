---
title: Fleet
description: Keeping an overview of many machines and instances, and acting on them together.
status: experimental
---

Looking after each instance by itself works for five of them, but not for five hundred. This section is about the tasks
that concern a whole region, environment, or kind of application.

## Organising instances

Groups are the tool for this. Every application belongs to one group, from which it inherits configuration, and can in
addition be included in any number of others. A group such as `sydney` can thus contain everything that runs in Sydney,
no matter where it is configured, and can collect new instances by a rule. [Groups](/docs/runtime/concepts/groups)
explains both forms, and [Permissions](/docs/runtime/security/permissions) how access is given through them.

## What you can do today

| Task | Read |
| --- | --- |
| Restart, stop, or start many instances at once | [Many instances at once](/docs/runtime/fleet/bulk-operations) |
| Add machines, describe them with labels, and remove them | [Add a machine](/docs/runtime/getting-started/add-a-machine) |
| Understand how Runtime chooses a machine | [Applications and instances](/docs/runtime/concepts/applications-and-instances#how-a-machine-is-chosen) |
| See what is free, and why an instance is not placed | [Resources and limits](/docs/runtime/applications/limits#when-an-instance-is-not-placed) |
| Bring in data that another system keeps on a machine | [Importing existing data](/docs/runtime/fleet/importing-data) |
| Watch machines, instances, and your own numbers | [Monitoring](/docs/runtime/integrations/monitoring) |
| Find out what happened in a group | [Audit log](/docs/runtime/security/audit-log) |

If you create machines automatically, your software can read from the API how many instances wait for room, which
resources they need, and why each machine is unsuitable. Runtime itself does not create machines.

## What is planned

These pages describe what is planned and does not work yet:

- [Moving and cloning instances](/docs/runtime/fleet/moving-instances)
- [Backups](/docs/runtime/fleet/backups)
- [Workflows and schedules](/docs/runtime/fleet/workflows)
- [Databases](/docs/runtime/fleet/datastores)
- [Fleet monitoring](/docs/runtime/fleet/monitoring)
