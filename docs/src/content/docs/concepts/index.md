---
title: Concepts
description: The vocabulary and model that every other page relies on, from workspaces and groups to revisions, releases, and agents.
status: experimental
---

Runtime describes what should run and then makes it so. Every page in these documents uses the same small set of ideas
to explain both halves. This section introduces each idea before the tasks and reference pages rely on it.

## The model in brief

A **workspace** is the outermost container. Everything you configure and everyone you grant access belongs to one
workspace, and one workspace cannot see another.

A **group** organises applications and instances inside a workspace. Groups can contain other groups, applications, and
instances, and they can also include members by rule. Access granted on a group reaches what it includes.

An **application** is the software you want to run and describe, independent of where it runs. A **target** binds an
application to a provider, a placement, a replica count, and the release that is active there.

An **environment** names a variant of a workspace, such as production or staging. Configuration layers for one
environment apply after the general layers, which is how a staging value can differ from a production value without
duplicating the rest.

**Inheritance** lets a value set at a workspace, group, or parent scope flow down to the applications below it.
**Revisions** are immutable snapshots of configuration. A **release** is built from a revision for a target and carries
a digest, so that rebuilding from the same inputs gives the same result.

An **instance** is one copy of an application placed on a machine. Runtime keeps its desired state apart from its
observed state, so it can report that an instance should be running while it is still starting or has failed.

An **agent** is the small service on each machine that turns a release into running instances. Agents connect out to the
server, enrol once with a single-use token, and keep applications running while the control plane is unavailable.

## Documents in this section

The concept pages explain these ideas in the order in which a new reader needs them:

- **Workspaces and environments**, including how the two divide a fleet.
- **Groups**, including nesting, rule-based membership, and access that follows included members.
- **Applications and targets**, and how an application moves between scopes without losing its history.
- **Instances**, and the difference between what is desired and what is observed.
- **Inheritance and provenance**, and how to tell which scope set a value.
- **Revisions and releases**, and why a release can be rebuilt to the same digest.
- **Agents**, and how a machine becomes trusted to run releases.

Some related behaviour is still planned. Archival and deletion with retained history, configurable promotion paths between
environments, and reverting to an earlier revision are listed under
[milestones 3 and 4](https://github.com/vontask/runtime/blob/main/ROADMAP.md#3-core-application-management) of the
roadmap.
