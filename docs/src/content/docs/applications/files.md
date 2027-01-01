---
title: Live files
description: Looking at and changing files of a running instance, and what happens when a file belongs to a release.
status: experimental
sidebar:
    order: 5
---

Configuration should come from a release. Sometimes you still need to see what is actually on a machine, rescue a file
that the application has written, or delete a cache. The file manager does this without a login on the machine, with
Runtime's permissions and audit log.

## Two kinds of files

| | |
| --- | --- |
| **Managed** files | Came with the release. Runtime knows what they should contain |
| All others | Were written by the application or by people. Runtime never changes them in a deployment |

The listing shows which is which, and whether a managed file now differs from its release, as `DRIFTED`:

```cli
runtime file list web-production-0 --app storefront/web --env production --path conf
```

In the dashboard, open the instance and choose its files. A [volume](/docs/runtime/applications/volumes) is a place of
its own. Choose it in the dashboard, or name it with `--volume`:

```cli
runtime file list store-production-0 --app storefront/store --env production --volume data
```

## Reading and downloading

```sh
runtime file read web-production-0 conf/site.conf --app storefront/web --env production
runtime file download web-production-0 uploads --archive --file uploads.tar.gz \
  --app storefront/web --env production
```

Text files of up to 1 MiB can be read and edited directly. Downloads have no such limit, continue after an interruption,
and are verified at the end. `--archive` packs a directory.

A file into which Runtime has inserted a secret can be read only by people with `secret.reveal`. Others see that it
exists. [Protected paths](/docs/runtime/security/protecting-secrets#protecting-files-that-runtime-did-not-write) do not
appear at all.

## Changing files

```sh
runtime file mkdir web-production-0 uploads/2027 --app storefront/web --env production
runtime file upload web-production-0 logo.png uploads/2027/logo.png --app storefront/web --env production
runtime file delete web-production-0 cache --app storefront/web --env production
```

The directory for an upload has to exist. `runtime file compress` and `runtime file extract` create and unpack `.zip`
and `.tar.gz` archives on the machine. An archive that contains a link or a path outside the target is refused as a
whole.

There is no undo. Download a file before you replace or delete it if you may need it again.

### Changing a managed file

A change to a managed file is refused at first:

```text
The active release owns "nightly.sh". Change it through a draft, or allow drift for this change.
```

The reason is that the next deployment would replace your change, and nobody would know what you had found out. If the
change should last, [publish it](/docs/runtime/configuration/drafts-and-review). To try something out on one instance
nevertheless, add `--managed`:

```cli
runtime file write web-production-0 conf/site.conf -f site.conf --managed --app storefront/web --env production
```

This also needs `config.write`, and is refused if a policy requires [approval](/docs/runtime/security/approvals) for
such changes. The file then counts as drifted. The next deployment makes a copy of it on the machine and restores the
version from the release, unless [Loop](/docs/runtime/loop) is set up to take the change over into the configuration.

## If a change is refused as busy

File changes and deployments never happen at the same time. If you receive `instance_busy`, a deployment is replacing
files at this moment. Wait until it is finished and try again.
