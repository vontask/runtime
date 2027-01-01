---
title: Policies
description: How a policy decides what happens to a managed file that was changed on a live instance.
status: experimental
sidebar:
    order: 10
---

A Loop policy decides how a live change is handled. It is managed through the API or the CLI and applies to a workspace,
a group, an application, or an instance. Without one, Runtime only lists changed files on the instance.

The policy's action for drift decides what the agent does with the running file:

- **Tolerate** leaves the change in place. With a time limit, the agent restores the file or raises attention afterwards.
- **Restore** backs up the changed file and returns the published content.
- **Escalate** leaves the change in place and records that it needs attention.

The agent keeps the policy on its machine and continues to apply it during an outage. If the server has not confirmed it
for longer than the policy allows, only mandatory policies still restore files.

The modes are direct, proposal, observe, authoritative, and disabled. Authoritative always restores the published
content, and disabled turns detection off. Direct and proposal are meant to return live changes to the published
configuration. That part does not work yet, so both only apply the action for drift today.

The remaining behaviour is described under
[milestone 13](https://github.com/vontask/runtime/blob/main/ROADMAP.md#13-loop-and-discovery) of the roadmap.
