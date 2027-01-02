---
title: Add a machine
description: Add the server's own machine or another one by installing an agent on it, and remove it again.
status: experimental
sidebar:
    order: 3
---

An agent turns a machine into a place where applications can run. This page adds one, either on the machine that runs the
server or on another. The second case differs only in how the agent is started.

## Requirements

- A running [server](/docs/runtime/getting-started/installation) and the role `admin` in the workspace, which its creator
  has.
- Docker Engine on the machine. It does not need Compose.
- The machine must reach the server's public address. It needs no inbound port for Runtime, only those that your
  applications publish.

An agent controls Docker, which gives it the same power as root on that machine. Do not share a machine between an agent
and people or software that you would not trust with each other.

## 1. Create a setup token

A token lets one agent join one workspace. It works once and expires after an hour unless you choose another time.

In the dashboard, open **Infrastructure**, then **Machines**, choose **Add a machine**, and give the machine a name. The dashboard then shows a
complete command for another machine. With the client:

```cli
runtime enrolment create --name machine-1
```

The token is shown only now. The name given here is the one that the agent keeps, whatever its own settings say. You can
change it later with `runtime agent update`.

## 2. Start the agent

### On the server's machine

The Compose file from the installation contains an agent that is not started by default. Pass the token once:

```sh
cd /opt/runtime
RUNTIME_ENROLMENT_TOKEN=vte_... docker compose --profile agent up --detach
```

The agent keeps its identity in `/var/lib/vontask-agent` and does not need the token again. From now on, add `--profile
agent` to Compose commands that should include the agent.

### On another machine

The agent's image has to be available there. Until images are published, copy it from the machine where you built it:

```sh
docker save "ghcr.io/vontask/runtime-agent:$VERSION" | ssh root@machine-2.example.com docker load
```

Then run this on the new machine as root, with your token, address, and version:

```sh
install -d -m 0700 /var/lib/vontask-agent
docker run --detach --name vontask-agent --restart unless-stopped \
  --network host --user 0:0 \
  --cap-drop ALL --cap-add CHOWN --cap-add DAC_OVERRIDE --cap-add FOWNER \
  --security-opt no-new-privileges:true \
  --volume /var/run/docker.sock:/var/run/docker.sock \
  --volume /var/lib/vontask-agent:/var/lib/vontask-agent \
  --env RUNTIME_SERVER_URL=https://runtime.example.com \
  --env RUNTIME_ENROLMENT_TOKEN=vte_... \
  --env RUNTIME_DATA_DIRECTORY=/var/lib/vontask-agent \
  --env RUNTIME_PROBE_ADDRESS=127.0.0.1 \
  --env RUNTIME_AGENT_LABELS=region=au \
  "ghcr.io/vontask/runtime-agent:$VERSION"
```

Three of these options are easy to get wrong:

- **The data directory has the same path inside and outside the container.** Docker mounts the files of applications from
  the machine, so the agent and Docker have to mean the same directory.
- **The agent runs as root.** Containers create files under accounts of their own, and only root can replace or delete
  them. Without root the agent starts with a warning, and deployments that meet such a file fail.
- **`RUNTIME_PROBE_ADDRESS` names the loopback address.** An agent on the machine's own network cannot find out by itself
  that it runs in a container there, and readiness checks of ports would fail.

If the server's certificate comes from a private authority, mount that certificate as well and name it in
`SSL_CERT_FILE`.

## 3. Check that it reports

```cli
runtime agent list
```

The agent appears within a few seconds with the state `online`. In the dashboard it is listed under **Infrastructure**, then **Machines**, with the
memory and CPU it offers. If it does not appear, look at its log with `docker compose logs agent` or, on another machine,
`docker logs vontask-agent`.

## Labels

Labels describe a machine, such as its region or its disks, and an application can ask for them. They are part of the
agent's own settings and are read when it starts:

```properties
RUNTIME_AGENT_LABELS=region=au,disk=ssd
```

An application whose target requires `region=au` is then placed only on machines with that label.
[Applications and instances](/docs/runtime/concepts/applications-and-instances#how-a-machine-is-chosen) explains how
Runtime chooses among them.

## Remove a machine

First stop new instances from being placed there. Instances that are already on the machine stay:

```cli
runtime agent update machine-2 --cordon
```

Scale down what runs there, and then withdraw the agent's credential:

```cli
runtime agent revoke machine-2
```

**Revoking does not stop anything on the machine.** Its applications keep running without supervision until you remove
their containers. Afterwards, remove the agent itself with `docker rm --force vontask-agent`. The directory
`/var/lib/vontask-agent` holds the files and volumes of the applications, so delete it only when you no longer need them.
