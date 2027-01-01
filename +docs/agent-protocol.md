# Agent Protocol

An agent is a background service on each managed machine that carries out Runtime's work there. It makes outbound HTTPS
requests to the control plane, so managed machines need no inbound access. The wire types are in `internal/protocol`.

## Annotated Contents

- [Requests](#requests) - **Mandatory:** The endpoints and their authority.
- [Enrolment](#enrolment) - **Mandatory:** Repeating a request whose response was lost, and storing the credential.
- [Leases](#leases) - **Mandatory:** Timing, renewal, and fencing.
- [Placement generations](#placement-generations) - **Mandatory:** Which agent may run or write an instance.
- [Operations](#operations) - **Mandatory:** What each operation kind guarantees.
- [Instance values](#instance-values) - **Mandatory:** Values resolved on the agent, and allocated ports.
- [Damaged records](#damaged-records) - **Mandatory:** Recovery without repeating an effect of unknown outcome.
- [Reports](#reports) - **Mandatory:** How observed state is replaced.
- [Providers](#providers) - **Mandatory:** Capabilities instead of assumed uniformity.
- [Limits and storage](#limits-and-storage) - **Mandatory:** What a machine enforces, and what each volume keeps.
- [Images and registries](#images-and-registries) - **Mandatory:** Access to private images, and which are removed.
- [Crashes](#crashes) - **Mandatory:** When an application is started again, and what is recorded.
- [Container isolation](#container-isolation) - **Mandatory:** What containers may do, and what is not isolated.
- [Session channel](#session-channel) - **Mandatory:** Concurrent console and file sessions.

## Requests

Agents advertise `files.protected` when they enforce the [protected paths](instance-sessions.md#protected-paths) that
file sessions and transfers carry. Each rule has a `volume`, a `path`, and the `source` that an error names. The control
plane refuses access through another agent if any rule binds the caller. The agent must check every path it discovers
locally, including archive members, even after the control plane has checked the request.

| Request | Purpose |
| --- | --- |
| `POST /agent/v1/enrol` | Exchange a single-use token for an agent ID and register the agent's credential |
| `POST /agent/v1/reports` | Replace the agent's observed state, capacity, measured use, and provider capabilities |
| `POST /agent/v1/claims` | Wait for one operation. Returns `204` when the wait ends without work |
| `POST /agent/v1/operations/{id}/renewals` | Extend a lease and deliver progress events |
| `POST /agent/v1/operations/{id}/results` | Record the final result |
| `POST /agent/v1/updates` | Send the version and the status of the updater, and receive the version to install. Accepted with every protocol number, as [runtime-updates.md](runtime-updates.md#agents) defines |
| `POST /agent/v1/evidence` | Deliver journalled audit events. Returns the highest sequence committed |
| `GET /agent/v1/policies` | Read the signed policy bundle for this agent |
| `POST /agent/v1/observations` | Send live changes, and receive which of them were stored |
| `POST /agent/v1/inventories` | Send the result of a search for unmanaged files |
| `POST /agent/v1/secrets` | Delivers one credential that the policy bundle asked for, as `sensitive-values.md` defines |
| `GET /agent/v1/blobs/{digest}` | Read content referenced by a release assigned to this agent |
| `GET /agent/v1/assets/{digest}` | Ask where to download an asset of such a release |
| `GET /agent/v1/assets/{digest}/content` | Download it here when storage has no address of its own. Accepts `Range: bytes=N-` |
| `POST /agent/v1/uploads` | Offer a file that the policy bundle wants [as an asset](asset-storage.md#live-files) |

An inventory names the placement and release it describes. One that arrives twice or out of order changes nothing, and one
of an earlier placement is refused with `placement_superseded`. The agent offers it three times and searches again later
if none arrives. It signs the digest of a file that holds credentials with a random key in `<data>/digest.json`. Losing
that key only makes such files appear changed.

`file-transfers.md` lists the requests for [transfers](file-transfers.md#interfaces), which an agent claims separately
from operations, and defines when two agents connect to each other.

All requests except enrolment carry `Authorization: Bearer <credential>` and `Runtime-Protocol: <integer>`. Errors use
the public API's structured error body.

## Enrolment

The agent creates its own credential, stores it, and only then sends its SHA-256 digest with the token. The server
never sees the credential during enrolment. A token enrols one agent. The same token with the same digest returns the
same identity again, even after the token has expired, so a lost response costs nothing. The same token with any other
digest is refused, which makes a stolen token useless once it has been spent. Revoking the agent ends repetition too.
The answer also holds the public key that signs policy bundles, which the agent pins.

The credential is stored in the agent's data directory. On Linux only the agent's account can open that directory. On
Windows an access list that inherits nothing admits the agent's account, the system, and administrators. The agent
applies this protection at every start and does not run without it.

## Leases

A lease lasts 30 seconds and the agent renews it every 10. A renewal or result must name the current attempt. A mismatch
returns `lease_lost`, after which the agent stops at the next safe point and reports nothing further for that attempt
except audit evidence. An agent that cannot renew treats its lease as expired when its own monotonic clock reaches the
lease duration, and may not begin changing the instance after that. A repeated result for an attempt already recorded
returns success. A renewal response may ask the agent to cancel. Cancellation is honoured until the application is
stopped or promotion begins, and also during a drain hook. After that the operation runs to completion.

Some steps need the author's rights at the moment they happen, not only when the operation was queued. The agent then
sends `permit: true` with a renewal and waits. The server decides in the transaction that extends the lease and answers
with `permit`, which is either granted or carries the `code` of the refusal. The agent asks again after an error and may
not take the step without an answer. Restores use this before they stop the instance, as
[backups.md](backups.md#authority-at-the-swap) defines.

The agent writes a finished result to disk before sending it and retries until the server accepts or rejects it.

## Placement generations

An instance's identity does not depend on a machine. Each assignment to an agent has a placement generation, which
rises whenever the instance is assigned again. Operations, renewals, results, and reports carry it, and the server
accepts only the current one from the agent it was given to.

The agent stores the newest generation it has accepted beside the instance and refuses an older one with
`placement_superseded`. The answer to a report names every reported instance whose assignment has moved on. For each,
the agent records the fence, stops the application, and neither starts nor changes the instance again. A restart does
not lift the fence. Only an operation with at least the fencing generation does. Files stay where they are.

An agent out of contact cannot learn of a fence. The server may therefore issue a new generation only when the old agent
has acknowledged that the instance is stopped, or when an operator declares that machine lost and accepts the risk.
Every open operation of the instance ends first.

A stop operation for a relocation carries `quiesce`. Before stopping the process the agent writes a durable `held` mark
beside the instance. A restarted agent keeps a held instance stopped, rejects file changes with `instance_moving`, and
never resumes it without a later operation or placement generation; `start` and `deploy` clear the mark. This makes the
stop confirmation for the final copy survive an agent or machine restart.

## Operations

- `deploy` ensures the instance exists with the release's workload definition, promotes the release, starts it if it
  should be running, and waits for readiness. With `live` it keeps the running application and changes only its files, or
  fails with `restart_required`. `deployment-rollouts.md` defines when.
- `run-hooks` runs the change hooks that its selection names and changes no files and no process. A deployment can carry
  `changeHooks`, which replaces the configured modes. A result lists what became of each matching hook, and an instance
  report lists the hooks that wait. `deployment-rollouts.md` defines both. The server bounds and checks what it stores.
- `start`, `stop`, and `restart` change only the process. `start` also returns traffic to a running application that a
  failed hook left without it.
- `remove` deletes the provider's instance and moves its files to a dated retention directory. Before the move it erases
  everything that may hold a secret: files rendered from templates, backups of them, and stored release trees. Other
  application data is erased when its retention ends, as `deployment-integrity.md` describes. Volumes stay in place.
- `reinstall` runs the installation procedure of the active release again and replaces what the last one produced, as
  `deployment-integrity.md` defines. The instance keeps its files if the procedure fails, and returns to the state it
  was wanted in.
- `takeover` gives a stopped instance a volume that a removed one left on the same machine.
- `import` carries out one pass of an import from a directory of the machine: `copy`, `final`, or `discard`. Its result
  has an `imported` object with the entries, the bytes, and, after a final pass, the list digest.
  [Instance migration](instance-migration.md#importing-data-of-another-system) defines the passes.
- `erase` deletes the volumes and retained files of a removed instance. It fails with `instance_present` while the
  instance still exists on the machine. Only a person's request creates one.

An agent runs operations for different instances concurrently up to its configured limit. One instance never has two,
because an operation holds the instance for as long as it runs.

Operations that stop or start an application run the hooks of its release, as `deployment-rollouts.md` defines. Each
run is an event with a `hook` object. The server keeps the message of an event whose `hook` it does not recognise.

Installation and upgrade procedures mark their events with a `procedure` object naming the procedure and its phase:
`started`, `output`, `succeeded`, or `failed` with the failure code. The message holds the same redacted, truncated
output, so procedure output stays distinct from deployment progress and hook output. The server keeps the message of an
event whose `procedure` it does not recognise.

## Instance values

The agent supplies values that differ between instances of one release. A file marked as a template, or a workload
environment value, refers to them like any variable, for example `${runtime.port.web}`.

| Name | Value |
| --- | --- |
| `runtime.instance.id`, `runtime.instance.name` | The instance's UUID and readable name |
| `runtime.instance.ordinal` | Its number among the target's replicas |
| `runtime.agent.id`, `runtime.agent.name` | The agent that runs it, with the name it enrolled under |
| `runtime.machine.address` | The configured address of the machine, or the one it uses to reach the control plane |
| `runtime.port.<name>` | The port on the machine for the workload port with that name |
| `runtime.memory.limit` | The memory the application may use, in whole MiB. It is defined only if the workload limits or reserves memory |
| `runtime.panel.uuid` | `serverUuid` of the operation, or else the instance's UUID |
| `runtime.panel.port` | The container port of the primary workload port, or `0`. With a panel provider it is the allocation |
| `runtime.panel.memory`, `.swap`, `.disk`, `.cpu`, `.io` | The limits in the units of Pterodactyl and Pelican |
| `runtime.panel.timezone` | The time zone of the machine, which the agent reads when it starts |
| `runtime.panel.location` | The agent's label `location`, or empty text |

[Panel variables](application-templates.md#panel-variables) defines the last five rows. A `deploy` operation carries
`serverUuid` only when one was chosen for the instance.

The release holds only the reference, so its digest is the same for every instance. More names may be added below
`runtime.`, which no user variable may use. `configuration-resolution.md` defines the errors.

A workload port that names no host port gets one from the agent's range. The instance keeps it until it is removed, also
across releases and restarts, unless something else on the machine has taken it while the application is stopped. The
port is fixed when a release is staged, so a rollback finds the port its files name. The engine can hold a port for a
moment after its container has stopped, so a deployment waits up to five seconds for the instance's own ports before it
treats them as taken. Fixed host ports should lie outside the range. Before anything is stopped, a deployment that names
a host port already given to another instance of the agent fails with `port_conflict`, and one that finds no free port
fails with `ports_exhausted`. A deployment that leaves the instance stopped does not ask whether a fixed port is free, so
it can prepare the successor of an application that still runs elsewhere on the machine. The engine refuses the later
start if the port is still in use. A value that cannot be determined fails a deployment that refers to it with
`variable_undefined`.

A port is published on every address of the machine unless its `address` names one. Two instances of an agent may then
use the same number on different addresses, and a program that listens on another address of the machine is not in the
way. Placement still counts a host port once for each machine, because it does not know a machine's addresses. Only a
provider with the capability `ports.address` receives such a workload. Readiness probes and forwarded ports use the
port's own address.

A change in one of these values affects a running application only when a deployment renders its files again, and only
if the release refers to the value.

## Damaged records

An agent that cannot read a stored record keeps its bytes beside the replacement, journals `record.rebuilt`, and
continues from what it observes:

- A damaged operation record loses which attempts have run. A first attempt is safe to run. For a later one the agent
  compares the instance with the intended result, and reports `outcome_unknown` where repeating could take an
  application down or remove files a second time.
- A damaged instance record is rebuilt from the provider. An application found stopped stays stopped until an operation
  starts it, because it may have been stopped on purpose.

`outcome_unknown` is a failure. A new operation, chosen by a person or the reconciler, resolves it.

## Reports

An agent reports every 10 seconds and after an instance changes. A report is complete: an instance it omits is no longer
present on that agent. When a provider cannot be reached, the agent still lists the instances it knows from its own
records and marks the provider unavailable. The server treats those instances as `unknown`. An incomplete observation is
never evidence of removal. Reports carry an increasing sequence, and an older sequence is ignored. The server uses its
own receive time for freshness, so agent clock errors cannot make stale state look current.

Besides those of its providers, a report names the `capabilities` of the agent itself, such as `transfers`. The server
gives an agent only work that it has said it can do, so an older agent keeps working without them. An agent without
`live` would ignore that field of an operation and restart the application, so it never receives such an operation for
an instance that has a release. A deployment that meets one, for instance after an agent was downgraded, waits until the
agent is updated or somebody cancels the deployment.

The answer to a report names the version of the agent's policy bundle in `policy`. The same version confirms the bundle
that the agent holds, and a higher one asks it to read `GET /agent/v1/policies`. Zero means that the agent has no bundle
or that the server could not tell. It confirms nothing and discards nothing. `disconnected-operation.md` defines the
bundle.

The capability `change_hooks` says that the agent runs change hooks. Without it `run-hooks` is refused, and a release
with change hooks has a manifest format that the agent does not accept.

The capability `data_import` says that the machine's administrator has listed directories to import from. Without it only
the `discard` pass is handed out, so that a copy can still be deleted after the directories were withdrawn.

The capability `restore_undo` says that the agent asks for a permit before a restore replaces data, keeps the replaced
data after acceptance, and can undo a restore. Without it the server refuses restores with `agent_unsupported` and keeps
queued ones until the agent is updated.

The capability `file_search` says that the agent understands regular expressions and the limits of a file search, and
that it reports what ended one. `instance-sessions.md` defines both.

The capability `loop` says that the agent acts on `loop` policies. It sends the live changes that it finds to
`POST /agent/v1/observations`, in bounded requests:

- An observation concerns one instance and one release. Edits that an operation replaced before they were sent follow in
  an observation of their own, which names the release they were made against.
- The agent keeps a change until the answer acknowledges its path and digest. Anything else is sent again.
- The agent answers a `secrets` request in its bundle with `POST /agent/v1/secrets`. If it cannot deliver the value, it
  reads the file again after a minute and never stores the value. A refusal by the server ends the request. The server
  answers 204, also when an answer is repeated, 404 when nothing current matches it, and 422 for a value that is empty,
  longer than 64 KiB, or not text.
- A request with `decided` stands for a person's decision about one credential. It replaces the permission of the rule
  (`credentials`) and nothing else: path, digest, reference, placement, and the freshness of the bundle must still match.

A report also carries the latest measurement of the machine and of each instance, with its age instead of its time for
the same reason. A provider that can measure its instances implements `Metered`. Anything it cannot measure is left out,
never sent as zero. The optional field `metrics` holds the numbers that applications publish about themselves, with
their age or the problem that prevented a reading. An older server ignores it. `telemetry-metrics.md` defines both.

It lists what removed instances left on the machine, which replaces the previous list, and up to 10 crashes. The agent
repeats a crash until a report that holds it is accepted, and the server recognises it by its ID. A crash that the
server cannot attribute to an instance of that agent is ignored without refusing the report.

## Providers

A provider declares its capabilities, and the server refuses an operation or placement the provider cannot perform. It
may also report the most instances it can hold.

| Provider | Lifecycle | Behaviour |
| --- | --- | --- |
| `docker` | Yes | Runs one container for each instance with its `files` directory mounted |
| `pterodactyl`, `pelican` | Yes | Runs one server of an existing panel for each instance, as `panel-providers.md` describes |
| `files` | No | Maintains files for an application that something else runs |

The contract is the `Provider` interface in `internal/agent/provider.go`. Every method may be repeated. Eight
capabilities add an interface of their own:

| Capability | Interface | Meaning |
| --- | --- | --- |
| `directory` | `Supplier` | The provider decides where the live files are, so the instance is created before its files are staged |
| `hold` | `Holder` | Others can start the instance, so the provider prevents that while files are replaced |
| `adoption` | `Adopter` | The provider lists what other agents left behind, and an operator can take it over |
| `console` | `Console` | The provider sends a line to the application, which console hooks and sessions need |
| `output` | `Teller` | The provider follows what the application writes, which the agent records for sessions |
| `crashes` | `Overseer` | The provider reports exits and leaves the restart to the agent if the release has a crash policy |
| `procedures` | `Performer` | The provider runs installation and upgrade procedures in containers of their own |
| `quarantine` | `Isolator` | The provider withdraws the published ports of a running application, and returns them later |

The other capabilities need no interface of their own. They are `volumes`, `volumes.files` for sessions in volumes,
`volumes.takeover`, `stop.requests`, `readiness.console`, `settings`, `ports.address`, and those that begin with `limits.`. `protocol.ListNeeds`
derives them from a workload, and both the server and the agent use it.

**Manifest format.** A release's manifest carries the lowest format that has everything it uses. An agent refuses a
format it does not know before it changes anything, instead of leaving out what it does not understand:

| Format | Adds |
| --- | --- |
| 1 | Files, variables, and the basic workload |
| 2 | Assets |
| 3 | Lifecycle hooks |
| 4 | Limits, volumes, and crash policies |
| 5 | Procedures, console stop requests and readiness, and settings |
| 6 | Application metrics |
| 8 | Change hooks |

**Refusal.** A provider checks a release before the agent downloads, creates, or stops anything. A setting it cannot
apply fails the deployment with `invalid_release`, and is never ignored.

**Ownership.** Providers label what they create with the instance ID and the agent ID. After a restart the agent finds
its instances from those labels, so losing its records cannot cause a duplicate. It never changes an object of another
agent. When such an object already exists for the instance, a deployment fails with `adoption_required`. On the machine,
`runtime-agent orphans` lists these objects and `runtime-agent adopt` takes one over. No operation from the control
plane can do that. The agent journals the adoption as `instance.adopted`.

**Stopping.** Without a `stop` in the workload, an application gets the stop signal of its image. `stop.input` sends a
line to its console instead, and `stop.signal` another signal. An application that has not exited after `stopSeconds` is
killed.

**Readiness.** With the kind `console`, an application is ready once a line of its output since this start matches
`pattern`, an RE2 expression. For ports, the agent checks readiness through the provider, which knows where one is
published. An agent in a container finds its own container by its host name and reaches the machine through the gateway
of its network. On the machine's own network its host name is the machine's, so the search fails, and
`RUNTIME_PROBE_ADDRESS` has to name the loopback address, as `deploy/compose.yaml` does. With a remote engine the agent
uses the engine's host. The setting replaces every one of these choices, except for a port that names its own address.

## Limits and storage

A workload's `resources` are what placement reserves. Its `limits` are what the machine enforces, and may be higher than
the reservation. Without `limits`, the reserved memory and CPU are also the limits.

| Limit | Enforced by | Effect |
| --- | --- | --- |
| `memoryBytes`, `swapBytes` | The kernel | The application is killed at the limit. It cannot swap unless `swapBytes` allows it |
| `cpuMillis` | The kernel | The application is slowed down |
| `processes` | The kernel | No further process or thread starts. The default is 2,048 |
| `ioWeight` | The kernel | A share of disk time while several instances compete. It is not a maximum |
| `diskBytes`, and `sizeBytes` of a volume | The agent | The application is stopped |

Each one is a capability, which the agent offers only if the machine can apply it. Placement therefore passes over a
machine that cannot. If a release still reaches one, the agent refuses it with `unsupported` before it downloads or
stops anything. Some kernels accept an `ioWeight` and then fail to start the container, so the agent tries the first one
on a container that runs nothing.

Storage is counted about once a minute, because this works on every filesystem. An application can therefore exceed its
limit for a short time, and a machine still needs free space of its own. An application above the limit stays stopped,
and starting it fails with `limit_exceeded` until enough has been deleted or the limit has been raised. `diskBytes`
covers the files, the volumes, and whatever else the application writes in its container.

A volume is a directory at `<data>/volumes/<instance-id>/<name>`. It belongs to one instance and appears in the
application at the volume's `mount`. Deployments and rollbacks never change its contents, and removing the volume from
the workload only stops mounting it. A mount may lie inside the `files` directory, which takes a directory such as a
game's world out of the release. A release that has a file at the same place is invalid.

Volumes outlive their instance without a time limit. A replacement is a new instance and starts with empty volumes.
Somebody can give it the old one: `POST /instances/{instanceId}/volumes/{volume}/takeover` names the removed instance,
needs `instance.control` and `file.write` for both, and is audited as `instance.volume_taken`.

- The receiving instance must be stopped, belong to the same agent, and mount the volume in its active release. While
  the exchange lasts, the agent holds both instances, so a volume always has exactly one possible writer.
- The two volumes change places. What the instance had in its own is retained under the removed instance and can be
  taken back or deleted. If there is such data, the operation fails with `volume_occupied` unless the request set
  `replace`.
- Each step is a rename on one filesystem and is recorded first. An interrupted takeover is finished before anything
  else happens to the instance.

The operation names the source of each adopted volume as it was known when queued: the removed instance's identity and
name, its application and environment, agent, placement, provider, and the time that identity was captured. The agent
keeps that provenance in its exchange record and journals `instance.volume_exchanged` evidence with the receiving and
source volume and a verification state. The server rejects evidence that names another source. An operation lists its
adopted volumes under `takenVolumes`: verification is `pending` while the operation is open, `verified` once matching
agent evidence confirms the exchange, and `unverified` when it ends without that confirmation. A source identity that
could not be established is marked `unavailable` with no source object rather than guessed.

`GET /retained-data` lists what removed instances left, and `DELETE /retained-data/{instanceId}` queues the `erase`
operation. The request needs both `instance.control` and `file.write`, and names the volumes in the audit log.

## Images and registries

A workspace holds the access to a private registry under the host with which its image references begin, or `docker.io`.
The server attaches it only to a `deploy`, `start`, or `restart` whose image comes from that host. The agent hands it to
the engine for the pull and never stores or logs it. A manifest names only the image. Changing the access needs
`secret.write` at the root and no new release.

The agent remembers which images it pulled itself. Every hour it removes those that no container on the machine uses,
that no kept release needs, and that nothing has asked for within `RUNTIME_IMAGE_RETENTION`, which is 7 days by default
and may be `never`. An image that was present before, or whose reference somebody has pointed elsewhere, is never
removed. Without a readable record the agent removes nothing.

## Crashes

An exit that no operation asked for is a crash. The workload's `crash` policy decides what follows:

- **Restarts.** The application is started again up to `restarts` times within `periodSeconds`, which is 600 by default.
  The next crash leaves it stopped until somebody starts it or deploys. Either begins a new count.
- **Clean exits.** With `ignoreClean`, an exit with code zero is accepted as intended. The application stays stopped, and
  no crash is recorded.
- **Machine and engine restarts.** An application that ended because its machine or the container engine stopped is
  started again, and nothing is counted or recorded.

The agent applies the policy itself, so it also works while the control plane is unreachable. It also finds
an exit that happened while the agent itself was not running, and records every crash before the application starts
again.

Without a policy the engine restarts the application every time. The agent notes until when it has followed the engine
and asks for later exits when it returns, so crashes during its absence are recorded as well. Docker remembers only its
last 256 events and forgets them when it restarts. On a busy machine, or after such a restart, some of those crashes
may be missing, and an application that ended with the engine may be counted as crashed if it can no longer be told
apart.

A crash record holds the time, the exit code, whether memory was exhausted, whether the application was started again,
and up to 16 KiB from the end of its output. Values of the release's secrets are replaced before the output leaves the
machine. If the agent cannot tell which values those are, it sends no output. The server keeps the newest 50 crashes of
an instance until it is removed. Reading them needs `instance.read`, and reading the output `console.read` as well. The
audit log records that a crash happened, never the output.

Whether memory was exhausted is what Docker reports, and Docker can lose that information. In a measurement on a machine
whose control groups systemd manages, it was missing after 5 of 40 such exits and never arrived later. An application
that was killed with exit code 137 is therefore described as possibly having used too much memory.

## Container isolation

Every container starts with these restrictions, which a workload cannot lift:

- It keeps no Linux capability. The one exception is an image that starts as root, which gets `CHOWN`, `DAC_OVERRIDE`,
  `FOWNER`, `KILL`, `SETGID`, and `SETUID`, because its entrypoint commonly prepares files and then changes user.
- It cannot gain privileges, so programs such as `sudo` do not work inside.
- It runs as the image's user, or as the numeric `user` of the workload. Set one whenever an image starts as root
  without needing to.
- It has a network of its own. Another instance reaches only its published ports.
- It is limited to 2,048 processes and threads, unless the workload sets another limit.
- The instance's `files` directory and its volumes are the only host paths it sees.

### Instance networks

The agent chooses the address range of each network itself, because Docker's own pools run out after about 30. It
divides the private ranges in `RUNTIME_NETWORK_RANGES` into blocks of 16 addresses. The default,
`10.213.0.0/16,172.30.0.0/16`, allows 8,192 instances. The agent skips every block that overlaps a route of the machine
or another Docker network, and takes the next one when another program claims a block first. A route that covers half of
all addresses or more, such as the default route, reserves nothing. A network that exists keeps its range after a
restart or a changed setting.

When no block is free, a deployment fails with `networks_exhausted` before it touches the running release. The agent
reports the most instances it can hold, so the server normally stops placing instances there first.

The agent sees the routes of the system it runs in. With a remote engine, with Docker Desktop, or inside a container
without host networking, set ranges that the engine's own machine does not use.

Containers ask the name servers that the engine chooses, which are usually the machine's. `RUNTIME_DNS_SERVERS` names
others, separated by commas, for applications and procedures alike. A container keeps the servers it was created with, so
a changed setting reaches an application with its next release. The containers ask them from their own networks, so the
machine's firewall has to allow it.

A workload's `user` is a number, and programs such as Node.js and OpenSSH fail when their own user has no name. If the
image's `/etc/passwd` lacks the number, the agent therefore adds it to the new container as `container`, with the
workload's `mount` as its home. Images without that file, or with a link in its place, stay as they are.

The agent also labels what it creates with its own ID. Every hour it removes each network that carries its ID, has no
container, and belongs to an instance it has no record or files of. It never removes a network without its ID, and it
ignores the containers of other agents on the same engine.

### Limits of isolation

This contains faults and ordinary compromise. **It is not enough for tenants who distrust each other:**

- Containers share the machine's kernel, and root in a container is root to the kernel unless Docker remaps users.
- A published port is open on every address of the machine, to other instances as well.
- Disk throughput and network throughput have no maximum, and disk space is limited only after it was used. Docker keeps
  at most 200 MB of each container's output.
- Outbound traffic is unrestricted, including to the machine itself and to services on its private networks.
- An agent controls Docker, so whoever controls the agent controls the machine.

## Session channel

Consoles and file sessions need data in both directions without inbound access. The agent opens one WebSocket to
`/agent/v1/sessions` with its credential and keeps it open. It is separate from every other request.
`instance-sessions.md` defines what people can do through it. The channel is implemented in `internal/protocol/channel`,
and the messages are in `internal/protocol/session.go`.

**Multiplexing.** The channel carries many sessions as numbered streams. The server opens streams and the agent accepts
or refuses each one. Frames hold at most 32 KiB, and each stream has its own credit in both directions, so a stalled
file transfer cannot hold up a console. Senders of large frames take turns. A frame of up to 4 KiB, such as a command, a
line of output, or credit, waits for at most one of them.

**Windows.** A receiver stores at most the credit it has given, which is the stream's window. Every window starts at
256 KiB. The receiver enlarges it, at most twofold at a time, while the reader waits for content and a whole window
arrives in less than about two round trips. It aims for twice what arrives within one round trip. More would not be
faster and would only fill queues that consoles share. A window that is several times larger than that shrinks again.

- **Bounds.** A window grows to at most 16 MiB. The windows of one channel hold at most 64 MiB together at each end, and
  those of all sessions on one server 512 MiB. Growth may use half of each total, and each step at most half of what is
  left of that. The remainder is for new streams, which fail with `session_limit` when even 256 KiB is not available. A
  peer that sends more than its credit, or gives credit for more than 16 MiB, loses the channel.
- **Round trips.** They are measured with heartbeats, beginning with one when the channel opens. The latest measurement
  counts, but as at most 50 ms more than the shortest. Without this limit, the queues that transfers fill themselves
  would keep enlarging the windows.
- **Agreement.** Windows grow only if both ends offer the WebSocket subprotocol `vontask.sessions.v2`. Otherwise they
  stay at 256 KiB, which is all that an older peer accepts. The change therefore needs no new protocol version. A
  proxy that removes the subprotocol costs throughput and nothing else.

**One TCP connection.** All sessions of an agent share it, so some limits remain. A lost packet delays every stream
until it has been sent again. The congestion window and the socket buffers of both systems bound the total throughput,
often below what the windows allow on long routes. Queues in the network delay consoles too. On Linux, each end leaves
at most about 128 KiB of unsent content to the kernel, so that small frames can overtake the rest. Other systems, and
proxies in between, may queue more.

**Heartbeats.** Each side pings every 10 seconds and closes the channel when no answer arrives within 15. The agent then
opens another one after a delay that grows while attempts fail. An agent has one channel: a new one replaces the old.

**Authorisation.** A session is for one person, instance, and kind of access, and reading and writing are different
kinds. The server checks the caller's permission when a session opens, repeats the check while it lasts, and closes it
when access ends. It sends the agent the session's ID, instance, placement generation, access, and expiry, and whether
rendered or managed files are allowed. The agent refuses anything outside that, and everything for an instance it is
fenced from. It checks the expiry and the placement again every second by itself.

**Attribution.** The server audits commands and changes with the session's ID before the agent receives them, and
refuses them when it cannot. Commands and output are never audited themselves. The agent journals file changes under the
same ID.

**Limits.** Sessions are limited for each person, instance, and agent, and refused beyond that with `session_limit`. The
agent records console output on disk and sends it from there, so a slow reader delays nobody and needs no memory. File
data waits for credit, and a stream that makes no progress for 30 seconds is closed. Credit is returned for every
128 KiB that is read, whatever the size of the window, so a slow reader is not mistaken for a stalled one.

**Independence.** Losing the channel ends its sessions and nothing else. It does not count as lost contact, and never
touches leases, operations, evidence, or applications. Sessions hold no lock on the instance. The step that puts a file
change in place is the exception: it takes the instance as an operation does, for that step only, and is refused with
`instance_busy` after waiting 5 seconds. A session cannot be resumed. A console asks for retained output from its last
position when it is opened again. Whatever has to survive a lost connection, such as a large file, uses a transfer with
requests of its own instead of the channel.

**File jobs.** A [file job](instance-sessions.md#file-jobs) is handed over in a session with the access `file.job`, whose
ID is the job's own and whose `until` is when it must have ended. The agent records the job in `jobs/`, answers with a
`JobReport`, and carries it out without the session. Sending the same ID again returns the job that exists. The server
follows jobs in one session with the access `file.jobs` for the whole agent. Each order in it extends the period in which
a job may change its instance, stops the job with a code, or lets the agent delete the record of a job whose end the
server has stored. The reply has a report for each remaining job, with the state `unknown` if the agent has no record of
it. The agent deletes records that nobody asks about two days after the job began. Agents offer this with the
capability `file_jobs`.

**Several servers.** The server that holds an agent's channel records so in the database and confirms it every 5
seconds. Another server that receives a session for that agent forwards it there, over a connection for that session
alone with windows of its own. A record that has not been confirmed for 30 seconds is ignored. If the holder has gone,
opening fails and the client retries.
