# Panel Providers

Contract facts for a provider that runs instances through Pterodactyl, and what Pelican does differently. They come from
the source revisions in [`capability-matrix.md`](capability-matrix.md#sources), which also defines the path prefixes
used here. The provider contract itself is in [`agent-protocol.md`](agent-protocol.md#providers).

## Annotated Contents

- [Design](#design) - **Mandatory:** Which component uses which interface, and what is never used.
- [Endpoints](#endpoints) - **Reference:** The panel endpoints a provider needs, and what success means.
- [Authentication and permissions](#authentication-and-permissions) - **Mandatory:** The two credentials and their
  scope.
- [Rate limits](#rate-limits) - **Mandatory:** Request budgets and how polling must be bounded.
- [Creation](#creation) - **Mandatory:** Avoiding duplicates, and judging an installation.
- [Power and state](#power-and-state) - **Mandatory:** Why an accepted request proves nothing, and how to confirm it.
- [Races with Wings](#races-with-wings) - **Mandatory:** Crash detection, restarts, and configuration rewriting.
- [Files on the volume](#files-on-the-volume) - **Mandatory:** Direct access, ownership, and paths the panel manages.
- [Removal](#removal) - **Mandatory:** Keeping data that the panel would delete.
- [Workload differences](#workload-differences) - **Mandatory:** Definitions a panel cannot represent.
- [Changes to the provider contract](#changes-to-the-provider-contract) - **Mandatory:** What Runtime must change first.
- [Version differences](#version-differences) - **Reference:** Pterodactyl 1.x, Pterodactyl 2.x, and Pelican.
- [Reference implementation](#reference-implementation) - **Contextual:** How it used a panel, and what failed.

## Design

The agent runs on the same machine as Wings. It uses the panel for everything that has panel state, and the server's
volume for files.

| Concern | Interface | Reason |
| --- | --- | --- |
| Create, find, suspend, and delete a server | Application API | Only the panel can keep its database and Wings in agreement |
| Start, stop, and read state | Client API | Wings must know a stop was intended, or it restarts the server |
| Read and write release files | The volume, directly | Promotion needs staging, a journal, and atomic replacement, which the file API lacks |
| Confirm what is running | Client API, with read-only container inspection as a second source | The panel caches state and reports `running` too early in one case |

A provider never uses:

- **The node token.** It is root over every server on that machine and can read their configuration from the panel.
- **The panel's database.** Its schema is private and changes between releases.
- **The container engine to change a server.** Wings treats an outside stop as a crash.
- **A panel plugin.** An installation must work with an unmodified panel.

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
| Egg definition | `GET /eggs/{id}?include=variables` | 1.x uses `/nests/{nest}/eggs/{id}` |
| Power | `POST /servers/{uuid}/power` (client) | `204`. Accepted only |
| State and use | `GET /servers/{uuid}/resources` (client) | A value up to 20 seconds old |
| Console command | `POST /servers/{uuid}/command` (client) | Accepted. Fails when the server is offline |
| Console and live state | `GET /servers/{uuid}/websocket` (client) | A Wings address and a token that lasts ten minutes |
| Files | `/servers/{uuid}/files/*` (client) | Not used for releases |

The numeric `id` belongs to the application API, and the UUID names the volume directory and the container. Store both
with the instance. Routes are in `P2:routes/api-application.php` and `P2:routes/api-client.php`.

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

Store both keys as secrets that only the agent on that machine can open. Setup must check each key with a harmless read,
state which permission is missing, and refuse a client key that belongs to an administrator unless the operator accepts
it. An agent must act only on servers whose `external_id` it recorded and whose node is its own machine.

## Rate limits

| Limit | Default | Counted for |
| --- | --- | --- |
| Application API | 256 requests a minute | Key owner |
| Client API | 256 requests a minute | Key owner |
| Websocket credentials | 5 a minute | Server, shared with everyone who opens its console |

Operators can change the first two (`P2:config/http.php`). Fixed limits for one server are in
`P2:app/Enum/ResourceLimit.php`. A refusal is `429`.

- All agents that share a user share the budget. Reading `/resources` for each instance every 10 seconds uses all of it
  at about 42 instances. Use read-only container inspection for routine observation, and the panel to confirm
  operations.
- Keep part of the budget for operations, so that observation cannot delay a stop.
- Follow `Retry-After` and the `X-RateLimit-Remaining` header. Add jitter, and never retry a refused request in a loop.
- A `429` means unknown state. It never means a server is absent or stopped.

## Creation

The panel has no idempotency keys. `external_id` is unique, so it takes that role. Set it to the instance ID.

1. Look up `external_id`. If it exists, check the node, egg, and owner, then adopt it.
2. Create with `external_id`, the node's allocation, `start_on_completion` false, and the full variable set.
3. After a timeout, a `5xx`, or a lost response, return to step 1. Do not create again until the lookup answers `404`
   after the panel's own request to Wings must have ended.
4. Treat `422` with the rule `unique` on `external_id` as proof that it exists, and return to step 1.
5. Wait until the server's `status` is null. Then check the installation.

The panel commits the record before it calls Wings, and deletes it when Wings fails
(`P2:app/Actions/Servers/CreateServer.php`). An early lookup can therefore find a record that is about to disappear. If
Wings accepted the request and only its answer was lost, a volume and container can remain without a record. Report such
an orphan. Never adopt or delete it by guess.

| `status` | Meaning | Provider action |
| --- | --- | --- |
| `installing` | The installer is running, or its result never arrived | Wait, up to a limit for the workload |
| `install_failed`, `reinstall_failed` | Wings could not run the installer | Fail with the reason |
| `suspended` | An administrator holds the server | Report it. Never release a hold Runtime did not place |
| `restoring_backup` | Files are being replaced | Wait. Do not write files |
| Null | None of these | Continue |

**A null status does not prove that installation worked.** Wings ignores the script's exit code (`W:server/install.go`),
so a script that exits with an error still counts as success. It also sets no time limit. Prefer an egg whose
installation does nothing, or `skip_scripts`, and let the release provide the files. Otherwise require evidence, such as
a named file.

Two agents never share an allocation, because the panel assigns it to one server. An allocation can still be taken
between reading the list and creating the server. That returns `422`, and the provider reads the list again.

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

This order leaves a gap in which a panel user or schedule can start the server. Suspension closes it. A suspended server
refuses power actions from both the panel and Wings. It also ends users' console and SFTP sessions, needs the
application key, and must be released on every path, including after an agent restart. Record it in the journal before
requesting it. Releasing it sets `status` to null whatever it was before, so suspend only a server whose status is null.
The panel does not record who suspended a server. If an administrator suspends it during Runtime's hold, the release
would undo that too, and the audit record must name the release. Use suspension for promotion by default, and let a
target turn it off.

**Wings restart.** Wings restores the last state of each server when it starts, and may start those that were running.
It also resets servers that were installing or restoring. An interrupted promotion must therefore finish or roll back
when the agent starts, whatever state the container is in. Suspension protects this case too.

**Configuration rewriting.** Before each start, Wings edits the files named by the egg's `config.files`
(`W:server/config_parser.go`). A managed file on that list changes after promotion and looks like drift, and a value
that Runtime wrote can be replaced. Read the list from the egg. Refuse to manage a whole file that is on it, or require
an egg with an empty list. A patch may manage other keys of that file.

**Panel users.** Subusers, SFTP, schedules, and restored backups can change managed files at any time. This is live
drift, and [`change-governance.md`](change-governance.md) decides what happens to it. A restore replaces files without
any notice to Runtime, so scan again after `restoring_backup`.

## Files on the volume

The volume is `<data root>/<server UUID>`. The root is `/var/lib/pterodactyl/volumes` by default and
`/var/lib/pelican/volumes` for Pelican, but operators change it. Read `system.data` from the Wings configuration, or
make it a required setting. Confirm it by finding the UUID of a known server. Never create the directory when it is
missing.

| Direct access is safe for | Use the panel for |
| --- | --- |
| Reading and hashing files | Start, stop, and suspend |
| Staging in a directory that Runtime owns | Image, startup, variables, limits, and allocations |
| Atomic replacement while the server is stopped and locked | Backups that panel users must see |
| Replacing a file that the workload marks as live | Deleting the server |

- **Ownership.** Everything must belong to the Wings user, by default UID and GID 988 for the official container and a
  system-assigned ID for a host installation. Read the IDs from the owner of the server directory. Set owner and mode on
  the staged file, before replacement. Wings repairs owners at start unless `check_permissions_on_boot` is off.
- **Privileges.** The agent needs to write as that user and to change ownership. Running as the same user avoids the
  second need, but then every server on the machine is within its reach.
- **Links.** The application and its users control this directory. Every path must be opened relative to the server
  directory without following links, and checked again at the moment of writing.
- **Same filesystem.** An atomic rename needs staging on the volume's filesystem. Keep it outside the server directory
  where possible. Inside it, users can read and change staged files, and the panel's backups include them.
- **Quota.** Direct writes are not checked against the disk limit. Wings notices them at its next count and can then
  refuse to start the server. Check the free part of the limit before staging, including space for rollback.
- **Panel paths.** Never touch `.sftp` under the data root, other servers' directories, or files that Wings rewrites.
- **Egg file denylist.** It restricts panel users only. It gives no protection from Runtime or the application.

The file API is unsuitable for releases. It truncates a file in place, has no conditional write, spends the rate budget,
and loses an update when interrupted.

## Removal

Deletion asks Wings to delete the volume first, and then removes the record. A `404` from Wings counts as deleted. This
conflicts with Runtime's rule that removal retains data, so a provider must:

1. Suspend the server and confirm that it stopped.
2. Erase managed secrets, then move the files to Runtime's retention directory and record the move in the journal.
3. Check that the server still has the recorded UUID and `external_id`.
4. Delete it, and treat `404` on lookup as completion.

When retention is on another filesystem, copy and verify before deleting. If the data cannot be retained, fail and leave
the server suspended. Do not use `force` automatically. It removes the record even when Wings fails, and leaves an
orphan.

The panel drops the server's databases and forgets its backups. Show both in the removal preview, and treat backups as
lost.

## Workload differences

| Runtime workload | Panel | Consequence |
| --- | --- | --- |
| `image` | Any image that reads `STARTUP`. Wings sets no command | An ordinary image starts its own entry point and ignores the command |
| `command` | One string in `startup`, with `{{VARIABLE}}` replacement | Reject arguments that cannot be quoted safely |
| `environment` | Only variables that the egg defines | Unknown names are dropped without an error. Compare before creating |
| Secret variables | Stored as plain values and shown to panel users with access | Refuse by default. Use a secret file with restricted access |
| `ports` | Allocations of the node, for TCP and UDP together | Container and host ports are equal. Container port choice is lost |
| `mount` | Always `/home/container` | Refuse another path |
| `resources` | Memory and processor limits, plus swap, disk, and I/O | Wings adds up to 15 percent to the memory limit |
| `readiness` | The egg's `done` text | Runtime runs its own check |
| `stopSeconds` | The egg's stop command, and a fixed wait for some actions | Runtime's limit decides when to `kill` |

Wings writes the environment to the installation log, so a secret variable also reaches that file.

Use one egg made for Runtime, with an empty `config.files` list, no installation script, and the variables that the
workload needs. The application API cannot create eggs in Pterodactyl, so the operator imports it once.

## Changes to the provider contract

The present interface in `internal/agent/provider.go` was made for Docker. A panel provider needs these changes:

- **Directory ownership.** `Spec.Directory` is chosen by the agent. A panel chooses the path when it creates the server.
  `Ensure` must return the directory, or a provider must resolve it, before promotion.
- **Provider identity.** The agent must store the panel's ID and UUID for each instance, and rebuild that record from
  `external_id` if it is lost.
- **Digest storage.** Docker labels hold the definition's digest. A panel has no suitable field, so the agent must
  compare the server's actual settings.
- **Slow creation.** Installation can take minutes. `Prepare` or `Ensure` needs progress, a time limit, and cancellation
  that does not leave a half-created server.
- **Definition limits.** A provider must state which workload fields it supports, so that validation can refuse a
  release before rollout.
- **Assigned ports.** Allocations are chosen before creation and are not free for the provider to change later.
- **Exclusive hold.** Promotion needs an optional step that prevents starts by others and is released after a failure.
- **Weaker guarantees.** `Stop` promises that nothing restarts the instance. A panel keeps that promise only while the
  server is suspended.
- **Fresh and partial state.** An observation needs its age and source, and a list must fail when any page fails.

The shared contract suite must cover a lost response after creation, a dropped power action, a crash during promotion, a
panel outage with the node running, a Wings restart, a `429` during observation, and an installer that fails without
saying so.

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

Pelican needs its own adapter with shared behaviour. Its request fields, status names, and egg format are close but not
equal, and may diverge further. Detect the product and version at setup, and refuse an untested major version.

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
