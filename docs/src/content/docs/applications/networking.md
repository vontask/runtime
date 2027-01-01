---
title: Networking
description: Publishing ports, putting a proxy in front of an application, and letting applications reach each other.
status: experimental
sidebar:
    order: 2
---

Every instance has a network of its own. It can open connections to the outside, and nothing can reach it except through
the ports that its workload publishes. Applications on the same machine are separated from each other in the same way.

## Publishing a port

```yaml
ports:
  - name: web
    container: 3000
  - name: game
    container: 25565
    host: 25565
  - name: voice
    container: 9987
    protocol: udp
```

`container` is the port on which the program listens inside the container. `name` is yours to choose, and lets the
readiness check and variables refer to the port.

Whether to set `host`, the port on the machine, depends on who has to know it:

- **Without `host`**, the agent picks a free port between 20000 and 29999, which the instance keeps through deployments.
  Several instances can then run on one machine. Use this for everything behind a proxy. `RUNTIME_PORT_RANGE` on the
  agent changes the range.
- **With `host`**, the port is always the same, as players or a firewall rule expect it. Each machine can then hold only
  one instance of the application, and a second one waits as `pending`.

Keep fixed ports out of the range that the agent uses for its own choice.

### Publishing on one address

A port is published on every address of the machine. If the machine has several, `address` limits it to one of them:

```yaml
ports:
  - name: game
    container: 25565
    host: 25565
    address: 203.0.113.7
```

Another program can then use the same port number on a different address. The address has to belong to the machine on
which the instance runs, so combine it with [labels](/docs/runtime/fleet) that lead to that machine. A
private address keeps the port away from the internet.

:::caution[Published ports are open on every address of the machine]
Unless a port has an `address`, Docker opens it on all of them. Docker opens them past most host firewalls, including `ufw`. If a port should not be reachable from the internet, block
it in front of the machine, for example in the firewall of your hosting provider.
:::

## Putting a proxy in front

Runtime does not route web traffic. Use a proxy such as Caddy, nginx, or HAProxy for names, certificates, and the
distribution among several instances. The proxy can be an application in Runtime itself or run beside it.

It has to know the addresses of the instances. With a fixed port they never change. With an automatic one, let each
instance announce itself. These two variables contain what others need to reach it:

```yaml
environment:
  ANNOUNCE: ${runtime.machine.address}:${runtime.port.web}
```

Use [hooks](/docs/runtime/deployment/hooks) to take an instance out of the proxy before it is replaced.

## Connecting applications

There are no common networks yet, so one application cannot reach another by its container name. They communicate
through published ports, also on the same machine:

1. Give the service that others need, such as a database or queue, a fixed `host` port.
2. Define its address once as a variable on the group that the applications share, for example `queue.host` with the
   value `10.20.0.11`.
3. Use the variable in the `environment` of every application that connects to it.

[A web service with a worker](/docs/runtime/configuration/examples/web-service-with-worker) is a complete example.

Because the port is open on every address of the machine unless you set `address`, **protect such a service with a password**, and restrict the
port to your private network in front of the machine. The separation between instances does not protect published ports.
Other applications on the machine can reach them as well.

### The address of the machine

`${runtime.machine.address}` is the address with which the agent reaches the server. If both run on the same machine,
this can be `127.0.0.1`, which inside a container means the container itself. Connections then fail although the address
looks right. Set the address that others should use on the agent, and deploy again:

```properties
RUNTIME_MACHINE_ADDRESS=10.20.0.11
```

## Finding a connection problem

1. `runtime instance list` shows whether the instance is `running` and `ready`. The readiness check connects from the
   machine, so a successful check proves that the application listens on the port.
2. Try the published port from the machine itself. If that works and a connection from elsewhere does not, a firewall is
   in between.
3. If not even that works, the program probably listens only on `127.0.0.1` inside its container. It has to listen on
   `0.0.0.0`.
