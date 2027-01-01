---
title: Loop
description: Keeping live files on an instance and published configuration in agreement, with clear ownership and safeguards.
status: experimental
---

Runtime publishes configuration to an instance when a release is deployed. People and applications also change files
directly on a running instance. Loop watches those live changes, notices where they differ from what was published, and
brings the two back into agreement according to a policy that the owner chooses.

The part that runs on the machine works: under a policy, the agent detects changes to managed files and tolerates them,
reports them, or restores the published content, also while it has no connection. Returning a live change to the
published configuration is planned, as are the safeguards and discovery.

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
