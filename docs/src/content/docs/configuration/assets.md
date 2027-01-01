---
title: Assets
description: How to store plugins, archives, and other large files, place them in an application, and move to a new version.
status: experimental
sidebar:
    order: 6
---

An asset is a file that is too large for the configuration itself, or that a build produces, such as a plugin, a data
set, or an archive. Runtime stores its content separately and records exactly which version each release contains.

Assets need storage, either a directory of the server or a bucket in S3-compatible storage. Without it, uploads are
refused with `asset_storage_missing`.

## Uploading a file

An asset belongs to a place and can be used there and beneath it:

```cli
runtime asset upload catalogue.tar.gz --scope shop --label 2026-12
```

The label is for people. Runtime itself numbers the versions and identifies the content by its SHA-256 digest.

## Placing it in an application

An entry puts one version of the asset at a path. It is inherited, limited, and protected like a
[file](/docs/runtime/configuration/files-and-layers):

```cli
runtime apply shop/web data/catalogue.tar.gz --kind asset --asset catalogue.tar.gz -m "Add the catalogue"
```

The agent downloads the content when the application is deployed, checks its digest, and keeps a copy for later
deployments on the same machine. If the disk has too little space, the deployment fails before it changes anything.

Runtime delivers an asset as it is. It does not unpack archives, replace variables, or apply patches in it.

## Moving to a new version

Uploading a file under the same name adds a version. **Applications keep the version that their configuration names**, so
an upload alone never changes one. Place the asset again to use the newest version:

```cli
runtime asset upload catalogue.tar.gz --scope shop --label 2027-01
```

```cli
runtime apply shop/web data/catalogue.tar.gz --kind asset --asset catalogue.tar.gz -m "Use the January catalogue"
```

To return to an earlier version, name it with `--asset-version`. `runtime asset versions` lists what exists.

## Archiving and retention

`runtime asset archive` hides an asset and frees its name. Applications that use it keep working and can still be
deployed.

Runtime deletes the content of a version only when nothing needs it any more, and by default not before 14 days have
passed. As long as a kept release or revision uses a version, its content stays, and every release and revision is kept
unless the workspace has a rule that says otherwise.

The database does not contain the content of assets. A backup therefore needs both, as
[Back up and upgrade the server](/docs/runtime/getting-started/backup-and-upgrade) describes.
