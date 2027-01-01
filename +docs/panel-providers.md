# Panel Providers

The `pterodactyl` and `pelican` providers run each instance as one server of an existing panel. This guide covers their
setup, the panel behaviour they depend on, and how they respond to it. Paths with a prefix refer to the source revisions
in [`capability-matrix.md`](capability-matrix.md#sources). The provider contract itself is in
[`agent-protocol.md`](agent-protocol.md#providers).

## Annotated Contents

- [Design](#design) - **Mandatory:** Which component uses which interface, and what is never used.
- [Setup](#setup) - **Mandatory:** What an operator prepares in the panel, and the agent's settings.
- [Ownership and adoption](#ownership-and-adoption) - **Mandatory:** How servers are marked, and taking over others.
- [Endpoints](#endpoints) - **Reference:** The panel endpoints a provider needs, and what success means.
- [Authentication and permissions](#authentication-and-permissions) - **Mandatory:** The two credentials and their
  scope.
- [Rate limits](#rate-limits) - **Mandatory:** Request budgets and how polling must be bounded.
- [Creation](#creation) - **Mandatory:** Avoiding duplicates, and judging an installation.
- [Power and state](#power-and-state) - **Mandatory:** Why an accepted request proves nothing, and how to confirm it.
- [Races with Wings](#races-with-wings) - **Mandatory:** Crash detection, restarts, and configuration rewriting.
- [Files on the volume](#files-on-the-volume) - **Mandatory:** Direct access, ownership, and paths the panel manages.
- [Removal](#removal) - **Mandatory:** Keeping data that the panel would delete.
- [Panel backups](#panel-backups) - **Reference:** Where panels keep archives and what they record about them.
- [Workload differences](#workload-differences) - **Mandatory:** Definitions a panel cannot represent.
- [Variables and placeholders](#variables-and-placeholders) - **Reference:** What both panels supply to applications, with
  units and special values, and how Runtime differs.
- [Records and observation](#records-and-observation) - **Mandatory:** What the agent stores, and how it detects
  changes.
- [Version differences](#version-differences) - **Reference:** Pterodactyl 1.x, Pterodactyl 2.x, and Pelican.
- [Reference implementation](#reference-implementation) - **Contextual:** How it used a panel, and what failed.

## Design

The agent runs on the same machine as Wings. It uses the panel for everything that has panel state, and the server's
volume for files.

| Concern | Interface | Reason |
| --- | --- | --- |
| Create, find, suspend, and delete a server | Application API | Only the panel can keep its database and Wings in agreement |
| Start and stop | Client API | Wings must know a stop was intended, or it restarts the server |
| Read and write release files | The volume, directly | Promotion needs staging, a journal, and atomic replacement, which the file API lacks |
| Confirm what is running | Read-only inspection of the container that Wings created | The panel caches state and reports `running` too early in one case |

A provider never uses:

- **The node token.** It is root over every server on that machine and can read their configuration from the panel.
- **The panel's database.** Its schema is private and changes between releases.
- **The container engine to change a server.** Wings treats an outside stop as a crash.
- **A panel plugin.** An installation must work with an unmodified panel.

Both providers share one adapter, `internal/agent/panel.go`. What differs is declared in `NewPterodactyl` and
`NewPelican`: the name, the way to recognise the product, the label of its containers, and the setting for the
out-of-memory killer. Pelican's code is under the AGPL and must never be copied. Take its behaviour from the public API,
the documentation, and observation.

## Setup

One agent manages one node of one panel, and must run on that node's machine. In the panel, an operator:

1. Imports `deploy/panel/pterodactyl-egg.json`, which both products accept, and adds a variable for every environment
   name that the workloads use.
2. Creates a user without administrator rights that will own the servers, and a client key for that user.
3. Creates an application key with write access to servers, and read access to nodes, allocations, and eggs.
4. Gives the node an allocation for every port that the workloads need.

The provider is enabled by adding its name to `RUNTIME_PROVIDERS`. It takes its settings only from the environment,
because other users of the machine can read a process's arguments. Every name begins with `RUNTIME_PTERODACTYL_` or
`RUNTIME_PELICAN_`.

| Setting | Meaning |
| --- | --- |
| `URL` | The panel's address. The host must be the one the panel is configured with |
| `APPLICATION_KEY`, `CLIENT_KEY` | The keys. With `_FILE` appended, the path of a file that holds the key |
| `NODE`, `USER`, `EGG` | The numbers that the panel shows for the node, the owner of the servers, and the egg |
| `VOLUMES` | The directory with one directory per server, `/var/lib/pterodactyl/volumes` or `/var/lib/pelican/volumes` by default |
| `CREATE` | `false` stops the agent from creating servers, so that an operator has to adopt one for each instance |
| `INSTALL_LIMIT` | The time a server may take to install, five minutes by default |

The agent needs access to the Docker socket, and to the volumes with the right to write as the user that owns them. In
practice it runs as root. In a container, the volumes must be mounted, and `RUNTIME_PROBE_ADDRESS` can name the address
of published ports when the agent does not find it.

At every probe, the provider reads its node and refuses a panel of the other product. Pterodactyl nodes belong to a
location, and Pelican nodes have a separate connection port. Before its first use, it also refuses a client key that
belongs to an administrator, and a panel that does not list eggs by number, as Pterodactyl 1.x does not. Neither API
states the panel's version.

## Ownership and adoption

Every server that an agent creates has the external ID `runtime:<agent>:<instance>`. The panel keeps that value unique.
An agent acts only on servers with its own ID in that place, on its own node.

If another agent's server exists for an instance, for example because this machine enrolled again after losing its data,
a deployment fails with `adoption_required` instead of creating a second one. An operator then decides on the machine:

```sh
runtime-agent orphans -provider pterodactyl
runtime-agent adopt -provider pterodactyl -instance <instance ID>
```

Adoption replaces the external ID and changes neither the files nor the running application. `-object` names a server by
its number, and is needed for one that has no mark. A server whose external ID belongs to another system is refused, as
is one with another egg, owner, or node. The next deployment brings the server to its release. Memory and processor
limits that the release does not state are kept from the adopted server.

Adopt only after a deployment was refused. The control plane has then assigned the instance to this agent. An agent that
reports an instance assigned elsewhere is told to stop it.

## Endpoints

Application paths begin with `/api/application`, and client paths with `/api/client`. Client paths accept the short or
full server UUID.

| Purpose | Request | Success means |
| --- | --- | --- |
| Find by Runtime identity | `GET /servers/external/{external_id}` | `404` means the panel holds no record now |
| List | `GET /servers?per_page=100&page=N` | One page. The list is complete only when every page was read |
| Create | `POST /servers` | `201`. The record exists and Wings accepted it. Installation has not finished |
| Change limits or allocations | `PATCH /servers/{id}/build` | Stored, and sent to Wings. Memory and processor limits apply at once, and ports at the next start |
| Change image, startup, or variables | `PATCH /servers/{id}/startup` | Stored. Takes effect at the next start |
| Suspend and release | `POST /servers/{id}/suspend`, `POST /servers/{id}/unsuspend` | `204` |
| Reinstall | `POST /servers/{id}/reinstall` | Accepted. Runs in the background |
| Delete | `DELETE /servers/{id}`, or `/servers/{id}/force` | `204`. The files are gone |
| Free ports | `GET /nodes/{id}/allocations` | One page |
| Mark a server | `PATCH /servers/{id}/details` | Stored. Needs the name and owner as well as `external_id` |
| Egg definition | `GET /eggs/{id}?include=variables` | 1.x uses `/nests/{nest}/eggs/{id}` |
| Power | `POST /servers/{uuid}/power` (client) | `204`. Accepted only |
| State and use | `GET /servers/{uuid}/resources` (client) | A value up to 20 seconds old |
| Console command | `POST /servers/{uuid}/command` (client) | Accepted. Fails when the server is offline |
| Console and live state | `GET /servers/{uuid}/websocket` (client) | A Wings address and a token that lasts ten minutes |
| Files | `/servers/{uuid}/files/*` (client) | Not used for releases |

The numeric `id` belongs to the application API, and the UUID names the volume directory and the container. The agent
stores both with the instance. Routes are in `P2:routes/api-application.php` and `P2:routes/api-client.php`.

The panel calls Wings under `/api/servers` with the node token (`W:router/router.go`). Those endpoints are listed here
only to explain panel behaviour: `/power`, `/commands`, `/install`, `/reinstall`, `/sync`, `/files`, `/backup`, and
`/transfer`.

## Authentication and permissions

Both APIs take `Authorization: Bearer <key>` and `Accept: application/json`. Both kinds of key can be limited to source
addresses.

- **Application key.** Has read or write access for each resource kind. Runtime needs write access to servers, and read
  access to nodes, allocations, and eggs. It cannot be limited to chosen servers, so its holder can delete any server on
  the panel.
- **Client key.** Acts as one user. Runtime needs `control.start`, `control.stop`, `control.restart`, and
  `websocket.connect` on its own servers. Give it to a separate user without administrator rights that owns those
  servers. A client key of an administrator reaches every server.

Permission names are in `P2:app/Models/Permission.php`. Neither API offers one key for both purposes, and an application
key cannot send power actions.

An error from the panel is reduced to its status, code, field, and rule, because its text can quote the request. The
agent follows no redirect, which would send a key to another address.

## Rate limits

| Limit | Default | Counted for |
| --- | --- | --- |
| Application API | 256 requests a minute | Key owner |
| Client API | 256 requests a minute | Key owner |
| Websocket credentials | 5 a minute | Server, shared with everyone who opens its console |

Operators can change the first two (`P2:config/http.php`). Fixed limits for one server are in
`P2:app/Enum/ResourceLimit.php`. A refusal is `429`.

- All agents that share a user share the budget. Reading `/resources` for each instance every 10 seconds would use all
  of it at about 42 instances. Routine observation therefore inspects containers, and reads the list of servers from the
  panel at most every 45 seconds.
- After a refusal, no request is sent with that key until the time in `Retry-After` has passed.
- A `429` means unknown state. It never means a server is absent or stopped.

## Creation

The panel has no idempotency keys. `external_id` is unique, so it takes that role.

1. Look up `external_id`. If it exists, check the node, egg, and owner, then use it. If a recorded server lost its mark,
   or another agent holds one for the instance, fail.
2. Create with `external_id`, the node's allocations, `start_on_completion` false, `skip_scripts` true, and the full
   variable set.
3. After a timeout, a `5xx`, or a lost response, return to step 1. Do not create again until the lookup answers `404`
   after the panel's own request to Wings must have ended.
4. Treat `422` with the rule `unique` on `external_id` as proof that it exists, and return to step 1.
5. Wait until the server's `status` is null. Then check the installation.

The panel commits the record before it calls Wings, and deletes it when Wings fails
(`P2:app/Actions/Servers/CreateServer.php`). An early lookup can therefore find a record that is about to disappear. If
Wings accepted the request and only its answer was lost, a volume and container can remain without a record. The
provider does not list such a remainder, and never deletes it.

| `status` | Meaning | Provider action |
| --- | --- | --- |
| `installing` | The installer is running, or its result never arrived | Wait, up to a limit for the workload |
| `install_failed`, `reinstall_failed` | Wings could not run the installer | Fail with the reason |
| `suspended` | An administrator holds the server | Report it. Never release a hold Runtime did not place |
| `restoring_backup` | Files are being replaced | Wait. Do not write files |
| Null | None of these | Continue |

Suspending a server ends its `installing` status in Pelican, so a server is held only after its installation.

**A null status does not prove that installation worked.** Wings ignores the script's exit code (`W:server/install.go`),
so a script that exits with an error still counts as success. It also sets no time limit. The provider therefore skips
the egg's script, limits the wait, and requires the volume to exist. The release provides the files.

Two agents never share an allocation, because the panel assigns it to one server. An allocation can still be taken
between reading the list and creating the server. That returns `422`, and the provider reads the list again. When no
suitable allocation is free, the deployment fails with `ports_exhausted`.

## Power and state

The panel's `204` proves that Wings accepted a request. Wings then works in the background
(`W:router/router_server.go`), and drops the action if another one holds the server's power lock. Nothing reports that
later.

- Confirm every action by observing the state that it should cause, within a time limit.
- Repeat a start or stop when the state has not changed. Both are safe to repeat. Split `restart` into a stop and a
  start, so that a repeated operation cannot restart a healthy server twice.
- Use the container's start time as the process identity. It shows whether a restart happened after a lost response.
- Never use `kill` unless the stop period has ended. It skips the lock.

| Panel state | Runtime state | Note |
| --- | --- | --- |
| `offline` | `stopped` | Also shown after a crash that Wings gave up on |
| `starting` | `starting` | Until the console prints the egg's `done` text |
| `running` | `running` | Not proof of readiness. Run Runtime's own check |
| `stopping` | `running` | The process can still write files |
| No answer | `unknown` | Includes `429`, `5xx`, and a node that does not respond |

A start needs the panel, because Wings fetches the server's configuration first. While the panel is down, no server can
be started and an accepted start can wait for the panel to return. Runtime's rule that applications start during a
control plane outage therefore holds only as far as the panel is reachable. The interface must say so.

The state becomes `running` when Wings reattaches to a container after its own restart, even if the application was
still starting. Readiness must come from Runtime's check, never from this state.

`409` means the panel refuses actions in the present status. Read the status again instead of repeating the request.

## Races with Wings

**Crash detection.** Wings restarts a server that exits without a stop request. By default a clean exit counts, and a
second crash within 60 seconds leaves it offline (`W:server/crash.go`). A crash just before promotion can therefore
start the application during it.

Promotion must follow this order:

1. Send the stop through the client API, so that Wings expects the exit.
2. Wait for `offline`, then confirm by inspection that the container is not running.
3. Take the instance lock and open the journal.
4. Confirm the container again before the first replacement and before the commit. If it runs, stop it and continue from
   the journal.
5. Commit, then start and check readiness.

This order leaves a gap in which a panel user or schedule can start the server. The provider closes it by suspending the
server after the stop and until the start. A suspended server refuses power actions from both the panel and Wings, and
its users' console and SFTP sessions end. The agent records the hold before requesting it, so that a restarted agent can
release it. A server whose files are half replaced, or already moved away for its removal, stays suspended until
recovery or removal has finished.

Releasing a suspension sets `status` to null whatever it was before, so the provider suspends only a server whose status
is null, and never releases a suspension that it did not record. The panel does not say who suspended a server. **If an
administrator suspends it during Runtime's hold, the release undoes that too.** An administrator who wants a server to
stay down should stop the instance in Runtime.

**Wings restart.** Wings restores the last state of each server when it starts, and may start those that were running.
It also resets servers that were installing or restoring. An interrupted promotion must therefore finish or roll back
when the agent starts, whatever state the container is in. Suspension protects this case too.

**Configuration rewriting.** Before each start, Wings edits the files named by the egg's `config.files`
(`W:server/config_parser.go`). A managed file on that list changes after promotion and looks like drift, and a value
that Runtime wrote can be replaced. The provider reads the list from the egg and refuses a release that manages a file
on it.

**Panel users.** Subusers, SFTP, schedules, and restored backups can change managed files at any time. This is live
drift, and [`change-governance.md`](change-governance.md) decides what happens to it. A restore replaces files without
any notice to Runtime, so scan again after `restoring_backup`.

## Files on the volume

The volume is `<data root>/<server UUID>`. The root is `/var/lib/pterodactyl/volumes` by default and
`/var/lib/pelican/volumes` for Pelican, but operators change it. The agent takes it from its
own setting and opens a server's directory only if it exists. It never creates one, because a missing directory means
that the setting is wrong.

| Direct access is safe for | Use the panel for |
| --- | --- |
| Reading and hashing files | Start, stop, and suspend |
| Staging in a directory that Runtime owns | Image, startup, variables, limits, and allocations |
| Atomic replacement while the server is stopped and locked | Backups that panel users must see |
| Replacing a file that the workload marks as live | Deleting the server |

- **Ownership.** Everything must belong to the Wings user, by default UID and GID 988 for the official container and a
  system-assigned ID for a host installation. The agent takes the IDs from the owner of the server directory, and sets
  owner and mode on the staged file before replacement.
- **Privileges.** The agent needs to write as that user and to change ownership. Running as the same user avoids the
  second need, but then every server on the machine is within its reach.
- **Links.** The application and its users control this directory. Every path must be opened relative to the server
  directory without following links, and checked again at the moment of writing.
- **Same filesystem.** An atomic rename needs a temporary file on the volume's filesystem. Release trees and backups
  stay in the agent's data directory, and only the file being replaced has a temporary name in the volume.
- **Quota.** Direct writes are not checked against the disk limit. Wings notices them at its next count and can then
  refuse to start the server. The provider sets no disk limit on the servers it creates.
- **Panel paths.** Never touch `.sftp` under the data root, other servers' directories, or files that Wings rewrites.
- **Egg file denylist.** It restricts panel users only. It gives no protection from Runtime or the application.

The file API is unsuitable for releases. It truncates a file in place, has no conditional write, spends the rate budget,
and loses an update when interrupted.

## Removal

Deletion makes Wings delete the volume, while Runtime's rule is that removal retains data. The agent therefore:

1. Stops the server and suspends it.
2. Erases managed secrets, then moves the files into its own data directory. Across filesystems, each entry is copied
   completely before it is deleted.
3. Deletes the server, and treats `404` as completion.

If the files cannot be moved, the removal fails and leaves the server suspended. The provider never uses `force`, which
removes the record even when Wings fails. Wings deletes the volume in the background, after the panel has answered.

The panel drops the server's databases and forgets its backups.

## Panel backups

`file-transfers.md` defines how backups are [imported](file-transfers.md#backups-of-a-panel) and who may delete them.
This section describes what the panels leave behind.

| | Pterodactyl 1.x and 2.x | Pelican |
| --- | --- | --- |
| Key in S3 | `<server UUID>/<backup UUID>.tar.gz` | The same |
| File on the machine | `<backup UUID>.tar.gz` below `/var/lib/pterodactyl/backups` | `<server UUID>/<backup UUID>.tar.gz` below `/var/lib/pelican/backups`, older ones directly in it |
| Place recorded | `disk`, either `wings` or `s3` | A backup host, of which a panel can have several |
| Deleted records | Kept with a deletion time | Removed |
| Deleting a server | Leaves the archives | Wings deletes its local archives unless configured otherwise |

- **Key.** The panels configure a `prefix` for S3 but do not apply it to backups. The directory on the machine is the
  setting `backup_directory` of Wings.
- **Archive.** A gzip-compressed TAR of files and links. Empty folders are missing, sockets are skipped, and hard links
  are separate files. Pelican adds `.pelicanconfig` as the first entry, which holds settings of the server.
- **Checksum.** `sha1:` and the digest of the whole archive. Pterodactyl gave records older than its change of algorithm
  the prefix `sha256:`.
- **Record.** UUID, name, size, checksum, times of creation and completion, success, lock, and ignored files. The client
  API returns all of these to a key with `backup.read`, but not the place. A backup without a time of completion is
  unfinished or failed, and is not imported.
- **Lock.** A locked backup is neither rotated nor deleted unless it failed. When a server reaches its limit, the panel
  deletes the oldest one that is not locked, so lock those that must survive until they have been copied.
- **Ignored files.** Patterns with the syntax of `.gitignore`, from the request or from `.pteroignore` in the server's
  directory. What they matched is not in the archive.
- **Restoring in the panel.** Wings does not compare the archive with the recorded checksum.

Evidence: `P2:app/Actions/Backups/`, `P1:app/Http/Controllers/Api/Remote/Backups/BackupRemoteUploadController.php`,
`P2:config/backups.php`, `W:server/backup/`, `LW:server/backup/`, `W:config/config.go`, and the client route for backups
in `P2:routes/api-client.php`.

## Workload differences

The provider refuses what a panel cannot represent before anything is downloaded or created. What depends on the egg is
refused before the server is created.

| Runtime workload | Panel | Consequence |
| --- | --- | --- |
| `image` | Any image that reads `STARTUP`. Wings sets no command | An ordinary image starts its own entry point and ignores the command |
| `command` | One string in `startup`, read by a shell and with `{{VARIABLE}}` replacement | Arguments may hold only letters, digits, and `_./:=,@%+-` |
| `environment` | Only variables that the egg defines | Another name is refused, because the panel would drop it silently |
| Secret variables | Stored as plain values and shown to panel users with access | Refused. Use a managed file |
| `ports` | Allocations of the node, for TCP and UDP together | Container and host ports are equal |
| `mount` | Always `/home/container` | Another path is refused |
| `user` | Chosen by Wings | Refused |
| `resources` | Memory and processor limits, plus swap, disk, and I/O | Wings adds up to 15 percent to the memory limit |
| `readiness` | The egg's `done` text | Runtime runs its own check |
| `stopSeconds` | The egg's stop command, and a fixed wait for some actions | Runtime's limit decides when to `kill` |

A port that names no host port gets the allocation with the container port's number. A workload whose environment refers
to `${runtime.port.<name>}` is told its port, so it may get any free allocation. Several instances of one target on the
same node need this.

Wings writes the environment to the installation log, so a secret variable would also reach that file.

Wings sets the variables of the [next section](#variables-and-placeholders) itself, and a variable of the server cannot
replace them. A workload may name one only with the value that Wings would give it, which is what `panelVariables`
produces. Another value is refused, because the application would silently receive a different one. The port in such a
value is the allocation, since a panel does not translate ports.

## Variables and placeholders

Images and Eggs rely on values that the panels provide without any declaration. Runtime supplies the same ones to a
workload that sets `panelVariables`, as [Panel variables](application-templates.md#panel-variables) defines. This section
records what the panels do and where Runtime differs. Evidence is from the revisions in
[`capability-matrix.md`](capability-matrix.md#sources), and no variable differs between Wings 1.13.6 and the later
commit.

Both products give the same environment to the application and to its installation container. Wings writes every name
in capitals. Its own five values come first and win over a variable with the same name (`W:server/server.go`,
`LW:server/server.go`).

| Variable | Pterodactyl | Pelican | Runtime |
| --- | --- | --- | --- |
| `TZ` | The time zone in the configuration of Wings | The server's `SERVER_TIMEZONE` if it is valid, otherwise as Pterodactyl | `TZ` in the agent's environment, otherwise the time zone of the machine, otherwise `UTC`. An imported Egg with a default for `SERVER_TIMEZONE` uses that variable |
| `STARTUP` | The command with its `{{VARIABLE}}` placeholders, which the image evaluates | The command after Wings has replaced them | As in Pterodactyl. Without an Egg, the workload's `command` quoted for a shell, or nothing |
| `SERVER_MEMORY` | The memory limit in MiB, without the overhead that Wings adds to the container. Zero means unlimited | The same | The memory limit, or else the reservation, in MiB. Zero means unlimited |
| `SERVER_IP` | The address of the default allocation. `127.0.0.1` becomes the address of the Docker network | The same, and `127.0.0.1` without an allocation | Always `0.0.0.0`, because the machine's address does not exist inside the container |
| `SERVER_PORT` | The port of the default allocation | The same, and `0` without an allocation | The container port of the primary workload port, or `0` without ports |
| `P_SERVER_UUID` | The server's UUID | The same | The instance's [server UUID](domain-model.md#server-uuid) |
| `P_SERVER_LOCATION` | The short name of the node's location | Not set | The agent's label `location`, or empty |
| `P_SERVER_ALLOCATION_LIMIT` | How many allocations the user may add | Not set | `0`, because ports are part of the workload. An import keeps a limit above zero |

The primary port is the workload port named `primary`, or else the first one. Neither product has a variable for the
processor or disk limit, or for additional allocations. Pterodactyl sends `P_SERVER_ALLOCATION_LIMIT` as a number, which
Wings prints with six decimal places. Runtime writes a whole number. Wings also uses the server's UUID as the container's
host name, which Runtime leaves to the container engine.

Before each start, Wings replaces these placeholders in the files of the Egg's `config.files`. Pelican renamed several
of them and converts the older names when it imports an Egg. In the importer both spellings have one meaning:

| Placeholder | Meaning | Runtime |
| --- | --- | --- |
| `server.build.default.ip`, `.port`, or `server.allocations.default.ip`, `.port` | The default allocation | As `SERVER_IP` and `SERVER_PORT` |
| `server.build.memory`, or `server.build.memory_limit` | Memory in MiB. Zero means unlimited | `runtime.panel.memory` |
| `server.build.swap` | Swap in MiB. Zero allows none, and `-1` sets no limit | `runtime.panel.swap` |
| `server.build.disk`, or `server.build.disk_space` | Disk in MiB. Zero means unlimited | `runtime.panel.disk` |
| `server.build.cpu`, or `server.build.cpu_limit` | Processor time in percent of one core. Zero means unlimited | `runtime.panel.cpu` |
| `server.build.io`, or `server.build.io_weight` | Share of disk time from 10 to 1000, by default 500 | `runtime.panel.io` |
| `server.build.env.NAME`, `server.environment.NAME`, `env.NAME` | A variable of the environment | The same variable |
| `server.uuid`, `server.meta.name` | The identity and name of the server | The server UUID and the instance's name |
| `config.docker.interface`, or `config.docker.network.interface` | The machine's address on the Docker network | `runtime.machine.address` |

Any other placeholder becomes empty text in the panels. The import reports it instead and leaves the value alone. Wings
writes text that looks like a whole number as a number, and Runtime does so for the limits and the port above. The value
of any other variable stays text in YAML, JSON, and TOML files.

Two details concern an import. `allocation` of a server in the application API is the **ID** of its default allocation
and not its port (`P1:app/Transformers/Api/Application/ServerTransformer.php`). Pelican can be configured to count
memory and disk in decimal megabytes (`use_binary_prefix`), and then sends Wings fewer MiB than its API shows. The API
does not reveal that setting, so an import treats every size as MiB.

## Records and observation

The panel has no field for the digest of a definition. For each instance, the agent keeps a private record in
`providers/<name>/` of its data directory. It holds the server's number and UUID, its allocations, the settings that
were applied, their digest, and whether the agent holds the server.

- **Changes in the panel.** An observation compares the server's settings with those applied. A difference is reported
  on the instance with the names of the changed settings, never their values, and the next deployment applies the
  release's settings again.
- **Outage.** The record is enough to locate the files and inspect the container. Applications keep running, the
  provider is reported as unavailable, and a deployment fails before it stops anything.
- **Lost record.** Everything except the hold is found again through the external ID. A server that was held when its
  record was lost is reported as suspended, and an administrator has to release it in the panel.
- **Lost mark.** When a recorded server no longer has its external ID, the provider refuses to create another one or to
  control it. Restore the external ID in the panel, or adopt the server by its number.

## Version differences

| Subject | Pterodactyl 1.x | Pterodactyl 2.x | Pelican |
| --- | --- | --- | --- |
| Eggs | Inside nests | Flat, with tags | Flat, with tags |
| Administration API | Application API only | Adds `/api/admin` for its own interface | Application API adds roles, mounts, webhooks, transfers, and eggs |
| Out of memory setting | `oom_disabled` | `oom_disabled` | `oom_killer`, with the opposite meaning |
| Locations | Yes | Yes | Replaced by tags |
| Log endpoint | No | `/logs`, up to 100 lines | No |
| `external_id` length | 191 | 191 | 255 |
| Default paths and user | `pterodactyl` | `pterodactyl` | `pelican` |
| Container status | On request | On request | Also sent to the panel by Wings |
| Install during another action | Can be refused late | Same | Refused and reported |

Three details of the APIs are easy to miss. An object without included relationships has an empty list in their place, a
`null` list in a request is refused, and Pelican ignores `oom_disabled` without an error. The Pelican panel also answers
with an empty page when the request's host is not the one it is configured with.

## Reference implementation

The Oceanias runtime does not create servers or control power through a panel API. Its image runs inside a server that
an administrator created, and deploys files when that server starts. A daemon on the machine also writes to the volumes
while servers run. A custom panel plugin gives the daemon a read-only list of servers, their directories, and their
environments.

These lessons apply to a provider. The entries are in [`regression-catalogue.md`](regression-catalogue.md).

| Entry | Lesson for a panel provider |
| --- | --- |
| RC-PRV-01 | A failed or incomplete list is unknown. It never means that servers are gone |
| RC-PRV-02 | One server that disappears during a list must not fail the others |
| RC-PRV-03 | Cached state has an age limit and belongs to one panel address |
| RC-PRV-04 | Deployment settings belong to the control plane, not to egg variables |
| RC-PRV-05 | A memory limit is not a heap size. Panel overhead makes the difference larger |
| RC-DEP-02 | Wings can start the server during promotion. The journal must cover it |
| RC-DEP-05 | Restore modes even when content is unchanged |
| RC-DEP-06 | One owner writes an instance's files at a time. Panel users do not take Runtime's lock |
| RC-DEP-07 | Check each path at the moment of writing |
| RC-GOV-17 | A repeated restart must not restart the server twice |
| RC-GOV-18 | Bind removal to the recorded server, not to its name or directory |

The catalogue has no entry for a wrong volume path, although the reference documentation recorded Pterodactyl's default
path for machines that used Pelican's. The rule to discover and confirm the path prevents that mistake.
