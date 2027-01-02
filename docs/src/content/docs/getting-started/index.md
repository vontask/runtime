---
title: Getting started
description: What Vontask Runtime is for, which parts of it work today, and where to begin.
status: experimental
---

Vontask Runtime deploys applications to machines that you control and keeps their configuration in one place. It suits
people who run more than a few services, bots, workers, or game servers, and who have noticed that most of the work lies
in their configuration: the same file copied into twenty directories, a value that differs in one of them for a reason
nobody remembers, and a change that has to be made on every machine by hand.

A server holds the configuration, its complete history, and the releases built from it. A small service, the agent, runs
on each machine, receives releases from the server, and runs the applications there. You work with both through a
dashboard, a command-line client, or an HTTP API.

## What Runtime does for you

- **Shared configuration with visible exceptions.** You set a file or value once for a group of applications, and an
  application overrides only what differs. For every value, Runtime can tell you where it comes from.
- **Changes you can review.** A change is prepared as a draft, and a preview shows its effect on each application before
  anything is published. Published revisions are never altered.
- **Deployments that fail safely.** An agent prepares and verifies the whole release before it stops the application. If
  the new release does not become ready, the previous one is put back.
- **Machines that work without the server.** Applications keep running, and are restarted after a crash or reboot, while
  the server cannot be reached.

Runtime does not create machines, configure their operating system, or build your software. It begins where a machine has
Docker and your application exists as an image or as files.

## Before you decide

Runtime is in development and has no release. You install it by building it from source, and a later version may change
its interface or stored data in ways that need work from you. It is a good time to try it and too early to depend on it.
Every page states whether what it describes is available, experimental, or only planned, and the
[roadmap](https://github.com/vontask/runtime/blob/main/ROADMAP.md) lists what is missing.

## Where to begin

1. [How Runtime works](/docs/runtime/getting-started/how-runtime-works) explains the parts and the path of a change. It
   takes a few minutes and makes the rest easier to follow.
2. [Install the server](/docs/runtime/getting-started/installation) builds the images and starts the server with
   PostgreSQL, behind a proxy with TLS.
3. [Add a machine](/docs/runtime/getting-started/add-a-machine) installs an agent on the same machine or on another.
4. [Deploy a web service](/docs/runtime/getting-started/first-deployment) leads from an empty workspace to a page that
   you can open, and then changes it and goes back.

Once you depend on an installation, read
[Back up and upgrade](/docs/runtime/getting-started/backup-and-upgrade). If you already run your applications with
Docker Compose, Ansible, Pterodactyl, or Pelican,
[Coming from another platform](/docs/runtime/getting-started/coming-from-another-platform) compares the two and says
what you would give up.
