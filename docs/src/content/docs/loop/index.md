---
title: Loop
description: Keeping live files on an instance and published configuration in agreement, with clear ownership and safeguards.
status: experimental
---

Runtime publishes configuration to an instance when a release is deployed. People and applications also change files
directly on a running instance. Loop notices where those files differ from what was published, and a policy that you
choose decides what happens to each difference.

Loop is experimental. It is off until you create a policy for it, and some parts are still missing. The
[limits](#what-does-not-work-yet) at the end of this page list them.

## How a live change travels

1. The agent compares managed files with the content that Runtime last wrote. It uses a changed file only once the file
   has stayed the same for a few seconds.
2. It reports what changed. In YAML, JSON, and the other formats that Runtime can patch, that is the changed keys and not
   the whole file. References to variables and secrets keep their place, and a changed secret value stays on the machine.
3. The server compares the change with the current configuration and with the other instances of the application.
4. Under the policy, the change is only recorded, opened as a proposal, published as a revision, or reversed.

A published change becomes part of the application's own patch. Inherited values that nobody edited stay inherited, and a
value that returns to the inherited one removes the override. Loop never creates separate configuration files for an
environment.

## Documents in this section

- [Policies](/docs/runtime/loop/policies) explains the modes and what the agent does with the running file.
- [Ownership and conflicts](/docs/runtime/loop/ownership-and-conflicts) covers several instances that edit one file.
- [Safeguards](/docs/runtime/loop/safeguards) covers frequent changes, missing files, and secrets.
- [Discovery and adoption](/docs/runtime/loop/discovery-and-adoption) covers files that Runtime does not manage.

## What does not work yet

- Changed plugins and other binaries have not yet been tested from a running agent to a deployment.
- New files are never adopted automatically. Somebody has to import them.
- A person cannot yet turn a single withheld credential into a secret from Loop. Only a policy can.

The remaining work is listed under
[milestone 13](https://github.com/vontask/runtime/blob/main/ROADMAP.md#13-loop-and-discovery) of the roadmap.
