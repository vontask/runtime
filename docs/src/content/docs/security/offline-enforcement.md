---
title: Disconnected operation
description: What a machine may do while it cannot reach the server, which rules it keeps enforcing, and what happens when it returns.
status: experimental
sidebar:
    order: 8
---

An interrupted connection should not stop your applications, and it should not become a way around your rules. An agent
without a connection therefore continues what was permitted before, and begins nothing new.

## What continues

| Without the server | |
| --- | --- |
| Applications keep running and are restarted after a crash or a reboot | Yes |
| A replacement that has already begun is finished, or undone if it fails | Yes |
| Published files are restored after a live edit, if a policy requires it | Yes |
| A deployment, start, stop, or restart that had not begun | No |
| Publishing, approving, or changing policies | No |

In a test for this page, the server was stopped while a web application was running. The application continued to
answer, and a process that was killed was started again. The crash appeared in the list after the server had returned.

The server shows the instances as `unknown` during that time, because it cannot know whether they still run.

There is no command on the machine that permits what the server would have to permit. An administrator of the machine
can of course stop containers and edit files directly. Runtime treats that as a [live change](/docs/runtime/loop) by an
unknown author.

## Work that was just handed over

An agent receives each task for 30 seconds and renews that period while it works. If the connection breaks before the
agent has begun to change the application, it stops. Once it has stopped the application to replace it, it completes the
replacement or returns to the previous release, since giving up halfway would leave the application down.

It is then possible that both sides disagree. Suppose that somebody cancels a deployment while a machine is cut off, but
the agent has already carried it out. The server keeps the cancellation, records `operation.contradicted` in the audit
log, and marks the instance:

```cli
runtime instance list
```

The column `NOTE` names the operation. Runtime does not go back by itself, because nobody has approved that either.
Decide which release you want and deploy it. This also settles the case if it is the one already running.

## Rules that stay on the machine

Rules for live files have to be applied where the files are. The server sends each agent the rules for its own
instances, signed, and the agent keeps them. It refuses a set with an invalid signature or one that is older than what
it has.

Policies for approvals are not sent, since only the server decides about them.

Rules become outdated during a long interruption. After 24 hours without confirmation the agent treats them as stale. It
then continues to restore files only where a mandatory policy requires it, and otherwise just notes the changes. Another
limit can be set in the policy:

```cli
runtime policy create --kind loop --scope storefront --env production --mode authoritative --drift restore --freshness 72 --mandatory
```

Choose a longer limit for places with unreliable connections where undoing edits is more important than keeping a repair
that somebody made locally during the outage. In either case the agent makes a copy of an edited file before it replaces
it.

## When the rules cannot be met

An instance is noncompliant if a mandatory rule is not being enforced, for example because the agent's storage for
evidence is full. By default that changes nothing for the application. A policy can require more after a grace period in
minutes:

| `--noncompliance` | After the grace period |
| --- | --- |
| `continue` | The application keeps running. This is the default |
| `escalate` | An event is raised, and repeated until the rules are met again |
| `quarantine` | The application keeps running without its network |
| `shutdown` | The application is stopped, and stays stopped until somebody starts it |

The agent counts the grace period without the server as well. `quarantine` and `shutdown` cause an outage by design. Use
them only where running without control is worse than not running, and with a grace period that leaves somebody time to
react.

Not every provider can carry them out. Runtime refuses such a policy if it covers an instance on a provider that cannot,
and later does not place instances there. If an instance nevertheless comes under the policy, for example because it was
moved into the group, `runtime instance list` says that the policy is not enforced.

## When the connection returns

1. The agent proves its identity. An agent that was revoked in the meantime is refused.
2. It fetches the current rules.
3. It delivers the record of what it did and the results of its work, in order.
4. It reports the present state of every instance, and the files that were edited.
5. It accepts new tasks.

You do not have to do anything for this. The server judges edited files by the rules that are valid now, and checks the
approvals of waiting deployments again. If one no longer counts, the deployment waits for a new one.

The agent reserves a fixed amount of disk space for its record, 16 MiB by default, which is sufficient for a long
interruption in normal operation. When it is nearly full, the agent stops accepting new work before it gives up a part
of the record. If records are lost nevertheless, the audit log shows how many, and never reports the time as complete.
