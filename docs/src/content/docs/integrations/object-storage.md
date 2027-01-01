---
title: Object storage
description: Keeping assets and transfers in S3-compatible storage, testing the access, and moving to another bucket.
status: experimental
sidebar:
    order: 3
---

Plugins, archives, and other [assets](/docs/runtime/configuration/assets) are stored in a directory of the server by
default. That is sufficient for one server and a moderate amount of data. Object storage is the better choice in these
cases:

- **Large files or many machines.** The agents download assets directly from the storage, and their traffic does not
  pass through the server.
- **Several servers.** All of them need access to the same files.
- **Limited disk space** on the machine of the server.

Any service with the S3 API can be used. Runtime has been tested with Amazon S3, Cloudflare R2, Garage, and Versity
Gateway.

## One bucket for assets

If you only want to store assets in a bucket, set the access in the environment of the server, and remove
`RUNTIME_ASSET_DIRECTORY`:

```properties
RUNTIME_ASSET_S3_ENDPOINT=https://objects.example.net
RUNTIME_ASSET_S3_REGION=auto
RUNTIME_ASSET_S3_BUCKET=example-runtime
RUNTIME_ASSET_S3_PREFIX=production
RUNTIME_ASSET_S3_ACCESS_KEY_ID=example
RUNTIME_ASSET_S3_SECRET_KEY_FILE=/run/secrets/storage
```

The endpoint is the address of the service without the name of the bucket, and can be left out for Amazon S3. Some
services that you host yourself also need `RUNTIME_ASSET_S3_PATH_STYLE=true`. The secret key is read from a file, so
that it does not appear in the environment of the container.

Do this before you upload the first asset. A server that already has assets in a directory finds them only if you
[move them](#moving-to-another-location) too.

## Several places for different purposes

With a configuration file, different kinds of data can use different storage:

| Purpose | What is stored |
| --- | --- |
| `assets` | The assets. They stay as long as a release or revision uses them |
| `transfers` | Files on their way to or from an instance. They are deleted when the transfer ends |
| `backups` | Reserved for backups of instances, which are planned |
| `imports` | Files of another system that Runtime may only read, for example for an [import from DVC](/docs/runtime/integrations/dvc) |

Each storage location is called a profile. Name the file with `RUNTIME_STORAGE_FILE`, and remove the `RUNTIME_ASSET_`
settings for the directory or bucket:

```yaml
profiles:
  objects:
    kind: s3
    endpoint: https://objects.example.net
    region: auto
    bucket: example-runtime
    prefix: production
    credentials:
      assets:
        access_key_id: example
        secret_key_file: /run/secrets/assets
  disk:
    kind: local
    directory: /var/lib/runtime/storage
purposes:
  assets: objects
  transfers: disk
```

Credentials are given for each purpose, so a key for transfers can be kept from reading assets. Runtime keeps the data
of each purpose and workspace below a prefix of its own, even in one bucket.

If you run several servers, all of them need the same file. A server that finds a mistake in it does not start, and
names the profile and field in its log.

Two further settings of a profile are useful with browsers and separate networks. `public_endpoint` is the address that
agents and browsers use if they cannot reach `endpoint`. `direct_uploads: true` lets browsers send large files straight
to the storage, which also requires a CORS rule in the bucket for the address of your dashboard.

## Importing from other storage

To import files of another system, such as the backups of a panel or a [DVC repository](/docs/runtime/integrations/dvc),
Runtime needs to read its bucket. Each workspace can add import profiles for this purpose under **Settings** and
**Import profiles**, or with `runtime import-profile create`. This requires the permission to change workspace settings.

Runtime never writes to this storage. It encrypts the credentials and does not show them again. If you change anything
except the name of a profile, enter both credentials again. You can delete a profile when no unfinished import and no
imported backup needs it. Backups that you have handed over to Runtime do not count.

Everyone who may import in the workspace can use its profiles. Limit the key to the bucket, and set a prefix if the
bucket also contains files that they should not read.

If a profile is refused with `address_forbidden`, its endpoint is in a private network. The operator can allow the
network with `RUNTIME_DELIVERY_NETWORKS`, as for [webhooks](/docs/runtime/integrations/webhooks).

Operators can also offer storage with `imports` credentials in the configuration file above. Every workspace can read it
unless the profile lists the IDs of the workspaces that may:

```yaml
profiles:
  previous-panel:
    kind: s3
    region: eu-west-1
    bucket: example-panel-backups
    workspaces: [0190a5c8-7f3e-7cc1-9d2b-3f1a5b6c7d8e]
    credentials:
      imports:
        access_key_id: example
        secret_key_file: /run/secrets/panel-read
```

Set this list on every such profile if several teams or customers share the installation. `runtime workspace get` shows
the ID of a workspace.

## Permissions of the key

Create a key that can access only this bucket:

| Purpose | On objects | On the bucket |
| --- | --- | --- |
| `assets`, `transfers` | `s3:PutObject`, `s3:GetObject`, `s3:DeleteObject`, `s3:AbortMultipartUpload`, `s3:ListMultipartUploadParts` | `s3:ListBucket`, `s3:ListBucketMultipartUploads` |
| `imports` | `s3:GetObject` | `s3:ListBucket` |

For Cloudflare R2, this corresponds to a token with "Object Read & Write", or "Object Read only" for imports. To replace
a secret key, overwrite its file. The server reads it again within 10 seconds and does not have to be restarted.

## Testing the access

The server tests every profile when it starts. You can repeat the test at any time:

```cli
runtime storage check objects
```

It writes, reads, and deletes small objects, and names the permission that appears to be missing. A step that is
`unsupported` is not an error. Runtime then avoids the function in question.

`runtime storage list` shows all profiles with their purposes, the number of objects, and the result of the latest test.
Both commands require an administrator of the installation.

## Moving to another location

The database records where each object is. If you change the bucket, endpoint, or prefix of a profile, the server
refuses to use it and reports `storage_moved`, because otherwise every asset would seem to have vanished. To move:

1. Stop all servers. Anything stored after the copy would be lost.
2. Copy all objects to the new location without changing their keys, for example with `rclone`.
3. Start one server with the new settings.
4. Let Runtime check that every object has arrived, and accept the location:

```cli
runtime storage accept objects
```

The command compares the presence and size of all objects. If some are missing, it changes nothing and reports
`storage_incomplete` with their number. Run it against the address of the server itself, because a load balancer sends
no requests to a server that is not ready yet.

Two installations can share a bucket if each has a prefix of its own. Runtime refuses a prefix that belongs to another
installation with `storage_foreign`, since it would otherwise treat the files there as abandoned.

Remember that the database refers to these files, and that a [backup](/docs/runtime/getting-started/backup-and-upgrade)
has to cover both.
