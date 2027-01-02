# Self-Hosted Installation, Backup, and Recovery

Runtime is pre-release software. This guide describes a single self-hosted control plane for evaluation and recovery
drills, not a production deployment. Use it to install the server and an agent, protect the installation's database,
storage, and keys, and practise a recovery before trusting it with data.

## Before you begin

You need:

- a Linux host with Docker Engine and Docker Compose v2;
- a DNS name and a TLS reverse proxy in front of the server, such as Caddy, nginx, or Traefik;
- a PostgreSQL password that contains no URL-reserved characters (`@`, `:`, `/`, `?`, `#`, `%`);
- a base64 master key and a setup token generated on the host;
- for an agent that runs Docker workloads, access to the Docker socket and permission to manage the files that
  containers create.

The example in [`deploy/compose.yaml`](../deploy/compose.yaml) runs PostgreSQL, the server, and optionally an agent.
The server listens on `127.0.0.1:8080` inside the Compose network and publishes that port only on the host's loopback
address. Terminate TLS at the reverse proxy and point it at `127.0.0.1:8080`.

## Install

Create the master key and keep a copy somewhere other than the database and the asset directory. Without the key,
stored secrets cannot be decrypted and older versions of them cannot be recovered.

```sh
openssl rand -base64 32 > master.key
chmod 0444 master.key
```

Set the installation values in a local `.env` or your deployment environment. The version must name a published
pre-release, without the `v` of its tag; no `latest` image is published.

```sh
export RUNTIME_VERSION=0.1.0-alpha.1
export RUNTIME_PUBLIC_URL=https://runtime.example.com
export RUNTIME_DATABASE_PASSWORD='replace-with-a-safe-password'
export RUNTIME_SETUP_TOKEN="$(openssl rand -hex 24)"
export RUNTIME_MASTER_KEY_PATH="$PWD/master.key"
export RUNTIME_TRUSTED_PROXIES=127.0.0.1/32
```

Start the control plane. The server applies its embedded database migrations on startup. The first request to the
dashboard opens setup, which needs `RUNTIME_SETUP_TOKEN`.

```sh
docker compose -f deploy/compose.yaml up --detach
```

Configure the reverse proxy to forward HTTPS traffic to `127.0.0.1:8080`. Set `RUNTIME_TRUSTED_PROXIES` to the
address ranges from which the proxy connects to the server; otherwise every caller appears to share the proxy's address
and sign-in limits and address restrictions cannot distinguish them. Follow [account-access.md](account-access.md) for
proxy and sign-in settings.

The server stores assets in the `assets` volume by default. For S3-compatible storage, set the `RUNTIME_ASSET_S3_*`
settings described in [asset-storage.md](asset-storage.md). Storage location changes are accepted explicitly with
`runtime storage accept`; a moved or replaced profile is not adopted silently.

## Add an agent

Create an enrolment token in the dashboard or with the CLI after setup. An enrolment token is single-use and is needed
only until the agent has enrolled.

```sh
docker compose -f deploy/compose.yaml --profile agent up --detach \
  --env-file .env
```

Set these environment variables for the agent:

| Variable | Purpose |
| --- | --- |
| `RUNTIME_SERVER_URL` | The control plane address the agent calls, normally the public HTTPS URL |
| `RUNTIME_ENROLMENT_TOKEN` | The single-use token created for this agent |
| `RUNTIME_AGENT_NAME` | A name that distinguishes the machine |
| `RUNTIME_DATA_DIRECTORY` | The agent's persistent data directory; mount it outside the container |
| `RUNTIME_CAPACITY_MEMORY_BYTES`, `RUNTIME_CAPACITY_CPU_MILLIS` | Optional advertised capacity; zero detects it |
| `RUNTIME_PROVIDERS` | Optional provider list, such as `docker,files` or a panel provider |
| `RUNTIME_AGENT_LABELS` | Optional placement labels, such as `region=au,disk=ssd` |

Agents make outbound connections only. They do not need an inbound firewall rule for normal deployment, console,
file, backup, or transfer work. A Docker agent controls the host's container engine through `/var/run/docker.sock`,
which is equivalent to root access on that machine. Keep the Docker socket and the agent's data directory out of reach
of containers and users that should not manage the host.

Panel providers are configured from the agent's environment as [panel-providers.md](panel-providers.md) describes.
They are separate from the `docker` provider and can be enabled alongside it.

