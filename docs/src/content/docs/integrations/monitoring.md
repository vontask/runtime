---
title: Monitoring
description: Prometheus metrics of the server and agents, useful alerts, and collecting numbers from your applications.
status: experimental
sidebar:
    order: 5
---

Runtime offers two kinds of numbers, for different people. The server and the agents publish metrics for Prometheus,
which tell the operators whether Runtime itself works. In addition, Runtime records how much the machines and instances
use and can collect numbers from your applications, which the members of a workspace see.

## Metrics of the server and the agents

Both are off until you choose an address for them:

| Process | Setting |
| --- | --- |
| Server | `RUNTIME_METRICS_LISTEN=127.0.0.1:9090` |
| Agent | `RUNTIME_AGENT_METRICS_LISTEN=127.0.0.1:9091` |

The metrics are then available at `/metrics` on that address, without a password. Use an address that only your
monitoring can reach. In a container, `127.0.0.1` means the container itself. Listen on `0.0.0.0:9090` there, and
publish the port only on an address of the machine that is not public:

```yaml
services:
  server:
    environment:
      RUNTIME_METRICS_LISTEN: 0.0.0.0:9090
    ports:
      - "127.0.0.1:9090:9090"
```

The server logs a warning in this case, because it cannot see how the port is published.

The metrics contain no names of workspaces or applications. They are meant for the operators of the installation, who do
not necessarily have access to every workspace.

### What to alert on

| Expression | Why |
| --- | --- |
| `up == 0` | Prometheus cannot reach the server or an agent |
| `runtime_inventory_up == 0` | The server cannot read its database |
| `max(runtime_agents{state="offline"}) > 0` | A machine has no connection. Its applications continue, but cannot be changed |
| `max(runtime_unplaced_instances) > 0`, for 10 minutes | No machine fits an instance |
| `max(runtime_audit_destinations_failing) > 0` | The audit log does not reach one of its destinations |
| `max(runtime_recovery_overdue) > 0` | Runtime itself has had no successful backup for too long |
| `max(runtime_webhooks{state="failing"}) > 0` | The receiver of a webhook does not accept messages |
| `runtime_agent_provider_available == 0` | An agent cannot reach Docker or the panel |
| `rate(runtime_http_requests_total{status="5xx"}[5m]) > 0` | Requests are failing in the server |

If you run several servers, all of them report the same numbers for agents, instances, and webhooks. Combine them with
`max` and not with `sum`, which would count everything several times. Only the metrics for requests and database
connections belong to a single server and can be added up.

A [webhook](/docs/runtime/integrations/webhooks) for `agent.offline` and `agent.online` tells another system about the
same, without Prometheus. Runtime waits 90 seconds before it announces a silent machine, and again after the server
has started, so a restart announces nothing.

Agents continue to answer while the server is down. `runtime_agent_connected` therefore shows an interruption from their
side, and `runtime_agent_policy_age_seconds` shows for how long it has lasted.

## Use of machines and instances

Every agent measures its machine and instances every 30 seconds. The dashboard shows the use of processor, memory, disk,
and network, and the client shows the current values:

```cli
runtime agent usage <agent>
```

```cli
runtime instance usage <instance>
```

A value that could not be measured is shown as unknown and never as zero. This concerns rates directly after a start,
which need two measurements, and applications without a container. Runtime keeps the measurements for a day. For longer
histories, use Prometheus.

These values are for information. Runtime places instances by what they [reserve](/docs/runtime/applications/limits) and
not by what they happen to use.

## Numbers from your applications

An application often knows best how it is doing: how many players are online, or how many orders are waiting. If it
publishes such numbers in the format of Prometheus, Runtime can read them and add them up over all instances.

Declare them in the workload, next to the port at which the application answers:

```yaml
ports:
  - name: http
    container: 8080
metrics:
  port: http
  path: /metrics
  intervalSeconds: 30
  values:
    open_orders:
      series: shop_open_orders
      unit: orders
    orders:
      series: shop_orders_total
      kind: counter
      sum: true
```

`series` is the name that the application uses. A `counter` only ever increases, so Runtime also calculates its increase
per second. If the application divides a series by labels, either choose one with `labels` or add all of them with
`sum`. A workload can declare 20 numbers.

After the next deployment, the values of all instances are available together:

```cli
runtime metric list --scope shop --env production
```

```cli
runtime metric instances open_orders --scope shop
```

The summary includes only instances with a current value. `STALE` counts those whose last value is too old, for example
because they are stopped, and `MISSING` those that never supplied one. If a value is missing, the list of instances
names the problem:

| Problem | Meaning |
| --- | --- |
| `unreachable`, `timeout` | The application does not answer at this port |
| `status` | The answer was not 200. The path may be wrong, or the application demands a password |
| `malformed`, `too_large` | The answer is not in the format of Prometheus, or exceeds 1 MiB |
| `absent` | The answer does not contain this series |
| `ambiguous` | Several series match. Choose one with `labels`, or set `sum` |
| `unsupported` | The [provider](/docs/runtime/deployment/providers/files) runs no container |

Everybody who can see the instance also sees these numbers and their names, so they must not contain anything
confidential.
