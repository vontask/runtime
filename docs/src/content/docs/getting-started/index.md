---
title: Getting started
description: What Vontask Runtime is, how to install it from source, and how to make a first deployment.
status: experimental
---

Vontask Runtime is a self-hosted platform for deploying applications to machines that you control. A server keeps the
desired configuration, the history of every change, and the releases built from it. A small agent runs on each machine,
receives releases from the server, and keeps the applications on that machine running. You reach both through a
dashboard, a command-line client, and an HTTP API.

This section takes you from a checkout to an application that is running and reachable. Runtime has no release yet, so
installation means building the server, the agent, and the dashboard from source, or building their container images
locally. There is no package, installer, or download to fetch.

## What this section covers

- **Introduction.** What problem Runtime solves, which parts exist, and what it deliberately leaves to other tools.
- **How Runtime works.** The server, the agent, the database, and the way a change travels from a draft to a running
  application.
- **Installation.** PostgreSQL, the server, the first administrator, TLS behind a reverse proxy, and enrolling an agent.
- **First deployment.** A single web service from an empty workspace to a reachable address, with the dashboard, the
  command-line client, and the API.
- **Coming from another platform.** What transfers from Pterodactyl, Pelican, Compose, or Ansible, and what does not.

[Coming from Pterodactyl or Pelican](/docs/runtime/getting-started/coming-from-pterodactyl-or-pelican) describes the
migration path that is still planned. The pages about installation and the first deployment are being written as the
installation steps are verified.

## Before you begin

You need a machine for the server and a machine for each agent, with Docker available on the agents. The server needs
PostgreSQL. The development environment in the runtime repository uses the same components and is the quickest way to
see a complete installation work.

The capabilities described here are marked **experimental** until installation has been tested from the published
pages alone. That test is one of the completion criteria of the documentation milestone in the
[roadmap](https://github.com/vontask/runtime/blob/main/ROADMAP.md#18-documentation-and-developer-experience).
