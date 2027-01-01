---
title: Agents
description: What an agent does on a machine, what it is trusted with, and what continues when it cannot reach the server.
status: available
sidebar:
    order: 6
---

Something on each machine has to start applications, put their files in place, and notice when they fail. A server could
do that over SSH, but it would need access to every machine, and it could do nothing during an outage. Runtime installs
an agent instead, which works on instructions from the server and keeps enough on the machine to carry on without it.

## Connecting and trust

The agent opens every connection. It asks the server for work and reports back over HTTPS, so machines can be behind a
firewall or a home router without any forwarded port.

An agent joins a workspace with an enrolment token, which works once and expires. It creates its own credential and shows
the server only a fingerprint of it, so the token is worthless once it has been used. An administrator can revoke an agent
at any time.

The trust has limits in both directions:

- **What an agent can learn.** It can read the releases of instances assigned to it, with the secrets that they use, and
  nothing else in the workspace. Whoever controls a machine can read the secrets of the applications there, which no
  software can prevent.
- **What the server can make an agent do.** It can run containers with any image and files, which amounts to control over
  the machine. It cannot make the agent run programs outside of containers. An administrator of the machine has to allow
  each of those by name.

## Replacing a release

An agent never edits a running application file by file. It proceeds in this order:

1. It downloads what it does not have yet and writes the complete release into a directory of its own. The application
   keeps running.
2. It verifies every file against the release.
3. It stops the application, puts the new files in place, and starts it.
4. It waits until the application is ready. If that does not happen in time, it puts the previous files back and starts
   the previous release.

If the machine loses power in the middle, the agent finds its notes when it starts again, and either finishes the step or
returns to the state before it. Files that Runtime did not put there are never deleted, which includes worlds, databases,
and logs.

The interruption is therefore the time that the application needs to stop and start. To have none at all, run several
instances behind a proxy, and let Runtime update them one after the other.

## Without the server

An agent that cannot reach the server keeps doing what it was last told, and starts nothing new:

| While the server is unreachable | |
| --- | --- |
| Applications keep running | Yes |
| A crashed application is restarted | Yes |
| Applications are started after the machine reboots | Yes |
| A replacement that has already begun is finished or undone | Yes |
| New deployments, restarts, or changes of any kind | No |

It keeps the results of its work and delivers them once the connection is back. In the meantime, the server shows the
instances as `unknown`.

## Providers

A provider is the part of the agent that knows how to run something. Each agent offers those that its machine supports:

| Provider | What it does |
| --- | --- |
| `docker` | Runs one container for each instance |
| `files` | Maintains the files of an application that something else starts, such as a system service |
| `pterodactyl`, `pelican` | Runs a server of an existing panel for each instance |

A target names its provider, and Runtime places the instances only on agents that offer it.

[Add a machine](/docs/runtime/getting-started/add-a-machine) describes how to install an agent and how to remove one.
