---
title: Ownership and conflicts
description: How changes from several instances of one application are combined, and when a person has to choose.
status: experimental
sidebar:
    order: 20
---

Instances of an application in one environment share their configuration. Loop compares what each of them reports for a
file:

- Instances that made the same change agree, and it is used once.
- Instances whose file still has the published content take no part.
- Instances with different content are in conflict. Somebody chooses one of them or restores all.

No instance takes precedence because it reported first.

The published configuration can change as well while somebody edits a live file. If both changed different keys, Loop
keeps both. If both changed the same key, the change is a conflict that names the key, and nothing is published until
somebody decides.

A change to a value that a mandatory setting of a group or the workspace fixes is held. Loop always writes to the
application and never changes a group or the workspace.

These rules are covered by tests of the server with simulated reports, but not yet by a test with several running agents.