## Backups

There are two different backups to protect:

1. **The control plane.** PostgreSQL, the asset store, and the master key together hold configuration, releases,
   audit history, stored secrets, and the objects releases refer to. Back them up as a related set. A database backup
   without the asset store loses release content; a database backup without the master key loses encrypted secrets.
2. **Application data.** Runtime's backup capability archives an instance's data on its agent and stores verified
   archives in the `backups` storage purpose. It is not a substitute for a control-plane backup.

### Back up the control plane

Runtime backs itself up while it runs, as [control-recovery.md](control-recovery.md) defines. Create a recovery key on a
machine other than the server, and keep the file in at least two safe places. **Without it, no backup can be restored.**

```sh
docker run --rm ghcr.io/vontask/runtime-server:$RUNTIME_VERSION recovery keygen > recovery.key
```

The command shows the public key, which starts with `age1`, and the file holds it as well. On the server, choose a
directory on another disk or a mounted share, and let the server's user write to it:

```sh
install -d -m 0700 -o 65532 -g 65532 /mnt/backup/runtime
```

Add the public key and the directory to `.env`, and recreate the server:

```sh
RUNTIME_RECOVERY_RECIPIENTS=age1...
RUNTIME_RECOVERY_PATH=/mnt/backup/runtime
```

Then switch the schedule on, and make the first backup at once:

```sh
runtime recovery set --mode managed --cron '0 3 * * 0' --time-zone Australia/Sydney --keep 3 --overdue-hours 192
runtime recovery start
runtime recovery status
```

Note the signer that the dashboard shows under Settings, Runtime backups, and keep it with the recovery key.

An S3-compatible bucket is an alternative or an addition. Set `RUNTIME_RECOVERY_S3_BUCKET`, `_ENDPOINT`, `_REGION`,
`_PREFIX`, `_ACCESS_KEY_ID`, `_SECRET_KEY_FILE`, and `_PATH_STYLE` in an override file, and mount the secret key as a
file. They mean the same as the `RUNTIME_ASSET_S3_` settings of [asset-storage.md](asset-storage.md). Use another
account or at least another bucket than for the assets.

For other tools, `recovery create` writes the same encrypted backup to standard output, and `recovery report` records the
outcome, so that a missing backup still causes a warning in the mode `external`:

```sh
docker compose -f deploy/compose.yaml exec -T server runtime-server recovery create --to - > runtime.tar
docker compose -f deploy/compose.yaml exec -T server runtime-server recovery report --outcome succeeded
```

### Back up an instance

Create a backup through the dashboard, CLI, or API. A backup is a verified archive and a file list; a policy can hold
its retention and protection. The CLI examples are:

```sh
runtime backup create <instance-id> --label before-upgrade
runtime backup list --instance <instance-id>
runtime backup show <backup-id>
runtime backup protect <backup-id>
```

Use `runtime backup policies list` to inspect retention. A protected backup is never removed by retention or ordinary
deletion; clear protection deliberately before deleting it. The complete contract, including batches and exemptions,
is in [backups.md](backups.md).

## Restore and recovery

### Recover the control plane

Recovery needs the image of the same or a newer version, a backup, and the private recovery key. No running control
plane is involved. Stop the original server first if it still exists, because two servers must never control the same
agents.

1. Put `compose.yaml` and the backup on the new host. Check the backup, and write out its settings and master key:

   ```sh
   mkdir recovered
   docker run --rm --interactive --user 0:0 --volume /mnt/backup/runtime:/backup:ro --volume "$PWD/recovered:/out" \
     ghcr.io/vontask/runtime-server:$RUNTIME_VERSION recovery extract --from /backup --identity-file - \
     --signer <signer> --output /out < recovery.key
   install -m 0444 recovered/master.key master.key
   ```

2. Write `.env` with the values from `recovered/environment`, above all `RUNTIME_PUBLIC_URL`, and with a new
   `RUNTIME_DATABASE_PASSWORD`. Set `RUNTIME_RECOVERY_PATH` to the directory of the backup, which user 65532 must be able
   to read.
3. Restore into the empty database and the empty assets volume. Compose starts PostgreSQL for this:

   ```sh
   docker compose -f deploy/compose.yaml run --rm --no-TTY server recovery restore \
     --from /var/lib/runtime/recovery --identity-file - --signer <signer> < recovery.key
   ```

   The command refuses a database or storage that is in use. Repeat it if it was interrupted. `--force` deletes what is
   there.
