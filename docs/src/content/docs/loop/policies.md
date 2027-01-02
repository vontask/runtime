---
title: Policies
description: How a policy decides what happens to a managed file that was changed on a live instance.
status: experimental
sidebar:
    order: 10
---

A live change policy decides how a live change is handled. You manage it in the dashboard, through the API, or with the CLI. It
applies to a workspace, a group, an application, or an instance, and can be limited to an environment or to certain
files. The most specific policy decides, unless one above it is mandatory. Without any policy, Runtime only lists changed
files on the instance.

## What happens to the change

| In the dashboard | In the API and CLI | Result |
| --- | --- | --- |
| Record only | `observe` | The change is recorded, and somebody can decide about it later. This is the default |
| Ask for approval | `proposal` | The change opens a change request, which somebody reviews |
| Publish automatically | `direct` | The change is published as a revision, as far as the other policies allow |
| Undo automatically | `authoritative` | The published content always returns |
| Off | `disabled` | Changes are not detected |

With **Publish automatically**, Runtime publishes without a person. Whoever creates or changes such a policy therefore
needs the permission to publish configuration there, as well as the permission to manage policies.

## What happens to the running file

The action for a file that differs from the configuration is chosen separately:

- **Leave it** (`tolerate`) leaves the change in place. With a time limit, the agent restores the file or raises attention
  afterwards.
- **Put the published content back** (`restore`) backs up the changed file and returns the published content.
- **Leave it and raise an alert** (`escalate`) leaves the change in place and records that it needs attention.

The agent keeps the policy on its machine and continues to apply it during an outage. If the server has not confirmed it
for longer than the policy allows, only mandatory policies still restore files.

## Plugins and other binaries

Runtime leaves binaries alone unless the policy includes them. With **Include plugins and other binaries** in the dashboard,
or `assets: true` in the API and CLI, a changed file that you manage as an [asset](/docs/runtime/configuration/assets)
is handled like any other change.

The agent first uploads the new file to asset storage, where it is checked. Until then, the change is on hold, and your
other changes continue. If the upload fails, the change shows the reason, and **Check again** requests the file once
more. The agent refuses a file in which it finds a secret value of the application. It does not look inside compressed
content, which includes most of a JAR file.

Two versions of a binary cannot be merged. If the configuration received another version in the meantime, somebody has to
choose one.

A plugin update often arrives under a new name, such as `maps-1.1.jar` in place of `maps-1.0.jar`. If you remove the old
file, Runtime recognises the new one and proposes to replace one with the other. It never publishes this by itself, not even
if the policy publishes automatically.

## New files

Runtime handles only files that Runtime already manages, unless the policy also has rules for finding others. Such a rule
lists files for you to decide about, or
[imports new ones automatically](/docs/runtime/loop/discovery-and-adoption#importing-new-files-automatically).

## Applying published changes without a restart

With `apply` set to `live`, a new revision reaches running instances within seconds, if it changes nothing but files. The
application keeps running, so it has to read its files again by itself, or be told to by a
[change hook](/docs/runtime/deployment/hooks#change-hooks). Changes to the image, the environment variables, or a binary
always wait for an ordinary deployment.
