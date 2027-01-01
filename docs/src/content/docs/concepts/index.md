---
title: Concepts
description: The ideas that the rest of the documentation relies on, and the order in which to read about them.
status: available
---

Runtime uses a small vocabulary with exact meanings, and most of its behaviour follows from how these terms fit
together. An instance runs a release, a release comes from a revision, and a revision contains what was set on an
application and on the groups above it. This section explains each of these ideas and the reason it exists.

## Terms at a glance

| Term | Meaning |
| --- | --- |
| Workspace | The outermost boundary. Configuration, secrets, machines, and access in one workspace are invisible to another |
| Group | A place for applications and other groups, which share its settings |
| Application | Something that can run, such as a web service, a bot, or a game server |
| Environment | A variant of the whole workspace, such as `production` or `staging` |
| Target | How many instances an application has in one environment, and which machines may run them |
| Instance | One running copy of an application, on one machine |
| Agent | The service on a machine that runs instances and reports on them |
| Draft | Changes that have not been published |
| Revision | A published draft with a number, which never changes |
| Release | The exact files and values of one application in one environment at one revision |
| Deployment | The act of bringing a release to the instances of a target |

A **scope** is any place that can hold configuration: the workspace itself, a group, or an application. Its **path**
names it, as in `storefront/web`, and a full stop stands for the workspace.

## Reading order

These pages build on each other. If you read only one, read the page on inheritance, because it is what most
distinguishes Runtime from tools that treat every application by itself.

1. [Workspaces and environments](/docs/runtime/concepts/workspaces-and-environments): the two outermost divisions, and
   when to use which.
2. [Groups](/docs/runtime/concepts/groups): sharing settings, and operating applications together that do not share any.
3. [Applications and instances](/docs/runtime/concepts/applications-and-instances): what is described and what runs, how
   a machine is chosen, and why Runtime shows a wanted state and an observed one.
4. [Inheritance](/docs/runtime/concepts/inheritance): how the value of a setting is determined, and how to find out
   where it came from.
5. [Revisions and releases](/docs/runtime/concepts/revisions-and-releases): what is recorded, what can be undone, and
   what a rollback does not do.
6. [Agents](/docs/runtime/concepts/agents): what a machine is trusted with, and what continues without the server.

[How Runtime works](/docs/runtime/getting-started/how-runtime-works) gives the same picture in less detail.
