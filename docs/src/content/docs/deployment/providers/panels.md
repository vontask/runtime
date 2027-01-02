---
title: Pterodactyl and Pelican
description: Letting Runtime create and deploy game servers in an existing Pterodactyl 2 or Pelican panel.
status: experimental
sidebar:
    order: 3
---

If you already run a panel, Runtime can work with it instead of replacing it. Each instance becomes one server in the
panel. Runtime delivers its files, starts and stops it, and checks whether it works. Your users keep their access to the
panel, including its console and file manager.

Use this if people depend on the panel. Otherwise [Docker](/docs/runtime/deployment/providers/docker) is simpler and can
do more. Taking over an existing server with its settings is
[planned](/docs/runtime/getting-started/coming-from-pterodactyl-or-pelican) and does not work yet.

## Requirements

- Pterodactyl 2.x or Pelican 1.x. Pterodactyl 1.x lacks a part of the interface that Runtime needs.
- One Runtime agent for each node, on the same machine as Wings. It needs access to the Docker socket and, as root, to
  the files of the servers.

Runtime works with an unmodified panel, and uses neither its database nor the token of its node.

## Preparing the panel

1. Import `deploy/panel/pterodactyl-egg.json` from Runtime's source, which both panels accept. Add a variable to the egg
   for every name that your workloads use in `environment`.
2. Create a user without administrator rights who will own the servers, and create a client API key for that user.
3. Create an application API key that can write servers, and read nodes, allocations, and eggs.
4. Create an allocation on the node for every port that the workloads need.

Runtime refuses a client key that belongs to an administrator. Such a key could control every server of the panel, and
not only those of Runtime.

## Setting up the agent

Add the provider to the agent's settings. For Pelican, the provider is `pelican`, and the names begin with
`RUNTIME_PELICAN_`:

```properties
RUNTIME_PROVIDERS=docker,pterodactyl
RUNTIME_PTERODACTYL_URL=https://panel.example.com
RUNTIME_PTERODACTYL_APPLICATION_KEY_FILE=/etc/vontask/application-key
RUNTIME_PTERODACTYL_CLIENT_KEY_FILE=/etc/vontask/client-key
RUNTIME_PTERODACTYL_NODE=1
RUNTIME_PTERODACTYL_USER=4
RUNTIME_PTERODACTYL_EGG=17
```

The three numbers are the IDs that the panel shows for the node, the user from step 2, and the egg. If Wings keeps its
servers elsewhere than in `/var/lib/pterodactyl/volumes`, set `RUNTIME_PTERODACTYL_VOLUMES` as well. If the agent runs
in a container, mount that directory and the two key files.

After a restart of the agent, use the provider like any other:

```cli
runtime target set community/survival --env production --provider pterodactyl --replicas 1
```

## What a panel cannot do

Runtime refuses a workload that the panel could carry out only in part, before it changes anything:

| Workload | In a panel |
| --- | --- |
| `image` | Has to be an image made for the panel, which reads the variable `STARTUP` |
| `mount` | Always `/home/container` |
| `user` | Chosen by the panel, and cannot be set |
| `environment` | Only names that the egg defines. Secrets are refused, because the panel would show them to its users. Put them into a file |
| `ports` | Each needs an allocation on the node. The port has the same number inside and outside of the container |
| `command` | Arguments can contain only letters, digits, and a few symbols |

The egg that comes with Runtime installs nothing, because the files come from the release. Runtime cannot manage a file
that an egg rewrites at every start, and refuses a release that contains one.

## Working side by side

- **During a deployment, the server is suspended in the panel** while its files are replaced. Otherwise somebody could
  start it with half of them. Panel users are disconnected from its console and can return afterwards.
- **To keep a server stopped, stop it in Runtime.** If you suspend it in the panel during a deployment, Runtime ends
  that suspension too, since the panel does not say who requested it.
- **Files that panel users change** count as edits outside of Runtime. [Live changes](/docs/runtime/loop) decides what happens
  to them.
- **If the panel is down, no server can be started.** Running ones continue. Wings asks the panel before each start,
  which Runtime cannot avoid.

When an instance is removed, Runtime moves its files into the agent's data directory before it deletes the server,
because the panel would delete them too. Databases that the panel created for the server are lost.

## If a deployment reports `adoption_required`

The panel has a server for this instance that belongs to another agent. This happens if you have set up the machine
again and its agent has received a new identity. Runtime does not take over such a server by itself. Check on the
machine that it is the right one, and adopt it:

```sh
runtime-agent orphans -provider pterodactyl
runtime-agent adopt -provider pterodactyl -instance <instance-id>
```

Adoption changes neither the files nor the running server. Deploy again afterwards.