4. Start the server, sign in again, and follow what the command printed about agents, revoked access, and deployments.
5. Check `runtime instance list`, `runtime master-key list`, and `runtime audit health`. Then switch the backups of
   Runtime on again, and delete `recovered`, which contains secrets.

Use `--from s3` with the settings of the bucket, or `--from` with a tar file, for backups in another place. Without a
recovery key, only a separate copy of the database, the assets, and the master key can help.

### Restore an instance

Request a restore from a backup to the same instance or another compatible instance. The server stages the archive on
the target agent, stops the application when the operation needs to, verifies the archive and manifest, swaps the data
aside, and keeps the replaced directory. Check the restored application before running `runtime backup accept
<restore-id>`, which starts the undo window of 7 days. `runtime backup undo <restore-id> --reason <text>` puts the
replaced data back before acceptance or within that window. A failed or cancelled restore before
the swap leaves the live data untouched. See [backups.md](backups.md) for the full sequence.

### Recover a failed release or lost machine

Use a release rollback or redeploy for a failed application release. For a lost agent, enrol a replacement machine,
place the instance there, and restore its latest backup. An instance relocation requires the source machine; if it is
gone, do not guess at retained data. Record the loss, check the audit history, restore from backup where possible, and
keep the old agent's credentials revoked.

## Upgrade

Before upgrading, run `runtime recovery start` and wait until the backup has succeeded.

### With an updater

An updater verifies a release, replaces one component, and returns to the previous version when the new one does not
work. [runtime-updates.md](runtime-updates.md) defines what it guarantees. Start it beside the server and the agent:

```sh
docker compose -f deploy/compose.yaml --profile updates up --detach
docker compose -f deploy/compose.yaml --profile agent --profile agent-updates up --detach
```

Each updater holds the Docker socket, which is equivalent to root access on the machine. It has no network listener and
changes only the container whose label names it. It writes the installed image to `.env` beside the Compose file, so a
later `docker compose up` keeps the version. An administrator of the installation then updates from the dashboard or
with the client:

```sh
runtime update check
runtime update preview
runtime update start
```

For standalone programs, run `runtime-updater server` or `runtime-updater agent` as the service instead of the program
itself. `RUNTIME_UPDATER_DIRECTORY` names a directory that only the updater can write to. At its first start the updater
installs the program that lies beside it. It passes its environment to that program and stops it when it is stopped
itself. `runtime-updater -help` lists the settings.

If PostgreSQL runs on another machine, read [what the copy of the database needs](runtime-updates.md#database) first.
Create its role with `CREATEDB` and make it the owner of the database, or choose an `external` backup for each update.

The updater and the command-line client are updated by hand, as
[runtime-updates.md](runtime-updates.md#installations) explains.

### By hand

Without an updater, change `RUNTIME_VERSION` to the next published release and recreate the server and agents. Remove
`RUNTIME_SERVER_IMAGE` and `RUNTIME_AGENT_IMAGE` from `.env` if an updater wrote them, because they take precedence:

```sh
docker compose -f deploy/compose.yaml pull
docker compose -f deploy/compose.yaml up --detach
```

The server runs forward migrations at startup. Rolling upgrades across several control-plane replicas are not yet
supported; keep one server during an upgrade. Never edit an applied migration or move a published tag. If an upgrade
fails, restore the prior version and its matching database backup. An older server refuses to start against a newer
schema and exits with `schema_newer`. A server that exits with `schema_busy` could not migrate because another program
kept a table locked. Stop other servers, and wait for a running backup of the database, before starting it again.

## Operator checklist

- Keep the private recovery key and the signer away from the server and from its backups.
- Put TLS in front of the server and set trusted proxies.
- Back up the control plane on a schedule to another machine or provider, and rehearse a recovery.
- Use backup policies and protection for important instances, and verify a restore on a non-critical instance.
- Restrict the Docker socket and agent data directory to trusted administrators.
- Configure audit delivery if records must survive loss of the server.
- Monitor server and agent metrics on a separate address as [telemetry-metrics.md](telemetry-metrics.md) describes.
- Treat this software as pre-release: interfaces and stored data may change without migration.
