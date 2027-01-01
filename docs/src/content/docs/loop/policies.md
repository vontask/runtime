---
title: Policies
description: How a policy decides what happens to a managed file that was changed on a live instance.
status: experimental
sidebar:
    order: 10
---

A Loop policy decides how a live change is handled. You manage it in the dashboard, through the API, or with the CLI. It
applies to a workspace, a group, an application, or an instance, and can be limited to an environment or to certain
files. The most specific policy decides, unless one above it is mandatory. Without any policy, Runtime only lists changed
files on the instance.

## What happens to the change

| Mode | Result |
| --- | --- |
| Observe | The change is recorded, and somebody can decide about it later. This is the default |
| Proposal | The change opens a proposal, which somebody reviews |
| Direct | The change is published as a revision, as far as the other policies allow |
| Authoritative | The published content always returns |
| Disabled | Changes are not detected |

A direct policy lets Loop publish without a person. Whoever creates or changes one therefore needs the permission to
publish configuration there, as well as the permission to manage policies.

## What happens to the running file

The action for drift is chosen separately:

- **Tolerate** leaves the change in place. With a time limit, the agent restores the file or raises attention afterwards.
- **Restore** backs up the changed file and returns the published content.
- **Escalate** leaves the change in place and records that it needs attention.

The agent keeps the policy on its machine and continues to apply it during an outage. If the server has not confirmed it
for longer than the policy allows, only mandatory policies still restore files.

## Applying published changes without a restart

With `apply` set to `live`, a new revision reaches running instances within seconds, if it changes nothing but files. The
application keeps running, so it has to read its files again by itself, or be told to by a
[change hook](/docs/runtime/deployment/hooks#change-hooks). Changes to the image, the environment variables, or a binary
always wait for an ordinary deployment.
