---
title: Hosting without a panel
description: Running game servers, bots, and similar software directly with Runtime, and what a panel can still do better.
status: experimental
sidebar:
    order: 6
---

Game servers and bots are often run with a panel such as Pterodactyl or Pelican. Runtime can run the same software by
itself on Docker, next to your web services and workers. This page compares the two, so that you can judge whether that
is enough for you.

## The pieces

| A panel has | In Runtime |
| --- | --- |
| An egg | A [template](/docs/runtime/configuration/templates), which has versions and typed variables. Existing eggs can be [imported](/docs/runtime/configuration/importing-eggs) |
| A server | An instance of an application |
| A node with Wings | A machine with an [agent](/docs/runtime/concepts/agents) |
| Allocations | [Ports](/docs/runtime/applications/networking), which the agent chooses or you fix |
| An installation script | The [installation procedure](/docs/runtime/deployment/procedures) of the workload |
| A console and a file manager | [Console](/docs/runtime/applications/console) and [live files](/docs/runtime/applications/files) |
| Subusers | [Roles on a single instance](/docs/runtime/security/permissions#access-to-one-instance) |
| The text that marks a server as started | A [readiness check](/docs/runtime/deployment/readiness) of the kind `console` |

The main difference is where settings live. A panel holds the files of each server separately, and a change to forty
servers is made forty times. In Runtime, the servers of a group share their files and differ only where you want them
to. Each change is reviewed, can be undone, and reaches the servers in a deployment that stops if one of them does not
start.

## Three settings that game servers need

- **A volume for the world.** Otherwise it lies among the files of the release and is lost with the instance after 30
  days. The mount of the volume may be inside the directory of the release.
- **A shutdown that saves.** Use `stop` with the console command of the server, and a `stopSeconds` that is long enough
  for your largest world.
- **A fixed port** if players enter the address directly. Behind a proxy such as Velocity, automatic ports are better.

Games often write into their own configuration files at every start. If Runtime delivered such a file as a whole, every
start would count as an edit. The workload's `settings` therefore change individual values in a file that the game owns:

```yaml
settings:
  - path: server.properties
    patch:
      operations:
        - op: set
          path: [max-players]
          value: ${max-players}
```

[A game server](/docs/runtime/configuration/examples/game-server) shows all of this with Paper.

## What is still missing

Consider these before you give up a panel. None of them works yet:

- [Backups](/docs/runtime/fleet/backups) and [moving a server to another machine](/docs/runtime/fleet/moving-instances)
- Schedules, for example for a nightly restart
- [SFTP](/docs/runtime/applications/sftp-and-ssh-keys) for people who use a desktop program for their files
- Databases that are created together with a server
- [Importing an existing panel](/docs/runtime/getting-started/coming-from-pterodactyl-or-pelican) with its servers and
  users

If you depend on one of them, keep the panel and let Runtime
[manage servers in it](/docs/runtime/deployment/providers/panels). Also keep in mind that containers are not a
sufficient separation between customers who do not trust each other, whether a panel or Runtime starts them.
