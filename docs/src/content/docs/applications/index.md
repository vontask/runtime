---
title: Applications
description: Running instances, what they may use, how they are reached, and how to look inside them.
status: experimental
---

Once an application is deployed, the questions change. How much memory may it take from its neighbours? How do other
applications reach it? What did it print before it stopped? This section is about the running instance, while
[Deployment](/docs/runtime/deployment) is about how a release gets there.

| I want to | Page |
| --- | --- |
| Limit memory, CPU, and disk space, or understand why an instance is not placed | [Resources and limits](/docs/runtime/applications/limits) |
| Publish a port, or connect applications with each other | [Networking](/docs/runtime/applications/networking) |
| Keep data through deployments, and find it after an instance was removed | [Volumes and data](/docs/runtime/applications/volumes) |
| Read the output and send commands | [Console](/docs/runtime/applications/console) |
| Look at or change files on a machine | [Live files](/docs/runtime/applications/files) |
| Run game servers and similar software without a panel | [Hosting without a panel](/docs/runtime/applications/native-hosting) |

Most of this belongs to the workload, so it is published, reviewed, and deployed like every other part of the
configuration. The console and the live files act on one running instance at once. They need permissions of their own,
which the role `operator` has.

[Private networks](/docs/runtime/applications/private-networks) between instances and access with
[SFTP](/docs/runtime/applications/sftp-and-ssh-keys) are planned.
