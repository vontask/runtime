---
title: Update Runtime
description: How Runtime updates its server and agents, what is verified first, and how to recover when an update fails.
status: experimental
sidebar:
    order: 6
---

Runtime updates its own server, which includes the dashboard, and its agents. Applications keep running throughout,
because only Runtime's own containers or programs are replaced. Consoles, file access, and deployments wait while the
component that serves them is replaced.

**Only alpha releases exist so far**, and the channel `stable` offers none of them. Updates have been tested with releases
signed for the tests, and not yet from one published release to another. An installation that was built from source has no
release to compare with, so build and install a newer version as
[Back up and upgrade](/docs/runtime/getting-started/backup-and-upgrade#upgrade) describes.

Only administrators of the installation can see or change updates. In the dashboard they are under **Settings**, then
**Updates**. A separate program on each machine, the **updater**, replaces the component beside it and puts the previous
version back if the new one does not work. A component without an updater keeps working, and Runtime shows that you have
to update it by hand. The updater itself and the command-line client are always updated by hand.

## Start the updaters

The image of the updater is published with each release. Once you run a published release with the `compose.yaml` from
the installation, start the updater of the server:

```sh
cd /opt/runtime
docker compose --profile updates up --detach
```

On a machine whose agent runs from the same file, add `--profile agent --profile agent-updates`. The updater controls
Docker on its machine, which is equivalent to root access, and has no network listener. After an update it writes the
installed image to `.env`, so that a later `docker compose up` keeps the new version.

To update an updater, raise `RUNTIME_VERSION` in `.env` and run the same command again.

## Channels, policies, and pins

The version number decides the channel. `1.2.3` is on `stable`, `1.2.3-beta.1` and `1.2.3-rc.1` are on `beta`, and
`1.2.3-alpha.1` is on `alpha`. The beta channel also offers stable releases, and the alpha channel offers every release.

The automatic policy decides what is installed without anybody asking:

| Policy | Installs |
| --- | --- |
| `off` (the default) | Nothing. Runtime only reports what is available |
| `patch` | Releases with the same major and minor version as yours |
| `minor` | Releases with the same major version. Before `1.0.0`, a minor release may break things |
| `all` | Every release of the channel |

A version whose update failed is not tried again until somebody asks for it.

A **pin** names one version and hides every other release. A pin can end by itself as soon as the channel has a release
above it, which lets you run a pre-release until the first stable release appears.

## Maintenance windows

A window names days, a start time, and a length, and all windows share one time zone, such as `Australia/Sydney`.
Automatic updates begin only inside a window, and you can ask a manual update to wait for one. A replacement that has
begun finishes even if the window closes, and the remaining agents wait for the next one.

## Preview and start

Before anything changes, Runtime shows a preview: what would be replaced or left out, whether the database needs
migrations, and which failures it can recover from by itself. Blockers, such as an agent that the new server could not
talk to, have to be resolved first. There is no way to override them. If the situation changes between the preview and
the start, Runtime asks you to preview again.

The server is updated first, and then the agents in batches. An agent is never newer than its server. Offline agents are
skipped and updated by a later run. When enough agents fail, the run stops and waits for you to resume or cancel it.

## Verification

Runtime offers a release only after it has verified the signed record of the release, which proves which build workflow
produced it from which commit. Each downloaded file or image has to match that record, and the updater checks it again
on the machine. A release that fails a check is refused, and no setting skips a check. When a newer release is refused,
the update page names it and says why. This does not prove that the code
is free of faults.

## What happens to the database

When a release changes the database, choose how it can be recovered:

- **Automatic** (the default). Runtime copies the database on the same PostgreSQL server before migrating it, and goes
  back to the copy if the update fails.
- **External.** You vouch for a backup of your own, for example where Runtime may not create databases. If the migration
  fails, the server refuses to start until you restore that backup, and then starts by itself.

The copy is a second database on the machine of PostgreSQL, which can be another one than that of the server. Runtime
needs nothing but the connection that it has already. The role in `RUNTIME_DATABASE_URL` must own the database and have
the `CREATEDB` privilege, no other program may be connected to the database, and a pool for transactions cannot be used.
The machine of PostgreSQL needs free space for about twice the size of the database, because it also logs the copy.
PostgreSQL does not report its free space, so the preview shows the size for you to compare. If the privileges are
missing, the preview names them and you can choose the external backup instead. Runtime keeps one copy at most, and
removes it after 7 days unless you change that setting.

The automatic copy is not a backup, because it is on the same disk as the database. Keep
[real backups](/docs/runtime/getting-started/backup-and-upgrade#set-up-weekly-backups) of the database, the stored files, and the
master key.

Extension packages, themes, activations, plugin storage, schedules and event deliveries are kept in PostgreSQL, so
they survive an update and an update that restores the previous version. A recorded schedule occurrence is not run a
second time. If a server does not support the extension API version of an installed plugin, it still starts and
degrades that plugin with `api_incompatible`; a later server with the supported API lifts that degradation by itself,
and during a rolling update an incompatible server's refusals stay local. See
[Plugins](/docs/runtime/security/plugins) for recovery.

**Once a new version has been committed, you cannot downgrade.** The new server has begun accepting changes by then, and
older servers refuse to start on the newer database. If a fault appears later, install a newer release, or restore a
backup and lose everything changed since it was made.

## When an update fails

Without migrations, or with the automatic copy, the updater restores the previous version by itself. The dashboard then
reports that the update failed and that the previous version is running. The failed update shows the steps to take, in
order, including what to do before you try again. The reason for the failure is in the log of the updater, which also
keeps the last output of a container that failed. The updater also writes them to its status directory, so you can read
them on the machine while the server is down.

While the server is being replaced, the dashboard cannot reach it for a short time. That is expected, and the progress
page keeps trying. Reload the dashboard after an update, because it is part of the server.
