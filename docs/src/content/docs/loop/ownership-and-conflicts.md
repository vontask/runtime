---
title: Ownership and conflicts
description: How several instances editing one resource would be reconciled without losing a change.
status: planned
sidebar:
    order: 20
---

When several instances of an application edit the same resource, two changes can disagree. Loop is planned to handle
this with baselines and change detection on the agent, and with a rule for ownership when more than one instance edits
one resource. Conflict handling does not exist yet.

The planned behaviour is listed under
[milestone 13](https://github.com/vontask/runtime/blob/main/ROADMAP.md#13-loop-and-discovery) of the roadmap.
