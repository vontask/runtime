---
title: Docker
description: How Runtime runs an application as a container, what it sets up around it, and what a machine needs for it.
status: experimental
sidebar:
    order: 1
---

The provider `docker` runs one container for each instance. Runtime creates, starts, and removes it, and the image can
come from any registry. The machine needs Docker Engine, but neither Compose nor Swarm.

## The workload

Everything about the container is in the workload. This is a fairly complete one:

```yaml
image: ghcr.io/example/storefront:2.4.1
command: [node, server.js]
user: "1000:1000"
mount: /app/config
environment:
  DATABASE_URL: postgres://shop:${database.password}@db.internal/shop
ports:
  - name: web
    container: 3000
resources:
  memoryBytes: 268435456
  cpuMillis: 250
readiness:
  kind: http
  port: web
  path: /health
stopSeconds: 20
```

| Field | Meaning |
| --- | --- |
| `image` | The image. Use an exact version or a digest. With `latest`, two machines can run different programs under the same release |
| `command` | Replaces the command of the image |
| `user` | The numeric user in the container. Set it if the image starts as root without needing to. Runtime adds a user that the image does not know, called `container`, with `mount` as its home |
| `mount` | Where Runtime's files appear in the container. Required |
| `environment` | Variables for the process, which can contain secrets |
| `ports` | Ports to [publish](/docs/runtime/applications/networking) |
| `resources` | What the instance [reserves](/docs/runtime/applications/limits) on the machine |
| `readiness`, `stop`, `crash` | How the application [starts and ends](/docs/runtime/deployment/readiness) |
| `volumes` | Directories for [data that must be kept](/docs/runtime/applications/volumes) |

`mount` hides whatever the image has at that path. Choose a directory that is meant for configuration, and not the one
in which the image keeps its program, unless your files are to replace it.

A group can define most of a workload and leave the image to each application, since a
[patch](/docs/runtime/configuration/patches) can change a single field.

## Files

The files of the release are in a directory on the machine, which is mounted at `mount`. The application can write there
as well. Its own files stay through deployments, because Runtime replaces only what it delivered. For data that matters,
use a volume, which no deployment touches and which survives the instance.

## Private images

Store the access to a registry once for the workspace:

```sh
runtime registry set ghcr.io --username deploy-bot --file token.txt
```

In the dashboard it is under **Settings** and **Image registries**. Runtime uses it for images whose name begins with
that host, and passes it to Docker only for the download. For Docker Hub, use the host `docker.io`.

Images that Runtime downloaded and that nobody uses any more are removed after 7 days. Images that were on the machine
before are left alone. `RUNTIME_IMAGE_RETENTION` on the agent changes the period.

## What Runtime sets for every container

- **No additional rights.** The container has no Linux capabilities, apart from a few for images that start as root, and
  cannot obtain any.
- **A network of its own.** Applications cannot reach each other by container name.
  [Networking](/docs/runtime/applications/networking) shows how they communicate.
- **Limits.** Memory and CPU are limited to what is reserved unless you set `limits`, and the number of processes to
  2,048.
- **Labels.** Runtime recognises its containers by labels, and leaves all others on the machine alone.

Do not change these containers with `docker` commands. The next deployment replaces them, and your change is lost.

## Requirements and limits

- One application is one container. A service with several parts becomes several applications in one group.
- Runtime does not build images. Build them before you deploy, for example in your
  [pipeline](/docs/runtime/integrations/continuous-integration).
- The networks need free address ranges. The agent takes them from `10.213.0.0/16` and `172.30.0.0/16`, and skips parts
  that the machine already uses. Set `RUNTIME_NETWORK_RANGES` if other machines in your network have such addresses.
- Containers use the name servers of the machine. Set `RUNTIME_DNS_SERVERS` on the agent, for example to `10.0.0.53`, if
  your applications need others to find private names.
