# Runtime Updates

Runtime updates its control plane, which contains the dashboard, and its agents through one system. Administrators of
the installation choose what it follows, and a separate program on each machine, the updater, replaces the component
and restores it when the new version does not work. Managed applications keep running throughout.

This guide defines the contract. [ROADMAP.md](../ROADMAP.md) records which parts exist.

## Annotated Contents

- [Parts](#parts) - **Mandatory:** What the control plane, the agent, and the updater may decide.
- [Channels and versions](#channels-and-versions) - **Mandatory:** How a version determines its channel, and what is never offered.
- [Settings](#settings) - **Mandatory:** Pins, automatic policies, and maintenance windows.
- [Release manifest](#release-manifest) - **Mandatory:** The machine-readable description that every update relies on.
- [Verification](#verification) - **Mandatory:** What is proved before anything is replaced, and what is not.
- [The updater's interface](#the-updaters-interface) - **Mandatory:** The files it exchanges, and what nobody can ask of it.
- [Replacement](#replacement) - **Mandatory:** The journalled stages, and how a crash at each one resolves.
- [Database](#database) - **Mandatory:** The copy before migrations, the point of no return, and old servers.
- [Agents](#agents) - **Mandatory:** Order, protocol range, batches, and applications.
- [Installations](#installations) - **Mandatory:** Containers, standalone programs, and the updater itself.
- [Failures](#failures) - **Mandatory:** What recovers by itself and what needs a person.
- [Management](#management) - **Mandatory:** Permissions, audit records, events, and interfaces.

## Parts

| Part | Decides | Never does |
| --- | --- | --- |
| Control plane | Which release is offered, when a run begins, and which agents are next | Downloads or starts a program, or names an address, image, or digest to an updater |
| Agent | When its machine is ready, after running operations have ended | Chooses a version, or replaces itself |
| Updater | Whether a release is genuine and fits, and whether the new version works | Listens on the network, accepts anything but a version, or installs an older release on request |

Every component has an updater of its own beside it. It knows one component and does not depend on that component to
finish or undo a replacement. A component without an updater continues to work. Runtime then shows what is available and
how to update by hand.

The updater does not replace itself, and the command-line client does not either. Both are distributed with every
release and are updated by hand, as [Installations](#installations) explains. The SDK is a Go module and is updated by
the module system.

## Channels and versions

The version alone determines the channel. `release-management.md` defines which tags can be released.

| Version | Channel | Offered to |
| --- | --- | --- |
| `1.2.3` | `stable` | Every channel |
| `1.2.3-beta.1`, `1.2.3-rc.1` | `beta` | `beta` and `alpha` |
| `1.2.3-alpha.1` | `alpha` | `alpha` |

Precedence follows Semantic Versioning, so `1.2.3` is above `1.2.3-rc.1`. The available release is the highest one that
the channel offers and the installation can move to. Drafts are invisible, because only published releases are read.
Two cases are never offered:

- **An older version.** Releases contain migrations that cannot be undone, and an older release can have known
  vulnerabilities. Changing to a channel whose releases are all older offers nothing until a higher one is published.
- **A development build** is neither offered nor updated, because it cannot be compared with a release.

## Settings

The installation has one set of settings. Each change names the revision that its author read, so nobody overwrites
another person's change.

**Automatic policy.** `off`, the default, only reports. `patch` installs releases with the same major and minor version,
`minor` those with the same major version, and `all` every release of the channel. The comparison is with the installed
version, and a later pre-release of the same version counts as a patch. Before `1.0.0` a minor version may break
things, which `minor` nevertheless accepts.

An automatic run is an ordinary run with the same checks. It begins only if nothing blocks it, and always uses the
`automatic` database copy. A version whose run failed is not tried again without a person's request.

**Pin.** A pin names exactly one version, regardless of the channel, and nothing else is offered while it exists. A
pinned version above the installed one is installed in the next window unless the policy is `off`. With
`untilChannelRelease` the pin ends when the channel has a release above it. An installation can therefore follow
`stable` while running a pre-release because no stable release exists yet. The system audits the end of the pin.

**Maintenance windows** have days, a local start, and a length, in one IANA time zone for all of them. Automatic runs,
and manual runs that ask for it, begin a replacement only inside a window. What has begun is finished after the window
closes, and the remaining agents wait for the next one. A start that a clock change skips moves to the first moment
after the gap, and one that occurs twice opens the window once.

## Release manifest

A release contains `release.json`, which describes everything that an update needs:

| Member | Meaning |
| --- | --- |
| `format` | The format of the manifest. An updater refuses one it does not know |
| `version`, `commit`, `createdAt` | The identity of the release |
| `protocol` | `minimum` and `maximum`: the agent protocols that its server accepts. Its agent speaks the maximum |
| `minimumSource` | The lowest version from which an installation may move directly to this one |
| `migrations` | `level`, the highest number, and `numbers`, all of them |
| `archives` | Name, system, architecture, size, and SHA-256 digest of each archive |
| `images` | Repository and digest of the image of each component |

`numbers` exists because branches number migrations in separate ranges. A database can lack a migration below its
highest one, which the level alone would hide. The release workflow derives the protocol and migrations from the built
source, never from a file that somebody has to remember. `cmd/manifest` writes the file.

## Verification

The workflow attests `release.json` with GitHub's build provenance, as it does the archives and images, and publishes
the attestation beside it as `release.json.sigstore.json`. Because the manifest contains the digest of every artifact,
verifying this one attestation covers the whole release. Runtime verifies it in Go with the Sigstore libraries, without
`gh` and without an account. All of the following must hold:

1. The certificate comes from the public Sigstore authority and was valid when the transparency log recorded the
   signature.
2. Its issuer is `https://token.actions.githubusercontent.com`, and its identity is exactly
   `https://github.com/vontask/runtime/.github/workflows/release.yml@refs/tags/v<version>`.
3. Its repository and owner have the numeric IDs compiled into Runtime, so nobody who takes over a freed name
   qualifies. The run was hosted by GitHub, and the event was the push of a tag.
4. The statement names the digest of this `release.json`, and the commit and version in the manifest match the
   certificate.
5. Each downloaded archive has the size and digest that the manifest gives. An image is pulled by digest, never by tag.
6. The release fits: its version is higher, the installed version is at least `minimumSource`, the protocols overlap,
   and there is an artifact for the system.

Any failure refuses the release, and no setting skips a check. The control plane verifies a release before it offers it,
and its overview names the newest refused release that it would otherwise have offered.
Each updater verifies it again with its own code and download, so a compromised control plane can at most choose when a
genuine, newer release is installed.

The Sigstore root of trust is compiled in and renewed through Sigstore's own update protocol when that can be reached.
Tests sign their releases with an authority of their own. Only code that runs as a Go test can create a verifier that
trusts it, and no setting selects another root.

**What this does not prove.** It proves which workflow built a release from which commit, and not that the code is free
of faults. Whoever can push a tag to the repository can build a release. An attacker who controls the network can withhold
a release but not replace it, so the overview shows when the last successful check was.

**Source.** The repository and the image registry are compiled in. A machine without access to them can be given the
files of a release in the updater's directory, which are verified in the same way. Only the operator of the machine can
put them there.

## The updater's interface

The updater has no network listener. It shares two directories with its component and with nothing else:

| Directory | Writer | Content |
| --- | --- | --- |
| `requests` | The component | One request: its ID, a version, and for a server the kind of database recovery |
| `status` | The updater | Its state, version, and journal, which the component can only read |

A request that has any other member, an invalid version, or an older one is refused and recorded. The updater never
reads an address, image, digest, path, or command from it. Repeating an ID does nothing. Requests are limited in size
and are read without following links.

The component passes the journal on: a server stores it, and an agent delivers it with `POST /agent/v1/updates`. While
the component is down, the journal stays in the directory and arrives later. The journal contains no output of a
program, which goes only to the log of the updater. Commands that an agent suggests for a recovery are not shown to
anybody, because a compromised machine could use them against an administrator.

The updater controls the container engine or starts programs, so it is as powerful as whoever owns the component on that
machine. It holds no database password. Work on the database is done by the release's own server program, which has
access already.

## Replacement

| Stage | Work | After a crash or failure |
| --- | --- | --- |
| `verifying` | Obtain and verify the manifest | Nothing has changed |
| `staging` | Obtain the archive or image, verify it, and run it once to report its version | Nothing has changed |
| `draining` | The component begins no new work and finishes what runs | The component continues |
| `stopping` | Stop the previous version | The previous version starts |
| `snapshot` | Copy the database, for a server with pending migrations | The previous version starts |
| `migrating` | Run the migrations with the new version | The copy returns and the previous version starts |
| `checking` | Start the new version in trial and wait until it is healthy | The copy returns and the previous version starts |
| `committed` | Record the new version and end the trial | The new version starts |

The updater writes and flushes each stage to its journal before it begins the work. On start it reads the journal first.
Before `committed` it restores the previous version, and from then on it completes the new one. One record therefore
decides, and every crash ends with one complete version. Restoring is journalled and repeatable too. The previous
version is kept until the next update succeeds.

**Trial.** A new version starts without doing anything that could not be taken back:

- A server in trial checks its database, master key, asset storage, and dashboard files, and answers health requests.
  It refuses every other request with `updating` and starts no background work. No data is therefore written between
  the copy and the commit, and returning to the copy loses nothing.
- An agent in trial recovers its records, reaches its providers, finds its instances, and delivers a report that the
  control plane accepts. It claims no operation.

A trial that is not healthy within its time limit failed. An agent that cannot reach the control plane is restored as
well, because the connection worked before the update. If the previous version cannot connect either, the cause lies
elsewhere, and the result says so.

## Database

Migrations only go forwards. When a release has any that the database lacks, a run needs a recovery point:

- **`automatic`** copies the database on the same PostgreSQL server after the previous server has stopped. The copy is
  complete only after its migrations and the number of rows in each table have been compared with the original. If the
  copy cannot be made, the update fails before any migration.
- **`external`** relies on a backup that an administrator vouches for, for example at a provider without the right to
  create databases. If a migration or the trial fails, Runtime puts the previous version in place, which refuses to
  start with `schema_newer` until somebody has restored that backup, and then starts by itself. Only a person can choose
  it.

The copy protects against a failed update. It is no backup, because it shares the disk of the original. Take one of the
database, assets, and master key as [installation.md](installation.md#backups) describes.

**The database can be on another machine.** The copy is a second database named `<database>_update_<time>`, which
PostgreSQL creates from the first one with `CREATE DATABASE ... TEMPLATE`. Runtime sends only SQL statements through
`RUNTIME_DATABASE_URL`. It needs no client tools, no access to the files of PostgreSQL, and no space for the copy on the
machine of the server or updater. The machine of the database has to provide the following:

| Requirement | Reason | Checked |
| --- | --- | --- |
| `CREATEDB`, and ownership of the database | To create, rename, and remove the copy | By the preview, which is blocked with `snapshot_unavailable` and names the `external` choice |
| A connection to the database `postgres` or `template1` | A database cannot be copied or renamed from inside | When the copy is made |
| A connection to the copy, `<database>_update_<14 digits>` | The copy is compared with the original. A `pg_hba.conf` that names single databases needs a rule for it, such as `"/^runtime_update_[0-9]{14}$"` in PostgreSQL 16 or later | When the copy is made |
| A direct connection, or a pool that keeps one session for each client | The statements cannot run through a pool for transactions | When the copy is made |
| No other connection to the database, such as that of a monitoring tool | PostgreSQL copies only an unused database. Runtime waits up to 30 seconds | When the copy is made |
| Free space for the size of the database, and as much again for its write-ahead log | The copy is complete, and PostgreSQL logs it | **No.** PostgreSQL does not report its free space, so the preview shows the size for a person to compare |

If one of the later checks fails, the previous version continues with the unchanged database. PostgreSQL removes what it
had copied when the disk is full.

**At most one copy exists.** Before an update makes its copy, it removes that of an earlier update, which has been
committed by then. After a failed update no copy remains: it either became the database again or is removed. Otherwise
the server deletes the copy after `snapshotDays`, 7 by default. Copies in other storage are outside of this, and belong
to the `external` choice.

**The commit is the point of no return.** From then on the new server accepts changes, and returning to the copy would
lose them. Runtime never does so by itself. A person can restore the copy or a backup and accepts that loss.

**Extensions travel with the database.** Installed packages, publisher keys, the active theme, activations with
their approvals and settings, plugin storage, event deliveries and schedules are all in PostgreSQL, so a database
copy, a restored update and a committed update keep them. A schedule occurrence recorded before the copy remains a
single occurrence and is neither repeated nor lost when the previous version runs again. A server whose extension API
version does not match an installed plugin's manifest still starts: it marks that plugin's activations degraded with
an `api_incompatible` reason and refuses their calls locally with `extension_degraded` instead of failing to start.
A later server with the supported API lifts exactly that `api_incompatible` degradation automatically, including
alongside an incompatible server during a rolling update, without lifting circuit-breaker degradations or a
deactivation by a person.

**An old server never starts on a newer schema.** Every server compares the migrations recorded in the database with
those it contains before it does anything else. If the database has one it does not know, it exits with
`schema_newer` and changes nothing. This holds however it was started, including by an old Compose file.

An update that runs no migration can return to the previous version without a copy, because both versions use the same
schema. Assets are not copied, as no release may change stored assets during a migration.

Returning to the copy gives the database a new identity, so the audit log continues in a new segment, as
[audit-log.md](audit-log.md#database-restores) defines.

**A migration waits for other sessions only for a limited time.** It changes several tables in one transaction, so a
server, backup, or tool that still uses them can block it or deadlock with it. Meanwhile everybody else who needs those
tables queues behind the migration. It therefore gives up on a lock after 5 seconds, rolls back, and tries again after a
pause of 3 seconds. The advisory lock that lets only one server migrate at a time is released between attempts. After 10
attempts the program exits with `schema_busy`. Earlier migrations stay applied, and the next start continues with the
one that failed. During an update the run fails instead, and the database is recovered as after any failed migration.
This relies on every migration being one transaction, so none may use `NO TRANSACTION`.

Several control-plane servers cannot be updated this way. A run is blocked with `several_servers` while more than one is
running.

## Agents

**The control plane goes first.** A server accepts a range of protocols that ends with its own, while an agent speaks
exactly one. An agent can therefore be older than its server, but never has a newer protocol. Agents are updated only to
the version of the running control plane.

Before the control plane is replaced, the protocol of every agent that is not revoked has to be in the range of the new
release. Otherwise the run is blocked with `agents_incompatible`: update those agents first, or go through an
intermediate release. An agent that is offline counts as well. An administrator who no longer needs one revokes it.

An agent whose protocol the server refuses nevertheless learns which version to install. `POST /agent/v1/updates` has a
fixed format that no protocol version changes, so a machine that returns after a long absence is not stranded. The agent
sends its version and the status of its updater, with `silent` when the updater has stopped writing, and receives the
version to install or nothing.

**Batches.** A run replaces at most `batchSize` agents at once. The next batch begins when all of them have succeeded
and stayed healthy for the settling time. After `failureLimit` failures the run stops, and a restored agent counts as a
failure. Nothing more begins until somebody resumes or cancels the run. Agents are ordered so that one of each platform
comes first.

- Agents that are offline when their turn comes, or have no updater, are skipped with the reason. They don't count as
  failures. An offline agent that returns with an older version is updated by the next run.
- The list of agents is fixed when the run begins. An agent enrolled later is not part of it.
- A paused, stopped, or cancelled run lets the replacements that have begun finish.

**Applications keep running.** Only the agent's own process or container is replaced. Containers of instances are not
its children, have their own restart policy, and are recognised by their labels afterwards. Panels and the `files`
provider are not affected either. During the replacement nobody can open a console or session, transfers pause and
continue, and a crash that the agent's crash policy handles waits until the agent is back. An operation that is running
delays the replacement up to the drain limit, after which the agent's update fails without having stopped anything.

## Installations

| | Containers | Standalone programs |
| --- | --- | --- |
| What is replaced | The container of the component, with its configuration and the new image by digest | The program in a directory for each version |
| How | Through the Docker socket, on the machine where the component runs | The updater starts the component and is itself started by systemd, launchd, or the Windows service manager |
| What a person's tools see | The image in the Compose project's `.env` is replaced, so a later `docker compose up` keeps it | One file names the current version |
| Systems | Linux on amd64 and arm64 | Linux, Windows, and macOS on amd64 and arm64 |

The updater for containers changes only containers that carry the label naming it, and only to the two official image
repositories. In `.env` it writes only the variable for the image of its component and preserves everything else.

**The updater itself is updated by hand**, while no replacement runs. One program that replaced itself could take the
component and its recovery with it. An older updater installs newer releases as long as it knows the format of their
manifest, and refuses one that it does not know without changing anything. The overview shows the version of each
updater. In containers, set `RUNTIME_VERSION` and start the updater's service again. For standalone programs, replace
the file `runtime-updater` and restart its service. The component stops and starts with it. The command-line client is
replaced in the same way, and has no service.

## Failures

| Failure | Recovered by itself | What a person does |
| --- | --- | --- |
| A release cannot be obtained or verified | Yes, nothing was changed | Reads the reason. Never installs it by hand |
| The new version does not start or is not healthy, without migrations | Yes, the previous version runs | Reports the fault, and resumes with a later release |
| The same with migrations and the `automatic` copy | Yes, the database returns to the copy | The same |
| The same with migrations and an `external` backup | **No** | Restores that backup. The previous version then starts by itself |
| The machine or updater stops at any stage | Yes, when the updater starts again | Nothing |
| The database cannot be copied, for example because its disk is full | Yes, the previous version runs | Removes the cause, or chooses an `external` backup |
| A fault appears after the commit | **No** | Installs a later release, or restores and loses later changes |
| The master key, database, or storage is lost | **No** | Follows [installation.md](installation.md#restore-and-recovery) |
| The updater is damaged | **No** | Starts the component by hand, and installs the updater again |

A failed result contains the instructions for its own case. That includes one whose previous version runs again: it says
where the reason is recorded, and what to do before the next attempt. The output of a failed container is copied to the
log of its updater before the container is removed, because it would be lost otherwise. The updater writes the
instructions into its `status` directory too, so they can be read on the machine when the control plane does not run.

## Management

Everything here needs an installation administrator, because it affects every workspace. It gives no access to a
workspace: the lists name the agents, their workspaces, versions, and platforms, and nothing that runs on them. Members of
a workspace see the version of their agents as before.

Updates act on machines, not on instances or groups. A run can be limited to the agents of one workspace or to chosen
ones. There is no exemption for an agent, since one that stays behind would sooner or later block the control plane.

- **Preview.** A run starts only with the digest of a preview, which shows what is replaced and skipped, the blockers,
  and which failures can be recovered. If the outcome has changed since, it is refused with `update_plan_changed`.
- **Overrides.** There are none. A blocker is resolved and never ignored.
- **Audit.** The installation's log records changes of settings, checks, and the start, pause, resumption, cancellation,
  and end of a run, as `update.*`. A run that the policy started has the actor `system`. The update of an agent is
  recorded as `agent.update_finished` in the log of its workspace.
- **Events.** Each workspace receives `runtime.update_changed` with the ID of the run when the state of the run or of
  the control plane changes, and `agent.update_changed` for its own agents. Changed settings and a newly available release
  are announced as `runtime.update_settings_changed` and `runtime.update_available`. None of them carries details.
- **Interfaces.** The API has the operations below `/updates`, and the CLI the group `runtime update`. The MCP server
  has the tool `read_updates`, and reaches everything else through `call_api`. An API token never administers the
  installation, so these operations need the session of a user. An `external` backup can be chosen only by a person.

While the control plane is replaced, its API does not answer or returns `updating`. A client that follows a run treats
both as progress and asks again until the run has ended.
