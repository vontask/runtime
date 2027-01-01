---
title: Workspaces and environments
description: The two outermost divisions of an installation, what each one separates, and how to choose between them.
status: available
sidebar:
    order: 1
---

Two questions come up before the first application exists: which things must be kept apart completely, and which are
variants of each other. Workspaces answer the first and environments the second.

## Workspaces separate completely

A workspace contains its own applications, configuration history, secrets, machines, members, and audit log. Nothing in
it can refer to anything in another. An agent belongs to one workspace, so two workspaces never share a machine through
the same agent.

Use a second workspace when two parties should not know about each other, such as two customers or a company and a
private project. **Do not use one for a second team or a second stage of the same software.** Settings cannot be shared
between workspaces, so you would maintain everything twice. Groups with their own permissions are the better tool for
teams, and environments for stages.

Accounts belong to the installation. One person signs in once and can be a member of several workspaces, with different
permissions in each.

## Environments are variants

An environment is a variant of everything in the workspace. An application is described once, and only the values that
differ are set for one environment:

| Setting on `storefront/web` | For | Value |
| --- | --- | --- |
| Variable `log-level` | every environment | `info` |
| Variable `log-level` | `staging` | `debug` |
| Variable `database.password` | `production` | a secret |

Each environment has its own instances, releases, and deployments. Publishing a change to a value without an environment
affects the configuration of all of them, but every environment keeps running its present release until you deploy
there. You can therefore try a change in `staging` and deploy it to `production` afterwards.

You choose the names, and Runtime attaches no meaning to them. An environment named `production` is not protected more
than another. What protects it are the permissions and approval rules that you set for it. Names such as `eu` and `au`
work equally well if your variants are regions.

An environment is not a machine either. One machine can run instances of several environments. If they should be apart,
label the machines and require the label in each [target](/docs/runtime/concepts/applications-and-instances).

## Creating and archiving

An administrator creates an environment with one command, or in the dashboard under **Settings**:

```cli
runtime environment create staging --name Staging
```

An environment that is no longer needed can be archived. It then disappears from lists and cannot receive changes, and
its history remains. Groups and applications can be archived too. Their configuration is kept and can be restored, until
somebody deletes the archived group or application for good. `runtime scope archive` shows the effect beforehand with
`--preview`. Workspaces cannot be archived or deleted yet. Promoting a release from one environment to the next along a
fixed path is also only
[planned](https://github.com/vontask/runtime/blob/main/ROADMAP.md#3-core-application-management). Today you deploy to
each environment yourself.
