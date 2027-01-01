---
title: A game server
description: A Minecraft server with Paper, a fixed port, a world that survives deployments, and a clean shutdown.
status: experimental
sidebar:
    order: 3
---

Game servers differ from web services in three ways. Their world has to survive every deployment, they save it only if
they are stopped properly, and they write their own configuration files. The template for Paper in Runtime's source takes
care of all three.

You accept the [Minecraft EULA](https://aka.ms/MinecraftEULA) through a variable, and the server does not start
otherwise. You need a workspace with the environment `production`, an agent on a machine with 2 GiB of free memory, and a
copy of Runtime's source.

## 1. Store the template

```sh
runtime group create community
runtime template create "Minecraft Paper" --scope community -f deploy/templates/minecraft-paper.json
runtime application create community/survival --name Survival
```

## 2. Choose a fixed port

Players enter an address, so the port should not depend on chance. `ports.yaml` replaces the template's list of ports:

```yaml
ports:
  - name: minecraft
    container: 25565
    host: 25565
```

## 3. Publish and deploy

Add the workload before the template, because both are stored in the same entry:

```sh
runtime draft create "Add the survival server"
runtime draft set workload "Add the survival server" community/survival -f ports.yaml
runtime template use "Minecraft Paper" "Add the survival server" community/survival \
  --set accept-eula=true --set motd="Welcome ashore" --set max-players=40
runtime draft publish "Add the survival server"

runtime target set community/survival --env production --provider docker --replicas 1
runtime deploy community/survival --env production --wait
```

The first deployment takes a few minutes. It downloads Paper, checks its digest, and waits until the server reports that
it is done. Then connect with the game to the address of the machine.

## Working with the server

`runtime console` reads the console and sends commands to it:

```cli
runtime console send survival-production-0 "say Restarting in five minutes" --app community/survival --env production
```

The message of the day and the player limit are variables. They are written into `server.properties` before each start,
and the rest of that file belongs to the server. A changed value reaches the game with the next deployment, which sends
`stop` and gives the server 90 seconds to save the world.

## The world

The worlds are in the volume `worlds`, apart from the files of the release, so a rollback does not undo what has happened
in the world. Runtime has no backups of volumes yet, and the world exists only on the machine on which the instance runs.
Copy it yourself before you change `minecraft-version`.
