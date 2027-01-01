---
title: Back up and upgrade
description: Save the server's data so that it can be restored, and move an installation to a newer version.
status: experimental
sidebar:
    order: 5
    label: Back up and upgrade the server
---

The server keeps everything in three places: the PostgreSQL database, the store for large files, and the master key. A
backup needs all three. This page saves and restores them for an installation made with
[Install the server](/docs/runtime/getting-started/installation), and then uses the backup to upgrade safely.

These steps cover only the server. Runtime does not back up the data of your applications. Their files and volumes are on
the machines below `/var/lib/vontask-agent`, and you have to save them with tools of your own.

## What a backup must contain

| Part | Without it |
| --- | --- |
| Database | Configuration, history, permissions, and the record of what runs are lost |
| Asset volume | The database refers to uploaded files that no longer exist |
| `master.key` | Every secret in the database is unreadable |
| `.env`, `compose.override.yaml`, `Caddyfile` | You have to write the settings again |

**Keep the master key apart from the database backup.** Together they reveal every secret, and a copy of the database
alone does not.

## Make a backup

The database and the stored files refer to each other, so stop the server while you copy them. Applications keep running
meanwhile. Only changes and deployments have to wait.

```sh
cd /opt/runtime
install -d -m 0700 backup
docker compose stop server
docker compose exec -T postgres pg_dump --username runtime --format custom runtime \
  > backup/database.dump
docker run --rm --volume vontask-runtime_assets:/assets:ro --volume "$PWD/backup:/backup" \
  alpine:3 tar -C /assets -czf /backup/assets.tar.gz .
docker compose start server
```

Copy `backup` and the settings to another machine, and `master.key` to its separate place. If the server stores large
files in S3-compatible storage instead, back up that bucket and leave out the second archive.

A backup proves its worth only when it is restored. Try the next section once on a spare machine.

## Restore a backup

Restoring replaces the whole server. On a new machine, first
[build the images](/docs/runtime/getting-started/installation#1-build-the-images-and-the-client) of the version that made
the backup, and put `compose.yaml`, the settings, `master.key`, and `backup` into `/opt/runtime`.

On the existing machine, remove the present data. **This deletes the current database and files.**

```sh
cd /opt/runtime
docker compose --profile agent down --volumes
```

Start only PostgreSQL, load the database, and unpack the files into the new volume before the server uses it:

```sh
docker compose up --detach --wait postgres
docker compose exec -T postgres pg_restore --username runtime --dbname runtime --exit-on-error \
  < backup/database.dump
docker compose create server
docker run --rm --volume vontask-runtime_assets:/assets --volume "$PWD/backup:/backup:ro" \
  alpine:3 tar -C /assets -xzpf /backup/assets.tar.gz
docker compose up --detach
```

Add `--profile agent` to the last command if the machine also runs the agent of this installation. Agents reconnect by
themselves, as long as the server has the same address, and report what is running now.

Then check three things:

- `runtime instance list` shows the instances as before the backup.
- `runtime master-key list` shows the key as `active` and `held`.
- `runtime audit health` reports `HEALTHY true`. The server notices that the database was restored and continues the
  audit log in a new segment, because it cannot know what the lost part contained. Its log shows this once as
  `database_restored`.

Whatever was deployed after the backup is unknown to the restored server. Deploy the affected applications again.

## Upgrade

An upgrade builds newer images and starts them. The server changes its tables by itself when it starts, and it is
unavailable for a few seconds. Applications are not restarted.

These are the steps for an installation built from source. [Update Runtime](/docs/runtime/getting-started/updating-runtime)
describes how releases are to be installed once there are any.

1. Read what changed since your version in the
   [commit history](https://github.com/vontask/runtime/commits/main/). Until there are releases, there are no release
   notes.
2. [Make a backup](#make-a-backup). Runtime cannot return an upgraded database to an older version, so the backup is the
   only way back.
3. Update the source and build the images and the client again, with a new `VERSION`:

   ```sh
   cd /usr/local/src/runtime
   git pull
   VERSION="0.0.0-$(git rev-parse --short=12 HEAD)"
   ```

   Continue with the build commands from
   [the installation](/docs/runtime/getting-started/installation#1-build-the-images-and-the-client).

4. Install the new `compose.yaml`, which may have changed, and name the new version. Your additions in
   `compose.override.yaml` stay as they are.

   ```sh
   cp deploy/compose.yaml /opt/runtime/
   cd /opt/runtime
   sed -i "s/^RUNTIME_VERSION=.*/RUNTIME_VERSION=$VERSION/" .env
   docker compose --profile agent up --detach
   ```

5. Check that `runtime version` prints the new version for the server, and that `runtime agent list` shows every agent
   as `online`.

### Update the other agents

Update the server first and the agents after it. The server gives an agent only work that the agent has said it can do,
so an older agent keeps its applications running while it waits for its turn.

Copy the new image to the machine as described in
[Add a machine](/docs/runtime/getting-started/add-a-machine#on-another-machine), remove the agent's container with
`docker rm --force vontask-agent`, and start it again with the new version and without `RUNTIME_ENROLMENT_TOKEN`. The
agent finds its identity in `/var/lib/vontask-agent`. The applications run in containers of their own and are not
interrupted.

### Return to the earlier version

**A server that exits with `schema_busy` could not change the tables.** Another program, such as a second server or a
running `pg_dump`, kept using one of them for more than a minute. Stop that program or let it finish, then start the
server again. It continues where it stopped.

**An older server does not start on the upgraded database.** It exits with `schema_newer` and changes nothing, because it
does not know the new tables. Versions from before this check existed do start and may damage the data. Set
`RUNTIME_VERSION` back to the old version, and [restore the backup](#restore-a-backup) that you made before the upgrade.

## Replace the master key

If the key may have been seen by somebody, or your rules require it, you can replace it while the server runs. Add a
second key as another line of the file, activate it, and wait until everything has been encrypted again:

```sh
cd /opt/runtime
openssl rand -base64 32 >> master.key
runtime master-key list
```

After a few seconds the list shows the new key as `available`. Activate it with its ID, and give a reason for the audit
log:

```cli
runtime master-key activate 0f3c5a7e9b1d2468 --reason "Yearly replacement"
```

Once the list shows the old key as `retired`, you can delete its line. Keep a copy for as long as you keep backups made
with it. Edit the file in place, because an editor that replaces the file leaves the container with the old one.
