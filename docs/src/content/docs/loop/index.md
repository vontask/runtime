---
title: Loop
description: Keeping live files on an instance and published configuration in agreement, with clear ownership and safeguards.
status: planned
---

Runtime publishes configuration to an instance when a release is deployed. People and applications also change files
directly on a running instance. Loop would watch those live changes, notice where they differ from what was published,
and bring the two back into agreement according to a policy that the owner chooses.

None of Loop works yet. The capabilities in this section are planned, and the pages below only explain what each part is
for. There is no procedure to follow and no example to run.

## What Loop is planned to do

A published configuration remains the source of truth, but an instance can be allowed to accept a live edit and report it
back as a scoped patch with its provenance. Whether that happens automatically depends on the policy: some files might
accept changes directly, others might require a proposal or a review, and others might be observed and restored.

When several instances edit one resource, Loop would need a single owner or a defined way to combine their changes.
Safeguards would stop conflicts, rapid back-and-forth changes, and destructive changes before they reach other instances,
and protected substitutions, such as secrets, would be restored before anything is published.

Discovery is the related task of finding files on an instance that Runtime does not manage, describing them, and letting
someone adopt them after review.

## Documents in this section

- [Policies](/docs/runtime/loop/policies) explains the planned modes and what each would allow.
- [Ownership and conflicts](/docs/runtime/loop/ownership-and-conflicts) covers several instances editing one resource and
  the conflicts that follow.
- [Safeguards](/docs/runtime/loop/safeguards) covers churn, oscillation, and destructive changes.
- [Discovery and adoption](/docs/runtime/loop/discovery-and-adoption) covers finding unmanaged files and adopting them
  deliberately.

The planned scope is listed under
[milestone 13](https://github.com/vontask/runtime/blob/main/ROADMAP.md#13-loop-and-discovery) of the roadmap.
