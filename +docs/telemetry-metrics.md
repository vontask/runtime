# Telemetry Metrics

Runtime reports on itself in two ways. Prometheus metrics describe a server or an agent to the people who operate the
installation. Measured use describes machines and instances to the members of a workspace, through the public API.
Applications can add numbers of their own, such as players online, which reach the same people the same way.

## Annotated Contents

- [Serving metrics](#serving-metrics) - **Mandatory:** The listener, and who can read it.
- [Labels](#labels) - **Mandatory:** What a metric may never contain.
- [Server metrics](#server-metrics) - **Reference:** Names, and how to combine several servers.
- [Agent metrics](#agent-metrics) - **Reference:** Names, and the state of the machine.
- [Measured use](#measured-use) - **Mandatory:** Values, freshness, unknown values, and retention.
- [Measuring providers](#measuring-providers) - **Mandatory:** What a provider supplies, and what it may leave out.
- [Application metrics](#application-metrics) - **Mandatory:** Declaring, reading, and storing an application's numbers.
- [Aggregation](#aggregation) - **Mandatory:** What a summary over several instances counts.

## Serving metrics

Metrics are off until an operator names an address for them, and the public port never serves them:

| Process | Setting |
| --- | --- |
| `runtime-server` | `RUNTIME_METRICS_LISTEN` |
| `runtime-agent` | `-metrics` or `RUNTIME_AGENT_METRICS_LISTEN` |

`GET /metrics` on that address needs no credential, so everybody who can connect can read it. Use `127.0.0.1:9090`
with a collector on the same machine, or an address that only the monitoring network reaches. The process logs a
warning when the address is not a loopback address. An address that is already in use stops the process at startup.

## Labels

A label holds one of a fixed set of values that the code defines, such as a state, an HTTP method, a class of status
such as `5xx`, or a route pattern from the OpenAPI document. It never holds a workspace, scope, application, or
instance, a name that somebody chose, a path from a request, or an error message. Each of these could reveal one tenant
to another reader, or create a new time series for every value. Requests that match no route share one value.

Questions about one workspace belong to the API, which checks permissions.

## Server metrics

| Metric | Meaning |
| --- | --- |
| `runtime_http_requests_total` | Finished requests by `method`, `route`, and class of `status` |
| `runtime_http_request_duration_seconds` | Histogram by `route` |
| `runtime_database_connections` | Connections of this server by `state` |
| `runtime_agents`, `runtime_instances` | By `state`. Instances are those placed on an agent |
| `runtime_unplaced_instances` | Instances that wait for an agent |
| `runtime_operations`, `runtime_deployments` | Unfinished ones by `state` |
| `runtime_live_targets` | Targets to which published configuration is applied by itself, by `state` |
| `runtime_webhooks` | By `state` |
| `runtime_webhook_messages_pending` | Messages that enabled webhooks have not accepted yet |
| `runtime_loop_changes` | Undecided live changes by `state` |
| `runtime_loop_targets` | Applications in an environment where Loop is `suspended`, or where its reconciliation is `failing` and repeated, by `state` |
| `runtime_audit_destinations_failing` | Enabled audit destinations that do not accept records |
| `runtime_audit_records_unsealed` | Audit records that wait to be sealed |
| `runtime_discovered_files` | Files that no release owned when they were found, by `state` |
| `runtime_discovery_searches` | Instances by the `result` of their latest search |
| `runtime_inventory_up` | `0` when the numbers from the database could not be read |
| `runtime_build_info` | Always `1`, with the `version` |

The first three describe one server, so add them up over all servers. The others, down to the unsealed records, count
the whole installation and are the same on every server. Use `max` for them, because `sum` would count everything once
for each server. They are read from the database at most every 10 seconds. When that fails they are absent instead of
zero, and an alert should therefore also watch `runtime_inventory_up`.

Both processes also export the usual Go runtime and process metrics.

## Agent metrics

| Metric | Meaning |
| --- | --- |
| `runtime_agent_connected` | Whether the control plane answers this agent |
| `runtime_agent_operations_total` | Finished operations by `kind` and `status` |
| `runtime_agent_instances` | Instances by the `state` last observed |
| `runtime_agent_provider_available` | Whether each `provider` answered the latest report |
| `runtime_agent_policy_age_seconds` | Time since the control plane last confirmed the policy bundle |
| `runtime_agent_live_changes` | Managed files that differ from their release where policy detects it |
| `runtime_agent_restorations_total` | Restorations of live files by `status` |
| `runtime_agent_noncompliant_instances` | Instances that lacked policy or evidence beyond their grace period |
| `runtime_agent_machine_cpu_cores` | Processor cores in use |
| `runtime_agent_machine_memory_bytes`, `runtime_agent_machine_disk_bytes` | By `kind`, used and total |
| `runtime_agent_machine_network_bytes_per_second` | By `direction` |

They come from the agent itself and stay available while the control plane is not.

## Measured use

An agent measures its machine and its running instances every 30 seconds, and the size of an instance's files and volumes
every five minutes. It sends the latest values with its reports. `GET /agents/{agentId}/usage` and
`GET /instances/{instanceId}/usage` return them to anybody who may read the agent or instance, and capacity includes
the current use of every machine.

| Value | Machine | Instance |
| --- | --- | --- |
| Processor | Thousandths of a core in use, averaged since the previous measurement | The same |
| Memory | In use and total | In use, without caches that the system can drop |
| Disk | In use and total on the disk that holds the agent's data | Size of the instance's files and volumes |
| Network | Bytes per second over physical interfaces | Bytes per second of its own network |

- **Source and time.** A measurement names what measured it, which is `machine` or a provider, and when. The time comes
  from the server's clock and the age that the agent sent.
- **Freshness.** A measurement is `fresh` for 90 seconds while its agent reports. An older one stays visible with its
  time and must not be shown as the present.
- **Unknown values.** What could not be measured is absent and listed in `unknown`. It is never zero, an estimate, or
  the limit of the instance. Rates are unknown until the second measurement and after a restart. The size of an
  instance with more than 500,000 files and directories is unknown, because counting them would load the disk.
- **Retention.** The last measurement of every five minutes is kept for 24 hours. Longer histories belong in a metrics
  system.

Use informs people and external provisioners. Placement, policies, and deployments never depend on it.

## Measuring providers

A provider that can measure its instances implements `agent.Metered`. It returns counters since each process started,
and the agent calculates the rates and notices restarts. A provider leaves out a value that it cannot read, and an
instance that it cannot read at all.

The `docker` provider measures processor, memory, and network. The `files` provider runs no process, so only the size of
the files is known. For any provider without `Metered`, processor, memory, and network are unknown.

## Application metrics

A workload declares which numbers the application publishes about itself and where the agent reads them:

```json
{"metrics": {"port": "web", "path": "/metrics", "intervalSeconds": 30, "values": {
  "players_online": {"series": "game_players", "labels": {"world": "spawn"}, "unit": "players"},
  "logins": {"series": "game_logins_total", "kind": "counter", "sum": true}
}}}
```

The application answers at a TCP port of the workload in the Prometheus text format. `path` and `intervalSeconds`
default to `/metrics` and 30, and the interval lies between 10 seconds and an hour. A workload declares at most 20
metrics, and everything else in the answer is ignored. `kind` is `gauge` unless it says `counter`. A metric reads
the one series that has all of its `labels`. If several match, `sum` adds them, and without it the metric has the problem
`ambiguous`. The declaration cannot contain variables. Like the rest of the workload it is inherited, so an environment
can change one metric or remove it with `null`. Changing it needs a new release, but does not recreate the container.

- **Requests.** The agent connects only to the port that its provider publishes for the instance, as the readiness check
  does. It follows no redirect, uses no proxy, sends no credential, and accepts only status 200. A request ends after
  5 seconds or 1 MiB, and at most 1,000 series of one name are read. No more than 16 requests run at once.
- **Providers.** `docker`, `pterodactyl`, and `pelican` implement `agent.Reachable`. With any other provider, every metric
  has the problem `unsupported`.
- **Reports.** A report carries the latest readings with their age, up to 5,000 of them. If the application gives its
  samples a time, the age counts from there. A counter also has its increase per second, which needs two readings of
  the same process.
- **Problems.** A failed reading has no value and says why with a fixed code: `unsupported`, `not_running`, `unreachable`,
  `timeout`, `status`, `too_large`, `malformed`, `absent`, `ambiguous`, or `out_of_range`. The answer itself is neither
  logged nor sent on.
- **States.** The server compares readings with what the instance's desired release declares. A metric is `fresh` while
  its agent reports and the value is younger than two intervals and 30 seconds. Afterwards, or as soon as the
  application has stopped, it is `stale` and keeps its value and time. Without any value it is `missing`. Neither is
  ever shown as zero.
- **Retention.** The latest value is kept as long as the release declares the metric, and the last value of every five
  minutes for six hours.

`GET /instances/{instanceId}/metrics` returns the metrics of one instance with that history. A name, unit, or label value
is visible to everybody who may read the instance or its configuration, so it must not contain a secret.

Prometheus metrics of the server and the agent never include these numbers, because their names and instances would
break the rule for [labels](#labels). A collector that needs them can read the application directly.

## Aggregation

`GET /metrics` summarises every metric over a workspace, or over the application or group in `scopeId`, and optionally
one environment. A group covers its included members too, and counts each instance once. Metrics with the same name but
another unit or kind are summarised apart, because their values cannot be added.

- `fresh`, `stale`, and `missing` count the instances whose release declares the metric. A stopped instance is counted
  as stale or missing.
- `sum`, `average`, `minimum`, and `maximum` use only fresh instances: the value of a gauge, and the increase per second
  of a counter. They are absent, not zero, when there is nothing to include.
- `covered` is how many instances those four include. It is smaller than `fresh` while a counter has no rate yet.
- Only instances that the caller may read take part. For a chosen scope, `incomplete` says that others exist.

`GET /metrics/{metricName}/instances` lists what each instance reports, and can select one state.
