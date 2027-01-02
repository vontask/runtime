---
title: Back up and upgrade
description: Back up the server to a directory or bucket, restore it onto a new machine, and install a newer version.
status: experimental
sidebar:
    order: 5
    label: Back up and upgrade the server
---

Runtime backs up its own server while it runs. Every backup is encrypted and contains everything that a new server needs
to take over: the database, the settings, the encryption keys, the installed extensions, and the uploaded files. This
page sets up such backups for an installation made with
[Install the server](/docs/runtime/getting-started/installation), restores one onto a new machine, and then uses backups to
upgrade safely.

These backups cover only the server. The files and volumes of your applications are on the machines that run them, and
have [backups of their own](/docs/runtime/fleet/backups).

## Create a recovery key

A backup can be read only with a recovery key, which has two parts. The server gets the public part and encrypts with
it. You keep the private part, which the server never sees. Somebody who takes over the server therefore cannot read your
earlier backups.

**Without the private key, every backup is useless.** Nobody can recover it for you. Create it on your own computer and
keep the file in at least two safe places, such as a password manager and a printed copy:

```sh
docker run --rm ghcr.io/vontask/runtime-server:$VERSION recovery keygen > recovery.key
```

The command prints the public key, which starts with `age1`. You can also create a key with
[age](https://age-encryption.org) itself, and use several public keys, separated by commas, if more than one person
should be able to restore a backup.

## Set up weekly backups

Choose a place that survives the loss of the server: a disk or network share that is mounted on it, or a bucket with a
storage provider. On the server, let the user of the container write to the directory:

```sh
install -d -m 0700 -o 65532 -g 65532 /mnt/backup/runtime
```

Add both settings to `/opt/runtime/.env`, and recreate the server with `docker compose up --detach`:

```sh
RUNTIME_RECOVERY_RECIPIENTS=age1...
RUNTIME_RECOVERY_PATH=/mnt/backup/runtime
```

Then open **Settings**, **Runtime backups** as an administrator of the installation, or use the client. This makes a
backup every Sunday at 03:00, keeps the last three, and warns when there has been none for eight days:

```cli
runtime recovery set --mode managed --cron "0 3 * * 0" --time-zone Australia/Sydney --keep 3 --overdue-hours 192
```

```cli
runtime recovery start
```

```cli
runtime recovery status
```

`runtime recovery start` makes the first backup at once. Files that the destination already has are not transferred
again. After each backup, the server reads everything back and compares it with its checksum. A failed backup never
replaces a good one.

**Note the signer** that the dashboard shows after the first backup, and keep it with the recovery key. It proves during a
recovery that your server made the backup, and not somebody else who can write to the destination.

### Use a bucket

A bucket can replace the directory or receive a second copy. Use credentials of its own, and a different account from
the one that stores your assets if you can. Put the secret key into the file `recovery-secret-key`, make it readable with
`chmod 0444 recovery-secret-key`, and add the settings to `compose.override.yaml`:

```yaml
services:
  server:
    environment:
      RUNTIME_RECOVERY_S3_BUCKET: runtime-recovery
      RUNTIME_RECOVERY_S3_ENDPOINT: https://s3.example.com
      RUNTIME_RECOVERY_S3_REGION: us-east-1
      RUNTIME_RECOVERY_S3_ACCESS_KEY_ID: your-access-key
      RUNTIME_RECOVERY_S3_SECRET_KEY_FILE: /run/secrets/recovery-secret-key
    secrets:
      - recovery-secret-key

secrets:
  recovery-secret-key:
    file: ./recovery-secret-key
```

Leave out the endpoint for Amazon S3, and add `RUNTIME_RECOVERY_S3_PREFIX` to share a bucket. Some compatible servers
need `RUNTIME_RECOVERY_S3_PATH_STYLE: "true"`. The server could delete its backups, so versioning or object lock on the
bucket is a good protection against somebody who takes it over.

### Keep what the server cannot see

The backup contains the settings that the server received, but not `compose.yaml`, `compose.override.yaml`, `.env`, and
the `Caddyfile`, because they are outside its container. Keep copies of them, or mount them and name their paths in
`RUNTIME_RECOVERY_FILES`, separated by commas.

### Use your own backup tools

If another tool stores your backups, let Runtime write an encrypted one for it, and report the result:

```sh
docker compose exec -T server runtime-server recovery create --to - > runtime.tar
docker compose exec -T server runtime-server recovery report --outcome succeeded --reference runtime.tar
```

Choose the mode **external** with `runtime recovery set --mode external`. Runtime then warns when no success has been
reported for too long. It cannot check what another tool has stored, so verify the file yourself as shown below.

### Notice failures

A failed or overdue backup appears under **Settings**, **Runtime backups** and in the audit log of the installation. To
hear about it elsewhere, subscribe a [webhook](/docs/runtime/integrations/webhooks) to `runtime.backup_failed` and
`runtime.backup_overdue`, or use the [metric](/docs/runtime/integrations/monitoring) `runtime_recovery_overdue`.

## Verify a backup

The server checks that every object is present and unchanged. Only you can check that your recovery key opens it. Do so
once after the setup, and again from time to time:

```sh
docker run --rm --interactive --user 0:0 --volume /mnt/backup/runtime:/backup:ro \
  ghcr.io/vontask/runtime-server:$VERSION recovery verify --from /backup --signer your-signer \
  --identity-file - < recovery.key
```

This decrypts everything without storing it. `recovery list --from /backup` shows all backups, and needs no key.

## Restore a backup

You need a machine with Docker, a backup, the private recovery key, and the signer. The original server is not needed. If
it still exists, **stop it for good first**, because two servers must never control the same machines.

1. Prepare `/opt/runtime` on the new machine with `compose.yaml` and your other files, as in
   [the installation](/docs/runtime/getting-started/installation), but do not start anything. Use the version that made
   the backup or a newer one. `recovery list` shows it.

2. Write out the settings and the master key of the original server:

   ```sh
   cd /opt/runtime
   mkdir recovered
   docker run --rm --interactive --user 0:0 \
     --volume /mnt/backup/runtime:/backup:ro --volume "$PWD/recovered:/out" \
     ghcr.io/vontask/runtime-server:$VERSION recovery extract --from /backup --signer your-signer \
     --identity-file - --output /out < recovery.key
   install -m 0444 recovered/master.key master.key
   ```

3. Complete `.env` with the help of `recovered/environment`. `RUNTIME_PUBLIC_URL` should stay the same, so that agents find
   the new server once its name points there. `RUNTIME_DATABASE_PASSWORD` can be new. Set `RUNTIME_RECOVERY_PATH` to the
   directory with the backup, and let user 65532 read it.

4. Restore into the empty database and the empty store for files. Docker Compose starts PostgreSQL by itself:

   ```sh
   docker compose run --rm -T server recovery restore --from /var/lib/runtime/recovery \
     --signer your-signer --identity-file - < recovery.key
   ```

   If this is interrupted, repeat the same command. Until it succeeds, the server refuses to start and reports
   `schema_restoring`.

5. Start the server with `docker compose up --detach`, and add `--profile agent` if this machine also runs an agent.

To restore from a bucket, put its settings into `compose.override.yaml` as above and use `--from s3`. For a file made with
`recovery create`, mount the file and name it instead. Add `--backup` with an ID to choose an older backup.

The command refuses a database or a store that already contains something. On a machine with an old installation,
`--force` **deletes the present database and replaces its files**.

### After the recovery

- **Sign in again.** All sessions have ended. Passwords, second factors, and API tokens are those of the backup.
- **Check the machines.** Agents reconnect by themselves. Add again the machines that joined after the backup. Revoke
  access again that was withdrawn since, because the backup still contains it.
- **Deploy again** what was deployed after the backup. The server does not know about it.
- **Switch backups of Runtime on again.** They are off after a recovery, so that a rehearsal cannot remove backups of the
  original.
- **Delete `recovered`.** It contains the master key and passwords.

Then check three things:

- `runtime instance list` shows the instances as before the backup.
- `runtime master-key list` shows the key as `active` and `held`.
- `runtime audit health` reports `HEALTHY true`. The server notices that the database was restored and continues the
  audit log in a new segment, because it cannot know what the lost part contained. Its log shows this once as
  `database_restored`.

Rehearse a recovery on a spare machine before you need one, without connecting that machine to your agents.

## Upgrade

An upgrade builds newer images and starts them. The server changes its tables by itself when it starts, and it is
unavailable for a few seconds. Applications are not restarted.

These are the steps for an installation built from source. [Update Runtime](/docs/runtime/getting-started/updating-runtime)
describes how releases are installed.

1. Read what changed since your version in the
   [commit history](https://github.com/vontask/runtime/commits/main/). Notes exist only for
   [releases](https://github.com/vontask/runtime/releases).
2. [Make a backup](#set-up-weekly-backups) with `runtime recovery start`, and wait until `runtime recovery list` shows
   that it has succeeded. Runtime cannot return an upgraded database to an older version, so the backup is the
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
running backup, kept using one of them for more than a minute. Stop that program or let it finish, then start the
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

Once the list shows the old key as `retired`, you can delete its line. Each backup of Runtime contains the keys of
its time, so old backups remain usable. Edit the file in place, because an editor that replaces the file leaves the container with the old one.
